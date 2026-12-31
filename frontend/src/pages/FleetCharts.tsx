import { type ReactNode, useMemo, useRef, useState } from 'react'
import { api } from '../lib/api'
import { dateTime, fmtBits, fmtBytes, fmtCompact, fmtShare } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import { type Days, type Period, midnight, stretch, toParts } from '../lib/period'
import type { FleetHistory, FleetNode, NodeView } from '../lib/types'
import { ChartGroup, LineChart, SpentChart } from '../ui/chart'
import { Button, Notice } from '../ui/core'
import { Roll } from '../ui/counter'
import { Modal } from '../ui/overlay'
import { Pager, usePages } from '../ui/pager'
import { ZoomBar, bitsAxis } from './NodeCharts'

/** The figures of all servers over a stretch of time, or of one of them. */
export interface FleetView extends FleetHistory {
  at: Days
  /** It is over: nothing will be added. */
  past: boolean
  /** «за 24 часа» */
  over: string
}

export async function askFleet(at: Days, node = '') {
  return { ...(await api.get<FleetHistory>(`nodes/fleet?from=${Math.round(at.from)}&to=${Math.round(at.to)}${node && `&node=${node}`}`)), at }
}

type Kind = 'spent' | 'speed' | 'conns' | 'guard'
type Point = FleetHistory['points'][number]

const TITLE: Record<Kind, string> = { spent: 'Потрачено трафика', speed: 'Скорость', conns: 'Соединения', guard: 'Отбито защитой' }
const NONE: Point[] = []
const packets = (v: number) => `${fmtCompact(v)} пак/с`
const guardOf = (n: NodeView) => Object.values(n.latest?.guard || {}).reduce((x, y) => x + y, 0)
const sumOf = (list: NodeView[], f: (n: NodeView) => number) => list.reduce((v, n) => v + f(n), 0)
const online = (nodes: NodeView[]) => nodes.filter((n) => n.online && n.latest)

/** The average and the highest of the points that are whole. */
function meanAndTop(points: Point[], f: (p: Point) => number) {
  const on = points.filter((p) => p.nodes && !p.open)
  if (!on.length) return undefined
  const top = on.reduce((a, p) => (f(p) > f(a) ? p : a))
  return { mean: sum(on.map(f)) / on.length, top: f(top), at: top.at }
}
const sum = (vs: number[]) => vs.reduce((a, b) => a + b, 0)

const partsOf = (view?: FleetView) => (view ? toParts(view.points, view.step, view.at, (p) => [p.rxSum, p.txSum]) : [])

interface ChartProps {
  kind: Kind
  view?: FleetView
  /** Whose figures of now they are. */
  nodes: NodeView[]
  /** The only server drawn. */
  only?: NodeView
  /** In its own window, where the figures stand above it. */
  large?: boolean
  onOpen?: () => void
  /** Looks closer at one day. */
  onPick: (d: Days) => void
}

