import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import { IconArchive, IconDownload, IconFolderSearch, IconLock, IconLockOpen, IconRestore, IconTrash, IconUpload } from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText, upload } from '../lib/api'
import { count, dateTime, fmtBytes, publicBase, relTime } from '../lib/format'
import { useAsync, useInterval, useNow } from '../lib/hooks'
import type { BackupFile, BackupJob, BackupSettings, BackupStatus } from '../lib/types'
import { Button, Field, Input, Loading, Notice, Select, Switch } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'

const EVERY: { value: number; label: string }[] = [
  { value: 0, label: 'Выключено' },
  { value: 12, label: 'Раз в 12 часов' },
  { value: 24, label: 'Раз в день' },
  { value: 72, label: 'Раз в 3 дня' },
  { value: 168, label: 'Раз в неделю' },
]
const KEEP = [3, 5, 7, 10]
const SETS: [string, string, string] = ['набор правил', 'набора правил', 'наборов правил']
const FILES: [string, string, string] = ['файл', 'файла', 'файлов']

const NODES: [string, string, string] = ['нода', 'ноды', 'нод']
const CERTS: [string, string, string] = ['сертификат', 'сертификата', 'сертификатов']

function contents(m: { rulesets: number; objects: number }) {
  return `${count(m.rulesets, SETS)}, ${count(m.objects, FILES)} в хранилище`
}

function servers(m: { nodes: number; certs: number }) {
  return `${count(m.nodes, NODES)}, ${count(m.certs, CERTS)}`
}

