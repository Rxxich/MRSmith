import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { IconArrowBackUp, IconArrowDown, IconArrowUp, IconChevronDown, IconCircleCheck, IconGripVertical, IconPlus, IconSearchOff, IconServer2, IconTerminal2 } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { type AttentionItem, attention, nodeList } from '../lib/attention'
import { norm } from '../lib/find'
import { count, dateTime, fmtBits, fmtBytes, fmtCompact, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { FleetHistory, FleetNode, KeptNode, NodeCode, NodeList, NodeView } from '../lib/types'
import { type Days, PRESETS, type Period, type Preset, isPast, midnight, overText, stretch, toParts } from '../lib/period'
import { ChartGroup, LineChart, SpentChart, Sparkline, levelOf } from '../ui/chart'
import { Button, CopyButton, Empty, Field, Loading, Notice, SearchBox, Segmented, Select } from '../ui/core'
import { Roll } from '../ui/counter'
import { useListMotionSwitch } from '../ui/motion'
import { Modal, useOverlay } from '../ui/overlay'
import { CalendarButton } from '../ui/period'
import { useReorder } from '../ui/reorder'
import { bitsAxis } from './NodeCharts'
import { NodeDrawer } from './NodeDetail'
import { words } from './issues'

/** 'own' is the order the panel keeps: as the admin put the servers, by name until then. */
type Sort = 'own' | 'name' | 'state' | 'cpu' | 'mem' | 'disk' | 'net' | 'conns' | 'traffic'
const SORT_KEY = 'mrsmith.nodes.sort'
const RANGE_KEY = 'mrsmith.nodes.range'

const share = (part?: number, whole?: number) => (part === undefined || !whole ? undefined : (part / whole) * 100)
const ofTotal = (part: number, whole: number) => `${fmtBytes(part)} из ${fmtBytes(whole)}`

function load<T extends string>(key: string, known: readonly T[], or: T): T {
  try {
    const v = localStorage.getItem(key) as T
    return known.includes(v) ? v : or
  } catch {
    return or
  }
}
function save(key: string, v: string) {
  try {
    localStorage.setItem(key, v)
  } catch {
    /* private window: for this visit only */
  }
}

const SORTS: Sort[] = ['own', 'name', 'state', 'cpu', 'mem', 'disk', 'net', 'conns', 'traffic']

const lower = (n: NodeView) => n.name.toLowerCase()
const NONE: string[] = []

/** Bigger first for figures, the troubled first for the state. */
function rank(n: NodeView, by: Sort, fleet?: Record<string, FleetNode>, bad?: Map<string, AttentionItem[]>): number {
  const m = n.online ? n.latest : undefined
  switch (by) {
    case 'state': {
      const issues = bad?.get(n.id) || []
      return (n.online ? 0 : 1000) + issues.reduce((v, x) => v + (x.level === 'bad' ? 100 : x.level === 'warn' ? 10 : 1), 0)
    }
    case 'cpu':
      return m?.cpu ?? -1
    case 'mem':
      return share(m?.memUsed, m?.memTotal) ?? -1
    case 'disk':
      return share(m?.diskUsed, m?.diskTotal) ?? -1
    case 'net':
      return m ? m.rxBps + m.txBps : -1
    case 'conns':
      return m?.tcpEstab ?? -1
    case 'traffic': {
      const f = fleet?.[n.id]
      return f ? f.rx + f.tx : -1
    }
  }
  return 0
}

/** All servers: their figures together, then one by one; a click slides one of them out. */
export function Nodes() {
  const { id } = useParams()
  const nav = useNavigate()
  const [params, setParams] = useSearchParams()
  const { data, error } = nodeList.use()
  const issues = attention.use().data?.items
  useNow()
  const [period, setPeriod] = useState<Period>(() => load<Preset>(RANGE_KEY, ['hour', 'day', 'week', 'month'], 'day'))
  // The figures come with the period they are of: the charts never show one under the other's dates.
  const fleet = useAsync(async (): Promise<FleetView> => {
    const at = stretch(period)
    return { ...(await api.get<FleetHistory>(`nodes/fleet?from=${Math.round(at.from)}&to=${Math.round(at.to)}`)), at, period }
  }, [period])
  // While a server is open, its own charts are what one looks at.
  useInterval(() => fleet.poll(), period === 'hour' ? 20_000 : 60_000, !id && !isPast(period))
  const over = overText(fleet.data?.period ?? period)
  // A year in the head of a column would run over the next one.
  const overShort = over.length > 13 ? 'за эти дни' : over
  const [sort, setSort] = useState<Sort>(() => load(SORT_KEY, SORTS, 'own'))
  const [text, setText] = useState('')
  const [adding, setAdding] = useState(params.get('add') === '1')
  const [listRef, motion] = useListMotionSwitch<HTMLDivElement>()
  // Opened from the list: closing goes back to it, and "back" does not open the server again.
  const pushed = useRef(false)

  // The order just made by hand, until the panel's answers have it too.
  const [own, setOwn] = useState<string[]>()
  const nodes = useMemo(() => {
    const list = data?.nodes || []
    if (!own) return list
    const place = (n: NodeView) => (own.indexOf(n.id) + 1 || own.length + 1)
    return [...list].sort((a, b) => place(a) - place(b))
  }, [data, own])
  const byNode = useMemo(() => {
    const m = new Map<string, AttentionItem[]>()
    for (const x of issues || []) if (x.ref && !x.later) m.set(x.ref, [...(m.get(x.ref) || []), x])
    return m
  }, [issues])
  const q = norm(text.trim())
  const shown = useMemo(() => {
    const list = nodes.filter((n) => !q || norm(`${n.name} ${n.ip || ''} ${n.domain || ''} ${n.info.hostname || ''} ${n.info.os || ''}`).includes(q))
    if (sort === 'own') return list
    if (sort === 'name') return [...list].sort((a, b) => (lower(a) < lower(b) ? -1 : lower(a) > lower(b) ? 1 : 0))
    return [...list].sort((a, b) => rank(b, sort, fleet.data?.nodes, byNode) - rank(a, sort, fleet.data?.nodes, byNode))
  }, [nodes, q, sort, fleet.data, byNode])
  // The open one may be out of the search: then it goes among all.
  const order = shown.some((n) => n.id === id) ? shown : nodes
  const cur = nodes.find((n) => n.id === id)
  useTitle(cur ? cur.name : 'Ноды')

  const close = useCallback(() => {
    if (pushed.current) nav(-1)
    else nav('/infra/nodes', { replace: true })
    pushed.current = false
  }, [nav])
  const go = useCallback((to: string) => nav(`/infra/nodes/${to}${window.location.search}`, { replace: true }), [nav])
  const pickSort = (s: Sort) => {
    setSort(s)
    save(SORT_KEY, s)
  }
  const th = (s: Sort, label: string, title?: string) => (
    <button type="button" role="columnheader" aria-sort={sort === s ? (s === 'name' ? 'ascending' : 'descending') : undefined} title={title} onClick={() => pickSort(s)}>
      {label}
      <IconChevronDown size={14} aria-hidden />
    </button>
  )
  // Among what a search has found the places mean nothing.
  const movable = sort === 'own' && !q && shown.length > 1
  const { toast } = useOverlay()
  const [said, setSaid] = useState('')
  const moves = useRef(0)
  const saving = useRef(Promise.resolve())
  const arrange = (ids: string[], moved: string) => {
    const my = ++moves.current
    setOwn(ids)
    setSaid(`${nodes.find((n) => n.id === moved)?.name}: место ${ids.indexOf(moved) + 1} из ${ids.length}`)
    // One after another: the last order must be the last one written.
    saving.current = saving.current.then(async () => {
      if (my !== moves.current) return
      try {
        await api.put('nodes/order', { ids })
      } catch (e) {
        if (my === moves.current) toast(`Порядок не сохранился: ${errorText(e)}`, 'error')
      }
      await nodeList.reload()
      if (my === moves.current) setOwn(undefined)
    })
  }
  const hand = useReorder(movable ? shown.map((n) => n.id) : NONE, arrange, motion)
  const endAdding = () => {
    setAdding(false)
    if (params.get('add')) setParams({}, { replace: true })
  }

  return (
    <div className="nodes-page">
      <div className="page-head">
        <div>
          <h1>Ноды</h1>
          <p>{nodes.length ? <StateLine nodes={nodes} /> : 'Серверы с агентом MRSmith'}</p>
        </div>
        <div className="row-flex">
          {nodes.length > 0 && (
            <div className="period">
              <Segmented
                label="Период"
                value={typeof period === 'string' ? period : ''}
                onChange={(r) => {
                  setPeriod(r as Preset)
                  save(RANGE_KEY, r)
                }}
                options={PRESETS}
              />
              <CalendarButton value={typeof period === 'string' ? null : period} since={fleet.data?.since ? new Date(fleet.data.since).getTime() : undefined} onPick={setPeriod} />
            </div>
          )}
          <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setAdding(true)}>
            Добавить ноду
          </Button>
        </div>
      </div>
      {error && (
        <Notice tone="error">{error.message}</Notice>
      )}
      {data && data.agent.builds.length === 0 && (
        <Notice tone="warn">
          В этой установке панели нет сборок агента (папка MRSMITH_AGENT_DIR пуста), поэтому подключить ноду не получится. В Docker-образе они есть.
        </Notice>
      )}
      {!data ? (
        !error && <Loading />
      ) : nodes.length === 0 ? (
        <section className="panel">
          <Empty
            icon={<IconServer2 size={30} />}
            title="Нод пока нет"
            action={
              <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setAdding(true)}>
                Добавить ноду
              </Button>
            }
          >
            Панель даст команду: выполните её на сервере от root, и агент подключится. Подойдёт чистый Debian 12 или 13. Агент сам ходит к панели по
            HTTPS, открывать порты на ноде не нужно.
          </Empty>
        </section>
      ) : (
        <>
          <FleetCharts nodes={nodes} fleet={fleet.data} waiting={fleet.loading && fleet.data?.period !== period} onPick={setPeriod} />
          {fleet.error && <Notice tone="error">{fleet.error.message}</Notice>}
          <div className="nodes-bar">
            <h2>Серверы</h2>
            {sort !== 'own' && nodes.length > 1 && (
              <Button size="sm" variant="ghost" icon={<IconGripVertical size={16} />} title="Ноды в вашем порядке, их можно перетаскивать" onClick={() => pickSort('own')}>
                Свой порядок
              </Button>
            )}
            {nodes.length > 5 && <SearchBox value={text} onChange={setText} placeholder="Название, IP или домен" />}
          </div>
          <div className="srv-table" role="table" aria-label="Серверы">
            <div className="srv-row srv-head" role="row">
              {th('name', 'Нода')}
              {th('state', 'Состояние', 'Сначала те, где что-то не так')}
              {th('cpu', 'CPU')}
              {th('mem', 'Память')}
              {th('disk', 'Диск')}
              {th('net', 'Сеть сейчас')}
              {th('conns', 'Соединения')}
              {th('traffic', `Трафик ${overShort}`)}
            </div>
            <div className={movable ? 'srv-rows is-movable' : 'srv-rows'} ref={listRef}>
              {shown.map((n, i) => (
                <div key={n.id} className="srv-item" role="presentation" {...(movable && hand.row(n.id))}>
                  {movable && (
                    <button type="button" className="srv-grip" title="Перетащить" aria-label={`Переместить ${n.name}, место ${i + 1} из ${shown.length}. Стрелки вверх и вниз`} {...hand.grip(n.id)}>
                      <IconGripVertical size={16} aria-hidden />
                    </button>
                  )}
                  <NodeRow n={n} on={n.id === id} issues={byNode.get(n.id)} sum={fleet.data?.nodes[n.id]} over={over} onOpen={() => (pushed.current = true)} />
                </div>
              ))}
            </div>
          </div>
          <p className="sr-only" role="status">
            {said}
          </p>
          {shown.length === 0 && (
            <Empty icon={<IconSearchOff size={28} />} title="Ничего не нашлось">
              Нет ноды, у которой «{text.trim()}» есть в названии, адресе или домене.
            </Empty>
          )}
        </>
      )}
      {!!data?.kept.length && <KeptNodes list={data.kept} />}
      <AddNode open={adding} onClose={endAdding} known={nodes} kept={data?.kept} onJoined={() => void nodeList.reload()} />
      <NodeDrawer id={id} node={cur} ready={!!data} order={order} issues={id ? byNode.get(id) : undefined} onClose={close} onGo={go} />
    </div>
  )
}