/** One of the charts about all servers, small in the row or large in its own window. */
function FleetChart({ kind, view, nodes, only, large, onOpen, onPick }: ChartProps) {
  const live = online(only ? [only] : nodes)
  const pts = view?.points || NONE
  const times = useMemo(() => pts.map((p) => new Date(p.at).getTime()), [pts])
  const parts = useMemo(() => (kind === 'spent' ? partsOf(view) : []), [kind, view])
  const past = !!view?.past
  // Up to this moment: the figures are of now, like those of the table.
  const fresh = !past && live.length > 0
  const none = !!view && !pts.some((p) => p.nodes)
  const height = large ? 300 : 126
  const title = large ? only?.name || 'Все ноды вместе' : TITLE[kind]
  const common = { title, times, ...(view?.at || stretch('day')), step: view?.step || 60, height, peaks: false, onOpen, whole: !large }
  // The point at hand has no samples of some servers yet: its sum would seem to fall.
  const pick = (f: (p: Point) => number) => pts.map((p) => (p.nodes && !p.open ? f(p) : null))

  if (kind === 'spent') {
    const all = Object.values(view?.nodes || {})
    const [rx, tx] = [sum(all.map((n) => n.rx)), sum(all.map((n) => n.tx))]
    return (
      <SpentChart
        title={large ? title : `${title} ${view?.over || ''}`}
        value={large ? undefined : view && !none ? <Roll text={fmtBytes(rx + tx)} /> : '—'}
        sub={none ? 'за это время данных нет' : large ? undefined : `входящий ${fmtBytes(rx)}, исходящий ${fmtBytes(tx)}`}
        names={['Входящий', 'Исходящий']}
        parts={parts}
        height={height}
        onOpen={onOpen}
        whole={!large}
        onPick={large && parts.length > 1 && parts[0].to - parts[0].from > 20 * 3600e3 ? (p) => onPick({ from: midnight(p.from), to: midnight(p.to - 1, 1) }) : undefined}
      />
    )
  }
  if (kind === 'speed')
    return (
      <LineChart
        now={fresh ? [sumOf(live, (n) => n.latest!.rxBps), sumOf(live, (n) => n.latest!.txBps)] : undefined}
        sub={large ? undefined : 'по всем нодам вместе'}
        series={[
          { name: 'Входящий', values: pick((p) => p.rx) },
          { name: 'Исходящий', values: pick((p) => p.tx) },
        ]}
        format={fmtBits}
        axisFormat={bitsAxis}
        {...common}
      />
    )
  const conns = kind === 'conns'
  const f = (p: Point) => (conns ? p.conns : p.dropped)
  const format = conns ? fmtCompact : packets
  const own = (n: NodeView) => (conns ? n.latest!.tcpEstab : guardOf(n))
  const mean = past ? meanAndTop(pts, f)?.mean : live.length ? sumOf(live, own) : undefined
  const most = live.reduce<NodeView | undefined>((a, n) => (!a || own(n) > own(a) ? n : a), undefined)
  return (
    <LineChart
      value={large ? undefined : mean === undefined ? '—' : <Roll text={format(mean)} />}
      sub={
        large ? undefined : past ? 'в среднем за эти дни' : !conns ? 'флуд, сканеры и блок-листы' : most && live.length > 1 ? `больше всего: ${most.name}, ${fmtCompact(own(most))}` : 'открытые соединения TCP'
      }
      series={[{ name: conns ? 'Соединения' : 'Отбито', values: pick(f) }]}
      format={format}
      axisFormat={fmtCompact}
      integer={conns}
      colors={[conns ? 'var(--series-4)' : 'var(--series-3)']}
      {...common}
    />
  )
}

interface FleetProps {
  nodes: NodeView[]
  fleet?: FleetView
  waiting: boolean
  period: Period
  /** The choice of the period, for the window of a chart too. */
  bar: ReactNode
  onPick: (d: Days) => void
}

