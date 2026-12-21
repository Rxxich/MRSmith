import { type KeyboardEvent, type PointerEvent, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { IconArrowsMaximize } from '@tabler/icons-react'

/** Series colours in fixed order (checked for colour-blind separation on the panel surface). */
export const SERIES_COLORS = ['var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)', 'var(--series-5)', 'var(--series-6)']

export interface Series {
  name: string
  values: (number | null)[]
}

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
  height?: number
  /** A line under the title: what the chart counts. */
  sub?: ReactNode
  /** Series drawn as layers on top of each other (parts of a whole). */
  stacked?: boolean
  /** Colours in place of the series palette. */
  colors?: string[]
  /** Clicking the chart opens its details. */
  onOpen?: () => void
}

const PAD = { left: 46, right: 10, top: 10, bottom: 22 }

/** A round step for about `count` ticks up to max. */
function niceStep(max: number, count: number) {
  const raw = max / count
  const pow = Math.pow(10, Math.floor(Math.log10(raw)))
  const n = raw / pow
  return (n <= 1 ? 1 : n <= 2 ? 2 : n <= 2.5 ? 2.5 : n <= 5 ? 5 : 10) * pow
}

const timeFmt = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit' })
const dateFmt = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short' })

/** Ticks along time: every 15 min for an hour or two, 6 h for a day, days for a week, weeks for a month. */
function timeTicks(from: number, to: number) {
  const span = to - from
  const every = span <= 2 * 3600e3 ? 15 * 60e3 : span <= 30 * 3600e3 ? 6 * 3600e3 : span <= 8 * 86400e3 ? 86400e3 : 7 * 86400e3
  // Days start at local midnight, not at UTC.
  const off = every >= 86400e3 ? new Date(from).getTimezoneOffset() * 60e3 : 0
  const out: number[] = []
  for (let t = Math.ceil((from - off) / every) * every + off; t <= to; t += every) out.push(t)
  return { ticks: out, fmt: (t: number) => (every >= 86400e3 ? dateFmt.format(t) : timeFmt.format(t)) }
}

