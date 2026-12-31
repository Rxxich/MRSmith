import { useLayoutEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconChevronRight } from '@tabler/icons-react'
import { fmtNum, fmtShare } from '../lib/format'
import { Roll } from './counter'
import { useListMotion } from './motion'

export interface Slice {
  id: string
  name: string
  value: number
  /** Where its row leads. */
  to?: string
}

/** Neighbours on the ring in this order are told apart by the colour-blind too; the last is of the rest. */
const COLORS = ['var(--series-1)', 'var(--series-2)', 'var(--series-3)', 'var(--series-4)', 'var(--series-5)']
const REST = 'var(--series-6)'
const [SIZE, OUT, IN, GAP, ROUND] = [148, 72, 56, 2.5, 4.5]
/** The narrowest part, by the inner edge: a thinner one would be a scratch without corners. */
const LEAST = (GAP + 3) / IN

const at = (r: number, a: number) => `${(SIZE / 2 + r * Math.sin(a)).toFixed(2)},${(SIZE / 2 - r * Math.cos(a)).toFixed(2)}`
const around = (r: number) => `M${at(r, 0)}A${r},${r} 0 1 1 ${at(r, Math.PI)}A${r},${r} 0 1 1 ${at(r, 0)}Z`

/**
 * A part of the ring from one angle to another. What is drawn is a smaller one
 * with a round-joined stroke as wide as was cut off: every corner is a true
 * arc, and the gaps are as wide inside as outside.
 */
function sector(from: number, to: number) {
  if (to - from > 2 * Math.PI - 1e-6) return { d: around(OUT) + around(IN), stroke: 0 }
  const r = Math.min(ROUND, ((to - from) * IN - GAP) / 2)
  if (r <= 0) return { d: '', stroke: 0 }
  const [out, inn, off] = [OUT - r, IN + r, GAP / 2 + r]
  const mid = (from + to) / 2
  const [a, b, c, d] = [Math.min(mid, from + off / out), Math.max(mid, to - off / out), Math.min(mid, from + off / inn), Math.max(mid, to - off / inn)]
  const wide = (x: number, y: number) => (y - x > Math.PI ? 1 : 0)
  return { d: `M${at(out, a)}A${out},${out} 0 ${wide(a, b)} 1 ${at(out, b)}L${at(inn, d)}A${inn},${inn} 0 ${wide(c, d)} 0 ${at(inn, c)}Z`, stroke: 2 * r }
}

const MOVE_MS = 600

/**
 * Draws the parts, each as wide as said, one after another. When the widths
 * change, the parts slide to them. It writes to the paths itself: React has
 * nothing to do in between.
 */
