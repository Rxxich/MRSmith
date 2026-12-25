import { type ReactNode, type Ref, useEffect, useImperativeHandle, useReducer, useRef } from 'react'
import { count, fmtClock } from '../lib/format'
import type { MapEvent, MapKind } from '../lib/types'
import type { EarthHandle } from '../ui/earth'
import { placeKey, labelText } from './mapparts'
import { Sign, Town } from './earthparts'

/** An offer nobody showed is old news after this. */
const STALE_MS = 16_000
/** From one card to the next: they are read, not counted. */
const PAUSE_MS = 2_600
/** This many of the same on one node: the card and the name of the node turn red. */
const MANY = 8
const LEAVE_MS = 290
const WEIGHT: Partial<Record<MapKind, number>> = { crowdsec: 3, guard: 2, list: 1 }

interface Offer {
  key: string
  n: number
  ips: Set<string>
  e: MapEvent
  t: number
}

interface Card extends Offer {
  id: number
  left: number
  gone: boolean
}

export interface NoticesHandle {
  offer: (e: MapEvent) => void
}

interface Props {
  ref?: Ref<NoticesHandle>
  earth: { current: EarthHandle | null }
  on: boolean
  /** Seconds a card stays. */
  hold: number
  /** What is still on the map: cards about the rest leave. */
  allows: (e: MapEvent) => boolean
  nodeName: (id: string) => string
  onPick: (e: MapEvent) => void
  onMany: (node: string) => void
  children: ReactNode
}

const spot = (e: MapEvent) => placeKey(e.kind, e.lat, e.lon)
const weight = (o: Offer) => (WEIGHT[o.e.kind] || 0) * 4 + o.n * 3

/**
 * What happens now, as cards. Events come by the hundred, so a card shows
 * every few seconds at most: the weightiest first, the same ones together.
 * All of them are in the journal.
 */
export function EarthNotices({ ref, earth, on, hold, allows, nodeName, onPick, onMany, children }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const boxes = useRef(new Map<number, HTMLDivElement>())
  const cards = useRef<Card[]>([])
  const offers = useRef(new Map<string, Offer>())
  const held = useRef(false)
  const last = useRef(0)
  const id = useRef(0)
  const changed = useRef(false)
  const [, draw] = useReducer((x: number) => x + 1, 0)
  const now = useRef({ on, hold, allows, onMany })
  now.current = { on, hold, allows, onMany }

  const bye = (c: Card) => {
    if (c.gone) return
    c.gone = true
    changed.current = true
    window.setTimeout(() => {
      cards.current = cards.current.filter((x) => x !== c)
      draw()
    }, LEAVE_MS)
  }

  useImperativeHandle(ref, () => ({
    offer: (e) => {
      if (!now.current.on || document.hidden || !WEIGHT[e.kind]) return
      const key = `${spot(e)}|${e.node}`
      const c = cards.current.find((x) => x.key === key && !x.gone)
      const o = c || offers.current.get(key)
      if (!o) {
        offers.current.set(key, { key, n: 1, ips: new Set([e.ip]), e, t: performance.now() })
        if (offers.current.size > 60) offers.current.delete(offers.current.keys().next().value!)
        return
      }
      o.n++
      o.ips.add(e.ip)
      o.e = e
      if (!c) return
      c.left = now.current.hold
      changed.current = true
      earth.current?.flash(spot(e), 2)
      if (c.n >= MANY) now.current.onMany(e.node)
    },
  }))

  useEffect(() => {
    const step = () => {
      if (document.hidden) return
      const t = performance.now()
      for (const [k, o] of offers.current) if (t - o.t > STALE_MS) offers.current.delete(k)
      const have = cards.current.filter((c) => !c.gone)
      if (offers.current.size && !held.current && t - last.current > (have.length ? PAUSE_MS : 600)) {
        const best = [...offers.current.values()].reduce((a, b) => (weight(b) > weight(a) ? b : a))
        offers.current.delete(best.key)
        last.current = t
        cards.current = [{ ...best, id: ++id.current, left: now.current.hold, gone: false }, ...cards.current]
        if (best.n >= MANY) now.current.onMany(best.e.node)
        // as many as fit under what stands above them
        const top = box.current?.querySelector('.earth-card')?.clientHeight || 0
        const most = window.matchMedia('(max-width: 860px)').matches ? 2 : Math.max(1, Math.min(5, Math.floor((window.innerHeight - 200 - top) / 92)))
        for (const c of have.slice(most - 1)) bye(c)
        changed.current = true
      }
      if (changed.current) {
        changed.current = false
        draw()
      }
    }
    const age = () => {
      if (!held.current) for (const c of cards.current) if (--c.left <= 0) bye(c)
    }
    const a = window.setInterval(step, 300)
    const b = window.setInterval(age, 1000)
    return () => {
      window.clearInterval(a)
      window.clearInterval(b)
    }
  }, [])

  // Another filter, or cards switched off.
  useEffect(() => {
    for (const [k, o] of offers.current) if (!on || !allows(o.e)) offers.current.delete(k)
    for (const c of cards.current) if (!on || !allows(c.e)) bye(c)
  }, [on, allows])

  // A thin line shows where a new card is about.
  const newest = cards.current[0]?.id
  useEffect(() => {
    const c = cards.current[0]
    const el = c && boxes.current.get(c.id)
    if (!c || !el || c.gone) return
    earth.current?.flash(spot(c.e), now.current.hold * 0.6)
    earth.current?.wire(c.e, el, 350, 2850)
  }, [newest])

  return (
    <div className="earth-notes" ref={box} onPointerEnter={() => (held.current = true)} onPointerLeave={() => (held.current = false)}>
      {children}
      <div className="earth-cards" aria-live="polite">
        {cards.current.map((c) => (
          <div
            key={c.id}
            ref={(el) => {
              if (el) boxes.current.set(c.id, el)
              else boxes.current.delete(c.id)
            }}
            className={`earth-note glass${c.n >= MANY ? ' is-many' : ''}${c.gone ? ' is-gone' : ''}`}
            onPointerEnter={(ev) => {
              earth.current?.wire(c.e, ev.currentTarget, 0, 600_000)
              earth.current?.flash(spot(c.e), 60)
            }}
            onPointerLeave={(ev) => {
              earth.current?.unwire(ev.currentTarget)
              earth.current?.flash(spot(c.e), 1)
            }}
          >
            <button
              type="button"
              onClick={() => {
                onPick(c.e)
                bye(c)
                draw()
              }}
            >
              <Sign kind={c.e.kind} size={17} />
              <b className="truncate">
                {labelText(c.e.kind, c.e.label)}
                {c.n > 1 && <em className="tnum"> ×{c.n}</em>}
              </b>
              <time className="tnum">{fmtClock(c.e.at)}</time>
              <span className="earth-note-way">
                <Town place={c.e.place} />
                <i aria-hidden>→</i>
                <span className="truncate">{nodeName(c.e.node)}</span>
              </span>
              <span className="earth-note-ip mono">
                {c.ips.size > 1 && `${count(c.ips.size, ['адрес', 'адреса', 'адресов'])}, последний `}
                {c.e.ip}
              </span>
            </button>
          </div>
        ))}
      </div>
    </div>
  )
}
