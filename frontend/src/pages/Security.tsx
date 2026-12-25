import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { IconBan, IconLockOpen, IconListCheck, IconShieldCheck, IconUserExclamation, IconWorld } from '@tabler/icons-react'
import { api } from '../lib/api'
import { nameOf } from '../lib/attention'
import { count, dateTime, fmtClock, fmtCompact, fmtNum, plural, relTime } from '../lib/format'
import { useAsync, useDebounced, useInterval, useNow, useTitle } from '../lib/hooks'
import { KEY_LISTS, counterName, decisionText, detailGroups, listName, scenarioText } from '../lib/security'
import type { AlertsPage, BlockListsPage, Decision, DecisionReport, NodeList, NodeView } from '../lib/types'
import { BarChart } from '../ui/chart'
import { Button, Empty, Loading, Notice, SearchBox, Segmented, Select, Tabs } from '../ui/core'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Roll } from '../ui/counter'
import { useListMotion } from '../ui/motion'
import { isInstalled } from './NodeCrowdSec'
import { Pager, usePages } from '../ui/pager'

type Tab = 'alerts' | 'bans' | 'lists'

/** The query string of a page: one setter keeps the rest. */
function useParam() {
  const [params, setParams] = useSearchParams()
  const set = (k: string, v: string) => {
    const next = new URLSearchParams(params)
    if (v) next.set(k, v)
    else next.delete(k)
    setParams(next, { replace: true })
  }
  return [params, set] as const
}

export function Security() {
  useTitle('Безопасность')
  useNow()
  const [params, setParams] = useSearchParams()
  const asked = params.get('tab')
  const tab: Tab = asked === 'bans' || asked === 'lists' ? asked : 'alerts'
  const node = params.get('node') || ''
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const list = nodes.data?.nodes || []
  const nodeName = (id: string) => nameOf(nodes.data, id, nodes.data ? undefined : '…')
  // A new tab keeps only the node: periods and filters differ per tab.
  const switchTab = (t: Tab) => {
    const next = new URLSearchParams()
    if (t !== 'alerts') next.set('tab', t)
    if (node) next.set('node', node)
    setParams(next, { replace: true })
  }

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Безопасность</h1>
          <p>
            Что видят защиты нод: срабатывания CrowdSec, баны CrowdSec и nftables, попадания по блок-листам. Общий список сообщества CrowdSec (CAPI)
            сюда не попадает.
          </p>
        </div>
        <Link className="btn btn-secondary" to={`/infra/map${node ? `?node=${node}` : ''}`}>
          <IconWorld size={16} /> На карте
        </Link>
      </div>

      <Tabs
        label="Что показать"
        value={tab}
        onChange={switchTab}
        items={[
          { value: 'alerts', label: 'Алерты', icon: <IconShieldCheck size={16} aria-hidden /> },
          { value: 'bans', label: 'Баны', icon: <IconBan size={16} aria-hidden /> },
          { value: 'lists', label: 'Блок-листы', icon: <IconListCheck size={16} aria-hidden /> },
        ]}
      />

      <div className="page-in stack" key={tab}>
        {tab === 'alerts' && <AlertsTab nodes={list} nodeName={nodeName} />}
        {tab === 'bans' && <BansTab nodes={list} nodeName={nodeName} />}
        {tab === 'lists' && <ListsTab nodes={list} nodeName={nodeName} />}
      </div>
    </div>
  )
}

interface TabProps {
  nodes: NodeView[]
  nodeName: (id: string) => string
}

function NodeSelect({ nodes }: { nodes: NodeView[] }) {
  const [params, set] = useParam()
  return (
    <Select value={params.get('node') || ''} onChange={(e) => set('node', e.target.value)} aria-label="Нода">
      <option value="">Все ноды</option>
      {nodes.map((n) => (
        <option key={n.id} value={n.id}>
          {n.name}
        </option>
      ))}
    </Select>
  )
}

interface NodeState {
  ok: boolean
  /** Nothing to say yet: grey, not red. */
  wait?: boolean
  text: string
}

