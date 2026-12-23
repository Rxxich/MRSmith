import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { IconBan, IconLockOpen, IconListCheck, IconShieldCheck, IconWorld } from '@tabler/icons-react'
import { api } from '../lib/api'
import { count, dateTime, fmtClock, fmtCompact, fmtNum, plural, relTime } from '../lib/format'
import { useAsync, useDebounced, useInterval, useNow, useTitle } from '../lib/hooks'
import { KEY_LISTS, counterName, decisionText, detailGroups, listName, scenarioText } from '../lib/security'
import type { AlertsPage, BlockListsPage, DecisionReport, NodeList, NodeView } from '../lib/types'
import { BarChart } from '../ui/chart'
import { Button, Empty, Loading, Notice, Pager, SearchBox, Segmented, Select } from '../ui/core'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Roll } from '../ui/counter'
import { useListMotion } from '../ui/motion'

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
  const tab = (params.get('tab') as Tab) || 'alerts'
  const node = params.get('node') || ''
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const list = nodes.data?.nodes || []
  const nodeName = (id: string) => list.find((n) => n.id === id)?.name || 'нода удалена'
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
        <Link className="btn btn-ghost" to={`/infra/map${node ? `?node=${node}` : ''}`}>
          <IconWorld size={16} /> Карта
        </Link>
      </div>

      <div className="tabs" role="tablist">
        <button type="button" role="tab" aria-selected={tab === 'alerts'} onClick={() => switchTab('alerts')}>
          <IconShieldCheck size={16} /> Алерты
        </button>
        <button type="button" role="tab" aria-selected={tab === 'bans'} onClick={() => switchTab('bans')}>
          <IconBan size={16} /> Баны
        </button>
        <button type="button" role="tab" aria-selected={tab === 'lists'} onClick={() => switchTab('lists')}>
          <IconListCheck size={16} /> Блок-листы
        </button>
      </div>

      <div className="tab-pane stack" key={tab}>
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

/** One status line per node: does the agent read this source? */
function NodeStates({ nodes, state }: { nodes: NodeView[]; state: (n: NodeView) => NodeState }) {
  if (nodes.length === 0) return null
  return (
    <div className="cs-nodes">
      {nodes.map((n) => {
        // What a node without a link said last is not news: grey, with when.
        const st: NodeState = n.online ? state(n) : { ok: false, wait: true, text: `нет связи ${relTime(n.lastSeen)}` }
        return (
          <span key={n.id} className="cs-node" title={st.text}>
            <span className={`dot ${st.wait ? 'dot-off' : st.ok ? 'dot-ok' : 'dot-error'}`} aria-hidden />
            <Link to={`/infra/nodes/${n.id}`}>{n.name}</Link>
            <span className="small muted truncate">{st.text}</span>
          </span>
        )
      })}
    </div>
  )
}

/** Rows per page: the panel sends this many at a time. */
const PAGE = 100

/** The page of a list; a new filter starts it from the first. */
function usePage(key: string) {
  const [at, setAt] = useState({ key, page: 0 })
  const page = at.key === key ? at.page : 0
  return [page, (p: number) => setAt({ key, page: p })] as const
}

const RANGES = [
  { value: 'hour', label: 'Час' },
  { value: 'day', label: 'Сутки' },
  { value: 'week', label: 'Неделя' },
] as const

// ---- alerts --------------------------------------------------------------------

