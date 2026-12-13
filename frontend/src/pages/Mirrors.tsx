import { type FormEvent, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconAdjustments, IconCloudDownload, IconFile, IconFileCode, IconPlus, IconRefresh, IconTrash } from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { count, dateTime, fileLink, fmtBytes, fmtInterval, publicBase, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { Mirror, MirrorFile, MirrorInput, MirrorPreview } from '../lib/types'
import { Button, CopyButton, CopyField, Empty, Field, Input, Loading, Notice, Switch, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { IntervalPicker } from '../ui/interval'

const FILES: [string, string, string] = ['файл', 'файла', 'файлов']

/** Reads the "own fields" box: empty is no fields, else a JSON object. */
function parseFields(text: string): { fields?: Record<string, unknown>; error?: string } {
  if (!text.trim()) return {}
  let v: unknown
  try {
    v = JSON.parse(text)
  } catch {
    return { error: 'Это не JSON: проверьте кавычки и запятые' }
  }
  if (!v || typeof v !== 'object' || Array.isArray(v)) return { error: 'Нужен объект в фигурных скобках, например { "minVersion": "1.2.0" }' }
  if ('assets' in v) return { error: 'Список файлов assets ведёт панель, его менять нельзя' }
  return { fields: v as Record<string, unknown> }
}

/** Which system a file is for, from its name. */
function platform(name: string) {
  const n = name.toLowerCase()
  if (n.includes('windows') || n.includes('win64') || n.includes('win32') || n.endsWith('.exe') || n.endsWith('.msi')) return 'Windows'
  if (n.includes('macos') || n.includes('darwin') || n.endsWith('.dmg') || n.endsWith('.pkg')) return 'macOS'
  if (n.includes('android') || n.endsWith('.apk')) return 'Android'
  if (n.includes('linux') || n.endsWith('.appimage') || n.endsWith('.deb') || n.endsWith('.rpm')) return 'Linux'
  if (n.includes('ios') || n.endsWith('.ipa')) return 'iOS'
  return 'Другое'
}

const PLATFORM_ORDER = ['Windows', 'macOS', 'Linux', 'Android', 'iOS', 'Другое']

function byPlatform<T extends { name: string }>(files: T[]) {
  const groups = new Map<string, T[]>()
  for (const f of files) {
    const p = platform(f.name)
    groups.set(p, [...(groups.get(p) || []), f])
  }
  return PLATFORM_ORDER.filter((p) => groups.has(p)).map((p) => ({ platform: p, files: groups.get(p)! }))
}

export function Mirrors() {
  useTitle('Зеркало')
  useNow()
  const list = useAsync(() => api.get<Mirror[]>('mirrors'), [])
  const busy = !!list.data?.some((m) => m.syncing || m.state.status === 'pending')
  useInterval(() => void list.reload(), busy ? 1500 : 30_000)
  const [form, setForm] = useState<Mirror | 'new' | null>(null)
  const manifests = (list.data || []).filter((m) => m.kind === 'manifest')
  const files = (list.data || []).filter((m) => m.kind === 'file')

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <div className="crumbs">
            <Link to="/storage">Хранилище</Link>
          </div>
          <h1>Зеркало</h1>
          <p>
            Копии файлов с GitHub и других сайтов на вашем домене. Дайте ссылку на manifest.json или на сам файл: панель скачает его, выдаст
            ссылку с вашего сервера и будет сама забирать новые версии.
          </p>
        </div>
        <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setForm('new')}>
          Добавить ссылку
        </Button>
      </div>
      {list.error && <Notice tone="error">{list.error.message}</Notice>}
      {!list.data ? (
        <Loading />
      ) : list.data.length === 0 ? (
        <section className="panel">
          <Empty
            icon={<IconCloudDownload size={30} />}
            title="Ссылок пока нет"
            action={
              <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setForm('new')}>
                Добавить ссылку
              </Button>
            }
          >
            Например, …/releases/latest/download/manifest.json — панель покажет программы из манифеста и предложит выбрать, какие скачать. Или
            …/releases/latest/download/App-setup.exe — панель скачает файл и даст постоянную ссылку на него.
          </Empty>
        </section>
      ) : (
        <>
          {manifests.map((m) => (
            <ManifestCard key={m.id} m={m} onEdit={() => setForm(m)} onChanged={() => void list.reload()} />
          ))}
          {files.length > 0 && (
            <section className="panel">
              <div className="panel-head">
                <div>
                  <h2>Файлы</h2>
                  <p>Отдельные файлы по ссылкам, обновляются, когда меняется оригинал</p>
                </div>
              </div>
              <div className="mirror-filelist">
                {files.map((m) => (
                  <FileRow key={m.id} m={m} onEdit={() => setForm(m)} onChanged={() => void list.reload()} />
                ))}
              </div>
            </section>
          )}
        </>
      )}
      <MirrorForm
        mirror={form}
        onClose={() => setForm(null)}
        onSaved={() => {
          setForm(null)
          void list.reload()
        }}
      />
    </div>
  )
}