/** What all servers do together: four charts of one period; each opens large. */
export function FleetCharts({ nodes, fleet, waiting, period, bar, onPick }: FleetProps) {
  const [open, setOpen] = useState<Kind | null>(null)
  const [kind, setKind] = useState<Kind>('spent')
  const [only, setOnly] = useState('')
  const [zoom, setZoom] = useState<Days | null>(null)
  // Another period: the picked stretch was of the former one.
  const [of, setOf] = useState(period)
  if (of !== period) {
    setOf(period)
    setZoom(null)
  }
  const show = (k: Kind) => {
    setKind(k)
    setOnly('')
    setZoom(null)
    setOpen(k)
  }

  // The page has the figures of all servers over the period; anything narrower is asked for.
  const want = open && (only || zoom) ? `${only} ${zoom ? `${zoom.from}-${zoom.to}` : JSON.stringify(period)}` : ''
  const more = useAsync(async () => {
    if (!want) return undefined
    const at = zoom || stretch(period)
    const [all, one] = await Promise.all([zoom ? askFleet(at) : undefined, only ? askFleet(at, only) : undefined])
    return { want, only, all, one }
  }, [want])
  useInterval(() => more.poll(), 60_000, !!want && !(zoom ? zoom.to < Date.now() - 120e3 : fleet?.past))
  const got = more.data?.want === want ? more.data : undefined
  const named = (v: Omit<FleetView, 'past' | 'over'>): FleetView => ({ ...v, past: zoom ? zoom.to < Date.now() - 120e3 : !!fleet?.past, over: zoom ? '' : fleet?.over || '' })
  const now = want ? got && { all: got.all ? named(got.all) : fleet, one: got.one && named(got.one), only: got.only } : { all: fleet, one: undefined, only: '' }
  // Until the answer is here, the former one stays.
  const last = useRef(now)
  if (now) last.current = now
  const view = now || last.current

  const kinds: Kind[] = ['spent', 'speed', 'conns', 'guard']
  return (
    <>
      <ChartGroup>
        <div className={fleet && !waiting ? 'fleet' : 'fleet is-waiting'}>
          {kinds.map((k) => (
            <FleetChart key={k} kind={k} view={fleet} nodes={nodes} onOpen={() => show(k)} onPick={onPick} />
          ))}
        </div>
      </ChartGroup>
      <Modal
        open={!!open}
        onClose={() => setOpen(null)}
        side
        title={TITLE[kind]}
        head={
          <div className="sheet-range">
            {bar}
            {zoom && <ZoomBar zoom={zoom} step={view?.all?.step || 60} onZoom={setZoom} />}
          </div>
        }
      >
        {more.error && !got && <Notice tone="error">{more.error.message}</Notice>}
        <ChartGroup
          onZoom={(from, to) => {
            // Shorter than that there would be three points in it.
            const less = Math.max(0, 10 * 60e3 - (to - from)) / 2
            setZoom({ from: from - less, to: Math.min(Date.now(), to + less) })
          }}
        >
          {open || view ? <FleetSheet kind={kind} nodes={nodes} view={view} waiting={waiting || !now} chosen={only} onOnly={setOnly} onPick={onPick} /> : null}
        </ChartGroup>
      </Modal>
    </>
  )
}

interface SheetProps {
  kind: Kind
  nodes: NodeView[]
  view?: { all?: FleetView; one?: FleetView; only: string }
  waiting: boolean
  chosen: string
  onOnly: (id: string) => void
  onPick: (d: Days) => void
}

/** What a server did, as one number to compare by, and the words beside it. */
const OF: Record<Kind, (n: FleetNode) => { value: number; text: string; note: string }> = {
  spent: (n) => ({ value: n.rx + n.tx, text: fmtBytes(n.rx + n.tx), note: `↓ ${fmtBytes(n.rx)}, ↑ ${fmtBytes(n.tx)}` }),
  speed: (n) => ({ value: n.rate, text: fmtBits(n.rate), note: `до ${fmtBits(n.rateMax)}` }),
  conns: (n) => ({ value: n.conns, text: fmtCompact(n.conns), note: `до ${fmtCompact(n.connsMax)}` }),
  guard: (n) => ({ value: n.dropped, text: packets(n.dropped), note: `до ${packets(n.droppedMax)}` }),
}
const HOW: Record<Kind, string> = {
  spent: 'всего за период',
  speed: 'в среднем в обе стороны, рядом самая высокая',
  conns: 'в среднем, рядом больше всего сразу',
  guard: 'в среднем, рядом больше всего',
}

