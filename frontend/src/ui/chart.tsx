import {
  Fragment,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  createContext,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { IconArrowsMaximize } from '@tabler/icons-react'
import { fmtBytes, fmtNum1, fmtNum2 } from '../lib/format'
import type { Part } from '../lib/period'
import { Roll } from './counter'

/** Series colours in fixed order (checked for colour-blind separation on the panel surface). */
export const SERIES_COLORS = ['var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)', 'var(--series-5)', 'var(--series-6)']

export interface Series {
  name: string
  values: (number | null)[]
  /** The highest sample behind each value, when the values are averages. */
  peaks?: (number | null)[]
}

// ---- charts that belong together ------------------------------------------------

/**
 * How often sliding charts are drawn. The line goes 10-15 pixels a second, so
 * this is already less than half a pixel a step: more frames look the same
 * and only heat the computer.
 */
const SLIDE_EVERY = 1000 / 30

/**
 * The right edge of charts that run by themselves. The samples of a node
 * come once a second and not quite evenly; the edge trails them by a little
 * more than that, so the line flows instead of stepping.
 */
export class LiveClock {
  private lag = 0
  private want = 0
  private at = 0
  private known = false
  private running = false
  private subs = new Set<(right: number) => void>()
  readonly still = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
  constructor() {
    this.lag = this.want = 1200
  }
  /** The time of the newest sample, by the node's own clock. */
  sample(t: number) {
    const lag = Date.now() - t + 1200
    if (!this.known) {
      this.known = true
      this.lag = this.want = lag
    }
    // Late samples widen the trail, early ones narrow it slowly.
    this.want = Math.max(lag, this.want - 25)
  }
  right(): number {
    const now = Date.now()
    const dt = Math.min(1000, now - (this.at || now))
    this.at = now
    this.lag += (this.want - this.lag) * Math.min(1, dt / 1500)
    return now - this.lag
  }
  onFrame(fn: (right: number) => void) {
    this.subs.add(fn)
    if (!this.running && !this.still) {
      this.running = true
      const draw = () => {
        if (!this.subs.size) {
          this.running = false
          return
        }
        const began = performance.now()
        const r = this.right()
        this.subs.forEach((f) => f(r))
        // the wait for the frame itself is a part of the pause
        window.setTimeout(() => requestAnimationFrame(draw), Math.max(0, SLIDE_EVERY - 6 - (performance.now() - began)))
      }
      requestAnimationFrame(draw)
    }
    return () => void this.subs.delete(fn)
  }
}

interface Group {
  /** Dragging across a chart picks a stretch of time. */
  onZoom?: (from: number, to: number) => void
  clock?: LiveClock
  /** Something covers the charts: they step with new samples, but do not slide. */
  covered?: boolean
  /** Stretches to shade, such as attacks. */
  marks?: Mark[]
}

export interface Mark {
  from: number
  to: number
}

const GroupCtx = createContext<Group | null>(null)

/** Charts inside share the picked stretch and the live clock. */
export function ChartGroup({ onZoom, clock, covered, marks, children }: Group & { children: ReactNode }) {
  const v = useMemo(() => ({ onZoom, clock, covered, marks }), [onZoom, clock, covered, marks])
  return <GroupCtx.Provider value={v}>{children}</GroupCtx.Provider>
}

// ---- axes -------------------------------------------------------------------------

const PAD = { left: 46, right: 10, top: 12, bottom: 24 }

/** A round step for about `count` ticks up to max. */
function niceStep(max: number, count: number) {
  const raw = max / count
  const pow = Math.pow(10, Math.floor(Math.log10(raw)))
  const n = raw / pow
  return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 2.5 ? 2.5 : n <= 5 ? 5 : 10) * pow
}

const S = 1000
const M = 60 * S
const H = 60 * M
const D = 24 * H
/** Only a stretch shorter than this shows seconds. */
const SECONDS = 10 * M
const TIME_STEPS = [5 * S, 10 * S, 15 * S, 30 * S, M, 2 * M, 5 * M, 10 * M, 15 * M, 30 * M, H, 2 * H, 3 * H, 6 * H, 12 * H, D, 2 * D, 7 * D, 14 * D]

const secFmt = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
const timeFmt = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit' })
const dateFmt = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short' })
const monthFmt = new Intl.DateTimeFormat('ru', { month: 'short' })
const minuteFmt = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
const fullFmt = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** Round moments of local time, about one per 80 pixels. */
function timeTicks(from: number, to: number, width: number) {
  const room = Math.max(2, Math.floor(width / 80))
  const least = to - from < SECONDS ? 0 : M
  const every = TIME_STEPS.find((s) => s >= least && (to - from) / s <= room)
  const out: { t: number; text: string }[] = []
  const start = new Date(from)
  if (!every) {
    // Months and years: January says which one began.
    const months = [1, 2, 3, 6, 12].find((n) => (to - from) / (n * 30 * D) <= room) ?? 12
    for (let i = 0; ; i++) {
      const at = new Date(start.getFullYear(), start.getMonth() + i, 1)
      const t = at.getTime()
      if (t > to) return out
      if (t >= from && at.getMonth() % months === 0) out.push({ t, text: at.getMonth() === 0 ? String(at.getFullYear()) : monthFmt.format(t).replace('.', '') })
    }
  }
  if (every >= D) {
    // By the calendar: a day is not always 24 hours.
    for (let i = 0; ; i++) {
      const at = new Date(start.getFullYear(), start.getMonth(), start.getDate() + i)
      const t = at.getTime()
      if (t > to) return out
      if (t >= from && Math.round((t - at.getTimezoneOffset() * M) / D) % (every / D) === 0) out.push({ t, text: dateFmt.format(t) })
    }
  }
  const off = start.getTimezoneOffset() * M
  for (let t = Math.ceil((from - off) / every) * every + off; t <= to; t += every) {
    const midnight = (t - off) % D === 0
    out.push({ t, text: midnight ? dateFmt.format(t) : every < M ? secFmt.format(t) : timeFmt.format(t) })
  }
  return out
}