const SETTLING: NodeState = { ok: false, wait: true, text: 'CrowdSec запускается' }
/** Not every server needs it. */
const NO_CROWDSEC: NodeState = { ok: false, wait: true, text: 'CrowdSec не установлен' }

/** Do the agents read this source? One line says where all is well, then each node with trouble. */
function NodeStates({ nodes, state, reads }: { nodes: NodeView[]; reads: string; state: (n: NodeView) => NodeState }) {
  if (nodes.length === 0) return null
  // What a node without a link said last is not news: grey, with when.
  const all = nodes.map((n) => ({ n, st: n.online ? state(n) : ({ ok: false, wait: true, text: `нет связи ${relTime(n.lastSeen)}` } as NodeState) }))
  const good = all.filter((x) => x.st.ok)
  return (
    <div className="cs-nodes small">
      <span className="cs-node" title={good.map((x) => `${x.n.name}: ${x.st.text}`).join('\n') || undefined}>
        <span className={good.length ? 'dot dot-ok' : 'dot dot-off'} aria-hidden />
        {reads} на {good.length === nodes.length && nodes.length > 1 ? 'всех нодах' : `${good.length} из ${count(nodes.length, ['ноды', 'нод', 'нод'])}`}
      </span>
      {all
        .filter((x) => !x.st.ok)
        .map(({ n, st }) => (
          <span key={n.id} className="cs-node" title={st.text}>
            <span className={`dot ${st.wait ? 'dot-off' : 'dot-error'}`} aria-hidden />
            <Link to={`/infra/nodes/${n.id}?tab=protect`}>{n.name}</Link>
            <span className="muted truncate">{st.text}</span>
          </span>
        ))}
    </div>
  )
}

const RANGES = [
  { value: 'hour', label: 'Час' },
  { value: 'day', label: '24 часа' },
  { value: 'week', label: '7 дней' },
] as const

// ---- alerts --------------------------------------------------------------------