/** A small line chart with a crosshair: one measure, one axis. */
export function LineChart({
  title,
  value,
  times,
  series: raw,
  from,
  to,
  step,
  format,
  axisFormat = format,
  max,
  integer,
  height = 150,
  sub,
  stacked,
  colors = SERIES_COLORS,
  onOpen,
}: Props) {
  // Stacked: each series is drawn on top of the ones before it.
  const series = useMemo(() => {
    if (!stacked) return raw
    const acc: (number | null)[] = raw[0]?.values.map(() => 0) ?? []
    return raw.map((s) => ({
      name: s.name,
      values: s.values.map((v, i) => {
        if (v === null || v === undefined || acc[i] === null) return (acc[i] = null)
        return (acc[i] = (acc[i] as number) + v)
      }),
    }))
  }, [raw, stacked])
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(480)
  const [hover, setHover] = useState<number | null>(null)

  useEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(200, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const plotW = width - PAD.left - PAD.right
  const plotH = height - PAD.top - PAD.bottom

  const { top, ticks } = useMemo(() => {
    let hi = max ?? 0
    if (max === undefined) {
      for (const s of series) for (const v of s.values) if (v !== null && v > hi) hi = v
      hi = hi > 0 ? hi * 1.1 : 1
    }
    const st = integer ? Math.max(1, niceStep(hi, 3)) : niceStep(hi, 3)
    const t = max ?? Math.ceil(hi / st) * st
    const out: number[] = []
    for (let v = 0; v <= t + st / 1000; v += st) out.push(v)
    return { top: t, ticks: out }
  }, [series, max, integer])

  const x = (t: number) => PAD.left + ((t - from) / Math.max(1, to - from)) * plotW
  const y = (v: number) => PAD.top + plotH - (Math.min(v, top) / top) * plotH

  // Paths broken at pauses longer than 2.5 steps.
  const paths = useMemo(
    () =>
      series.map((s) => {
        let line = ''
        let area = ''
        let seg: [number, number][] = []
        const flush = () => {
          if (seg.length === 0) return
          line += seg.map(([px, py], i) => `${i ? 'L' : 'M'}${px.toFixed(1)},${py.toFixed(1)}`).join('')
          const base = (PAD.top + plotH).toFixed(1)
          area +=
            `M${seg[0][0].toFixed(1)},${base}` +
            seg.map(([px, py]) => `L${px.toFixed(1)},${py.toFixed(1)}`).join('') +
            `L${seg[seg.length - 1][0].toFixed(1)},${base}Z`
          seg = []
        }
        times.forEach((t, i) => {
          const v = s.values[i]
          if (v === null || v === undefined || (i > 0 && t - times[i - 1] > step * 2500)) flush()
          if (v !== null && v !== undefined) seg.push([x(t), y(v)])
        })
        flush()
        return { line, area }
      }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [series, times, from, to, top, width, height, step],
  )

  const { ticks: xTicks, fmt: xFmt } = useMemo(() => timeTicks(from, to), [from, to])

  const nearest = (px: number) => {
    if (times.length === 0) return null
    const t = from + ((px - PAD.left) / plotW) * (to - from)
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

  const onMove = (e: PointerEvent<SVGRectElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    setHover(nearest(e.clientX - r.left + PAD.left))
  }

  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (times.length === 0) return
    if (e.key === 'ArrowLeft') setHover((h) => Math.max(0, (h ?? times.length) - 1))
    else if (e.key === 'ArrowRight') setHover((h) => Math.min(times.length - 1, (h ?? times.length - 2) + 1))
    else if (e.key === 'Escape') setHover(null)
    else if (e.key === 'Enter' && onOpen) onOpen()
    else return
    e.preventDefault()
  }

  const last = (s: Series) => {
    for (let i = s.values.length - 1; i >= 0; i--) if (s.values[i] !== null) return s.values[i] as number
    return null
  }
  const label = `${title}: ${raw.map((s) => `${s.name} ${last(s) === null ? 'нет данных' : format(last(s)!)}`).join(', ')}`
  const hx = hover !== null ? x(times[hover]) : 0
  const tipLeft = hover !== null && hx > width / 2

  return (
    <section className={onOpen ? 'chart chart-open' : 'chart'}>
      <div className="chart-head">
        <div className="chart-title">
          <h3>{title}</h3>
          {sub && <p>{sub}</p>}
        </div>
        {value !== undefined && <span className="chart-value">{value}</span>}
        {onOpen && (
          <button type="button" className="btn btn-ghost btn-sm btn-icon chart-more" title="Подробнее" aria-label={`${title}: подробнее`} onClick={onOpen}>
            <IconArrowsMaximize size={15} />
          </button>
        )}
      </div>
      {raw.length > 1 && (
        <div className="chart-legend">
          {raw.map((s, i) => (
            <span key={s.name}>
              <i style={{ background: colors[i] }} aria-hidden />
              {s.name}
            </span>
          ))}
        </div>
      )}
      <div
        ref={box}
        className="chart-box"
        tabIndex={0}
        role="img"
        aria-label={onOpen ? `${label}. Enter — подробнее` : label}
        onKeyDown={onKey}
        onBlur={() => setHover(null)}
      >
        <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`}>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className="chart-grid" />
              <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end" className="chart-axis">
                {axisFormat(t)}
              </text>
            </g>
          ))}
          {xTicks.map((t) => (
            <text key={t} x={x(t)} y={height - 6} textAnchor="middle" className="chart-axis">
              {xFmt(t)}
            </text>
          ))}
          {series.length === 1 && <path d={paths[0].area} fill={colors[0]} opacity={0.1} />}
          {stacked &&
            paths
              .map((p, i) => <path key={`a${i}`} d={p.area} fill={colors[i]} opacity={0.3} />)
              .reverse()}
          {paths.map((p, i) => (
            <path
              key={i}
              d={p.line}
              fill="none"
              stroke={colors[i]}
              strokeWidth={stacked ? 1.5 : 2}
              strokeLinejoin="round"
              strokeLinecap="round"
            />
          ))}
          {hover !== null && (
            <g>
              <line x1={hx} x2={hx} y1={PAD.top} y2={PAD.top + plotH} className="chart-cross" />
              {series.map((s, i) =>
                s.values[hover] === null || s.values[hover] === undefined ? null : (
                  <circle key={i} cx={hx} cy={y(s.values[hover]!)} r={4} fill={colors[i]} className="chart-dot" />
                ),
              )}
            </g>
          )}
          <rect
            x={PAD.left}
            y={PAD.top}
            width={plotW}
            height={plotH}
            fill="transparent"
            style={onOpen ? { cursor: 'pointer' } : undefined}
            onPointerMove={onMove}
            onPointerLeave={() => setHover(null)}
            onClick={onOpen}
          />
        </svg>
        {hover !== null && (
          <div className="chart-tip" style={tipLeft ? { right: width - hx + 12 } : { left: hx + 12 }}>
            <div className="chart-tip-time">{new Date(times[hover]).toLocaleString('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', second: '2-digit' })}</div>
            {(stacked ? [...raw].reverse() : raw).map((s) => {
              const i = raw.indexOf(s)
              return (
                <div key={s.name} className="chart-tip-row">
                  <i style={{ background: colors[i] }} aria-hidden />
                  <b>{s.values[hover] === null || s.values[hover] === undefined ? '—' : format(s.values[hover]!)}</b>
                  {raw.length > 1 && <span>{s.name}</span>}
                </div>
              )
            })}
          </div>
        )}
      </div>
    </section>
  )
}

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
export function BarChart({ title, value, times, values, step, format, color = SERIES_COLORS[0], height = 140 }: BarProps) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(480)
  const [hover, setHover] = useState<number | null>(null)
  useEffect(() => {
    const el = box.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(200, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const plotW = width - PAD.left - PAD.right
  const plotH = height - PAD.top - PAD.bottom
  const hi = Math.max(1, ...values)
  const st = Math.max(1, niceStep(hi, 3))
  const top = Math.ceil(hi / st) * st
  const ticks: number[] = []
  for (let v = 0; v <= top; v += st) ticks.push(v)
  const n = Math.max(1, times.length)
  const slot = plotW / n
  const barW = Math.max(1, slot - 2)
  const y = (v: number) => PAD.top + plotH - (v / top) * plotH
  const from = times[0] ?? 0
  const to = (times[times.length - 1] ?? 0) + step * 1000
  const every = to - from <= 2 * 3600e3 ? 15 * 60e3 : to - from <= 30 * 3600e3 ? 6 * 3600e3 : 24 * 3600e3
  const xTicks: number[] = []
  for (let t = Math.ceil(from / every) * every; t <= to; t += every) xTicks.push(t)
  const x = (t: number) => PAD.left + ((t - from) / Math.max(1, to - from)) * plotW
  const total = values.reduce((a, b) => a + b, 0)
  const hx = hover !== null ? PAD.left + hover * slot + slot / 2 : 0
  const fmtTime = (t: number) => new Date(t).toLocaleString('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })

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
          {ticks.map((t) => (
            <g key={t}>
              <line x1={PAD.left} x2={width - PAD.right} y1={y(t)} y2={y(t)} className="chart-grid" />
              <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end" className="chart-axis">
                {format(t)}
              </text>
            </g>
          ))}
          {xTicks.map((t) => (
            <text key={t} x={x(t)} y={height - 6} textAnchor="middle" className="chart-axis">
              {timeFmt.format(t)}
            </text>
          ))}
          {values.map((v, i) => {
            if (!v) return null
            const h = Math.max(2, (v / top) * plotH)
            const bx = PAD.left + i * slot + 1
            const by = PAD.top + plotH - h
            const r = Math.min(4, barW / 2, h)
            return (
              <path
                key={i}
                d={`M${bx},${by + h}V${by + r}Q${bx},${by} ${bx + r},${by}H${bx + barW - r}Q${bx + barW},${by} ${bx + barW},${by + r}V${by + h}Z`}
                fill={color}
                opacity={hover === null || hover === i ? 1 : 0.55}
              />
            )
          })}
          <rect
            x={PAD.left}
            y={PAD.top}
            width={plotW}
            height={plotH}
            fill="transparent"
            onPointerMove={(e) => {
              const r = e.currentTarget.getBoundingClientRect()
              setHover(Math.min(n - 1, Math.max(0, Math.floor((e.clientX - r.left) / slot))))
            }}
            onPointerLeave={() => setHover(null)}
          />
        </svg>
        {hover !== null && times[hover] !== undefined && (
          <div className="chart-tip" style={hx > width / 2 ? { right: width - hx + 12 } : { left: hx + 12 }}>
            <div className="chart-tip-time">
              {fmtTime(times[hover])} – {timeFmt.format(times[hover] + step * 1000)}
            </div>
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