/** "14:02:10 — 14:09:30", "14:05 — 14:10", with dates when the stretch crosses a day. */
export function fmtStretch(from: number, to: number) {
  const day = new Date(from).toDateString() !== new Date(to).toDateString()
  const today = new Date(from).toDateString() === new Date().toDateString()
  const f = to - from < SECONDS && (from % M || to % M) ? secFmt : timeFmt
  const one = (t: number) => (day || !today ? `${dateFmt.format(t)} ${f.format(t)}` : f.format(t))
  return day ? `${one(from)} — ${one(to)}` : `${one(from)} — ${f.format(to)}`
}

export function fmtSpan(ms: number) {
  if (ms < 2 * M && ms !== M) return `${Math.round(ms / S)} с`
  if (ms < 2 * H) return `${Math.round(ms / M)} мин`
  if (ms < 2 * D) return `${fmtNum1(ms / H)} ч`
  return `${fmtNum1(ms / D)} д`
}

// ---- shapes -----------------------------------------------------------------------

type Pt = [number, number]

/** A smooth curve through the points that never overshoots them (monotone in x). */
function curve(p: Pt[]): string {
  if (p.length === 0) return ''
  const f = (v: number) => v.toFixed(1)
  let d = `${f(p[0][0])},${f(p[0][1])}`
  if (p.length === 1) return d
  const n = p.length
  const slope: number[] = new Array(n)
  const sec = (i: number) => (p[i + 1][1] - p[i][1]) / (p[i + 1][0] - p[i][0] || 1)
  for (let i = 1; i < n - 1; i++) {
    const h0 = p[i][0] - p[i - 1][0]
    const h1 = p[i + 1][0] - p[i][0]
    const s0 = sec(i - 1)
    const s1 = sec(i)
    const q = (s0 * h1 + s1 * h0) / (h0 + h1 || 1)
    slope[i] = (Math.sign(s0) + Math.sign(s1)) * Math.min(Math.abs(s0), Math.abs(s1), 0.5 * Math.abs(q)) || 0
  }
  slope[0] = n > 2 ? (3 * sec(0) - slope[1]) / 2 : sec(0)
  slope[n - 1] = n > 2 ? (3 * sec(n - 2) - slope[n - 2]) / 2 : sec(0)
  for (let i = 0; i < n - 1; i++) {
    const dx = (p[i + 1][0] - p[i][0]) / 3
    d += `C${f(p[i][0] + dx)},${f(p[i][1] + dx * slope[i])},${f(p[i + 1][0] - dx)},${f(p[i + 1][1] - dx * slope[i + 1])},${f(p[i + 1][0])},${f(p[i + 1][1])}`
  }
  return d
}

/** The room between two curves over the same moments. */
const between = (hi: Pt[], lo: Pt[]) => `M${curve(hi)}L${curve([...lo].reverse())}Z`

interface Points {
  times: number[]
  /** Average of each series at a point, and the highest sample in it. */
  avg: (number | null)[][]
  peak: (number | null)[][]
  /** Milliseconds one point stands for. */
  span: number
  /** Points are averages. */
  merged: boolean
}

/**
 * At most one point per four pixels: more turn a line into fur. A point is
 * the average of its samples and remembers their peak. Points start at round
 * moments, so they stay put as new samples come. From half an hour up they
 * are whole minutes.
 */
function merge(times: number[], series: Series[], step: number, span: number, width: number): Points {
  const k = Math.ceil(span / (step * S) / Math.max(40, width / 4))
  let size = k * step * S
  if (span >= 30 * M) size = Math.ceil(size / M) * M
  if (size <= step * S) return { times, avg: series.map((s) => s.values), peak: series.map((s) => s.peaks || s.values), span: step * S, merged: step >= 60 && series.some((s) => s.peaks) }
  const out: Points = { times: [], avg: series.map(() => []), peak: series.map(() => []), span: size, merged: true }
  let i = 0
  while (i < times.length) {
    const slot = Math.floor(times[i] / size)
    let j = i
    let t = 0
    while (j < times.length && Math.floor(times[j] / size) === slot) t += times[j++]
    out.times.push(t / (j - i))
    series.forEach((s, n) => {
      let sum = 0
      let cnt = 0
      let hi = -Infinity
      for (let x = i; x < j; x++) {
        const v = s.values[x]
        if (v === null || v === undefined) continue
        sum += v
        cnt++
        hi = Math.max(hi, v, s.peaks?.[x] ?? v)
      }
      out.avg[n].push(cnt ? sum / cnt : null)
      out.peak[n].push(cnt ? hi : null)
    })
    i = j
  }
  return out
}

function useWidth() {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(480)
  // Scrolled out of sight there is nothing to slide.
  const seen = useRef(true)
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(200, Math.round(e.contentRect.width))))
    const io = new IntersectionObserver((list) => void (seen.current = list[list.length - 1].isIntersecting))
    ro.observe(el)
    io.observe(el)
    return () => {
      ro.disconnect()
      io.disconnect()
    }
  }, [])
  return { box, width, seen }
}

const cleanId = (id: string) => 'c' + id.replace(/[^a-zA-Z0-9]/g, '')