function AlertsTab({ nodes, nodeName }: TabProps) {
  const [params, set] = useParam()
  const node = params.get('node') || ''
  const range = params.get('range') || 'day'
  const [text, setText] = useState(params.get('q') || '')
  const q = useDebounced(text.trim(), 300)
  const filter = new URLSearchParams({ range, ...(node ? { node } : {}), ...(q ? { q } : {}) }).toString()
  const at = usePages('alerts', filter)
  const qs = `${filter}&page=${at.page}&size=${at.size}`
  const page = useAsync(() => api.get<AlertsPage>(`security/alerts?${qs}`), [qs])
  useInterval(() => page.poll(), 30_000)
  const r = page.data?.report
  const info = useIPInfo(r?.items.map((a) => a.value))

  return (
    <>
      <div className="xray-filters">
        <NodeSelect nodes={nodes} />
        <Segmented label="Период" value={range} onChange={(v) => set('range', v === 'day' ? '' : v)} options={[...RANGES]} />
        <SearchBox value={text} onChange={setText} placeholder="IP, сценарий, логин, путь" />
      </div>
      <NodeStates
        nodes={nodes}
        reads="Алерты читаются"
        state={(n) =>
          !isInstalled(n.info.crowdsec)
            ? NO_CROWDSEC
            : n.info.crowdsec?.settling
            ? SETTLING
            : n.info.crowdsec?.alerts
              ? { ok: true, text: 'алерты читаются' }
              : { ok: false, text: n.info.crowdsec?.alertsNote || n.info.crowdsec?.note || 'агент не сообщил' }
        }
      />
      {page.error && <Notice tone="error">{page.error.message}</Notice>}
      {!r ? (
        <Loading />
      ) : (
        <>
          <div className="ledger">
            <div>
              <b>
                <Roll text={String(fmtNum(r.total))} />
              </b>
              <span>{plural(r.total, ['алерт', 'алерта', 'алертов'])}</span>
            </div>
            <div>
              <b>
                <Roll text={String(fmtNum(r.sources))} />
              </b>
              <span>атакующих адресов</span>
            </div>
            <div>
              <b>
                <Roll text={String(fmtNum(r.events))} />
              </b>
              <span>событий за ними</span>
            </div>
            <div>
              <b>
                <Roll text={String(fmtNum(r.banned))} />
              </b>
              <span>закончились баном</span>
            </div>
          </div>
          {r.total > 0 && (
            <section className="panel">
              <BarChart
                title="Алерты"
                times={r.timeline.map((b) => new Date(b.at).getTime())}
                values={r.timeline.map((b) => b.n)}
                step={r.step}
                format={(v) => fmtCompact(v)}
                color="var(--map-attack)"
              />
            </section>
          )}
          {(r.scenarios.length > 1 || (page.data?.countries.length ?? 0) > 0) && (
            <div className="sec-chips">
              {r.scenarios.length > 1 && (
                <div className="row-flex small">
                  <span className="muted">Сценарии:</span>
                  {r.scenarios.slice(0, 8).map((s) => (
                    <button key={s.name} type="button" className="copy-chip" onClick={() => setText(s.name)}>
                      {scenarioText(s.name)} <b>{s.count}</b>
                    </button>
                  ))}
                </div>
              )}
              {(page.data?.countries.length ?? 0) > 0 && (
                <div className="row-flex small">
                  <span className="muted">Откуда:</span>
                  {page.data!.countries.slice(0, 8).map((c) => (
                    <span key={c.name} className="sec-tag">
                      {c.name} <b>{c.count}</b>
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}
          {r.total === 0 ? (
            <section className="panel">
              <Empty icon={<IconShieldCheck size={30} />} title="Алертов не было">
                Здесь появятся срабатывания сценариев CrowdSec на нодах: перебор SSH, сканеры, атаки на nginx — с тем, что адрес пытался сделать.
              </Empty>
            </section>
          ) : (
            <section className="panel">
              <div className="xray-table" role="table">
                <div className="xray-tr xray-th al-tr" role="row">
                  <span role="columnheader">Когда</span>
                  <span role="columnheader">Адрес</span>
                  <span role="columnheader">Сценарий</span>
                  <span role="columnheader">Что делал</span>
                  <span role="columnheader">Итог</span>
                  <span role="columnheader">Нода</span>
                </div>
                {r.items.map((a) => {
                  const groups = detailGroups(a.details)
                  const what = groups.map((g) => `${g.name}: ${g.values.join(', ')}`).join('\n')
                  return (
                    <div key={`${a.node}-${a.id}-${a.start}`} className="xray-tr al-tr" role="row">
                      <span role="cell" className="small">
                        {fmtClock(a.stop)}
                        <span className="muted line">{count(a.events, ['событие', 'события', 'событий'])}</span>
                      </span>
                      <span role="cell" className="sec-addr">
                        <button type="button" className="link-btn mono truncate" onClick={() => setText(a.value)} title="Все алерты этого адреса">
                          {a.value}
                        </button>
                        <OwnerLine info={info.get(a.value)} />
                      </span>
                      <span role="cell" className="small truncate" title={a.scenario}>
                        {scenarioText(a.scenario)}
                        {a.simulated && <span className="muted line">симуляция</span>}
                      </span>
                      <span role="cell" className="small al-what" title={what}>
                        {groups.length === 0 ? (
                          <span className="muted">—</span>
                        ) : (
                          groups.slice(0, 2).map((g) => (
                            <span key={g.name} className="truncate line">
                              <span className="muted">{g.name}:</span> {g.values.join(', ')}
                            </span>
                          ))
                        )}
                      </span>
                      <span role="cell" className="small">
                        {a.decision ? decisionText(a.decision, a.decisionFor) : <span className="muted">без бана</span>}
                      </span>
                      <span role="cell" className="small truncate">
                        {nodeName(a.node)}
                      </span>
                    </div>
                  )
                })}
              </div>
              <Pager at={at} total={r.total} />
            </section>
          )}
        </>
      )}
    </>
  )
}

// ---- bans -----------------------------------------------------------------------

function BansTab({ nodes, nodeName }: TabProps) {
  const [params, set] = useParam()
  const node = params.get('node') || ''
  const range = params.get('range') || 'active'
  const clients = params.get('clients') === '1'
  const [text, setText] = useState(params.get('q') || '')
  const q = useDebounced(text.trim(), 300)
  const filter = new URLSearchParams({ range, ...(node ? { node } : {}), ...(clients ? { clients: '1' } : {}), ...(q ? { q } : {}) }).toString()
  const at = usePages('bans', filter)
  const qs = `${filter}&page=${at.page}&size=${at.size}`
  const rep = useAsync(() => api.get<DecisionReport>(`security/decisions?${qs}`), [qs])
  const r = rep.data
  // Asked just now, until the server says it of itself; a new ban of the address is another key.
  const [asked, setAsked] = useState<Record<string, number>>({})
  const banKey = (d: { node: string; value: string; seen: string }) => `${d.node}|${d.value}|${d.seen}`
  const isLifting = (d: Decision) =>
    !d.ended && new Date(d.until).getTime() > Date.now() && (Date.now() - (asked[banKey(d)] || 0) < 30_000 || !!r?.unbanning?.[d.node]?.includes(d.value))
  const bansRef = useListMotion<HTMLDivElement>()
  // While a node lifts a ban the list is asked for often, to show it gone.
  const waiting = !!r?.items.some(isLifting)
  useInterval(() => rep.poll(), waiting ? 3_000 : 30_000)
  const info = useIPInfo(r?.items.map((d) => d.value))
  const [unbanErr, setUnbanErr] = useState('')
  const manage = (id: string) => nodes.find((n) => n.id === id)?.info.mode === 'manage'
  const unban = async (d: Decision) => {
    const k = banKey(d)
    setUnbanErr('')
    setAsked((m) => ({ ...m, [k]: Date.now() }))
    try {
      await api.post('security/unban', { node: d.node, ip: d.value })
      await rep.reload()
    } catch (e) {
      setAsked((m) => ({ ...m, [k]: 0 }))
      setUnbanErr(e instanceof Error ? e.message : String(e))
    }
  }

  return (
    <>
      <div className="xray-filters">
        <NodeSelect nodes={nodes} />
        <Segmented
          label="Какие баны"
          value={range}
          onChange={(v) => set('range', v === 'active' ? '' : v)}
          options={[
            { value: 'active', label: 'Действуют' },
            { value: 'day', label: 'За 24 часа' },
            { value: 'week', label: 'За 7 дней' },
          ]}
        />
        <button
          type="button"
          className="btn btn-secondary client-toggle"
          aria-pressed={clients}
          onClick={() => set('clients', clients ? '' : '1')}
          title="Показать только баны адресов, с которых подключались ваши клиенты"
        >
          <IconUserExclamation size={16} aria-hidden />
          Адреса клиентов
          {!!r?.clients && <span className="tab-count">{fmtNum(r.clients)}</span>}
        </button>
        <SearchBox value={text} onChange={setText} placeholder="IP или сценарий" />
      </div>
      <NodeStates
        nodes={nodes}
        reads="CrowdSec читается"
        state={(n) =>
          !isInstalled(n.info.crowdsec)
            ? NO_CROWDSEC
            : n.info.crowdsec?.settling
            ? SETTLING
            : { ok: !!n.info.crowdsec?.ready, text: n.info.crowdsec?.ready ? 'CrowdSec читается' : n.info.crowdsec?.note || 'агент не сообщил' }
        }
      />
      {rep.error && <Notice tone="error">{rep.error.message}</Notice>}
      {unbanErr && <Notice tone="error">{unbanErr}</Notice>}
      {!r ? (
        <Loading />
      ) : (
        <>
          <div className="ledger">
            <div>
              <b>
                <Roll text={String(fmtNum(r.active))} />
              </b>
              <span>действующих банов</span>
            </div>
            <div>
              <b>
                <Roll text={String(fmtNum(r.total))} />
              </b>
              <span>{range === 'active' ? 'всего показано' : range === 'day' ? 'за 24 часа' : 'за 7 дней'}</span>
            </div>
            <div className={r.clients ? 'is-warn' : undefined}>
              <b>
                <Roll text={String(fmtNum(r.clients))} />
              </b>
              <span>{r.clients ? 'из них держат адреса клиентов' : 'адресов клиентов среди них'}</span>
            </div>
            <div>
              <b>
                <Roll text={String(r.scenarios[0] ? scenarioText(r.scenarios[0].name) : '—')} />
              </b>
              <span>частая причина</span>
            </div>
          </div>
          {r.scenarios.length > 1 && (
            <div className="row-flex small">
              {r.scenarios.slice(0, 8).map((s) => (
                <button key={s.name} type="button" className="copy-chip" onClick={() => setText(s.name)}>
                  {scenarioText(s.name)} <b>{s.count}</b>
                </button>
              ))}
            </div>
          )}
          {r.total === 0 ? (
            <section className="panel">
              <Empty icon={<IconShieldCheck size={30} />} title={clients ? 'Адресов клиентов среди банов нет' : range === 'active' ? 'Сейчас никто не забанен' : 'Банов не было'}>
                {clients
                  ? 'Панель сверяет баны с логами Xray: если клиент подключался с забаненного адреса, бан появится здесь и во «Внимании».'
                  : 'Здесь появятся адреса, которые заблокировали CrowdSec и nftables-защита нод: перебор SSH, сканеры, атаки на nginx.'}
              </Empty>
            </section>
          ) : (
            <section className="panel">
              <div className="xray-table" role="table" ref={bansRef}>
                <div className="xray-tr xray-th cs-tr has-act" role="row">
                  <span role="columnheader">Адрес</span>
                  <span role="columnheader">За что</span>
                  <span role="columnheader">Нода</span>
                  <span role="columnheader">С</span>
                  <span role="columnheader">До</span>
                  <span role="columnheader" aria-label="Действия" />
                </div>
                {r.items.map((d) => {
                  const active = !d.ended && new Date(d.until).getTime() > Date.now()
                  const lifting = isLifting(d)
                  return (
                    <div key={`${d.node}-${d.id}-${d.value}-${d.seen}`} className={`xray-tr cs-tr has-act${active ? '' : ' cs-ended'}${d.client ? ' is-client' : ''}`} role="row">
                      <span role="cell" className="sec-addr">
                        <span className="cl-id">
                          <span className="mono truncate">{d.value}</span>
                          {d.client && (
                            <Link
                              className="client-tag"
                              to={`/infra/xray?kind=ip&q=${encodeURIComponent(d.value)}&tab=users`}
                              title={`С этого адреса подключался ваш клиент, последний раз ${relTime(d.client.last)} (${nodeName(d.client.node)}). Открыть в логах Xray`}
                            >
                              клиент {d.client.user || 'без ID'}
                            </Link>
                          )}
                        </span>
                        <OwnerLine info={info.get(d.value)} />
                      </span>
                      <span role="cell" className="small" title={d.scenario}>
                        <span className="truncate line">{scenarioText(d.scenario)}</span>
                        {active && d.ports === 'ssh' && (
                          <span className="muted line" title="Область CrowdSec «только SSH»: остальные порты и ping для адреса открыты">
                            закрыт только SSH
                          </span>
                        )}
                        {active && d.ports === 'all' && <span className="muted line">закрыты все порты</span>}
                      </span>
                      <span role="cell" className="small">
                        {nodeName(d.node)}
                      </span>
                      <span role="cell" className="small muted">
                        {dateTime(d.seen)}
                      </span>
                      <span role="cell" className="small muted">
                        {active ? `${dateTime(d.until)} (${relTime(d.until)})` : `снят ${dateTime(d.ended || d.until)}`}
                      </span>
                      <span role="cell" className="unban-cell">
                        {active && manage(d.node) && (
                          <Button
                            size="sm"
                            variant="ghost"
                            icon={<IconLockOpen size={14} />}
                            busy={lifting}
                            onClick={() => void unban(d)}
                            title="Снять бан CrowdSec и nftables для этого адреса на ноде"
                          >
                            {lifting ? 'Снимаю' : 'Разбанить'}
                          </Button>
                        )}
                      </span>
                    </div>
                  )
                })}
              </div>
              <Pager at={at} total={r.total} />
            </section>
          )}
        </>
      )}
    </>
  )
}

// ---- block lists ------------------------------------------------------------------

function spanText(sec: number) {
  return sec >= 86400 ? 'за сутки' : sec >= 3600 ? `за ${count(Math.round(sec / 3600), ['час', 'часа', 'часов'])}` : 'за час'
}

function ListsTab({ nodes, nodeName }: TabProps) {
  const [params, set] = useParam()
  const node = params.get('node') || ''
  const range = params.get('range') || 'day'
  const listId = params.get('list') || ''
  const clients = params.get('clients') === '1'
  const [text, setText] = useState('')
  const q = useDebounced(text.trim(), 300)
  const filter = new URLSearchParams({ range, ...(node ? { node } : {}), ...(listId ? { list: listId } : {}), ...(clients ? { clients: '1' } : {}), ...(q ? { q } : {}) }).toString()
  const at = usePages('lists', filter)
  const qs = `${filter}&page=${at.page}&size=${at.size}`
  const page = useAsync(() => api.get<BlockListsPage>(`security/lists?${qs}`), [qs])
  useInterval(() => page.poll(), 30_000)
  const d = page.data
  const info = useIPInfo(d?.report.items.map((h) => h.ip))
  const counters = (d?.counters || []).filter((c) => c.total > 0 || c.now > 0)
  const known = new Set((d?.nodes || []).flatMap((n) => n.guard?.lists || []))
  const lists = [...(d?.report.lists || [])]
  for (const id of known) if (!lists.some((l) => l.id === id)) lists.push({ id, ips: 0, nodes: [], last: '' })
  lists.sort((a, b) => Number(KEY_LISTS.has(b.id)) - Number(KEY_LISTS.has(a.id)) || b.ips - a.ips || a.id.localeCompare(b.id))

  return (
    <>
      <div className="xray-filters">
        <NodeSelect nodes={nodes} />
        <Segmented label="Период" value={range} onChange={(v) => set('range', v === 'day' ? '' : v)} options={[...RANGES]} />
        <button
          type="button"
          className="btn btn-secondary client-toggle"
          aria-pressed={clients}
          onClick={() => set('clients', clients ? '' : '1')}
          title="Показать только адреса, с которых подключались ваши клиенты"
        >
          <IconUserExclamation size={16} aria-hidden />
          Адреса клиентов
          {!!d?.report.clients && <span className="tab-count">{fmtNum(d.report.clients)}</span>}
        </button>
        <SearchBox value={text} onChange={setText} placeholder="IP" />
      </div>
      <NodeStates
        nodes={nodes}
        reads="nftables читается"
        state={(n) =>
          n.info.guard?.table
            ? { ok: true, text: `таблица ${n.info.guard.table}, ${count(n.info.guard.lists?.length || 0, ['список', 'списка', 'списков'])}` }
            : { ok: false, wait: !n.protect && !n.info.guard?.error, text: n.info.guard?.note || (n.protect ? 'агент не сообщил о nftables' : 'защита не включена') }
        }
      />
      {page.error && <Notice tone="error">{page.error.message}</Notice>}
      {!d ? (
        <Loading />
      ) : (
        <>
          <section className="panel">
            <div className="panel-head">
              <h2>Что отбила nftables-защита</h2>
              <span className="small muted">пакеты {spanText(d.countersSpan)} и сейчас</span>
            </div>
            {counters.length === 0 ? (
              <div className="panel-body small muted">
                Пока ничего не отбито — или на нодах не включена защита. Счётчики приходят каждые 10 секунд вместе с метриками.
              </div>
            ) : (
              <div className="xray-table" role="table">
                <div className="xray-tr xray-th gc-tr" role="row">
                  <span role="columnheader">Причина</span>
                  <span role="columnheader">{spanText(d.countersSpan)}</span>
                  <span role="columnheader">сейчас</span>
                </div>
                {counters.map((c) => (
                  <div key={c.name} className="xray-tr gc-tr" role="row">
                    <span role="cell" className="truncate">
                      {counterName(c.name)}
                    </span>
                    <span role="cell" className="tnum">
                      {fmtCompact(c.total)}
                    </span>
                    <span role="cell" className="tnum muted">
                      {c.now >= 0.05 ? `${fmtCompact(c.now)} п/с` : '—'}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </section>

          {lists.length > 0 && (
            <div className="bl-grid">
              {lists.map((l) => (
                <button
                  key={l.id}
                  type="button"
                  className={`bl-card ${listId === l.id ? 'is-on' : ''}`}
                  aria-pressed={listId === l.id}
                  onClick={() => set('list', listId === l.id ? '' : l.id)}
                >
                  <span className="bl-name">
                    {listName(l.id)}
                    {KEY_LISTS.has(l.id) && <span className="sec-tag">важный</span>}
                  </span>
                  <b>{fmtNum(l.ips)}</b>
                  <span className="small muted">
                    {l.ips ? `${plural(l.ips, ['адрес', 'адреса', 'адресов'])}, последний ${relTime(l.last)}` : 'попаданий не было'}
                  </span>
                </button>
              ))}
            </div>
          )}

          {d.report.total === 0 ? (
            <section className="panel">
              <Empty icon={<IconListCheck size={30} />} title={clients ? 'Адресов клиентов среди попаданий нет' : 'Попаданий не было'}>
                {clients
                  ? 'Панель сверяет попадания с логами Xray за 7 дней: если клиент подключался с такого адреса, он появится здесь и во «Внимании».'
                  : 'Здесь появятся адреса, которые стучались на ноды из блок-листов: госсети, СКИПА, сканеры, Spamhaus. Ноды помнят их сутки.'}
              </Empty>
            </section>
          ) : (
            <section className="panel">
              <div className="xray-table" role="table">
                <div className="xray-tr xray-th cs-tr" role="row">
                  <span role="columnheader">Адрес</span>
                  <span role="columnheader">Список</span>
                  <span role="columnheader">Нода</span>
                  <span role="columnheader">Впервые</span>
                  <span role="columnheader">Нода помнит до</span>
                </div>
                {d.report.items.map((h) => (
                  <div key={`${h.node}-${h.kind}-${h.ip}`} className={`xray-tr cs-tr${h.client && !h.passed ? ' is-client' : ''}`} role="row">
                    <span role="cell" className="sec-addr">
                      <span className="cl-id">
                        <span className="mono truncate">{h.ip}</span>
                        {h.client && (
                          <Link
                            className="client-tag"
                            to={`/infra/xray?kind=ip&q=${encodeURIComponent(h.ip)}&tab=users`}
                            title={`С этого адреса подключался ваш клиент, последний раз ${relTime(h.client.last)} (${nodeName(h.client.node)}). Открыть в логах Xray`}
                          >
                            клиент {h.client.user || 'без ID'}
                          </Link>
                        )}
                      </span>
                      <OwnerLine info={info.get(h.ip)} />
                    </span>
                    <span role="cell" className="small">
                      <span className="truncate line">{listName(h.kind)}</span>
                      {h.passed && <span className="muted line">теперь пропускается</span>}
                    </span>
                    <span role="cell" className="small truncate">
                      {nodeName(h.node)}
                    </span>
                    <span role="cell" className="small muted">
                      {dateTime(h.first)}
                    </span>
                    <span role="cell" className="small muted">
                      {h.until ? dateTime(h.until) : '—'}
                    </span>
                  </div>
                ))}
              </div>
              <Pager at={at} total={d.report.total} />
            </section>
          )}
        </>
      )}
    </>
  )
}