function useParts(widths: number[]) {
  const paths = useRef<(SVGPathElement | null)[]>([])
  const shown = useRef<number[]>([])
  useLayoutEffect(() => {
    const draw = (ws: number[]) => {
      shown.current = ws
      let a = 0
      ws.forEach((w, i) => {
        const s = sector(a, (a += w))
        paths.current[i]?.setAttribute('d', s.d)
        paths.current[i]?.setAttribute('stroke-width', String(s.stroke))
      })
    }
    const from = shown.current
    if (!from.length || matchMedia('(prefers-reduced-motion: reduce)').matches) return draw(widths)
    const t0 = performance.now()
    let frame = requestAnimationFrame(function step(now) {
      const t = Math.min(1, Math.max(0, (now - t0) / MOVE_MS))
      const k = 1 - (1 - t) ** 4
      draw(t < 1 ? from.map((f, i) => f + (widths[i] - f) * k) : widths)
      if (t < 1) frame = requestAnimationFrame(step)
    })
    return () => cancelAnimationFrame(frame)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [widths.join()])
  return paths
}

/** The angles of shares of a whole. The thinnest get the least there is, the others give it away evenly. */
function angles(shares: number[]) {
  const thin = new Set<number>()
  for (;;) {
    const left = 2 * Math.PI - thin.size * LEAST
    const of = shares.reduce((v, s, i) => (thin.has(i) ? v : v + s), 0)
    const list = shares.map((s, i) => (thin.has(i) ? LEAST : (s / of) * left))
    const more = list.findIndex((v, i) => !thin.has(i) && v < LEAST)
    if (more < 0) return list
    thin.add(more)
  }
}

interface DonutProps {
  title: string
  sub: string
  to: string
  /** Under the sum in the middle. */
  unit: (n: number) => string
  format?: (n: number) => string
  slices: Slice[]
}

/**
 * How a whole splits: a ring of parts with the sum in the middle, and beside
 * it the same in words. Five parts have colours, the rest goes together. A
 * part under the pointer tells its figure in the middle.
 */
export function Donut({ title, sub, to, unit, format = fmtNum, slices }: DonutProps) {
  const [over, setOver] = useState('')
  const own = useRef(new Map<string, number>())
  const all = slices.filter((s) => s.value > 0).sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  const sum = all.reduce((v, s) => v + s.value, 0)
  const top = all.slice(0, COLORS.length)
  const rest = all.slice(COLORS.length)

  // A colour stays with its part when the figures change places.
  const mine = own.current
  for (const id of [...mine.keys()]) if (!top.some((s) => s.id === id)) mine.delete(id)
  for (const s of top) if (!mine.has(s.id)) mine.set(s.id, COLORS.findIndex((_, i) => ![...mine.values()].includes(i)))
  const list = top.map((s) => ({ ...s, color: COLORS[mine.get(s.id)!] }))
  if (rest.length) list.push({ ...(rest.length === 1 ? rest[0] : { id: '*', name: `Остальные (${rest.length})`, value: sum - top.reduce((v, s) => v + s.value, 0) }), color: REST })

  // A place on the ring for each colour, taken or not: a part that comes grows out of nothing.
  const places = [...COLORS, REST].map((color, i) => ({ color, part: list.find((s) => (mine.get(s.id) ?? COLORS.length) === i) }))
  const taken = places.filter((p) => p.part)
  const wide = angles(taken.map((p) => p.part!.value / sum))
  const paths = useParts(places.map((p) => (p.part ? wide[taken.indexOf(p)] : 0)))
  const rows = useListMotion<HTMLUListElement>()
  const cur = list.find((s) => s.id === over)
  const hover = (id: string) => ({ onPointerEnter: () => setOver(id), onPointerLeave: () => setOver('') })

  return (
    <section className="donut" aria-label={`${title} ${sub}`}>
      <Head title={title} sub={sub} to={to} />
      <div className="donut-body">
        <div className="donut-ring">
          <svg width={SIZE} height={SIZE} viewBox={`0 0 ${SIZE} ${SIZE}`} aria-hidden>
            <circle cx={SIZE / 2} cy={SIZE / 2} r={(OUT + IN) / 2} fill="none" strokeWidth={OUT - IN} className={sum ? 'donut-track is-off' : 'donut-track'} />
            {places.map(({ color, part }, i) => (
              <path
                key={color}
                ref={(e) => void (paths.current[i] = e)}
                fill={color}
                fillRule="evenodd"
                stroke={color}
                strokeLinejoin="round"
                className={cur && cur.id !== part?.id ? 'is-dim' : undefined}
                {...(part && hover(part.id))}
              />
            ))}
          </svg>
          <p aria-hidden>
            <b>{cur ? format(cur.value) : <Roll text={format(sum)} />}</b>
            <span>{cur ? fmtShare((cur.value / sum) * 100) : unit(sum)}</span>
          </p>
        </div>
        <ul ref={rows}>
          {!sum && (
            <li key="none" className="donut-none">
              <span>За это время ничего</span>
            </li>
          )}
          {list.map((s) => {
            const row = (
              <>
                <i style={{ background: s.color }} aria-hidden />
                <span className="truncate">{s.name}</span>
                <b>
                  <Roll text={format(s.value)} />
                </b>
                <small>
                  <Roll text={fmtShare((s.value / sum) * 100)} />
                </small>
              </>
            )
            return (
              <li key={s.id} className={over === s.id ? 'is-over' : undefined} {...hover(s.id)}>
                {s.to ? <Link to={s.to}>{row}</Link> : <div>{row}</div>}
              </li>
            )
          })}
        </ul>
      </div>
    </section>
  )
}

const Head = ({ title, sub, to }: { title: string; sub: string; to: string }) => (
  <Link className="donut-head" to={to}>
    <h3>
      {title} <IconChevronRight size={15} aria-hidden />
    </h3>
    <p>{sub}</p>
  </Link>
)

/** Its place and look while the figures are on their way. */
export const DonutAhead = () => (
  <section className="donut is-ahead" aria-hidden>
    <div className="donut-head">
      <i className="ahead-bar" />
    </div>
    <div className="donut-body">
      <div className="donut-ring">
        <i />
      </div>
      <ul>
        {[0, 1, 2, 3, 4].map((i) => (
          <li key={i}>
            <i className="ahead-bar" />
          </li>
        ))}
      </ul>
    </div>
  </section>
)