function nearest(times: number[], t: number) {
  if (times.length === 0) return null
  let lo = 0
  let hi = times.length - 1
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (times[mid] < t) lo = mid + 1
    else hi = mid
  }
  if (lo > 0 && Math.abs(times[lo - 1] - t) < Math.abs(times[lo] - t)) lo--
  return lo
}

/**
 * A report of sums over `step` seconds each, known by their beginnings, for a
 * line chart. A sum stands where its stretch ends. The stretch that goes on,
 * or that not every node has told of yet, is left out, and the chart begins
 * and ends with its data: what stays empty is time nobody told of.
 */
export function sumPoints<T extends { at: string }>({ from: begin, to: end, step, timeline }: { from: string; to: string; step: number; timeline: T[] }) {
  const now = Date.parse(end)
  const len = step * S
  const told = timeline.filter((p) => Date.parse(p.at) + len + M <= now)
  const points = told.length ? told : timeline
  const times = points.map((p) => Math.min(now, Date.parse(p.at) + len))
  const last = times[times.length - 1]
  const to = now - last <= 2 * len + M ? last : now
  const since = Date.parse(begin)
  const from = times[0] - since <= 2 * len ? Math.max(times[0], since) : since
  const holes = [from, ...times, to].some((t, i, all) => i > 0 && t - all[i - 1] > 2.5 * len)
  return { points, times, from, to, holes }
}

// ---- line chart -------------------------------------------------------------------

interface Props {
  title: string
  /** The current value, shown next to the title. */
  value?: ReactNode
  /** Sample times in ms, ascending. */
  times: number[]
  series: Series[]
  from: number
  to: number
  /** Seconds between samples: a longer pause breaks the line. */
  step: number
  format: (v: number) => string
  axisFormat?: (v: number) => string
  /** A fixed top of the scale, e.g. 100 for percent. */
  max?: number
  /** Whole numbers only (counts): no 0.5 ticks. */
  integer?: boolean
  /** Values are bytes: ticks are round in KB, MB, GB. */
  bytes?: boolean
  height?: number
  /** A line under the title: what the chart counts. */
  sub?: ReactNode
  /** Show the highest sample of each point: a pale band and a figure in the hint. */
  peaks?: boolean
  /** Values are sums over the step before their time (sumPoints): the hint names the stretch. */
  sums?: boolean
  /** Series drawn as layers on top of each other (parts of a whole). */
  stacked?: boolean
  /** Colours in place of the series palette. */
  colors?: string[]
  /** What each series is, for the legend's title. */
  hints?: (string | undefined)[]
  /** Clicking the chart opens its details. */
  onOpen?: () => void
  /** A click anywhere opens it: there is no button for that. */
  whole?: boolean
  /** The figures of this moment, one per series, where they are fresher than the last point. Their digits roll. */
  now?: number[]
}

const More = ({ title, onOpen }: { title: string; onOpen: () => void }) => (
  <button type="button" className="btn btn-ghost btn-sm btn-icon chart-more" title="Подробнее" aria-label={`${title}: подробнее`} onClick={onOpen}>
    <IconArrowsMaximize size={15} />
  </button>
)

/**
 * Lines over time: one measure, one axis. The pointer shows the values of a
 * moment on every chart of the group; dragging picks a stretch to look at.
 */
