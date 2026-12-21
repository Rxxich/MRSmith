import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconDeviceFloppy, IconPlus, IconRefresh, IconShieldCheck, IconTrash } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, fmtNum, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { BlockList, GuardPage, GuardSettings } from '../lib/types'
import { Button, Field, Input, Loading, Notice, Segmented, Select, Switch, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'

/** What each feature does, in the words of remnanode-tools. */
const FEATURES: { id: string; title: string; hint: (s: GuardSettings) => string }[] = [
  { id: 'scan', title: 'Анти-скан портов', hint: () => 'SYN на закрытые порты: сначала подозрение, при продолжении — бан' },
  { id: 'ssh', title: 'Защита SSH от перебора', hint: (s) => `больше ${s.sshRate} подключений в минуту с IP — сначала drop, потом бан` },
  { id: 'syn', title: 'Лимит SYN-флуда с одного IP', hint: (s) => `${s.synRate} новых соединений в секунду с адреса, лишнее отбрасывается без бана` },
  { id: 'icmp', title: 'Лимит пинга', hint: () => 'не больше 10 ICMP echo в секунду с адреса' },
  { id: 'bl', title: 'Блок-листы IP', hint: () => 'адреса из списков ниже (госсети, СКИПА, сканеры, Spamhaus…) блокируются полностью' },
  {
    id: 'conn',
    title: 'Лимит соединений с одного IP',
    hint: (s) => `больше ${s.connLimit} соединений — отказ. Осторожно: мобильные операторы держат тысячи абонентов за одним IP`,
  },
]

const GROUPS: { id: BlockList['group']; title: string; note: string }[] = [
  { id: 'key', title: 'Важные', note: 'госсети и СКИПА — включены везде' },
  { id: 'reputation', title: 'Репутация', note: 'сканеры и известные плохие сети' },
  { id: 'own', title: 'Свои', note: 'списки по ссылке' },
]

const lines = (s: string) =>
  s
    .split(/[\s,;]+/)
    .map((x) => x.trim())
    .filter(Boolean)

/** How the protection stands on one node. */
function nodeState(n: GuardPage['nodes'][number], version: string): { tone: 'ok' | 'warn' | 'error' | 'muted'; text: string } {
  const g = n.guard
  if (g?.foreign) return { tone: 'warn', text: 'стоит защита remnanode-tools — снимите её в rnt, чтобы управляла панель' }
  if (n.mode !== 'manage') return { tone: 'muted', text: 'агент в режиме «только наблюдать»' }
  if (!n.protect) return g?.managed ? { tone: 'warn', text: 'снимается…' } : { tone: 'muted', text: 'выключена' }
  if (g?.error) return { tone: 'error', text: g.error }
  if (!n.online) return { tone: 'muted', text: 'нода не на связи' }
  if (g?.pending) return { tone: 'warn', text: 'применяется, ждёт подтверждения связи…' }
  if (g?.applied && g.applied === version) return { tone: 'ok', text: 'действует' }
  if (g?.applied) return { tone: 'warn', text: 'обновляется до нового профиля…' }
  return { tone: 'warn', text: 'ждёт агента' }
}

export function Protect() {
  useTitle('Защита')
  useNow()
  const { toast } = useOverlay()
  const page = useAsync(() => api.get<GuardPage>('guard'), [])
  const d = page.data
  const busy = !!d && (d.updating || d.nodes.some((n) => n.protect && n.online && n.guard?.applied !== d.version))
  useInterval(() => void page.reload(), busy ? 3000 : 15_000)
  const [form, setForm] = useState<(GuardSettings & { whitelistText: string; localText: string; excludeText: string }) | null>(null)
  const [saving, setSaving] = useState(false)
  const [adding, setAdding] = useState(false)
  const [crowdsec, setCrowdsec] = useState<string | null>(null)

  useEffect(() => {
    if (d && !form)
      setForm({
        ...d.settings,
        whitelistText: d.settings.whitelist.join('\n'),
        localText: d.settings.local.join('\n'),
        excludeText: d.settings.exclude.join('\n'),
      })
  }, [d, form])

  const set = <K extends keyof NonNullable<typeof form>>(k: K, v: NonNullable<typeof form>[K]) => setForm((f) => (f ? { ...f, [k]: v } : f))
  const toggleFeature = (id: string, on: boolean) =>
    setForm((f) => (f ? { ...f, features: on ? [...f.features.filter((x) => x !== id), id] : f.features.filter((x) => x !== id) } : f))

  const save = async () => {
    if (!form) return
    setSaving(true)
    try {
      const st = await api.put<GuardSettings>('guard/settings', {
        ...form,
        whitelist: lines(form.whitelistText),
        local: lines(form.localText),
        exclude: lines(form.excludeText),
      })
      setForm({ ...st, whitelistText: st.whitelist.join('\n'), localText: st.local.join('\n'), excludeText: st.exclude.join('\n') })
      toast('Профиль сохранён: защищённые ноды получат его за полминуты')
      await page.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setSaving(false)
    }
  }

  const protect = async (id: string, on: boolean) => {
    try {
      await api.put(`nodes/${id}/protect`, { on })
      await page.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const setList = async (l: BlockList, enabled: boolean) => {
    try {
      await api.put(`guard/lists/${l.id}`, { name: l.name, urls: l.urls, enabled })
      await page.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const removeList = async (l: BlockList) => {
    try {
      await api.del(`guard/lists/${l.id}`)
      await page.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const updateNow = async () => {
    try {
      await api.post('guard/update')
      toast('Списки скачиваются заново')
      setTimeout(() => void page.reload(), 1500)
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  if (page.error) return <Notice tone="error">{page.error.message}</Notice>
  if (!d || !form) return <Loading />
  const blOn = form.features.includes('bl')

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Защита</h1>
          <p>
            Защита нод на nftables, как в remnanode-tools: анти-скан, перебор SSH, SYN- и ICMP-флуд, мусорные пакеты, блок-листы. Один профиль на все
            ноды, включается на каждой. Порты она не закрывает (это делает ufw), а режет атаки на открытые. После применения агент проверяет связь с
            панелью: если её нет 2,5 минуты, защита снимается сама.
          </p>
        </div>
      </div>

      <section className="panel">
        <div className="panel-head">
          <h2>Ноды</h2>
          <span className="small muted">профиль {d.version}</span>
        </div>
        {d.nodes.length === 0 ? (
          <div className="panel-body small muted">
            Нод пока нет: добавьте их в <Link to="/infra/nodes">«Нодах»</Link>.
          </div>
        ) : (
          <div className="xray-table" role="table">
            {d.nodes.map((n) => {
              const st = nodeState(n, d.version)
              return (
                <div key={n.id} className="xray-tr pt-tr" role="row">
                  <span role="cell" className="truncate">
                    <span className={`dot ${n.online ? 'dot-ok' : 'dot-error'}`} aria-hidden /> <Link to={`/infra/nodes/${n.id}`}>{n.name}</Link>
                  </span>
                  <span role="cell" className={`small pt-state pt-${st.tone}`} title={st.text}>
                    {st.text}
                  </span>
                  <span role="cell">
                    <Switch
                      checked={n.protect}
                      disabled={n.mode !== 'manage' || !!n.guard?.foreign}
                      onChange={(v) => protect(n.id, v)}
                      label={n.protect ? 'Включена' : 'Выключена'}
                    />
                  </span>
                  <span role="cell">
                    <Button size="sm" variant="ghost" disabled={n.mode !== 'manage' || !n.online} onClick={() => setCrowdsec(n.id)}>
                      CrowdSec
                    </Button>
                  </span>
                </div>
              )
            })}
          </div>
        )}
      </section>

      <section className="panel">
        <div className="panel-head">
          <h2>Профиль защиты</h2>
          <Button variant="primary" size="sm" icon={<IconDeviceFloppy size={15} />} busy={saving} onClick={save}>
            Сохранить
          </Button>
        </div>
        <div className="panel-body stack">
          <div className="pt-features">
            {FEATURES.map((f) => (
              <Switch
                key={f.id}
                checked={form.features.includes(f.id)}
                onChange={(v) => toggleFeature(f.id, v)}
                label={f.title}
                hint={f.hint(form)}
              />
            ))}
          </div>
          <div className="wiz-grid">
            <Field label="Срок бана">
              {() => (
                <Segmented
                  label="Срок бана"
                  value={form.banTime}
                  onChange={(v) => set('banTime', v)}
                  options={[
                    { value: '1h', label: '1 час' },
                    { value: '1d', label: '1 сутки' },
                    { value: '7d', label: '7 дней' },
                  ]}
                />
              )}
            </Field>
            <Field label="SSH: подключений в минуту">
              {(id) => <Input id={id} mono type="number" value={form.sshRate} onChange={(e) => set('sshRate', Number(e.target.value))} />}
            </Field>
            <Field label="Анти-скан: попыток в минуту">
              {(id) => <Input id={id} mono type="number" value={form.scanRate} onChange={(e) => set('scanRate', Number(e.target.value))} />}
            </Field>
            <Field label="SYN: соединений в секунду с IP">
              {(id) => <Input id={id} mono type="number" value={form.synRate} onChange={(e) => set('synRate', Number(e.target.value))} />}
            </Field>
            {form.features.includes('conn') && (
              <Field label="Соединений с одного IP">
                {(id) => <Input id={id} mono type="number" value={form.connLimit} onChange={(e) => set('connLimit', Number(e.target.value))} />}
              </Field>
            )}
          </div>
          <Field
            label="Белый список"
            hint={`IP и сети через запятую или с новой строки: обходят все лимиты, баны и блок-листы. Адреса панели Remnawave${d.panelIps.length ? ` (${d.panelIps.join(', ')})` : ''} из «Настроек нод» добавляются сами.`}
          >
            {(id) => <Textarea id={id} rows={3} value={form.whitelistText} onChange={(e) => set('whitelistText', e.target.value)} />}
          </Field>
        </div>
      </section>

      <section className={`panel ${blOn ? '' : 'pt-off'}`}>
        <div className="panel-head">
          <div>
            <h2>Блок-листы</h2>
            <p>
              {blOn
                ? 'Панель скачивает их сама и раздаёт нодам: на нодах GitHub не нужен.'
                : 'Включите «Блок-листы IP» в профиле, чтобы ноды их применяли.'}
            </p>
          </div>
          <div className="row-flex">
            <Select value={String(form.everyHours)} onChange={(e) => set('everyHours', Number(e.target.value))} aria-label="Как часто обновлять">
              {[1, 3, 6, 12, 24].map((h) => (
                <option key={h} value={h}>
                  {h === 24 ? 'раз в сутки' : `раз в ${count(h, ['час', 'часа', 'часов'])}`.replace('раз в 1 час', 'каждый час')}
                </option>
              ))}
            </Select>
            <Button size="sm" icon={<IconRefresh size={15} />} busy={d.updating} onClick={updateNow}>
              Обновить сейчас
            </Button>
            <Button size="sm" variant="ghost" icon={<IconPlus size={15} />} onClick={() => setAdding(true)}>
              Свой список
            </Button>
          </div>
        </div>
        {GROUPS.map((g) => {
          const items = d.lists.filter((l) => l.group === g.id)
          if (items.length === 0) return null
          return (
            <div key={g.id} className="pt-group">
              <div className="pt-group-head">
                <b>{g.title}</b> <span className="small muted">— {g.note}</span>
              </div>
              {items.map((l) => (
                <div key={l.id} className="pt-list">
                  <Switch checked={l.enabled} onChange={(v) => setList(l, v)} label={l.name} hint={l.urls.join(' · ')} />
                  <span className="small pt-list-stat">
                    {l.version ? (
                      <>
                        {fmtNum(l.v4 + l.v6)} {l.v6 ? `(IPv6: ${fmtNum(l.v6)})` : ''}
                        <span className="muted"> · {relTime(l.updated)}</span>
                      </>
                    ) : (
                      <span className="muted">{l.enabled ? 'ещё не скачан' : '—'}</span>
                    )}
                    {l.status === 'fail' && <span className="pt-error line">{l.error}</span>}
                  </span>
                  {!l.builtin && (
                    <Button
                      size="sm"
                      variant="ghost"
                      iconOnly
                      icon={<IconTrash size={15} />}
                      aria-label="Удалить список"
                      onClick={() => removeList(l)}
                    />
                  )}
                </div>
              ))}
            </div>
          )
        })}
        <div className="panel-body wiz-grid">
          <Field label="Свои адреса" hint="заблокировать полностью (IP и сети); частные сети пропускаются">
            {(id) => <Textarea id={id} rows={4} value={form.localText} onChange={(e) => set('localText', e.target.value)} />}
          </Field>
          <Field label="Исключения" hint="адреса, которые никакой список не блокирует">
            {(id) => <Textarea id={id} rows={4} value={form.excludeText} onChange={(e) => set('excludeText', e.target.value)} />}
          </Field>
        </div>
        <div className="panel-foot">
          <Button variant="primary" icon={<IconDeviceFloppy size={16} />} busy={saving} onClick={save}>
            Сохранить профиль
          </Button>
        </div>
      </section>

      <AddList open={adding} onClose={() => setAdding(false)} onDone={() => void page.reload()} />
      <CrowdSecDialog node={d.nodes.find((n) => n.id === crowdsec) || null} onClose={() => setCrowdsec(null)} />
    </div>
  )
}

function AddList({ open, onClose, onDone }: { open: boolean; onClose: () => void; onDone: () => void }) {
  const { toast } = useOverlay()
  const [id, setId] = useState('')
  const [name, setName] = useState('')
  const [urls, setUrls] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    try {
      await api.put(`guard/lists/${id.trim().toLowerCase()}`, { name, urls: lines(urls), enabled: true })
      toast('Список добавлен, панель скачает его за минуту')
      setId('')
      setName('')
      setUrls('')
      onDone()
      onClose()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Свой блок-лист"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} disabled={!id || !name || !urls} onClick={submit}>
            Добавить
          </Button>
        </>
      }
    >
      <div className="stack">
        <Field label="Код" hint="латиница и цифры, до 10 знаков: имя набора на нодах">
          {(fid) => <Input id={fid} mono value={id} onChange={(e) => setId(e.target.value)} placeholder="myscan" />}
        </Field>
        <Field label="Название">{(fid) => <Input id={fid} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
        <Field label="Ссылки" hint="https://, по одной в строке: по IP или сети в строке, CSV или JSON Spamhaus">
          {(fid) => <Textarea id={fid} rows={3} value={urls} onChange={(e) => setUrls(e.target.value)} />}
        </Field>
      </div>
    </Modal>
  )
}

function CrowdSecDialog({ node, onClose }: { node: GuardPage['nodes'][number] | null; onClose: () => void }) {
  const { toast } = useOverlay()
  const [scope, setScope] = useState<'ssh' | 'all'>('ssh')
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    if (!node) return
    setBusy(true)
    try {
      await api.post(`nodes/${node.id}/jobs`, { kind: 'crowdsec', crowdsec: { scope } })
      toast(
        <>
          Установка CrowdSec началась — ход на <Link to={`/infra/nodes/${node.id}`}>странице ноды</Link>
        </>,
      )
      onClose()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={!!node}
      onClose={onClose}
      title={`CrowdSec на ${node?.name || ''}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconShieldCheck size={16} />} busy={busy} onClick={submit}>
            Установить
          </Button>
        </>
      }
    >
      <div className="stack">
        <p className="small muted">
          CrowdSec разбирает логи sshd и nginx ноды, банит атакующих и получает общий список вредоносных адресов от сообщества. Ставится из
          репозитория CrowdSec, ключ проверяется по полному отпечатку. Адреса белого списка и панели Remnawave не банятся.
        </p>
        <Segmented
          label="Где блокировать"
          value={scope}
          onChange={setScope}
          options={[
            { value: 'ssh', label: 'Только SSH' },
            { value: 'all', label: 'Все порты' },
          ]}
        />
        <p className="small muted">
          {scope === 'ssh'
            ? 'Рекомендуется: мобильные операторы держат тысячи абонентов за одним IP, бан на всех портах задел бы клиентов.'
            : 'Строже, но возможны ложные баны клиентов за общими адресами операторов.'}
        </p>
      </div>
    </Modal>
  )
}