/** One chart large: the figures of the period, the line, and what each server had in it. */
function FleetSheet({ kind, nodes, view, waiting, chosen, onOnly, onPick }: SheetProps) {
  const only = nodes.find((n) => n.id === view?.only)
  const cur = view?.one || view?.all
  const live = online(only ? [only] : nodes)
  const rows = useMemo(() => {
    const all = view?.all?.nodes || {}
    const list = nodes.filter((n) => all[n.id]).map((n) => ({ id: n.id, name: n.name, ...OF[kind](all[n.id]) }))
    return list.sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  }, [nodes, view?.all, kind])
  const total = sum(rows.map((r) => r.value))
  const at = usePages('fleet', kind)
  return (
    <div className={waiting ? 'stack fleet-sheet is-waiting' : 'stack fleet-sheet'}>
      {cur && <Facts kind={kind} view={cur} live={live} />}
      <FleetChart kind={kind} view={cur} nodes={nodes} only={only} large onPick={onPick} />
      {rows.length > 0 && (
        <section>
          <div className="by-node-head">
            <h3 className="sheet-h">По нодам</h3>
            <p className="small muted">{HOW[kind]}</p>
            {chosen && (
              <Button size="sm" variant="ghost" onClick={() => onOnly('')}>
                Все ноды
              </Button>
            )}
          </div>
          <ul className="by-node">
            {rows.slice(at.offset, at.offset + at.size).map((r) => (
              <li key={r.id}>
                <button type="button" aria-pressed={chosen === r.id} title={chosen === r.id ? 'Вернуть все ноды' : 'Показать на графике только эту ноду'} onClick={() => onOnly(chosen === r.id ? '' : r.id)}>
                  <span className="truncate">{r.name}</span>
                  <i aria-hidden>
                    <i style={{ transform: `translateX(${(rows[0].value ? (r.value / rows[0].value) * 100 : 0) - 100}%)` }} />
                  </i>
                  <b>{r.text}</b>
                  <small>{kind === 'spent' && total ? `${fmtShare((r.value / total) * 100)}, ${r.note}` : r.note}</small>
                </button>
              </li>
            ))}
          </ul>
          <Pager at={at} total={rows.length} />
        </section>
      )}
    </div>
  )
}

/** The figures of a period above its chart. */
function Facts({ kind, view, live }: { kind: Kind; view: FleetView; live: NodeView[] }) {
  const items: { name: string; value: ReactNode; note?: string; color?: string }[] = []
  if (kind === 'spent') {
    const all = Object.values(view.nodes)
    const [rx, tx] = [sum(all.map((n) => n.rx)), sum(all.map((n) => n.tx))]
    const parts = partsOf(view)
    const most = parts.reduce<(typeof parts)[number] | undefined>((a, p) => (!a || sum(p.values) > sum(a.values) ? p : a), undefined)
    items.push(
      { name: 'Всего', value: fmtBytes(rx + tx) },
      { name: 'Входящий', value: fmtBytes(rx), color: 'var(--series-1)' },
      { name: 'Исходящий', value: fmtBytes(tx), color: 'var(--series-2)' },
    )
    if (most && parts.length > 1 && rx + tx) items.push({ name: 'Больше всего', value: fmtBytes(sum(most.values)), note: most.title })
  } else {
    const f = { speed: (p: Point) => p.rx + p.tx, conns: (p: Point) => p.conns, guard: (p: Point) => p.dropped }[kind]
    const format = { speed: fmtBits, conns: fmtCompact, guard: packets }[kind]
    const own = { speed: (n: NodeView) => n.latest!.rxBps + n.latest!.txBps, conns: (n: NodeView) => n.latest!.tcpEstab, guard: guardOf }[kind]
    const now = !view.past && live.length ? sumOf(live, own) : undefined
    const both = kind === 'speed' ? 'в обе стороны' : undefined
    if (now !== undefined) items.push({ name: 'Сейчас', value: format(now), note: both })
    const m = meanAndTop(view.points, f)
    if (m) {
      // The points are averages of minutes: this very moment may be above them all.
      const top = now !== undefined && now >= m.top ? { value: format(now), note: 'сейчас' } : { value: format(m.top), note: dateTime(m.at) }
      items.push({ name: 'В среднем', value: format(m.mean), note: both }, { name: 'Больше всего', ...top })
    }
  }
  if (!items.length) return null
  return (
    <dl className="sheet-figures">
      {items.map((x) => (
        <div key={x.name}>
          <dt>
            {x.color && <i style={{ background: x.color }} aria-hidden />}
            {x.name}
          </dt>
          <dd>{x.value}</dd>
          {x.note && <dd className="sheet-note">{x.note}</dd>}
        </div>
      ))}
    </dl>
  )
}