/** Deleted servers whose data the panel still has. */
function KeptNodes({ list }: { list: KeptNode[] }) {
  const { toast, confirm } = useOverlay()
  const [busy, setBusy] = useState('')
  const act = async (n: KeptNode, done: string, run: () => Promise<unknown>) => {
    setBusy(n.id)
    try {
      await run()
      toast(done)
      void attention.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy('')
      void nodeList.reload()
    }
  }
  const erase = async (n: KeptNode) => {
    const ok = await confirm({
      title: `Стереть данные ноды «${n.name}»?`,
      body: 'Графики, логи Xray, история атак и банов удалятся сразу. Вернуть их нельзя.',
      confirm: 'Стереть',
      danger: true,
    })
    if (ok) void act(n, `Данные ноды «${n.name}» стёрты`, () => api.del(`nodes/kept/${n.id}`))
  }
  return (
    <section className="nodes-kept" aria-label="Удалённые ноды">
      <div className="nodes-bar">
        <h2>Удалённые ноды</h2>
      </div>
      <p className="small muted">Подключите такой сервер снова, и он займёт прежнее место сам. Если агент на нём ещё работает, хватит кнопки «Вернуть»: он выйдет на связь в течение 10 минут.</p>
      <ul>
        {list.map((n) => (
          <li key={n.id}>
            <span className="kept-name">
              <b>{n.name}</b>
              {n.ip && <small className="mono">{n.ip}</small>}
            </span>
            <span className="small muted kept-when">
              удалена {relTime(n.deletedAt)}, данные хранятся до {dateTime(n.until)}
            </span>
            <span className="kept-acts">
              <Button
                size="sm"
                icon={<IconArrowBackUp size={16} />}
                busy={busy === n.id}
                onClick={() => void act(n, `Нода «${n.name}» возвращена`, () => api.post(`nodes/kept/${n.id}/restore`))}
              >
                Вернуть
              </Button>
              <Button size="sm" variant="ghost" disabled={busy === n.id} onClick={() => void erase(n)}>
                Стереть
              </Button>
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

function StateLine({ nodes }: { nodes: NodeView[] }) {
  const waiting = nodes.filter((n) => n.waiting).length
  const off = nodes.filter((n) => !n.online && !n.waiting)
  if (waiting && !off.length) return <>Панель только что запустилась, ждём ответа {count(waiting, ['ноды', 'нод', 'нод'])}</>
  if (!off.length) return <>Все {nodes.length} на связи</>
  return (
    <>
      На связи {nodes.length - off.length - waiting} из {nodes.length}.{' '}
      <span className="text-bad">
        {off.length === 1 ? 'Не отвечает' : 'Не отвечают'} {off.slice(0, 3).map((n) => n.name).join(', ')}
        {off.length > 3 && ` и ещё ${off.length - 3}`}
      </span>
    </>
  )
}

const pct = (v: number) => `${v < 10 && v > 0 ? v.toFixed(1) : Math.round(v)}%`

type FleetView = FleetHistory & { at: Days; period: Period }

/** What all servers do together: four charts of one period. */
function FleetCharts({ nodes, fleet, waiting, onPick }: { nodes: NodeView[]; fleet?: FleetView; waiting: boolean; onPick: (d: Days) => void }) {
  const live = nodes.filter((n) => n.online && n.latest)
  const sum = (f: (m: NonNullable<NodeView['latest']>) => number) => live.reduce((v, n) => v + f(n.latest!), 0)
  const rx = sum((m) => m.rxBps)
  const tx = sum((m) => m.txBps)
  const cpu = live.length ? sum((m) => m.cpu) / live.length : 0
  const busy = live.reduce<NodeView | undefined>((a, n) => (!a || n.latest!.cpu > a.latest!.cpu ? n : a), undefined)
  const dropped = sum((m) => Object.values(m.guard || {}).reduce((x, y) => x + y, 0))
  const pts = fleet?.points || []
  const times = useMemo(() => pts.map((p) => new Date(p.at).getTime()), [pts])
  const at = fleet?.at || stretch('day')
  const past = !!fleet && isPast(fleet.period)
  // Up to this moment: the figures are of now, like those of the table.
  const fresh = !past && live.length > 0
  const common = { times, ...at, step: fleet?.step || 60, height: 126, peaks: false }
  // The point at hand has no samples of some servers yet: its sum would seem to fall.
  const pick = (f: (p: FleetHistory['points'][number]) => number) => pts.map((p) => (p.nodes && !p.open ? f(p) : null))
  const mean = (f: (p: FleetHistory['points'][number]) => number) => {
    const on = pts.filter((p) => p.nodes)
    return on.length ? on.reduce((v, p) => v + f(p), 0) / on.length : 0
  }
  const none = !!fleet && !pts.some((p) => p.nodes)
  const all = Object.values(fleet?.nodes || {})
  const inSum = all.reduce((v, n) => v + n.rx, 0)
  const outSum = all.reduce((v, n) => v + n.tx, 0)
  const parts = useMemo(() => (fleet ? toParts(fleet.points, fleet.step, fleet.at, (p) => [p.rxSum, p.txSum]) : []), [fleet])
  return (
    <ChartGroup>
      <div className={fleet && !waiting ? 'fleet' : 'fleet is-waiting'}>
        <SpentChart
          title={`Потрачено трафика ${fleet ? overText(fleet.period) : ''}`}
          value={fleet && !none ? <Roll text={fmtBytes(inSum + outSum)} /> : '—'}
          sub={none ? 'за это время данных нет' : `входящий ${fmtBytes(inSum)}, исходящий ${fmtBytes(outSum)}`}
          names={['Входящий', 'Исходящий']}
          parts={parts}
          height={126}
          onPick={parts.length > 1 && parts[0].to - parts[0].from > 20 * 3600e3 ? (p) => onPick({ from: midnight(p.from), to: midnight(p.to - 1, 1) }) : undefined}
        />
        <LineChart
          title="Скорость"
          now={fresh ? [rx, tx] : undefined}
          sub="по всем нодам вместе"
          series={[
            { name: 'Входящий', values: pick((p) => p.rx) },
            { name: 'Исходящий', values: pick((p) => p.tx) },
          ]}
          format={fmtBits}
          axisFormat={bitsAxis}
          {...common}
        />
        <LineChart
          title="CPU"
          now={fresh && busy ? [cpu, busy.latest!.cpu] : undefined}
          sub={busy && !past ? `больше всех занят ${busy.name}: ${pct(busy.latest!.cpu)}` : past ? 'в среднем за эти дни' : '\u00a0'}
          series={[
            { name: 'В среднем', values: pick((p) => p.cpu) },
            { name: 'Самая занятая', values: pick((p) => p.cpuMax) },
          ]}
          format={pct}
          max={100}
          {...common}
        />
        <LineChart
          title="Отбито защитой"
          value={past && none ? '—' : <Roll text={`${fmtCompact(past ? mean((p) => p.dropped) : dropped)} пак/с`} />}
          sub={past ? 'в среднем за эти дни' : 'флуд, сканеры и блок-листы'}
          series={[{ name: 'Отбито', values: pick((p) => p.dropped) }]}
          format={(v) => `${fmtCompact(v)} пак/с`}
          axisFormat={fmtCompact}
          colors={['var(--series-3)']}
          {...common}
        />
      </div>
    </ChartGroup>
  )
}

function NodeRow({ n, on, issues = [], sum, over, onOpen }: { n: NodeView; on: boolean; issues?: AttentionItem[]; sum?: FleetNode; over: string; onOpen: () => void }) {
  const m = n.online ? n.latest : undefined
  const list = issues.filter((x) => x.kind !== 'offline')
  const first = list[0] && words(list[0])
  const state = n.waiting ? 'ждём ответа' : !n.online ? `нет связи ${relTime(n.lastSeen)}` : first ? short(first.title, n.name) : 'работает'
  const level = n.waiting ? undefined : !n.online ? 'bad' : list[0]?.level
  return (
    <Link to={`/infra/nodes/${n.id}`} className="srv-row" role="row" aria-current={on || undefined} onClick={onOpen} draggable={false}>
      <span className="srv-name" role="cell">
        <span className={`dot ${n.waiting ? 'dot-off' : !n.online ? 'dot-error' : level === 'bad' ? 'dot-error' : level === 'warn' ? 'dot-warn' : 'dot-ok'}`} aria-hidden />
        <span className="truncate">
          <b className="truncate line">{n.name}</b>
          <small className="truncate line">
            <span className="mono">{n.ip}</span>
          </small>
          {n.info.local && <small className="truncate line">сервер панели</small>}
        </span>
      </span>
      <span className="srv-state" role="cell">
        <span className={level === 'bad' ? 'text-bad' : level === 'warn' ? 'text-warn' : undefined}>{state}</span>
        {list.length > 1 && <small className="truncate line">и ещё {list.length - 1}</small>}
      </span>
      <Gauge label="CPU" value={m?.cpu} sub={m && `load ${m.load[0].toFixed(2)}, ${n.info.cpus} vCPU`} hour={n.spark?.cpu} />
      <Gauge label="Память" value={share(m?.memUsed, m?.memTotal)} sub={m && ofTotal(m.memUsed, m.memTotal)} warn={80} hour={n.spark?.mem} />
      <Gauge label="Диск" value={share(m?.diskUsed, m?.diskTotal)} sub={m && ofTotal(m.diskUsed, m.diskTotal)} warn={80} />
      <span className="srv-net" role="cell">
        <span className="srv-label">Сеть</span>
        {m ? (
          <>
            <span className="srv-rates">
              <span title="Входящий">
                <IconArrowDown size={14} aria-label="Входящий" />
                <Roll text={fmtBits(m.rxBps)} />
              </span>
              <span title="Исходящий">
                <IconArrowUp size={14} aria-label="Исходящий" />
                <Roll text={fmtBits(m.txBps)} />
              </span>
            </span>
            {n.spark && <Sparkline values={n.spark.net} least={125_000} color="var(--series-1)" label="Трафик за час" />}
          </>
        ) : (
          <span className="srv-none">—</span>
        )}
      </span>
      <span className="srv-num" role="cell">
        <span className="srv-label">Соединения</span>
        {m ? <Roll text={fmtCompact(m.tcpEstab)} /> : <span className="srv-none">—</span>}
      </span>
      <span className="srv-num" role="cell" title={sum ? `↓ ${fmtBytes(sum.rx)}, ↑ ${fmtBytes(sum.tx)}` : undefined}>
        <span className="srv-label">Трафик {over}</span>
        {sum ? <Roll text={fmtBytes(sum.rx + sum.tx)} /> : <span className="srv-none">—</span>}
      </span>
    </Link>
  )
}

/** An issue without the name of its server, where the name is right there. */
const short = (title: string, name: string) => title.replace(`${name}: `, '').replace(`${name} `, '')

const LEVEL_WORD = { ok: '', warn: ', многовато', bad: ', на пределе' }

/** A share of a whole: the figure, a bar that changes colour as it fills, the last hour. */
function Gauge({ label, value, sub, warn = 70, hour }: { label: string; value?: number; sub?: ReactNode; warn?: number; hour?: number[] }) {
  if (value === undefined)
    return (
      <span className="gauge" role="cell">
        <span className="srv-label">{label}</span>
        <span className="srv-none">—</span>
      </span>
    )
  const level = levelOf(value, warn)
  const text = `${value < 10 ? value.toFixed(1) : Math.round(value)}%`
  return (
    <span className={`gauge gauge-${level}`} role="cell" title={`${label}: ${text}${LEVEL_WORD[level]}`}>
      <span className="srv-label">{label}</span>
      <span className="gauge-top">
        <b>
          <Roll text={text} />
        </b>
        {hour && <Sparkline values={hour} max={100} color="var(--gauge)" label={`${label} за час`} />}
      </span>
      <span className="gauge-track">
        <i style={{ transform: `scaleX(${Math.min(1, Math.max(0.01, value / 100))})` }} />
      </span>
      <small className="truncate">{sub}</small>
    </span>
  )
}

/** Makes a one-time code, shows the command and waits for the node. */
function AddNode({ open, onClose, known, kept = [], onJoined }: { open: boolean; onClose: () => void; known: NodeView[]; kept?: KeptNode[]; onJoined: () => void }) {
  const [code, setCode] = useState<NodeCode | null>(null)
  const [error, setError] = useState('')
  const [mode, setMode] = useState<'manage' | 'observe'>('manage')
  const [joined, setJoined] = useState<NodeView | null>(null)
  // Whose place the server takes: '' the panel finds out itself, 'new', or the ID of a node.
  const [place, setPlace] = useState('')
  // The nodes there were, and since when one that joins counts (by the panel's clock).
  const before = useRef<{ ids: Set<string>; since: number }>({ ids: new Set(), since: 0 })
  const off = known.filter((n) => !n.online && !n.waiting)

  const makeCode = async (to: string) => {
    setPlace(to)
    setError('')
    try {
      const c = await api.post<NodeCode>('nodes/codes', to === 'new' ? { fresh: true } : to ? { node: to } : {})
      before.current.since ||= new Date(c.now).getTime()
      setCode(c)
    } catch (e) {
      setCode(null)
      setError(errorText(e))
    }
  }
  useEffect(() => {
    // Forgotten when it closes: the next one must not begin with a code that was used.
    setCode(null)
    setJoined(null)
    if (!open) return
    before.current = { ids: new Set([...known, ...kept].map((n) => n.id)), since: 0 }
    void makeCode('')
    // what is known is read once, when the dialog opens
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  useInterval(
    async () => {
      try {
        const l = await api.get<NodeList>('nodes')
        const fresh = l.nodes.find((n) => !before.current.ids.has(n.id) || new Date(n.joinedAt).getTime() >= before.current.since)
        if (fresh) {
          setJoined(fresh)
          onJoined()
        }
      } catch {
        /* keep waiting */
      }
    },
    3000,
    open && !!code && !joined,
  )

  const command = code ? code.command + (mode === 'observe' ? ' --observe' : '') : ''
  const sudo = code ? command.replace('| sh -s --', '| sudo sh -s --') : ''

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Добавить ноду"
      wide
      footer={
        <Button variant={joined ? 'primary' : 'ghost'} onClick={onClose}>
          {joined ? 'Готово' : 'Закрыть'}
        </Button>
      }
    >
      <div className="stack-s">
        {error && <Notice tone="error">{error}</Notice>}
        {!code && !error && <Loading>Создаю код…</Loading>}
        {code && (
          <>
            <Segmented
              label="Что панель может делать на ноде"
              value={mode}
              onChange={setMode}
              options={[
                { value: 'manage', label: 'Управлять' },
                { value: 'observe', label: 'Только наблюдать' },
              ]}
            />
            <p className="small muted">
              {mode === 'manage'
                ? 'Агент присылает состояние сервера и делает то, что вы нажмёте в панели: обновления, защита, сертификаты, Remnanode. Произвольные команды он не выполняет.'
                : 'Агент только присылает состояние сервера. Расширить права из панели нельзя: для этого агента подключают заново.'}
            </p>
            {(off.length > 0 || kept.length > 0) && !joined && (
              <Field
                label="Какой это сервер"
                hint={
                  place === ''
                    ? 'Если железо и IP совпадут с нодой, которая не отвечает или удалена, сервер займёт её место: имя, графики и логи останутся.'
                    : place === 'new'
                      ? 'Нода появится с чистой историей, даже если сервер похож на прежний.'
                      : 'Сервер займёт место этой ноды, даже если у него другие железо и IP. Имя, графики и логи останутся.'
                }
              >
                {(fid) => (
                  <Select id={fid} value={place} onChange={(e) => void makeCode(e.target.value)}>
                    <option value="">Определить автоматически</option>
                    <option value="new">Новый сервер</option>
                    {off.map((n) => (
                      <option key={n.id} value={n.id}>
                        Вместо «{n.name}» (не отвечает)
                      </option>
                    ))}
                    {kept.map((n) => (
                      <option key={n.id} value={n.id}>
                        Вместо «{n.name}» (удалена)
                      </option>
                    ))}
                  </Select>
                )}
              </Field>
            )}
            <span className="field-label">Выполните на сервере от root</span>
            <div className="copy node-command">
              <code>{command}</code>
              <CopyButton text={command} label="Скопировать команду" />
            </div>
            <p className="small muted">
              Если вы зашли не под root: <span className="mono">{sudo.split(' | ')[1]}</span> вместо последней части. Код одноразовый и действует час.
              Агенту нужен Linux с systemd (Debian 12 или 13), он ставится в <span className="mono">/usr/local/bin/mrsmith-agent</span>.
            </p>
            {joined ? (
              <div className="node-joined" role="status">
                <IconCircleCheck size={18} color="var(--ok)" aria-hidden />
                {before.current.ids.has(joined.id) ? (
                  <span>
                    Сервер занял место ноды <Link to={`/infra/nodes/${joined.id}`}>{joined.name}</Link>: её графики, логи и настройки в панели на месте.
                  </span>
                ) : (
                  <span>
                    Нода <Link to={`/infra/nodes/${joined.id}`}>{joined.name}</Link> подключилась. Переименовать её можно на её странице.
                  </span>
                )}
              </div>
            ) : (
              <div className="node-wait small muted">
                <IconTerminal2 size={16} aria-hidden /> Жду, когда агент подключится…
              </div>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}