export function LineChart({
  title,
  value,
  times: rawTimes,
  series: raw,
  from,
  to,
  step,
  format,
  axisFormat = format,
  max,
  integer,
  bytes,
  height = 172,
  sub,
  peaks = true,
  sums,
  stacked,
  colors = SERIES_COLORS,
  hints,
  onOpen,
  whole,
  now,
}: Props) {
  const uid = cleanId(useId())
  const group = useContext(GroupCtx)
  // The moment under the pointer.
  const [at, setAt] = useState<number | null>(null)
  const clock = group?.clock
  const covered = group?.covered
  const { box, width, seen } = useWidth()
  // The groups that slide while the clock runs; the clips around them stand still.
  const moving = useRef<(SVGGElement | null)[]>([])
  const tip = useRef<HTMLDivElement>(null)
  const [drag, setDrag] = useState<{ a: number; b: number } | null>(null)
  const press = useRef<{ x: number; id: number } | null>(null)

  const plotW = width - PAD.left - PAD.right
  const plotH = height - PAD.top - PAD.bottom
  const base = PAD.top + plotH
  const span = Math.max(1, to - from)

  const pts = useMemo(() => merge(rawTimes, raw, step, span, plotW), [rawTimes, raw, step, span, plotW])
  const times = pts.times

  // Stacked: each series stands on the ones before it.
  const tops = useMemo(() => {
    if (!stacked) return pts.avg
    let under: (number | null)[] = times.map(() => 0)
    return pts.avg.map((vs) => (under = vs.map((v, i) => (v === null || v === undefined || under[i] === null ? null : v + (under[i] as number)))))
  }, [pts, stacked, times])
  const band = peaks && pts.merged && !stacked && raw.length <= 2

  const { top, ticks } = useMemo(() => {
    let hi = max ?? 0
    if (max === undefined) {
      for (const vs of band ? pts.peak : tops)
        vs.forEach((v, i) => {
          if (v !== null && v !== undefined && v > hi && times[i] >= from - pts.span && times[i] <= to + pts.span) hi = v
        })
      hi = hi > 0 ? hi * 1.08 : 1
    }
    const unit = bytes ? Math.pow(1024, Math.max(0, Math.floor(Math.log(hi / 4) / Math.log(1024)))) : 1
    const nice = niceStep(hi / unit, 4) * unit
    const st = integer ? Math.max(1, nice) : bytes && unit === 1 ? Math.ceil(nice) : nice
    const t = max ?? Math.ceil(hi / st) * st
    const out: number[] = []
    for (let v = 0; v <= t + st / 1000; v += st) out.push(v)
    return { top: t, ticks: out }
  }, [tops, pts, band, times, from, to, max, integer, bytes])

  const x = (t: number) => PAD.left + ((t - from) / span) * plotW
  const y = (v: number) => base - (Math.min(v, top) / top) * plotH

  // Everything that does not follow the pointer.
  const drawn = useMemo(() => {
    // Lines break at pauses longer than two and a half steps.
    const pause = Math.max(pts.span, step * S) * 2.5
    const shapes = tops.map((vs, n) => {
      const lines: string[] = []
      const areas: string[] = []
      const bands: string[] = []
      const dots: Pt[] = []
      let hi: Pt[] = []
      let lo: Pt[] = []
      let pk: Pt[] = []
      const flush = () => {
        if (hi.length === 1) dots.push(hi[0])
        if (hi.length > 1) {
          lines.push('M' + curve(hi))
          areas.push(between(hi, lo))
          if (band) bands.push(between(pk, hi))
        }
        hi = []
        lo = []
        pk = []
      }
      times.forEach((t, i) => {
        const v = vs[i]
        if (v === null || v === undefined || (i > 0 && t - times[i - 1] > pause)) flush()
        if (v === null || v === undefined) return
        hi.push([x(t), y(v)])
        lo.push([x(t), stacked && n > 0 ? y(tops[n - 1][i] ?? 0) : base])
        if (band) pk.push([x(t), y(pts.peak[n][i] ?? v)])
      })
      flush()
      return { line: lines.join(''), area: areas.join(''), band: bands.join(''), dots }
    })
    return (
      <>
        {shapes.map((s, i) => (
          <path key={`b${i}`} d={s.band} fill={colors[i]} opacity={0.13} />
        ))}
        {shapes.map((s, i) => (stacked || raw.length <= 2 ? <path key={`a${i}`} d={s.area} fill={`url(#${uid}g${i})`} /> : null))}
        {shapes.map((s, i) => (
          <path key={`l${i}`} d={s.line} fill="none" stroke={colors[i]} strokeWidth={stacked ? 1.5 : 2} strokeLinejoin="round" strokeLinecap="round" />
        ))}
        {shapes.map((s, i) => s.dots.map(([px, py], k) => <circle key={`d${i}-${k}`} cx={px} cy={py} r={1.8} fill={colors[i]} />))}
      </>
    )
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pts, tops, band, from, to, top, width, height, step, stacked, uid, colors, raw.length])

  const tail = clock ? 4 * S : 0 // the edge runs ahead until the next render
  const xTicks = useMemo(() => timeTicks(from, to + tail, plotW + (tail / span) * plotW), [from, to, tail, plotW, span])

  // A chart that stands still often begins and ends at midnight, right on a
  // label: it turns inside. On a sliding one labels just pass under the edge.
  const side = (px: number) => (clock && !clock.still ? 'middle' : px < PAD.left + 14 ? 'start' : px > PAD.left + plotW - 14 ? 'end' : 'middle')

  // Live: the plot slides left between renders.
  const shift = useRef(0)
  useLayoutEffect(() => {
    const move = (right: number) => {
      shift.current = clock && !clock.still ? ((right - to) / span) * plotW : 0
      // as a style: the picture of the line slides, nothing is laid out or drawn again
      for (const g of moving.current) if (g) g.style.transform = shift.current ? `translateX(${(-shift.current).toFixed(2)}px)` : ''
      if (tip.current) tip.current.style.transform = shift.current ? `translateX(${(-shift.current).toFixed(1)}px)` : ''
    }
    if (!clock) {
      move(to)
      return
    }
    move(clock.right())
    if (covered) return
    return clock.onFrame((right) => seen.current && move(right))
  }, [clock, covered, to, span, plotW, at === null])

  const slides = clock && !clock.still && !covered ? 'chart-slides' : undefined
  const timeAt = (px: number) => from + ((px + shift.current - PAD.left) / plotW) * span
  const local = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    return e.clientX - r.left + PAD.left
  }
  const zoom = clock ? undefined : group?.onZoom
  const point = (px: number) => {
    const i = nearest(times, timeAt(px))
    setAt(i === null ? null : times[i])
  }

  const onDown = (e: PointerEvent<SVGRectElement>) => {
    if (e.button !== 0) return
    press.current = { x: local(e), id: e.pointerId }
  }
  const onMove = (e: PointerEvent<SVGRectElement>) => {
    const px = local(e)
    point(px)
    const p = press.current
    if (!p || !zoom) return
    if (!drag && Math.abs(px - p.x) < 6) return
    if (!drag) e.currentTarget.setPointerCapture(p.id)
    const lim = (v: number) => Math.min(PAD.left + plotW, Math.max(PAD.left, v))
    setDrag({ a: lim(p.x), b: lim(px) })
  }
  const onUp = () => {
    const p = press.current
    press.current = null
    if (drag) {
      setDrag(null)
      const a = timeAt(Math.min(drag.a, drag.b))
      const b = timeAt(Math.max(drag.a, drag.b))
      // Less than half a minute has nothing to show: widen it around the middle.
      const min = 30 * S
      const mid = (a + b) / 2
      if (zoom) zoom(b - a < min ? mid - min / 2 : a, b - a < min ? mid + min / 2 : b)
      return
    }
    if (p && !whole) onOpen?.()
  }
  const onCancel = () => {
    press.current = null
    setDrag(null)
  }
  // A drag may end outside of the plot.
  useEffect(() => {
    if (!drag) return
    const esc = (e: globalThis.KeyboardEvent) => e.key === 'Escape' && onCancel()
    window.addEventListener('keydown', esc)
    return () => window.removeEventListener('keydown', esc)
  }, [drag])

  const hover = useMemo(() => {
    if (at === null || times.length === 0) return null
    const i = nearest(times, at)
    return i !== null && Math.abs(times[i] - at) <= Math.max(pts.span, step * S) * 1.5 ? i : null
  }, [at, times, pts.span, step])

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (times.length === 0) return
    const n = times.length
    if (e.key === 'ArrowLeft') setAt(times[Math.max(0, (hover ?? n) - 1)])
    else if (e.key === 'ArrowRight') setAt(times[Math.min(n - 1, (hover ?? n - 2) + 1)])
    else if (e.key === 'Escape' && at !== null) setAt(null)
    else if (e.key === 'Enter' && onOpen) onOpen()
    else return
    e.preventDefault()
  }

  const last = (n: number) => {
    if (now) return now[n]
    const vs = raw[n].values
    for (let i = vs.length - 1; i >= 0; i--) if (vs[i] !== null && vs[i] !== undefined) return vs[i] as number
    return null
  }
  const label = `${title}: ${raw.map((s, n) => `${s.name} ${last(n) === null ? 'нет данных' : format(last(n)!)}`).join(', ')}`
  const hx = hover !== null ? x(times[hover]) : 0
  // The note keeps one width while the pointer moves: room for the longest
  // figures of the period is there from the start.
  const room = useMemo(() => {
    const longest = (vs: (number | null)[]) => vs.reduce<string>((a, v) => (v === null || v === undefined ? a : ((t) => (t.length > a.length ? t : a))(format(v))), '—')
    return raw.map((s, i) => ({ name: s.name, value: longest(pts.avg[i]), peak: peaks && pts.merged && !stacked ? longest(pts.peak[i]) : '' }))
  }, [raw, pts, peaks, stacked, format])
  const tipLeft = hx - shift.current > width / 2
  // The hint only grows while the pointer is here: figures differ by a pixel
  // or two, and its edge would tremble.
  const wide = useRef(0)
  useLayoutEffect(() => {
    const el = tip.current
    if (!el) {
      wide.current = 0
      return
    }
    wide.current = Math.max(wide.current, Math.ceil(el.getBoundingClientRect().width))
    el.style.minWidth = `${wide.current}px`
  })

  return (
    <section className={onOpen ? 'chart chart-open' : 'chart'} onClick={whole ? onOpen : undefined}>
      <div className="chart-head">
        <div className="chart-title">
          <h3>{title}</h3>
          {sub && <p className="truncate">{sub}</p>}
        </div>
        {raw.length === 1 && value !== undefined && <span className="chart-value">{value}</span>}
        {raw.length > 1 && (
          <div className="chart-legend">
            {raw.map((s, i) => (
              <span key={s.name} title={hints?.[i] || s.name}>
                <i style={{ background: colors[i] }} aria-hidden />
                <em>{s.name}</em>
                <b>{last(i) === null ? '—' : now ? <Roll text={format(last(i)!)} /> : format(last(i)!)}</b>
              </span>
            ))}
          </div>
        )}
        {onOpen && !whole && <More title={title} onOpen={onOpen} />}
      </div>
      <div
        ref={box}
        className="chart-box"
        tabIndex={0}
        role="img"
        aria-label={onOpen ? `${label}. Enter — подробнее` : label}
        onKeyDown={onKey}
        onBlur={() => setAt(null)}
      >
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`}>
          <defs>
            {raw.map((_, i) => (
              <linearGradient key={i} id={`${uid}g${i}`} x1="0" x2="0" y1={PAD.top} y2={base} gradientUnits="userSpaceOnUse">
                <stop offset="0" stopColor={colors[i]} stopOpacity={stacked ? 0.6 : 0.34} />
                <stop offset="1" stopColor={colors[i]} stopOpacity={stacked ? 0.28 : 0.02} />
              </linearGradient>
            ))}
          </defs>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className={t === 0 ? 'chart-grid chart-grid-base' : 'chart-grid'} />
              <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end" className="chart-axis">
                {axisFormat(t)}
              </text>
            </g>
          ))}
          {/* an inner svg cuts what slides past its edge, and costs less than a clip path */}
          <svg x={PAD.left - 14} y={base} width={plotW + 24} height={PAD.bottom} viewBox={`${PAD.left - 14} ${base} ${plotW + 24} ${PAD.bottom}`}>
            <g ref={(el) => void (moving.current[0] = el)} className={slides}>
              {xTicks.map(({ t, text }) => (
                <text key={t} x={x(t)} y={height - 7} textAnchor={side(x(t))} className="chart-axis">
                  {text}
                </text>
              ))}
            </g>
          </svg>
          <svg x={PAD.left} y={PAD.top - 4} width={plotW} height={plotH + 5} viewBox={`${PAD.left} ${PAD.top - 4} ${plotW} ${plotH + 5}`}>
            <g ref={(el) => void (moving.current[1] = el)} className={slides}>
              {group?.marks
                ?.filter((m) => m.to > from && m.from < to)
                .map((m) => (
                  <rect key={m.from} x={x(m.from)} y={PAD.top} width={Math.max(2, x(m.to) - x(m.from))} height={plotH} className="chart-mark" />
                ))}
              {drawn}
            </g>
          </svg>
          <g ref={(el) => void (moving.current[2] = el)}>
            {hover !== null && (
              <>
                <line x1={hx} x2={hx} y1={PAD.top} y2={base} className="chart-cross" />
                {tops.map((vs, i) =>
                  vs[hover] === null || vs[hover] === undefined ? null : (
                    <circle key={i} cx={hx} cy={y(vs[hover]!)} r={4.5} fill={colors[i]} className="chart-dot" />
                  ),
                )}
              </>
            )}
          </g>
          {drag && (
            <rect x={Math.min(drag.a, drag.b)} y={PAD.top} width={Math.abs(drag.b - drag.a)} height={plotH} className="chart-pick" />
          )}
          <rect
            x={PAD.left}
            y={PAD.top}
            width={plotW}
            height={plotH}
            className={zoom ? 'chart-hit chart-hit-zoom' : onOpen ? 'chart-hit chart-hit-open' : 'chart-hit'}
            onPointerDown={onDown}
            onPointerMove={onMove}
            onPointerUp={onUp}
            onPointerCancel={onCancel}
            onPointerLeave={() => {
              if (!drag) {
                press.current = null
                setAt(null)
              }
            }}
          />
        </svg>
        {drag ? (
          <div className="chart-tip chart-tip-pick" style={{ left: Math.min(width - 170, Math.max(0, (drag.a + drag.b) / 2 - 85)) }}>
            <b>{fmtSpan(((Math.abs(drag.b - drag.a) || 1) / plotW) * span)}</b>
            <span>{fmtStretch(timeAt(Math.min(drag.a, drag.b)), timeAt(Math.max(drag.a, drag.b)))}</span>
          </div>
        ) : (
          hover !== null && (
            <div ref={tip} className="chart-tip" style={tipLeft ? { right: width - hx + 12 } : { left: hx + 12 }}>
              <div className="chart-tip-time">{sums && pts.span === step * S ? fmtStretch(times[hover] - pts.span, times[hover]) : (to - from < SECONDS ? fullFmt : minuteFmt).format(times[hover])}</div>
              {(stacked ? raw.map((_, i) => raw.length - 1 - i) : raw.map((_, i) => i)).map((i) => {
                const v = pts.avg[i][hover]
                const pk = pts.peak[i][hover]
                return (
                  <div key={raw[i].name} className="chart-tip-row">
                    <i style={{ background: colors[i] }} aria-hidden />
                    <b>{v === null || v === undefined ? '—' : format(v)}</b>
                    {raw.length > 1 && <span>{raw[i].name}</span>}
                    {peaks && pts.merged && !stacked && <em>пик {pk === null || pk === undefined ? '—' : format(pk)}</em>}
                  </div>
                )
              })}
              {room.map((r) => (
                <div key={r.name} className="chart-tip-row chart-tip-room" aria-hidden>
                  <i />
                  <b>{r.value}</b>
                  {raw.length > 1 && <span>{r.name}</span>}
                  {r.peak && <em>пик {r.peak}</em>}
                </div>
              ))}
              {pts.merged && pts.span >= M && <div className="chart-tip-note">среднее за {fmtSpan(pts.span)}</div>}
            </div>
          )
        )}
      </div>
    </section>
  )
}

// ---- bars -------------------------------------------------------------------------

interface BarProps {
  title: string
  value?: ReactNode
  /** Bar start times in ms, ascending, one per stretch of `step` seconds. */
  times: number[]
  values: number[]
  step: number
  format: (v: number) => string
  color?: string
  height?: number
}

/** Counts per stretch of time: thin bars on one axis, a tooltip on hover. */
export function BarChart({ title, value, times, values, step, format, color = SERIES_COLORS[0], height = 160 }: BarProps) {
  const uid = cleanId(useId())
  const { box, width } = useWidth()
  const [hover, setHover] = useState<number | null>(null)
  const plotW = width - PAD.left - PAD.right
  const plotH = height - PAD.top - PAD.bottom
  const base = PAD.top + plotH
  const hi = Math.max(1, ...values)
  const st = Math.max(1, niceStep(hi, 4))
  const top = Math.ceil(hi / st) * st
  const ticks: number[] = []
  for (let v = 0; v <= top; v += st) ticks.push(v)
  const n = Math.max(1, times.length)
  const slot = plotW / n
  const barW = Math.max(1, Math.min(28, slot - 2))
  const y = (v: number) => base - (v / top) * plotH
  const from = times[0] ?? 0
  const to = (times[times.length - 1] ?? 0) + step * 1000
  const xTicks = times.length ? timeTicks(from, to, plotW) : []
  const x = (t: number) => PAD.left + ((t - from) / Math.max(1, to - from)) * plotW
  const total = values.reduce((a, b) => a + b, 0)
  const hx = hover !== null ? PAD.left + hover * slot + slot / 2 : 0

  return (
    <section className="chart">
      <div className="chart-head">
        <h3>{title}</h3>
        {value !== undefined && <span className="chart-value">{value}</span>}
      </div>
      <div
        ref={box}
        className="chart-box"
        tabIndex={0}
        role="img"
        aria-label={`${title}: всего ${format(total)}`}
        onKeyDown={(e) => {
          if (e.key === 'ArrowLeft') setHover((h) => Math.max(0, (h ?? n) - 1))
          else if (e.key === 'ArrowRight') setHover((h) => Math.min(n - 1, (h ?? -1) + 1))
          else if (e.key === 'Escape') setHover(null)
          else return
          e.preventDefault()
        }}
        onBlur={() => setHover(null)}
      >
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`}>
          <defs>
            <linearGradient id={`${uid}g`} x1="0" x2="0" y1={PAD.top} y2={base} gradientUnits="userSpaceOnUse">
              <stop offset="0" stopColor={color} />
              <stop offset="1" stopColor={color} stopOpacity={0.55} />
            </linearGradient>
          </defs>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className={t === 0 ? 'chart-grid chart-grid-base' : 'chart-grid'} />
              <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end" className="chart-axis">
                {format(t)}
              </text>
            </g>
          ))}
          {xTicks.map(({ t, text }) => (
            <text key={t} x={x(t)} y={height - 7} textAnchor="middle" className="chart-axis">
              {text}
            </text>
          ))}
          {values.map((v, i) => {
            if (!v) return null
            const h = Math.max(2, (v / top) * plotH)
            const bx = PAD.left + i * slot + (slot - barW) / 2
            const by = base - h
            const r = Math.min(4, barW / 2, h)
            return (
              <path
                key={i}
                d={`M${bx},${by + h}V${by + r}Q${bx},${by} ${bx + r},${by}H${bx + barW - r}Q${bx + barW},${by} ${bx + barW},${by + r}V${by + h}Z`}
                fill={`url(#${uid}g)`}
                opacity={hover === null || hover === i ? 1 : 0.45}
              />
            )
          })}
          <rect
            x={PAD.left}
            y={PAD.top}
            width={plotW}
            height={plotH}
            className="chart-hit"
            onPointerMove={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              setHover(Math.min(n - 1, Math.max(0, Math.floor((e.clientX - r.left) / slot))))
            }}
            onPointerLeave={() => setHover(null)}
          />
        </svg>
        {hover !== null && times[hover] !== undefined && (
          <div className="chart-tip" style={hx > width / 2 ? { right: width - hx + 12 } : { left: hx + 12 }}>
            <div className="chart-tip-time">{fmtStretch(times[hover], times[hover] + step * 1000)}</div>
            <div className="chart-tip-row">
              <i style={{ background: color }} aria-hidden />
              <b>{format(values[hover])}</b>
            </div>
          </div>
        )}
      </div>
    </section>
  )
}