export function BackupsPanel() {
  const me = useMe()
  const base = publicBase(me)
  const { toast, confirm } = useOverlay()
  const status = useAsync(() => api.get<BackupStatus>('backups'), [])
  const [saving, setSaving] = useState(false)
  const [progress, setProgress] = useState<number | null>(null)
  // Jobs seen running on this page: their plain "created" result is worth
  // showing once; an automatic backup made overnight is not.
  const [watched, setWatched] = useState<Set<string>>(new Set())
  const picker = useRef<HTMLInputElement>(null)
  useNow()

  const st = status.data
  const running = st?.job ?? null
  useEffect(() => {
    if (running) setWatched((w) => (w.has(running.startedAt) ? w : new Set(w).add(running.startedAt)))
  }, [running])
  const last = st?.last
  const showLast =
    !!last &&
    last.kind !== 'auto' &&
    (!!last.error || last.op === 'restore' || watched.has(last.startedAt))
  const dismiss = async () => {
    try {
      status.setData(await api.post<BackupStatus>('backups/dismiss'))
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  useInterval(() => status.poll(), 1500, !!running)
  // Pick up an automatic backup that is about to be made.
  const dueSoon = !!st?.settings.everyHours && !!st.nextAutoAt && new Date(st.nextAutoAt).getTime() - Date.now() < 90_000
  const sendSoon = !!st?.unsent?.nextAt && new Date(st.unsent.nextAt).getTime() - Date.now() < 90_000
  useInterval(() => status.poll(), 20_000, (dueSoon || sendSoon) && !running)

  const save = async (next: BackupSettings) => {
    setSaving(true)
    try {
      status.setData(await api.put<BackupStatus>('backups/settings', { ...next, linkBase: base }))
      toast('Настройки бэкапов сохранены')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setSaving(false)
    }
  }

  const create = async () => {
    try {
      status.setData(await api.post<BackupStatus>('backups', { linkBase: base }))
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const [picked, setPicked] = useState<BackupFile | null>(null)
  const [asking, setAsking] = useState(false)
  const exclude = async () => {
    const ok = await confirm({
      title: 'Не класть ноды в бэкап?',
      body: 'Ноды, сертификаты и настройки перестанут попадать в новые бэкапы. Прежние архивы останутся как есть, их пароль не изменится.',
      confirm: 'Не класть',
    })
    if (!ok) return
    try {
      status.setData(await api.put<BackupStatus>('backups/password', { password: '' }))
      toast('Ноды больше не входят в бэкап')
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const remove = async (f: BackupFile) => {
    const ok = await confirm({
      title: 'Удалить бэкап?',
      body: `Файл ${f.name} удалится из папки backup на сервере. Вернуть его будет нельзя.`,
      confirm: 'Удалить',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del(`backups/files/${encodeURIComponent(f.name)}`)
      toast('Бэкап удалён')
      void status.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const send = async (file: File) => {
    const form = new FormData()
    form.append('file', file)
    setProgress(0)
    try {
      const saved = await upload<BackupFile>('backups/upload', form, setProgress).promise
      toast(`Архив ${saved.name} в папке, его можно восстановить`)
      void status.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setProgress(null)
    }
  }

  const check = async () => {
    await status.reload()
    toast('Папка проверена')
  }

  return (
    <section className="panel" id="backups">
      <div className="panel-head">
        <div>
          <h2>Бэкапы</h2>
          <p>Наборы правил с ручными правками, файлы хранилища, а под паролем ещё ноды и сертификаты. Логин, графики и журналы не входят.</p>
        </div>
        {st && (
          <Button size="sm" variant="ghost" icon={<IconFolderSearch size={15} />} onClick={check} disabled={status.loading && !running}>
            Проверить папку
          </Button>
        )}
      </div>
      {status.error && (
        <div className="panel-body">
          <Notice tone="error">{status.error.message}</Notice>
        </div>
      )}
      {!st ? (
        !status.error && <Loading />
      ) : (
        <>
          <div className="panel-body stack">
            {!st.ready && st.problem && <Notice tone="warn">{st.problem}</Notice>}
            {running && <JobNotice job={running} />}
            {!running && last && showLast && (
              <LastNotice job={last} onHide={dismiss} />
            )}
            <div className="backup-plan">
              <Field label="Создавать автоматически">
                {(id) => (
                  <Select id={id} value={st.settings.everyHours} disabled={saving} onChange={(e) => save({ ...st.settings, everyHours: Number(e.target.value) })}>
                    {EVERY.map((o) => (
                      <option key={o.value} value={o.value}>
                        {o.label}
                      </option>
                    ))}
                  </Select>
                )}
              </Field>
              <Field label="Хранить автоматических" hint="Более старые удаляются сами">
                {(id) => (
                  <Select id={id} value={st.settings.keep} disabled={saving} onChange={(e) => save({ ...st.settings, keep: Number(e.target.value) })}>
                    {[...new Set([...KEEP, st.settings.keep])]
                      .sort((a, b) => a - b)
                      .map((n) => (
                        <option key={n} value={n}>
                          {count(n, ['последний', 'последних', 'последних'])}
                        </option>
                      ))}
                  </Select>
                )}
              </Field>
              <div className="backup-switch">
                <Switch
                  checked={st.settings.telegram}
                  disabled={saving || !st.telegram}
                  onChange={(v) => save({ ...st.settings, telegram: v })}
                  label="Отправлять в Telegram"
                  hint={st.telegram ? 'Каждый новый бэкап, до 50 МБ' : 'Сначала задайте TELEGRAM_TOKEN и ADMIN_ID в .env'}
                />
              </div>
            </div>
            {st.settings.everyHours > 0 && <Schedule st={st} />}
            <div className={st.locked ? 'backup-lock is-on' : 'backup-lock'}>
              {st.locked ? <IconLock size={20} aria-hidden /> : <IconLockOpen size={20} aria-hidden />}
              <div>
                <b>{st.locked ? 'Ноды и сертификаты входят в бэкап' : 'Ноды и сертификаты в бэкап не входят'}</b>
                <span>
                  {st.locked
                    ? `Они зашифрованы паролем, он задан ${dateTime(st.locked)}. Без него эту часть не восстановить.`
                    : 'Если сервер с панелью сломается, ноды, сертификаты, доступы к DNS и настройки защиты придётся заводить заново. Задайте пароль, и они начнут попадать в бэкап: внутри ключи, поэтому без пароля нельзя.'}
                </span>
              </div>
              <div className="backup-lock-do">
                {st.locked && (
                  <Button size="sm" variant="ghost" onClick={exclude}>
                    Не класть
                  </Button>
                )}
                <Button size="sm" onClick={() => setAsking(true)}>
                  {st.locked ? 'Сменить пароль' : 'Задать пароль'}
                </Button>
              </div>
            </div>
            {st.lastError && <Notice tone="warn">{st.lastError}</Notice>}
            {st.unsent && running?.op !== 'send' && <Unsent u={st.unsent} busy={!!running} onStatus={(v) => status.setData(v)} />}
            <p className="small muted">
              Архивы лежат в папке backup рядом с docker-compose.yml. Чтобы перенести панель на другой сервер, положите архив в такую же
              папку там или загрузите его кнопкой ниже, затем нажмите «Восстановить».
            </p>
          </div>
          <div className="panel-foot backup-actions">
            <input
              ref={picker}
              type="file"
              hidden
              accept=".zip,application/zip"
              onChange={(e) => {
                const f = e.target.files?.[0]
                e.target.value = ''
                if (f) void send(f)
              }}
            />
            <Button
              variant="secondary"
              icon={<IconUpload size={16} />}
              busy={progress !== null}
              disabled={!st.ready}
              onClick={() => picker.current?.click()}
            >
              {progress !== null ? `Загружаю ${Math.round(progress * 100)}%` : 'Загрузить архив'}
            </Button>
            <Button variant="primary" icon={<IconArchive size={17} />} busy={running?.op === 'create'} disabled={!st.ready || !!running} onClick={create}>
              Создать бэкап
            </Button>
          </div>
          <FileList files={st.files} running={running} onRestore={setPicked} onDelete={remove} />
          <PasswordDialog open={asking} changing={!!st.locked} onClose={() => setAsking(false)} onDone={status.setData} />
          <RestoreDialog file={picked} base={base} onClose={() => setPicked(null)} onDone={status.setData} />
        </>
      )}
    </section>
  )
}

/** The password nodes and certificates are locked with. */
function PasswordDialog({ open, changing, onClose, onDone }: { open: boolean; changing: boolean; onClose: () => void; onDone: (st: BackupStatus) => void }) {
  const { toast } = useOverlay()
  const [password, setPassword] = useState('')
  const [repeat, setRepeat] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const form = useId()
  useEffect(() => {
    if (!open) return
    setPassword('')
    setRepeat('')
    setError('')
  }, [open])
  const save = async (e: FormEvent) => {
    e.preventDefault()
    if (password !== repeat) {
      setError('Пароль и повтор не совпадают')
      return
    }
    setError('')
    setBusy(true)
    try {
      onDone(await api.put<BackupStatus>('backups/password', { password }))
      toast('Пароль задан, ноды попадут в следующий бэкап')
      onClose()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={changing ? 'Новый пароль бэкапа' : 'Пароль бэкапа'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button type="submit" form={form} variant="primary" busy={busy}>
            Сохранить
          </Button>
        </>
      }
    >
      <form id={form} className="stack" onSubmit={save}>
        {error && <Notice tone="error">{error}</Notice>}
        <p>
          Сохраните пароль отдельно от сервера: панель его не покажет, а без него ноды из бэкапа не достать.
          {changing && ' У прежних архивов останется старый пароль.'}
        </p>
        <Field label="Пароль" hint="Не короче 10 символов. Не берите тот, с которым входите в панель.">
          {(id) => <Input id={id} type="password" autoComplete="new-password" minLength={10} maxLength={256} value={password} onChange={(e) => setPassword(e.target.value)} required autoFocus />}
        </Field>
        <Field label="Повторите пароль">
          {(id) => <Input id={id} type="password" autoComplete="new-password" minLength={10} maxLength={256} value={repeat} onChange={(e) => setRepeat(e.target.value)} required />}
        </Field>
      </form>
    </Modal>
  )
}

/** What a restore will change, and the password when nodes are inside. */
function RestoreDialog({ file, base, onClose, onDone }: { file: BackupFile | null; base: string; onClose: () => void; onDone: (st: BackupStatus) => void }) {
  const [withNodes, setWithNodes] = useState(true)
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const form = useId()
  useEffect(() => {
    if (!file) return
    setWithNodes(true)
    setPassword('')
    setError('')
  }, [file])
  const m = file?.manifest
  const locked = m?.locked
  const moved = !!m?.linkBase && m.linkBase !== base
  const ask = !!locked && withNodes && !file?.opens
  const go = async (e: FormEvent) => {
    e.preventDefault()
    if (!file) return
    setError('')
    setBusy(true)
    try {
      onDone(await api.post<BackupStatus>('backups/restore', { name: file.name, linkBase: base, servers: !!locked && withNodes, password: ask ? password : '' }))
      onClose()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={!!m}
      onClose={onClose}
      title="Восстановить из бэкапа?"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button type="submit" form={form} variant="danger" busy={busy}>
            Восстановить
          </Button>
        </>
      }
    >
      {m && (
        <form id={form} className="stack" onSubmit={go}>
          {error && <Notice tone="error">{error}</Notice>}
          <p>
            Наборы правил и файлы хранилища заменятся содержимым бэкапа от {dateTime(m.createdAt)}. В нём {contents(m)}.
          </p>
          {m.names && m.names.length > 0 && <p className="small muted">Наборы: {m.names.join(', ')}.</p>}
          {locked ? (
            <Switch
              checked={withNodes}
              onChange={setWithNodes}
              label="Вместе с нодами и сертификатами"
              hint={`В бэкапе ${servers(locked)}, доступы к DNS, настройки защиты и панели. Они заменят нынешние.`}
            />
          ) : (
            <p className="small muted">Нод и сертификатов в этом бэкапе нет, нынешние останутся как есть.</p>
          )}
          {ask && (
            <Field label="Пароль этого бэкапа">
              {(id) => <Input id={id} type="password" autoComplete="off" value={password} onChange={(e) => setPassword(e.target.value)} required autoFocus />}
            </Field>
          )}
          {moved && (
            <p>
              Бэкап сделан на {m.linkBase}. Здесь ссылки будут начинаться с {base}, поэтому в конфигах mihomo нужно заменить адрес.
              {locked && withNodes && ' Агенты на нодах знают прежний адрес панели. Чтобы они подключились сами, направьте этот домен на новый сервер.'}
            </p>
          )}
          <p>Перед этим панель сохранит нынешние данные в отдельный бэкап. Логин и пароль от панели не меняются.</p>
        </form>
      )}
    </Modal>
  )
}

/** The way from the last automatic backup to the next one. */
function Schedule({ st }: { st: BackupStatus }) {
  const every = st.settings.everyHours * 3600_000
  const last = st.lastAutoAt ? new Date(st.lastAutoAt).getTime() : 0
  const f = last ? Math.min(1, Math.max(0, (Date.now() - last) / every)) : null
  const next = st.nextAutoAt && new Date(st.nextAutoAt).getTime() > Date.now() + 45_000 ? relTime(st.nextAutoAt) : 'в течение минуты'
  return (
    <div>
      <div className="temper" role="img" aria-label={`Следующий автоматический бэкап ${next}`}>
        {f !== null && <i style={{ transform: `scaleX(${Math.max(f, 0.02)})` }} />}
      </div>
      <div className="temper-legend">
        <span>{last ? `Последний автоматический ${relTime(st.lastAutoAt)}` : 'Автоматических бэкапов ещё не было'}</span>
        <span>Следующий {next}</span>
      </div>
    </div>
  )
}

/** An archive that is on the server but has not reached Telegram. */
function Unsent({ u, busy, onStatus }: { u: NonNullable<BackupStatus['unsent']>; busy: boolean; onStatus: (v: BackupStatus) => void }) {
  const { toast } = useOverlay()
  const act = async (go: () => Promise<BackupStatus>) => {
    try {
      onStatus(await go())
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  const soon = u.nextAt && new Date(u.nextAt).getTime() > Date.now() + 45_000 ? relTime(u.nextAt) : 'в течение минуты'
  return (
    <Notice tone="warn">
      <div className="stack-s">
        <span>
          Бэкап {u.file} есть на сервере, но не ушёл в Telegram: {u.error.replace(/^Telegram: /, '')}.{u.nextAt && ` ${count(u.tries, ['попытка', 'попытки', 'попыток'])}, следующая ${soon}.`}
        </span>
        <div className="row-flex">
          {u.nextAt && (
            <Button size="sm" disabled={busy} onClick={() => act(() => api.post<BackupStatus>('backups/send'))}>
              Отправить сейчас
            </Button>
          )}
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => act(() => api.del<BackupStatus>('backups/send'))}>
            {u.nextAt ? 'Не отправлять' : 'Понятно'}
          </Button>
        </div>
      </div>
    </Notice>
  )
}

function JobNotice({ job }: { job: BackupJob }) {
  return (
    <Notice>
      {job.op === 'send'
        ? `Отправляю ${job.name} в Telegram…`
        : job.op === 'restore'
          ? `Восстанавливаю из ${job.name}. Сначала панель сохраняет нынешние данные, затем заменяет их.`
          : job.kind === 'auto'
            ? 'Создаю автоматический бэкап…'
            : 'Создаю бэкап…'}
    </Notice>
  )
}

function LastNotice({ job, onHide }: { job: BackupJob; onHide: () => void }) {
  const hide = (
    <button type="button" className="link-btn" onClick={onHide}>
      Скрыть
    </button>
  )
  if (job.error) {
    return (
      <Notice tone="error">
        {job.op === 'restore' ? `Восстановить из ${job.name} не получилось, данные остались прежними: ` : 'Бэкап не создан: '}
        {job.error} {hide}
      </Notice>
    )
  }
  if (job.op === 'create') {
    return (
      <Notice>
        Бэкап {job.name} создан. {hide}
      </Notice>
    )
  }
  const r = job.restore!
  const moved = r.oldBase && r.newBase && r.oldBase !== r.newBase
  return (
    <Notice>
      <div className="stack-s">
        <span>
          Восстановлено из {job.name}, в нём {contents(r)}. Наборы собираются заново, это займёт до минуты.
          {r.servers && ` Вернулись ${servers({ nodes: r.nodes || 0, certs: r.certs || 0 })} и настройки: ноды подключатся в течение минуты, если адрес панели прежний.`}
          {r.safety && ` Прежние данные сохранены в ${r.safety}.`}
        </span>
        {moved && (
          <span>
            Адрес ссылок сменился: был {r.oldBase}, теперь {r.newBase}. Замените его в конфигах mihomo, остальная часть ссылок прежняя.
            {r.rebased > 0 && ` ${count(r.rebased, ['источник ссылался', 'источника ссылались', 'источников ссылались'])} на старый адрес панели, панель их переписала.`}
          </span>
        )}
        {!r.oldBase && <span>В бэкапе нет адреса старой панели. Проверьте, с какого адреса mihomo скачивает ссылки.</span>}
        <span>{hide}</span>
      </div>
    </Notice>
  )
}

const KIND: Record<string, { label: string; cls: string }> = {
  auto: { label: 'автоматический', cls: 'tag tag-muted' },
  manual: { label: 'вручную', cls: 'tag tag-muted' },
  'before-restore': { label: 'до восстановления', cls: 'tag tag-warn' },
}

interface ListProps {
  files: BackupFile[]
  running: BackupJob | null
  onRestore: (f: BackupFile) => void
  onDelete: (f: BackupFile) => void
}

function FileList({ files, running, onRestore, onDelete }: ListProps) {
  if (files.length === 0) {
    return <div className="panel-body muted backup-empty">В папке пока нет бэкапов.</div>
  }
  return (
    <div className="backup-list">
      {files.map((f) => {
        const m = f.manifest
        const kind = m && KIND[m.kind]
        return (
          <div key={f.name} className="backup-row">
            <div className="backup-what">
              <div className="row-flex">
                <b>{m ? dateTime(m.createdAt) : dateTime(f.modTime)}</b>
                {f.foreign ? <span className="tag tag-domain">с другого сервера</span> : kind && <span className={kind.cls}>{kind.label}</span>}
              </div>
              <span className="mono-soft small truncate" title={f.name}>
                {f.name}
              </span>
            </div>
            <div className="backup-inside">
              {m ? (
                <>
                  <span>
                    {contents(m)}
                    {m.locked && `, ${servers(m.locked)}`}
                  </span>
                  {m.linkBase && <span className="small muted truncate">{m.linkBase}</span>}
                </>
              ) : (
                <span className="small text-error">{f.error}</span>
              )}
            </div>
            <span className="backup-size muted nowrap">{fmtBytes(f.size)}</span>
            <div className="backup-row-actions">
              <a className="btn btn-ghost btn-sm" href={`api/backups/files/${encodeURIComponent(f.name)}`} download={f.name}>
                <IconDownload size={15} aria-hidden />
                Скачать
              </a>
              {m && (
                <Button size="sm" icon={<IconRestore size={15} />} disabled={!!running} onClick={() => onRestore(f)}>
                  Восстановить
                </Button>
              )}
              <Button size="sm" variant="ghost" iconOnly aria-label={`Удалить ${f.name}`} title="Удалить" disabled={running?.name === f.name} onClick={() => onDelete(f)}>
                <IconTrash size={15} />
              </Button>
            </div>
          </div>
        )
      })}
    </div>
  )
}