/** Sync and delete, shared by both kinds of mirrors. */
function useMirrorActions(m: Mirror, onChanged: () => void) {
  const me = useMe()
  const { toast, confirm } = useOverlay()
  const [syncing, setSyncing] = useState(false)
  const sync = async () => {
    setSyncing(true)
    try {
      await api.post(`mirrors/${m.id}/sync`, { baseUrl: publicBase(me) })
      onChanged()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setSyncing(false)
    }
  }
  const remove = async () => {
    const ok = await confirm({
      title: `Удалить «${m.name}»?`,
      body: `Файлы (${fmtBytes(m.state.bytes)}) удалятся с сервера, и ссылки на них перестанут работать.`,
      confirm: 'Удалить',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del(`mirrors/${m.id}`)
      toast('Удалено')
      onChanged()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  return { sync, remove, syncing }
}

function Progress({ m }: { m: Mirror }) {
  const p = m.state.progress
  return (
    <div className="mirror-progress" aria-live="polite">
      <div className="progress">
        <i style={{ width: p && p.total ? `${Math.round((p.done / p.total) * 100)}%` : '4%' }} />
      </div>
      <span className="small muted">
        {p
          ? `Скачиваю ${p.file}: ${fmtBytes(p.done)}${p.total ? ` из ${fmtBytes(p.total)}` : ''}${p.count > 1 ? `, файл ${p.index} из ${p.count}` : ''}`
          : 'Проверяю ссылку…'}
      </span>
    </div>
  )
}

function StateNotices({ m }: { m: Mirror }) {
  const me = useMe()
  const base = publicBase(me)
  const st = m.state
  const working = m.syncing || st.status === 'pending'
  return (
    <>
      {working && <Progress m={m} />}
      {st.status === 'error' && st.error && !working && (
        <Notice tone="error">
          {st.error}
          {st.syncedAt ? ' Клиенты получают прежнюю копию.' : ''}
          {st.nextCheckAt ? ` Следующая попытка ${relTime(st.nextCheckAt)}.` : ''}
        </Notice>
      )}
      {!m.fixedBase && m.kind === 'manifest' && m.baseUrl && m.baseUrl !== base && (
        <Notice tone="warn">
          Ссылки в манифесте построены от адреса {m.baseUrl}, а панель сейчас открыта по {base}. Нажмите «Проверить сейчас», чтобы перестроить их.
        </Notice>
      )}
    </>
  )
}

function checkText(m: Mirror) {
  const st = m.state
  const every = m.intervalHours ? fmtInterval(m.intervalHours * 60) : 'только вручную'
  const parts = [every]
  if (st.checkedAt) parts.push(`последняя ${relTime(st.checkedAt)}`)
  if (m.intervalHours && st.nextCheckAt && !m.syncing) parts.push(`следующая ${relTime(st.nextCheckAt)}`)
  return parts.join(', ')
}

function ManifestCard({ m, onEdit, onChanged }: { m: Mirror; onEdit: () => void; onChanged: () => void }) {
  const { sync, remove, syncing } = useMirrorActions(m, onChanged)
  const st = m.state
  const working = m.syncing || st.status === 'pending'
  const files = st.files || []
  const mirrored = files.filter((f) => f.mirrored)
  const rest = files.filter((f) => !f.mirrored)
  const own = Object.keys(m.fields || {})

  return (
    <section className="panel">
      <div className="panel-head">
        <div className="grow mirror-title">
          <h2>
            <IconFileCode size={17} className="muted" aria-hidden /> {m.name}
          </h2>
          <p className="truncate" title={m.url}>
            Манифест: {m.url}
          </p>
        </div>
        <div className="row-flex">
          <Button size="sm" busy={syncing || working} onClick={() => void sync()} icon={<IconRefresh size={15} />}>
            {working ? 'Обновляется…' : 'Проверить сейчас'}
          </Button>
          <Button size="sm" variant="ghost" onClick={onEdit} icon={<IconAdjustments size={15} />} disabled={working}>
            Настройки
          </Button>
          <Button size="sm" variant="ghost" iconOnly onClick={() => void remove()} title="Удалить" aria-label={`Удалить ${m.name}`} icon={<IconTrash size={15} />} />
        </div>
      </div>
      <div className="panel-body stack">
        <StateNotices m={m} />
        <dl className="facts">
          <dt>Версия</dt>
          <dd>{st.version || (working ? 'скачивается' : '—')}</dd>
          <dt>На сервере</dt>
          <dd>
            {count(mirrored.length, FILES)} из {files.length}, {fmtBytes(st.bytes)}
          </dd>
          <dt>Проверка</dt>
          <dd>{checkText(m)}</dd>
        </dl>
        {m.link && (
          <div className="stack-s">
            <h3 className="mirror-sub">Ссылка на манифест</h3>
            <CopyField value={m.link} />
            <p className="small muted">
              Копия манифеста, в которой ссылки на скачанные файлы ведут на ваш сервер.{' '}
              {own.length ? `Свои поля: ${own.join(', ')}. Остальное как в оригинале.` : 'Остальные поля как в оригинале.'}
            </p>
          </div>
        )}
        {mirrored.length > 0 && (
          <div className="stack-s">
            <MirrorTable files={mirrored} latest={m.id} />
            <p className="small muted">
              Кнопка копирует постоянную ссылку вида …/mirror/{m.id}/latest/имя-файла. Она не меняется с выходом новых версий и всегда ведёт на
              текущую.
            </p>
          </div>
        )}
        {rest.length > 0 && (
          <details className="mirror-files">
            <summary>
              {mirrored.length ? 'Остальные' : 'Файлы манифеста'}: {count(rest.length, FILES)} по исходным ссылкам
            </summary>
            <MirrorTable files={rest} />
          </details>
        )}
      </div>
    </section>
  )
}

/** latest: the mirror's folder, to copy links that outlive the version. */
function MirrorTable({ files, latest }: { files: MirrorFile[]; latest?: string }) {
  const me = useMe()
  return (
    <div className="table-wrap">
      <table className="table mirror-table">
        <tbody>
          {files.map((f) => (
            <tr key={f.name}>
              <td className="mono-soft mirror-name">{f.name}</td>
              <td className="muted nowrap mirror-platform">{platform(f.name)}</td>
              <td className="num muted nowrap">{f.size ? fmtBytes(f.size) : '—'}</td>
              <td className="nowrap">{f.mirrored ? <span className="tag tag-ok">на сервере</span> : <span className="tag tag-muted">по исходной ссылке</span>}</td>
              <td className="actions">
                {f.mirrored && f.key && (
                  <CopyButton
                    text={fileLink(me, 'mirror', latest ? `${latest}/latest/${f.name}` : f.key)}
                    label={latest ? `Скопировать постоянную ссылку на ${f.name}` : `Скопировать ссылку на ${f.name}`}
                  />
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function FileRow({ m, onEdit, onChanged }: { m: Mirror; onEdit: () => void; onChanged: () => void }) {
  const { sync, remove, syncing } = useMirrorActions(m, onChanged)
  const st = m.state
  const working = m.syncing || st.status === 'pending'
  const f = st.files?.[0]
  const facts = [st.version, f?.size ? fmtBytes(f.size) : '', st.syncedAt ? `скачан ${dateTime(st.syncedAt)}` : '', checkText(m)].filter(Boolean)
  return (
    <div className="mirror-file">
      <div className="spread">
        <div className="mirror-title grow">
          <b>
            <IconFile size={16} className="muted" aria-hidden /> {m.name}
          </b>
          <span className="small muted truncate" title={m.url}>
            {m.url}
          </span>
        </div>
        <div className="row-flex">
          <Button size="sm" busy={syncing || working} onClick={() => void sync()} icon={<IconRefresh size={15} />} title="Проверить сейчас">
            {working ? 'Обновляется…' : 'Проверить'}
          </Button>
          <Button size="sm" variant="ghost" iconOnly onClick={onEdit} disabled={working} title="Настройки" aria-label={`Настройки ${m.name}`} icon={<IconAdjustments size={15} />} />
          <Button size="sm" variant="ghost" iconOnly onClick={() => void remove()} title="Удалить" aria-label={`Удалить ${m.name}`} icon={<IconTrash size={15} />} />
        </div>
      </div>
      <StateNotices m={m} />
      {m.link && <CopyField value={m.link} />}
      <span className="small muted">{facts.join(', ')}</span>
    </div>
  )
}

function emptyInput(): MirrorInput {
  return { id: '', name: '', kind: 'file', url: '', all: false, assets: [], intervalHours: 6, baseUrl: '' }
}

function MirrorForm({ mirror, onClose, onSaved }: { mirror: Mirror | 'new' | null; onClose: () => void; onSaved: () => void }) {
  const me = useMe()
  const { toast } = useOverlay()
  const editing = mirror && mirror !== 'new' ? mirror : null
  const [form, setForm] = useState<MirrorInput>(emptyInput)
  const [preview, setPreview] = useState<MirrorPreview | null>(null)
  const [looking, setLooking] = useState(false)
  const [lookError, setLookError] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [fieldsText, setFieldsText] = useState('')
  const [ownOpen, setOwnOpen] = useState(false)
  const parsed = parseFields(fieldsText)

  const inspect = async (url: string, keep?: MirrorInput) => {
    if (!url.trim()) return
    setLooking(true)
    setLookError('')
    setPreview(null)
    try {
      const p = await api.post<MirrorPreview>('mirrors/inspect', { url: url.trim() })
      setPreview(p)
      setForm((f) =>
        keep
          ? { ...keep, kind: p.kind }
          : { ...f, url: url.trim(), kind: p.kind, name: p.name, id: p.id, all: false, assets: [] },
      )
    } catch (e) {
      setLookError(errorText(e))
    } finally {
      setLooking(false)
    }
  }

  useEffect(() => {
    if (!mirror) return
    setError('')
    setLookError('')
    setPreview(null)
    if (mirror === 'new') {
      setForm(emptyInput())
      setFieldsText('')
      setOwnOpen(false)
    } else {
      const own = mirror.fields && Object.keys(mirror.fields).length ? JSON.stringify(mirror.fields, null, 2) : ''
      setFieldsText(own)
      setOwnOpen(!!own)
      const f: MirrorInput = {
        id: mirror.id,
        name: mirror.name,
        kind: mirror.kind,
        url: mirror.url,
        all: !!mirror.all,
        assets: mirror.assets || [],
        intervalHours: mirror.intervalHours,
        baseUrl: mirror.baseUrl,
      }
      setForm(f)
      if (mirror.kind === 'manifest') void inspect(mirror.url, f)
    }
  }, [mirror]) // eslint-disable-line react-hooks/exhaustive-deps

  const set = <K extends keyof MirrorInput>(k: K, v: MirrorInput[K]) => setForm((f) => ({ ...f, [k]: v }))
  const toggle = (name: string) => set('assets', form.assets.includes(name) ? form.assets.filter((a) => a !== name) : [...form.assets, name])
  const files = preview?.files || []
  const known = !!preview || !!editing
  const kind = preview?.kind || form.kind
  const pickedSize = kind === 'manifest' ? files.filter((a) => form.all || form.assets.includes(a.name)).reduce((n, a) => n + a.size, 0) : files[0]?.size || 0

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!known || (editing && form.url.trim() !== editing.url && !preview)) {
      void inspect(form.url, editing ? form : undefined)
      return
    }
    if (parsed.error) {
      setError(`Свои поля манифеста: ${parsed.error.charAt(0).toLowerCase()}${parsed.error.slice(1)}`)
      return
    }
    setSaving(true)
    setError('')
    try {
      const body = { ...form, kind, fields: kind === 'manifest' ? parsed.fields : undefined, baseUrl: publicBase(me) }
      if (editing) await api.put(`mirrors/${editing.id}`, body)
      else await api.post('mirrors', body)
      toast(editing ? 'Сохранено, проверяю ссылку' : 'Добавлено, файлы скачиваются')
      onSaved()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Modal
      open={!!mirror}
      onClose={onClose}
      title={editing ? `Настройки «${editing.name}»` : 'Добавить ссылку'}
      wide={kind === 'manifest' && known}
      footer={
        <>
          <span className="small muted grow">{known && pickedSize > 0 ? `Займёт на сервере около ${fmtBytes(pickedSize)}` : ''}</span>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" type="submit" form="mirror-form" busy={saving || looking}>
            {!known ? 'Проверить ссылку' : editing ? 'Сохранить' : 'Добавить'}
          </Button>
        </>
      }
    >
      <form id="mirror-form" className="stack" onSubmit={submit}>
        {error && <Notice tone="error">{error}</Notice>}
        <Field label="Ссылка" hint="На manifest.json или на сам файл, например https://github.com/…/releases/latest/download/App-setup.exe">
          {(id) => (
            <div className="input-group">
              <Input
                id={id}
                mono
                value={form.url}
                onChange={(e) => {
                  set('url', e.target.value)
                  if (!editing) setPreview(null)
                }}
                placeholder="https://"
                required
                autoFocus={!editing}
              />
              {(editing || known) && (
                <Button onClick={() => void inspect(form.url, editing ? form : undefined)} busy={looking}>
                  Проверить
                </Button>
              )}
            </div>
          )}
        </Field>
        {lookError && <Notice tone="error">{lookError}</Notice>}
        {looking && <Loading>Открываю ссылку…</Loading>}

        {known && !looking && (
          <>
            {preview && (
              <p className="mirror-found">
                {preview.kind === 'manifest'
                  ? `Манифест${preview.version ? ` версии ${preview.version}` : ''}: ${count(preview.files.length, FILES)}.`
                  : `Файл ${preview.files[0]?.name}${preview.files[0]?.size ? `, ${fmtBytes(preview.files[0].size)}` : ''}${preview.version ? `, версия ${preview.version}` : ''}.`}
              </p>
            )}
            <div className="form-grid">
              <Field label="Название">{(id) => <Input id={id} value={form.name} onChange={(e) => set('name', e.target.value)} required />}</Field>
              <Field label="Папка в бакете mirror" hint={editing ? 'Папку поменять нельзя' : 'Входит в ссылки на файлы'}>
                {(id) => <Input id={id} mono value={form.id} disabled={!!editing} onChange={(e) => set('id', e.target.value.toLowerCase())} required />}
              </Field>
              <IntervalPicker
                units={['off', 'hour', 'day', 'week']}
                value={form.intervalHours * 60}
                onChange={(v) => set('intervalHours', v / 60)}
              />
            </div>

            {kind === 'manifest' && preview && (
              <div className="stack-s">
                <div className="spread">
                  <h3 className="mirror-sub">Что скачать на сервер</h3>
                  <Switch checked={form.all} onChange={(v) => set('all', v)} label="Все файлы" />
                </div>
                {form.all ? (
                  <p className="small muted">
                    Панель будет держать все {count(files.length, FILES)} манифеста, включая те, что появятся в следующих версиях.
                  </p>
                ) : (
                  <div className="mirror-picker">
                    {byPlatform(files).map((g) => (
                      <fieldset key={g.platform}>
                        <legend>{g.platform}</legend>
                        {g.files.map((a) => (
                          <label key={a.name} className="mirror-pick">
                            <input type="checkbox" className="pick" checked={form.assets.includes(a.name)} onChange={() => toggle(a.name)} />
                            <span className="mono-soft truncate" title={a.name}>
                              {a.name}
                            </span>
                            <span className="small muted nowrap">{a.size ? fmtBytes(a.size) : ''}</span>
                          </label>
                        ))}
                      </fieldset>
                    ))}
                  </div>
                )}
                <p className="small muted">Невыбранные файлы останутся в копии манифеста со своими исходными ссылками.</p>
              </div>
            )}

            {kind === 'manifest' && (
              <details className="mirror-files mirror-own" open={ownOpen} onToggle={(e) => setOwnOpen(e.currentTarget.open)}>
                <summary>Свои поля манифеста</summary>
                <Field
                  label="JSON-объект"
                  error={fieldsText.trim() ? parsed.error : undefined}
                  hint={
                    <>
                      Поля добавляются в копию манифеста или заменяют такие же поля оригинала, и так при каждом обновлении. Значение null удаляет
                      поле.{preview?.fields?.length ? ` В оригинале есть: ${preview.fields.join(', ')}.` : ''} Если программа проверяет подпись
                      манифеста, изменённая копия может её не пройти.
                    </>
                  }
                >
                  {(id) => (
                    <Textarea
                      id={id}
                      rows={4}
                      value={fieldsText}
                      onChange={(e) => setFieldsText(e.target.value)}
                      placeholder={'{\n  "minVersion": "1.2.0"\n}'}
                    />
                  )}
                </Field>
              </details>
            )}
          </>
        )}
      </form>
    </Modal>
  )
}
