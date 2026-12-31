import { useEffect, useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { IconAdjustments, IconListCheck, IconPlus, IconRefresh, IconServer2, IconTrash } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, fmtNum, relTime } from '../lib/format'
import { guardDraft } from '../lib/guarddraft'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { BlockList, GuardPage, GuardSettings } from '../lib/types'
import { Button, Field, Input, Loading, Notice, SaveBar, Segmented, Select, Switch, Tabs, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { crowdsecLine } from './NodeCrowdSec'

/** What each feature does, in the words of remnanode-tools. */
const FEATURES: { id: string; title: string; hint: (s: GuardSettings) => string }[] = [
  { id: 'scan', title: 'Анти-скан портов', hint: () => 'перебор закрытых портов: сначала подозрение, при продолжении — бан' },
  { id: 'ssh', title: 'Защита SSH от перебора', hint: (s) => `больше ${s.sshRate} подключений в минуту с IP — сначала drop, потом бан` },
  { id: 'syn', title: 'Лимит SYN-флуда с одного IP', hint: (s) => `${s.synRate} новых соединений в секунду с адреса, лишнее отбрасывается без бана` },
  { id: 'icmp', title: 'Лимит пинга', hint: () => 'не больше 10 ICMP echo в секунду с адреса' },
  {
    id: 'flood',
    title: 'Защита от флуда',
    hint: () => 'отбрасывает лавину UDP и TCP вне соединений, а забаненные адреса — раньше и с меньшей нагрузкой на процессор',
  },
  { id: 'bl', title: 'Блок-листы IP', hint: () => 'адреса из включённых списков (госсети, СКИПА, сканеры, Spamhaus…) блокируются полностью' },
  {
    id: 'conn',
    title: 'Лимит соединений с одного IP',
    hint: (s) => `больше ${s.connLimit} соединений — отказ. Осторожно: мобильные операторы держат тысячи абонентов за одним IP`,
  },
]

const GROUPS: { id: BlockList['group']; title: string; note: string }[] = [
  { id: 'russia', title: 'Россия', note: 'госсети и сканеры' },
  { id: 'reputation', title: 'Репутация', note: 'сканеры всего мира и известные плохие сети' },
  { id: 'own', title: 'Свои', note: 'списки по ссылке' },
]

/** What each level of a list means: they count in opposite ways. */
const LEVELS: Record<string, (level: number) => string> = {
  firehol: (n) =>
    [
      'Самые опасные сети. Клиентов почти не задевает.',
      'Ещё и адреса, с которых атаковали за последние двое суток. Бывают домашние: кто-то из клиентов может не подключиться.',
      'Ещё и замеченные за последние 30 дней. Риск отрезать клиентов самый большой.',
    ][n - 1],
  ipsum: (n) =>
    `Адреса, которые есть минимум в ${n} чёрных списках, примерно ${{ 7: '400', 6: '1 500', 5: '4 000', 4: '10 000', 3: '21 000' }[n]}. ` +
    (n > 5 ? 'Клиентов почти не задевает.' : n === 5 ? 'Риск задеть клиента небольшой.' : 'Кто-то из клиентов может не подключиться.'),
}

const lines = (s: string) =>
  s
    .split(/[\s,;]+/)
    .map((x) => x.trim())
    .filter(Boolean)

/** How the protection stands on one node. */
function nodeState(n: GuardPage['nodes'][number], version: string): { tone: 'ok' | 'warn' | 'error' | 'muted'; text: string } {
  const g = n.guard
  if (g?.foreign) return { tone: 'warn', text: 'стоит защита другого скрипта — снимите её там же, чтобы управляла панель' }
  if (n.mode !== 'manage') return { tone: 'muted', text: 'агент в режиме «только наблюдать»' }
  if (!n.protect) return g?.managed ? { tone: 'warn', text: 'снимается…' } : { tone: 'muted', text: 'выключена' }
  if (g?.error) return { tone: 'error', text: g.error }
  if (!n.online) return { tone: 'muted', text: 'нода не на связи' }
  if (g?.pending) return { tone: 'warn', text: 'применяется, ждёт подтверждения связи…' }
  if (g?.applied && g.applied === version) return { tone: 'ok', text: 'действует' }
  if (g?.applied) return { tone: 'warn', text: 'обновляется до нового профиля…' }
  return { tone: 'warn', text: 'ждёт агента' }
}

type Tab = 'nodes' | 'profile' | 'lists'
type ListDraft = Pick<BlockList, 'id' | 'name' | 'urls' | 'enabled' | 'level'>
/** Everything on the page that waits for «Сохранить». */
type Form = GuardSettings & { whitelistText: string; localText: string; excludeText: string; lists: ListDraft[]; /** Only those switched here. */ nodes: Record<string, boolean> }

const toForm = (d: GuardPage): Form => ({
  ...d.settings,
  whitelistText: d.settings.whitelist.join('\n'),
  localText: d.settings.local.join('\n'),
  excludeText: d.settings.exclude.join('\n'),
  lists: d.lists.map(({ id, name, urls, enabled, level }) => ({ id, name, urls, enabled, level })),
  nodes: {},
})

/** Two forms are the same when they say the same, in whatever order. */
const ordered = (f: Form) =>
  JSON.stringify({
    ...f,
    features: [...f.features].sort(),
    whitelist: lines(f.whitelistText),
    local: lines(f.localText),
    exclude: lines(f.excludeText),
    whitelistText: '',
    localText: '',
    excludeText: '',
    lists: [...f.lists].sort((a, b) => a.id.localeCompare(b.id)),
    nodes: {},
  })

export function Protect() {
  useTitle('Защита')
  useNow()
  const { toast } = useOverlay()
  const page = useAsync(() => api.get<GuardPage>('guard'), [])
  const d = page.data
  const busy = !!d && (d.updating || d.nodes.some((n) => n.protect && n.online && n.guard?.applied !== (n.want || d.version)))
  useInterval(() => page.poll(), busy ? 3000 : 15_000)
  const [params, setParams] = useSearchParams()
  const asked = params.get('tab')
  const tab: Tab = asked === 'profile' || asked === 'lists' ? asked : 'nodes'
  // What is being edited; without changes the page shows what the server keeps.
  const [draft, setDraftOnly] = useState<Form | null>(() => guardDraft.get<Form>())
  const setDraft = (f: Form | null) => {
    guardDraft.set(f)
    setDraftOnly(f)
  }
  const kept = useMemo(() => d && toForm(d), [d])
  const form = draft || kept
  const dirty = !!draft && !!kept && !!d && (ordered(draft) !== ordered(kept) || d.nodes.some((n) => (draft.nodes[n.id] ?? n.protect) !== n.protect))
  useEffect(() => {
    if (!dirty) return
    const ask = (e: BeforeUnloadEvent) => e.preventDefault()
    addEventListener('beforeunload', ask)
    return () => removeEventListener('beforeunload', ask)
  }, [dirty])
  const [saving, setSaving] = useState(false)
  const [adding, setAdding] = useState(false)

  const set = <K extends keyof Form>(k: K, v: Form[K]) => form && setDraft({ ...form, [k]: v })
  const toggleFeature = (id: string, on: boolean) => form && set('features', on ? [...form.features.filter((x) => x !== id), id] : form.features.filter((x) => x !== id))

  const save = async () => {
    if (!form || !kept || !d) return
    setSaving(true)
    const { whitelistText, localText, excludeText, lists, nodes, ...rest } = form
    try {
      await api.put<GuardSettings>('guard/settings', {
        ...rest,
        whitelist: lines(whitelistText),
        local: lines(localText),
        exclude: lines(excludeText),
        lists,
        nodes: Object.fromEntries(d.nodes.filter((n) => (nodes[n.id] ?? n.protect) !== n.protect).map((n) => [n.id, nodes[n.id]])),
      })
      await page.reload()
      setDraft(null)
      toast('Сохранено: ноды получат изменения за полминуты')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setSaving(false)
    }
  }

  const protect = (id: string, on: boolean) => form && set('nodes', { ...form.nodes, [id]: on })
  const setList = (id: string, to: Partial<ListDraft>) => form && set('lists', form.lists.map((l) => (l.id === id ? { ...l, ...to } : l)))
  const removeList = (id: string) => form && set('lists', form.lists.filter((l) => l.id !== id))

  const updateNow = async () => {
    try {
      await api.post('guard/update')
      toast('Списки скачиваются заново')
      setTimeout(() => void page.reload(), 1500)
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  if (!d || !form) return page.error ? <Notice tone="error">{page.error.message}</Notice> : <Loading />
  const blOn = form.features.includes('bl')
  // The lists as they will be: with what the server knows of those it has.
  const lists = form.lists.map((l): BlockList & { fresh?: boolean } => {
    const have = d.lists.find((x) => x.id === l.id)
    return have ? { ...have, ...l } : { ...l, group: 'own', v4: 0, v6: 0, fresh: true }
  })
  const working = d.nodes.filter((n) => nodeState(n, n.want || d.version).tone === 'ok').length

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Защита</h1>
          <p>
            Правила nftables на нодах: один профиль на все, включается на каждой. Порты защита не закрывает (это делает ufw), а режет атаки на открытые. Если после
            применения связь с панелью пропала на 2,5 минуты, защита снимается сама.
          </p>
        </div>
      </div>
      {page.error && <Notice tone="error">{page.error.message}</Notice>}

      <Tabs
        label="Разделы защиты"
        value={tab}
        onChange={(t) => setParams(t === 'nodes' ? {} : { tab: t }, { replace: true })}
        items={[
          {
            value: 'nodes',
            label: 'Ноды',
            icon: <IconServer2 size={16} aria-hidden />,
            extra: d.nodes.length > 0 && <span className="tab-count">{`${working} из ${d.nodes.length}`}</span>,
            title: `Защита действует на ${working} из ${d.nodes.length}`,
          },
          { value: 'profile', label: 'Профиль', icon: <IconAdjustments size={16} aria-hidden /> },
          { value: 'lists', label: 'Блок-листы', icon: <IconListCheck size={16} aria-hidden />, extra: <span className="tab-count">{lists.filter((l) => l.enabled).length}</span> },
        ]}
      />

      <div key={tab} className="stack page-in">
      {tab === 'nodes' && (
      <section className="panel">
        <div className="panel-head">
          <h2>Где работает</h2>
          <span className="small muted">
            профиль <span className="mono">{d.version}</span>
          </span>
        </div>
        {d.nodes.length === 0 ? (
          <div className="panel-body small muted">
            Нод пока нет: добавьте их в <Link to="/infra/nodes">«Нодах»</Link>.
          </div>
        ) : (
          <div className="xray-table" role="table">
            <div className="xray-tr xray-th pt-tr" role="row">
              <span role="columnheader">Нода</span>
              <span role="columnheader">Состояние</span>
              <span role="columnheader">Защита</span>
              <span role="columnheader">CrowdSec</span>
            </div>
            {d.nodes.map((n) => {
              const on = form.nodes[n.id] ?? n.protect
              const st =
                on === n.protect ? nodeState(n, n.want || d.version) : ({ tone: 'warn', text: on ? 'включится, когда сохраните' : 'снимется, когда сохраните' } as const)
              const cs = crowdsecLine(n.crowdsec)
              return (
                <div key={n.id} className="xray-tr pt-tr" role="row">
                  <span role="cell" className="truncate">
                    <Link className="pt-node" to={`/infra/nodes/${n.id}?tab=protect`}>
                      <span className={`dot ${n.online ? 'dot-ok' : 'dot-error'}`} aria-hidden />
                      {n.name}
                    </Link>
                  </span>
                  <span role="cell" className={`small pt-state pt-${st.tone}`} title={st.text}>
                    {st.text}
                  </span>
                  <span role="cell">
                    <Switch
                      checked={on}
                      disabled={n.mode !== 'manage' || !!n.guard?.foreign}
                      onChange={(v) => protect(n.id, v)}
                      label={on ? 'Включена' : 'Выключена'}
                    />
                  </span>
                  <span role="cell">
                    <Link to={`/infra/nodes/${n.id}?tab=protect`} className={`pt-cs small pt-${n.online ? cs.tone : 'muted'}`} title="CrowdSec этой ноды: состояние и настройка">
                      {cs.text}
                    </Link>
                  </span>
                </div>
              )
            })}
          </div>
        )}
      </section>
      )}

      {tab === 'profile' && (
      <section className="panel">
        <div className="panel-head">
          <div>
            <h2>Что отбивать</h2>
            <p>Мусорные пакеты отбрасываются всегда</p>
          </div>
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
            <Field label="Анти-скан: портов в минуту">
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
            hint={`IP и сети через запятую или с новой строки: обходят все лимиты, баны и блок-листы. Адреса панели Remnawave${d.panelIps.length ? ` (${d.panelIps.join(', ')})` : ''} из настроек добавляются сами.`}
          >
            {(id) => <Textarea id={id} rows={3} value={form.whitelistText} onChange={(e) => set('whitelistText', e.target.value)} />}
          </Field>
        </div>
      </section>
      )}

      {tab === 'lists' && (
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
          const items = lists.filter((l) => l.group === g.id)
          if (items.length === 0) return null
          return (
            <div key={g.id} className="pt-group">
              <div className="pt-group-head">
                <b>{g.title}</b> <span className="small muted">{g.note}</span>
              </div>
              {items.map((l) => (
                <div key={l.id} className="pt-list">
                  <Switch
                    checked={l.enabled}
                    onChange={(enabled) => setList(l.id, { enabled })}
                    label={l.name}
                    hint={l.levels ? l.urls[0].replace(/[^/]*$/, '') : l.urls.join(', ')}
                  />
                  <span className="small pt-list-stat">
                    {l.version ? (
                      <>
                        {fmtNum(l.v4 + l.v6)} {l.v6 ? `(IPv6: ${fmtNum(l.v6)})` : ''}
                        <span className="muted line">
                          {l.levels && l.got !== l.level ? `это уровень ${l.got}` : relTime(l.updated)}
                          {l.proxied && l.status === 'ok' && ', через прокси'}
                        </span>
                      </>
                    ) : (
                      <span className="muted">{l.fresh ? 'скачается, когда сохраните' : l.enabled ? 'ещё не скачан' : '—'}</span>
                    )}
                  </span>
                  {!l.builtin && (
                    <Button
                      size="sm"
                      variant="ghost"
                      iconOnly
                      icon={<IconTrash size={15} />}
                      aria-label="Удалить список"
                      title="Удалить список"
                      onClick={() => removeList(l.id)}
                    />
                  )}
                  {l.levels && l.level && <LevelPicker list={l} onChange={(level) => setList(l.id, { level })} />}
                  {l.status === 'fail' && <span className="pt-error small">{l.error}</span>}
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
      </section>
      )}
      </div>
      <SaveBar show={dirty} busy={saving} onSave={save} onReset={() => setDraft(null)} />

      <AddList open={adding} onClose={() => setAdding(false)} taken={form.lists} onAdd={(l) => set('lists', [...form.lists, l])} />
    </div>
  )
}

/** How strict a list is: to the right it cuts more addresses. */
function LevelPicker({ list, onChange }: { list: BlockList; onChange: (level: number) => void }) {
  const levels = list.levels || []
  const at = levels.indexOf(list.level || 0)
  const text = (n: number) => LEVELS[list.id]?.(n) || ''
  return (
    <div className="pt-level">
      <div className="pt-level-bar">
        <span className="small muted">Осторожнее</span>
        <span className="pt-level-track">
          {levels.map((n) => (
            <i key={n} aria-hidden />
          ))}
          <input
            type="range"
            min={0}
            max={levels.length - 1}
            value={at}
            onChange={(e) => onChange(levels[Number(e.target.value)])}
            aria-label={`${list.name}: уровень`}
            aria-valuetext={`Уровень ${levels[at]}. ${text(levels[at])}`}
          />
        </span>
        <span className="small muted">Строже</span>
      </div>
      {/* All in one place: the longest sets the height, and nothing below jumps. */}
      <div className="pt-level-texts">
        {levels.map((n, i) => (
          <p key={n} className={`small ${i === at ? 'is-on' : ''}`}>
            <b>Уровень {n}.</b> {text(n)}
          </p>
        ))}
      </div>
    </div>
  )
}

function AddList({ open, onClose, taken, onAdd }: { open: boolean; onClose: () => void; taken: ListDraft[]; onAdd: (l: ListDraft) => void }) {
  const [id, setId] = useState('')
  const [name, setName] = useState('')
  const [urls, setUrls] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    if (!open) return
    setId('')
    setName('')
    setUrls('')
    setError('')
  }, [open])
  // The same rules as on the server: found here, not after «Сохранить».
  const submit = () => {
    const code = id.trim().toLowerCase()
    const links = lines(urls)
    const bad = links.find((u) => !u.startsWith('https://'))
    if (!/^[a-z0-9]{1,10}$/.test(code) || code === 'local') return setError('Код: латиница и цифры, до 10 знаков, кроме «local».')
    if (taken.some((l) => l.id === code)) return setError(`Список с кодом «${code}» уже есть.`)
    if (bad) return setError(`Ссылка должна начинаться с https://: ${bad}`)
    onAdd({ id: code, name: name.trim(), urls: links, enabled: true })
    onClose()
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
          <Button variant="primary" disabled={!id.trim() || !name.trim() || !urls.trim()} onClick={submit}>
            Добавить
          </Button>
        </>
      }
    >
      <div className="stack">
        {error && <Notice tone="error">{error}</Notice>}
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