interface SpentProps {
  title: string
  value?: ReactNode
  sub?: ReactNode
  /** What the total is made of, from the bottom up. */
  names: string[]
  /** Bytes of every hour, day or month of the period. */
  parts: Part[]
  colors?: string[]
  height?: number
  /** A click looks closer at the hour or day under the pointer. */
  onPick?: (p: Part) => void
  /** Opens it large. */
  onOpen?: () => void
  /** A click anywhere opens it: there is no button for that. */
  whole?: boolean
}

/**
 * How much went through since the start of the period, its parts one on
 * another. A total never falls; what each hour or day added is in the hint.
 */
export function SpentChart({ title, value, sub, names, parts, colors = SERIES_COLORS, height = 172, onPick, onOpen, whole }: SpentProps) {
  const uid = cleanId(useId())
  const { box, width } = useWidth()
  const [hover, setHover] = useState<number | null>(null)
  const plotW = width - PAD.left - PAD.right
  const plotH = height - PAD.top - PAD.bottom
  const base = PAD.top + plotH
  const n = parts.length
  const from = n ? parts[0].from : 0
  const to = n ? parts[n - 1].to : 1
  // sums[k][i]: what series k had gathered by the end of part i.
  const sums = useMemo(
    () =>
      names.map((_, k) => {
        let sum = 0
        return parts.map((p) => (sum += p.values[k] || 0))
      }),
    [names.length, parts],
  )
  const upTo = (k: number, i: number) => sums.slice(0, k + 1).reduce((v, s) => v + s[i], 0)
  const all = names.length - 1
  const total = n ? upTo(all, n - 1) : 0
  // Round numbers of one unit: 5 ТБ, 10 ТБ, 15 ТБ.
  const pow = Math.min(5, Math.floor(Math.log(Math.max(1, total)) / Math.log(1024)))
  const unit = Math.pow(1024, pow)
  const st = niceStep(Math.max(1, total) / unit, 4) * unit
  const axis = (v: number) => (v ? `${fmtNum2(v / unit)}${['', 'K', 'M', 'G', 'T', 'P'][pow]}` : '0')
  const top = Math.ceil(Math.max(1, total) / st) * st
  const ticks: number[] = []
  for (let v = 0; v <= top + st / 1000; v += st) ticks.push(v)
  const x = (t: number) => PAD.left + ((t - from) / Math.max(1, to - from)) * plotW
  const y = (v: number) => base - (v / top) * plotH
  const edge = (k: number): Pt[] => [[x(from), base], ...parts.map((p, i): Pt => [x(p.to), k < 0 ? base : y(upTo(k, i))])]
  const at = hover !== null && hover < n ? hover : null
  const hx = at !== null ? x(parts[at].to) : 0
  // Beside the line: to the left in the right half, if it fits there. Never past the window's edge.
  const tip = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = tip.current
    if (!el || !box.current) return
    const w = el.offsetWidth
    const before = hx - 12 - w
    const last = document.documentElement.clientWidth - 20 - w - box.current.getBoundingClientRect().left
    el.style.left = `${hx > width / 2 && before >= 0 ? before : Math.max(0, Math.min(last, hx + 12))}px`
  })

  return (
    <section className={onOpen ? 'chart chart-open' : 'chart'} onClick={whole ? onOpen : undefined}>
      <div className="chart-head">
        <div className="chart-title">
          <h3>{title}</h3>
          {sub && <p className="truncate">{sub}</p>}
        </div>
        {value !== undefined && <span className="chart-value">{value}</span>}
        {onOpen && !whole && <More title={title} onOpen={onOpen} />}
      </div>
      <div
        ref={box}
        className="chart-box"
        tabIndex={0}
        role="img"
        aria-label={`${title}: всего ${fmtBytes(total)}`}
        onKeyDown={(e) => {
          if (e.key === 'ArrowLeft') setHover((h) => Math.max(0, (h ?? n) - 1))
          else if (e.key === 'ArrowRight') setHover((h) => Math.min(n - 1, (h ?? -1) + 1))
          else if (e.key === 'Enter' && at !== null && onPick) onPick(parts[at])
          else if (e.key === 'Enter' && onOpen) onOpen()
          else if (e.key === 'Escape' && hover !== null) setHover(null)
          else return
          e.preventDefault()
          e.stopPropagation()
        }}
        onBlur={() => setHover(null)}
      >
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`}>
          <defs>
            {names.map((_, k) => (
              <linearGradient key={k} id={`${uid}s${k}`} x1="0" x2="0" y1={PAD.top} y2={base} gradientUnits="userSpaceOnUse">
                <stop offset="0" stopColor={colors[k]} stopOpacity={0.6} />
                <stop offset="1" stopColor={colors[k]} stopOpacity={0.28} />
              </linearGradient>
            ))}
          </defs>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className={t === 0 ? 'chart-grid chart-grid-base' : 'chart-grid'} />
              <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end" className="chart-axis">
                {axis(t)}
              </text>
            </g>
          ))}
          {n > 0 &&
            timeTicks(from, to, plotW).map(({ t, text }) => (
              <text key={t} x={x(t)} y={height - 7} textAnchor={x(t) < PAD.left + 14 ? 'start' : x(t) > PAD.left + plotW - 14 ? 'end' : 'middle'} className="chart-axis">
                {text}
              </text>
            ))}
          {total > 0 && names.map((_, k) => <path key={`a${k}`} d={between(edge(k), edge(k - 1))} fill={`url(#${uid}s${k})`} />)}
          {total > 0 && names.map((_, k) => <path key={`l${k}`} d={`M${curve(edge(k))}`} fill="none" stroke={colors[k]} strokeWidth={2} strokeLinejoin="round" />)}
          {at !== null && (
            <>
              <rect x={x(parts[at].from)} y={PAD.top} width={Math.max(1, hx - x(parts[at].from))} height={plotH} className="chart-part" />
              <line x1={hx} x2={hx} y1={PAD.top} y2={base} className="chart-cross" />
              {total > 0 && names.map((_, k) => <circle key={k} cx={hx} cy={y(upTo(k, at))} r={4.5} fill={colors[k]} className="chart-dot" />)}
            </>
          )}
          <rect
            x={PAD.left}
            y={PAD.top}
            width={plotW}
            height={plotH + PAD.bottom}
            className={onPick || onOpen ? 'chart-hit chart-hit-open' : 'chart-hit'}
            onPointerMove={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              const t = from + ((e.clientX - r.left) / Math.max(1, r.width)) * (to - from)
              const i = parts.findIndex((p) => t < p.to)
              setHover(i < 0 ? n - 1 : i)
            }}
            onPointerLeave={() => setHover(null)}
            onClick={() => (onPick ? at !== null && onPick(parts[at]) : !whole && onOpen?.())}
          />
        </svg>
        {at !== null && (
          <div ref={tip} className="chart-tip">
            <div className="chart-tip-time">{parts[at].title}</div>
            <div className="chart-sums">
              <span />
              <span>добавилось</span>
              <span>накопилось</span>
              {names
                .map((_, k) => all - k)
                .map((k) => (
                  <Fragment key={k}>
                    <span>
                      <i style={{ background: colors[k] }} aria-hidden />
                      {names[k]}
                    </span>
                    <b>{fmtBytes(parts[at].values[k] || 0)}</b>
                    <b>{fmtBytes(sums[k][at])}</b>
                  </Fragment>
                ))}
              {names.length > 1 && (
                <>
                  <span>Всего</span>
                  <b>{fmtBytes(parts[at].values.reduce((v, w) => v + w, 0))}</b>
                  <b>{fmtBytes(upTo(all, at))}</b>
                </>
              )}
            </div>
          </div>
        )}
      </div>
    </section>
  )
}