function AlertsTab({ nodes, nodeName }: TabProps) {
  const [params, set] = useParam()
  const node = params.get('node') || ''
  const range = params.get('range') || 'day'
  const [text, setText] = useState(params.get('q') || '')
  const q = useDebounced(text.trim(), 300)
  const filter = new URLSearchParams({ range, ...(node ? { node } : {}), ...(q ? { q } : {}) }).toString()
  const [pageNo, setPageNo] = usePage(filter)
  const qs = `${filter}&page=${pageNo}`
  const page = useAsync(() => api.get<AlertsPage>(`security/alerts?${qs}`), [qs])
  useInterval(() => void page.reload(), 30_000)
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
        state={(n) =>
          n.info.crowdsec?.settling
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
            <BarChart
              title="Алерты"
              times={r.timeline.map((b) => new Date(b.at).getTime())}
              values={r.timeline.map((b) => b.n)}
              step={r.step}
              format={(v) => fmtCompact(v)}
              color="var(--map-attack)"
            />
          )}
          {(r.scenarios.length > 1 || (page.data?.countries.length ?? 0) > 0) && (
            <div className="sec-chips">
              {r.scenarios.length > 1 && (
                <div className="row-flex small">
                  <span className="muted">Сценарии:</span>
                  {r.scenarios.slice(0, 8).map((s) => (
                    <button key={s.name} type="button" className="copy-chip" onClick={() => setText(s.name)}>
                      {scenarioText(s.name)} · {s.count}
                    </button>
                  ))}
                </div>
              )}
              {(page.data?.countries.length ?? 0) > 0 && (
                <div className="row-flex small">
                  <span className="muted">Откуда:</span>
                  {page.data!.countries.slice(0, 8).map((c) => (
                    <span key={c.name} className="sec-tag">
                      {c.name} · {c.count}
                    </span>
                  ))}
                </div>
              )}
            </div>
          )}
          {r.items.length === 0 ? (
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
              <Pager page={pageNo} size={PAGE} total={r.total} onPage={setPageNo} />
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
  const [text, setText] = useState('')
  const q = useDebounced(text.trim(), 300)
  const filter = new URLSearchParams({ range, ...(node ? { node } : {}), ...(q ? { q } : {}) }).toString()
  const [pageNo, setPageNo] = usePage(filter)
  const qs = `${filter}&page=${pageNo}`
  const rep = useAsync(() => api.get<DecisionReport>(`security/decisions?${qs}`), [qs])
  const r = rep.data
  const [asked, setAsked] = useState<Record<string, boolean>>({})
  const bansRef = useListMotion<HTMLDivElement>()
  // While a node lifts a ban the list is asked for often, to show it gone.
  const stillBanned = (k: string) => !!r?.items.some((d) => `${d.node}|${d.value}` === k && !d.ended && new Date(d.until).getTime() > Date.now())
  const waiting = Object.keys(r?.unbanning || {}).length > 0 || Object.keys(asked).some((k) => asked[k] && stillBanned(k))
  useInterval(() => void rep.reload(), waiting ? 3_000 : 30_000)
  const info = useIPInfo(r?.items.map((d) => d.value))
  const [unbanErr, setUnbanErr] = useState('')
  const manage = (id: string) => nodes.find((n) => n.id === id)?.info.mode === 'manage'
  const unban = async (d: { node: string; value: string }) => {
    const k = `${d.node}|${d.value}`
    setUnbanErr('')
    setAsked((m) => ({ ...m, [k]: true }))
    try {
      await api.post('security/unban', { node: d.node, ip: d.value })
      await rep.reload()
    } catch (e) {
      setAsked((m) => ({ ...m, [k]: false }))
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
            { value: 'day', label: 'За сутки' },
            { value: 'week', label: 'За неделю' },
          ]}
        />
        <SearchBox value={text} onChange={setText} placeholder="IP или сценарий" />
      </div>
      <NodeStates
        nodes={nodes}
        state={(n) =>
          n.info.crowdsec?.settling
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
              <span>{range === 'active' ? 'всего показано' : range === 'day' ? 'за сутки' : 'за неделю'}</span>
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
                  {scenarioText(s.name)} · {s.count}
                </button>
              ))}
            </div>
          )}
          {r.items.length === 0 ? (
            <section className="panel">
              <Empty icon={<IconShieldCheck size={30} />} title={range === 'active' ? 'Сейчас никто не забанен' : 'Банов не было'}>
                Здесь появятся адреса, которые заблокировали CrowdSec и nftables-защита нод: перебор SSH, сканеры, атаки на nginx.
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
                  const k = `${d.node}|${d.value}`
                  const lifting = active && (asked[k] || r.unbanning?.[d.node]?.includes(d.value))
                  return (
                    <div key={`${d.node}-${d.id}-${d.value}-${d.seen}`} className={`xray-tr cs-tr has-act ${active ? '' : 'cs-ended'}`} role="row">
                      <span role="cell" className="sec-addr">
                        <span className="mono truncate line">{d.value}</span>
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
              <Pager page={pageNo} size={PAGE} total={r.total} onPage={setPageNo} />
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
  const [text, setText] = useState('')
  const q = useDebounced(text.trim(), 300)
  const filter = new URLSearchParams({ range, ...(node ? { node } : {}), ...(listId ? { list: listId } : {}), ...(q ? { q } : {}) }).toString()
  const [pageNo, setPageNo] = usePage(filter)
  const qs = `${filter}&page=${pageNo}`
  const page = useAsync(() => api.get<BlockListsPage>(`security/lists?${qs}`), [qs])
  useInterval(() => void page.reload(), 30_000)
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
        <SearchBox value={text} onChange={setText} placeholder="IP" />
      </div>
      <NodeStates
        nodes={nodes}
        state={(n) =>
          n.info.guard?.table
            ? { ok: true, text: `таблица ${n.info.guard.table}, ${count(n.info.guard.lists?.length || 0, ['список', 'списка', 'списков'])}` }
            : { ok: false, text: n.info.guard?.note || 'агент не сообщил о nftables' }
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
                Пока ничего не отбито — или на нодах нет защиты remnanode-tools. Счётчики приходят каждые 10 секунд вместе с метриками.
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
                    {l.ips ? `${plural(l.ips, ['адрес', 'адреса', 'адресов'])} · последний ${relTime(l.last)}` : 'попаданий не было'}
                  </span>
                </button>
              ))}
            </div>
          )}

          {d.report.items.length === 0 ? (
            <section className="panel">
              <Empty icon={<IconListCheck size={30} />} title="Попаданий не было">
                Здесь появятся адреса, которые стучались на ноды из блок-листов: госсети, СКИПА, сканеры, Spamhaus. Ноды помнят их сутки.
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
                  <div key={`${h.node}-${h.kind}-${h.ip}`} className="xray-tr cs-tr" role="row">
                    <span role="cell" className="sec-addr">
                      <span className="mono truncate line">{h.ip}</span>
                      <OwnerLine info={info.get(h.ip)} />
                    </span>
                    <span role="cell" className="small truncate">
                      {listName(h.kind)}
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
              <Pager page={pageNo} size={PAGE} total={d.report.total} onPage={setPageNo} />
            </section>
          )}
        </>
      )}
    </>
  )
}