// ---- small ones -------------------------------------------------------------------

/** The last hour in a line of text's height: a shape, not figures. */
export function Sparkline({ values, max, least = 1, color = SERIES_COLORS[0], label }: { values: number[]; max?: number; /** The top without max is never below this: noise near zero stays flat. */ least?: number; color?: string; label: string }) {
  const uid = cleanId(useId())
  const w = 100
  const h = 28
  const top = max ?? Math.max(least, ...values)
  // A point a minute is more than the width holds: three make one.
  const p: Pt[] = []
  const k = values.length > 40 ? 3 : 1
  for (let i = 0; i < values.length; i += k) {
    const part = values.slice(i, i + k)
    const v = part.reduce((a, b) => a + b, 0) / part.length
    p.push([(Math.min(i + (k - 1) / 2, values.length - 1) / Math.max(1, values.length - 1)) * w, h - 1.5 - (Math.min(v, top) / top) * (h - 4)])
  }
  if (p.length < 2) return null
  const line = curve(p)
  return (
    <svg className="spark" viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" role="img" aria-label={label}>
      <defs>
        <linearGradient id={uid} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor={color} stopOpacity={0.35} />
          <stop offset="1" stopColor={color} stopOpacity={0} />
        </linearGradient>
      </defs>
      <path d={`M${line}L${p[p.length - 1][0].toFixed(1)},${h}L${p[0][0].toFixed(1)},${h}Z`} fill={`url(#${uid})`} />
      <path d={`M${line}`} fill="none" stroke={color} strokeWidth={1.5} vectorEffect="non-scaling-stroke" strokeLinejoin="round" />
    </svg>
  )
}

/** The colour of a share that is fine, getting high, or too high. */
export const levelOf = (pct: number, warn = 70, bad = 90) => (pct >= bad ? 'bad' : pct >= warn ? 'warn' : 'ok')
