import { type ReactNode, type Ref, useEffect, useImperativeHandle, useRef, useState } from 'react'
import { Globe } from '../earth/globe.js'
import { Names, type NamedNode } from '../earth/names.js'
import { orbit } from '../earth/orbit'
import { SIGNS } from '../earth/signs'
import { type Arc, type Dot, KINDS, TRACERS, Traffic } from '../earth/traffic.js'
import { layerColors } from '../lib/security'
import type { HeatCell, MapEvent, MapKind, MapNode, MapPoint, MapVisual } from '../lib/types'
import { EarthGhost } from './earthghost'
import type { MapItem } from './worldmap'

/** Pictures of the Earth: public/earth. A browser keeps them for good, so changed ones go into a folder with the next number. */
const FILES = 'earth/2/'

/** Lines that stand all the time, of the busiest ways only: with all of them the Earth would sit in a cage of wire. The others show their way behind their light. */
const STANDING: Record<MapKind, number> = { crowdsec: 22, guard: 22, list: 22, client: 34, out: 22 }
/** Every point has an arc to the node it knocks on most; so many more of each layer go to its other nodes. */
const EXTRA = 50

const PACE = [0, 0.5, 1, 2.2]

/** How often the Earth is built anew when the video card gives up, before the page gives up too. */
const TRIES = 2

/** A phone or a tablet: it is held in hands, runs on a battery and has a few hundred megabytes for a page. */
const handheld = () => window.matchMedia('(pointer: coarse) and (hover: none)').matches

let able: boolean | undefined
/** Whether a video card can draw it here: a processor doing its work would manage a picture in a second or two. */
export function earthRuns() {
  if (able === undefined) {
    const g = document.createElement('canvas').getContext('webgl2', { failIfMajorPerformanceCaveat: true })
    able = !!g
    g?.getExtension('WEBGL_lose_context')?.loseContext()
  }
  return able
}

export const spotKey = (p: { kind: string; lat: number; lon: number }) => `${p.kind}|${p.lat}|${p.lon}`

export interface EarthHandle {
  fly: (lon: number, lat: number, zoom: number) => void
  /** Comes nearer to a place unless it is near already. */
  visit: (lon: number, lat: number) => void
  /** Turns to a place, from as far as it is looked at now. */
  turn: (lon: number, lat: number) => void
  /** Steps back to see all of it. */
  whole: () => void
  /** Whether a part of it is looked at from near by. */
  near: () => boolean
  /** Something new flies from its place to its node. */
  event: (e: MapEvent) => void
  /** Shows the sign of a place for a while. */
  flash: (key: string, seconds: number) => void
  /** A thin line from a card to the place it tells about, after a pause and for a while (ms). */
  wire: (at: { lon: number; lat: number }, box: HTMLElement, wait: number, last: number) => void
  /** Takes the line of a card away in a moment. */
  unwire: (box: HTMLElement) => void
}

interface Props {
  ref?: Ref<EarthHandle>
  nodes: MapNode[]
  /** Nodes something comes down on right now. */
  alarmed: Set<string>
  points: MapPoint[]
  /** When the panel counted them, and how many seconds a source counts as active: what a node connects to ages sooner. */
  asOf: string | undefined
  liveFor: number
  outFor: number
  /** Only active sources are shown: their points pale with age. */
  fade: boolean
  /** null: the heat is off. */
  heat: HeatCell[] | null
  visual: MapVisual
  iss: { line1: string; line2: string } | null | undefined
  picked: MapItem | null
  /** How much of the page the filters take on top and the journal at the bottom, pixels. */
  top: number
  bottom: number
  /** mates: nodes that stand under the same name. */
  onPick: (item: MapItem | null, mates?: MapNode[]) => void
  onZoomed: (zoomed: boolean) => void
  onFail: () => void
  renderTip: (item: MapItem) => ReactNode
}

interface Engine {
  globe: Globe
  traffic: Traffic
  names: Names
  still: boolean
}

interface Wire {
  at: { lon: number; lat: number }
  box: HTMLElement
  from: number
  until: number
  xy?: [number, number, number]
}

const clamp = (v: number, a: number, b: number) => Math.min(b, Math.max(a, v))

/** The colours of the layers on the Earth: a little calmer than in the lists. */
function calm(hex: string) {
  const c = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
  const y = c[0] * 0.3 + c[1] * 0.59 + c[2] * 0.11
  return c.map((v) => y + (v - y) * 0.86)
}

/**
 * A dark living Earth with the traffic over it. What it draws and how is in
 * src/earth; here it gets the panel's data and tells what was clicked.
 */
export function Earth(p: Props) {
  const host = useRef<HTMLDivElement>(null)
  const tipBox = useRef<HTMLDivElement>(null)
  const engine = useRef<Engine | null>(null)
  const wire = useRef<Wire | null>(null)
  const spots = useRef(new Map<string, MapPoint>())
  const now = useRef(p)
  now.current = p
  const [epoch, setEpoch] = useState(0)
  const tries = useRef(0)
  const [slow, setSlow] = useState(false)
  const [there, setThere] = useState(false)
  const [tip, setTip] = useState<MapItem | null>(null)

  useEffect(() => {
    const box = host.current!
    const still = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    const earth = document.createElement('canvas')
    earth.className = 'earth-globe'
    earth.tabIndex = 0
    earth.setAttribute('role', 'application')
    earth.setAttribute('aria-label', 'Земля. Стрелки поворачивают, плюс и минус приближают')
    const sheet = document.createElement('canvas')
    sheet.className = 'earth-traffic'
    const labels = document.createElement('div')
    labels.className = 'earth-names'
    labels.setAttribute('role', 'group')
    labels.setAttribute('aria-label', 'Ноды')
    box.append(earth, sheet, labels)
    const timers: number[] = []
    let globe: Globe | undefined
    let traffic: Traffic | undefined
    let over = false
    let zoomed = false
    let hover = ''
    let down: [number, number] | null = null
    let look: { x: number; y: number } | null = null
    let rest = { x: 0, y: 0, ms: 0 }

    const again = () => {
      if (over) return
      over = true
      if (tries.current++ < TRIES) timers.push(window.setTimeout(() => setEpoch((n) => n + 1), 1200))
      else now.current.onFail()
    }
    const at = (e: PointerEvent) => {
      const b = earth.getBoundingClientRect()
      return { x: e.clientX - b.left, y: e.clientY - b.top }
    }
    // Only what can be seen: the heat has no points, so a tip over it would tell about nothing.
    const under = ({ x, y }: { x: number; y: number }): MapPoint | null => {
      const hit = traffic!.at(globe!, x, y)
      return (hit && spots.current.get(hit.key)) || null
    }
    const hide = () => {
      look = null
      hover = ''
      setTip(null)
      earth.classList.remove('is-hit')
    }
    // Once in a picture, however often the mouse reports.
    const point = (spot: { x: number; y: number }) => {
      const p = under(spot)
      const key = p ? spotKey(p) : ''
      if (key !== hover) {
        hover = key
        setTip(p && { type: 'point', point: p })
        earth.classList.toggle('is-hit', !!p)
      }
      const t = tipBox.current
      if (t && p) {
        const x = Math.min(box.clientWidth - t.offsetWidth - 10, spot.x + 16)
        t.style.transform = `translate(${x}px, ${Math.max(8, spot.y - t.offsetHeight - 10)}px)`
      }
    }
    const drawWire = (ms: number, g: Globe) => {
      const w = wire.current
      if (!w) return
      const left = w.until - ms
      if (left < 0 || !w.box.isConnected) {
        wire.current = null
        return
      }
      const s = g.spot(w.at.lon, w.at.lat)
      if (!s || s[2] <= 0.02 || ms <= w.from) return
      if (!w.xy || ms - w.xy[2] > 120) {
        const b = w.box.getBoundingClientRect()
        const c = earth.getBoundingClientRect()
        w.xy = [b.left - c.left - 4, b.top - c.top + b.height / 2, ms]
      }
      const [x, y] = w.xy
      if (x <= s[0] + 30 || x >= g.w) return
      const a = 0.5 * Math.min(1, left / 400) * Math.min(1, (ms - w.from) / 250)
      const dx = x - 26 - s[0]
      const dy = y - s[1]
      const l = Math.hypot(dx, dy) || 1
      traffic!.line(x, y, x - 26, y, a)
      traffic!.line(x - 26, y, s[0] + (dx / l) * 13, s[1] + (dy / l) * 13, a)
    }

    try {
      traffic = new Traffic(sheet, { marks: KINDS.map((k) => SIGNS[k]), still })
      globe = new Globe(earth, {
        dir: new URL(FILES, document.baseURI).href,
        pad: box,
        still,
        light: handheld(),
        onLost: again,
        onFrame: (ms, g) => {
          if (!g.eye) return
          const z = g.zoom > 1.35 || (g.zoom < 0.75 && !now.current.bottom)
          if (z !== zoomed) now.current.onZoomed((zoomed = z))
          if (!g.stat?.drawn) return
          names.draw(ms, g, traffic!.ready, traffic!)
          drawWire(ms, g)
          traffic!.draw(g, names.list)
          if (look) {
            point(look)
            rest = { ...look, ms }
            look = null
          } else if (hover && ms - rest.ms > 100) {
            // the Earth turns under a mouse at rest, and points come and go
            rest.ms = ms
            const p = under(rest)
            if (!p || spotKey(p) !== hover) hide()
          }
        },
      })
    } catch {
      again()
    }
    const names = new Names(labels, [], {
      still,
      onPick: (n, near) => now.current.onPick({ type: 'node', node: n }, near),
    })
    if (globe && traffic) {
      globe.names = names
      engine.current = { globe, traffic, names, still }
      sheet.addEventListener('webglcontextlost', again)
      const began = performance.now()
      const show = () => {
        if (over) return
        // its programs are tried out first, so nothing stumbles when it is touched
        if (globe!.stat?.drawn && (globe!.hot || performance.now() - began > 6000)) {
          earth.classList.add('is-on')
          setSlow(false)
          setThere(true)
          // it has held for a while: a failure days later starts the count anew
          timers.push(window.setTimeout(() => (tries.current = 0), 60_000))
          return
        }
        if (performance.now() - began > 2500) setSlow(true)
        timers.push(window.setTimeout(show, 50))
      }
      show()
    }

    const press = (e: PointerEvent) => {
      down = e.target === earth ? [e.clientX, e.clientY] : null
      hide()
    }
    const release = (e: PointerEvent) => {
      if (!down || !engine.current || Math.hypot(e.clientX - down[0], e.clientY - down[1]) > 5) return
      const p = under(at(e))
      if (p || now.current.picked) now.current.onPick(p && { type: 'point', point: p })
    }
    const move = (e: PointerEvent) => {
      if (e.buttons || e.target !== earth || e.pointerType === 'touch') hide()
      else look = at(e)
    }
    box.addEventListener('pointerdown', press)
    box.addEventListener('pointerup', release)
    box.addEventListener('pointermove', move)
    box.addEventListener('pointerleave', hide)

    return () => {
      over = true
      setThere(false)
      engine.current = null
      for (const t of timers) window.clearTimeout(t)
      box.removeEventListener('pointerdown', press)
      box.removeEventListener('pointerup', release)
      box.removeEventListener('pointermove', move)
      box.removeEventListener('pointerleave', hide)
      globe?.destroy()
      traffic?.destroy()
      earth.remove()
      sheet.remove()
      labels.remove()
    }
  }, [epoch])

  // ---- the panel's data

  const { nodes, alarmed, points, heat, visual, iss, picked, top, bottom, asOf, liveFor, outFor, fade } = p
  const counted = useRef({ asOf, at: 0 })
  if (!counted.current.at || counted.current.asOf !== asOf) counted.current = { asOf, at: performance.now() }
  const first = useRef(new Map<string, string>())
  useEffect(() => {
    engine.current?.names.set(nodes.filter((n) => n.placed).map((n): NamedNode => ({ ...n, state: alarmed.has(n.id) ? 'bad' : n.online ? '' : 'off' })))
  }, [nodes, alarmed, epoch])

  const pickedKey = picked?.type === 'point' ? spotKey(picked.point) : ''
  const pickedNode = picked?.type === 'node' ? picked.node.id : ''
  useEffect(() => {
    const e = engine.current
    if (!e) return
    const at = new Map(nodes.filter((n) => n.placed).map((n) => [n.id, [n.lon, n.lat] as [number, number]]))
    const ways: Record<MapKind, { n: number; p: MapPoint; key: string; node: string; main: boolean; age: number }[]> = { crowdsec: [], guard: [], list: [], client: [], out: [] }
    const dots: Dot[] = []
    const clock = (counted.current.asOf ? Date.parse(counted.current.asOf) : Date.now()) + performance.now() - counted.current.at
    const life = (k: MapKind) => (k === 'out' ? outFor : liveFor)
    const mains = new Map<string, string>()
    spots.current = new Map(points.map((x) => [spotKey(x), x]))
    for (const [key, x] of spots.current) {
      const age = Math.max(0, (clock - Date.parse(x.last)) / 1000) || 0
      dots.push({ key, kind: x.kind, lon: x.lon, lat: x.lat, n: x.n, size: 1.55 + Math.min(1.9, Math.log10(1 + x.n) * 0.6), age, life: life(x.kind) })
      const to = (x.nodes?.length ? x.nodes : [{ name: x.node, count: x.n }]).filter((q) => at.has(q.name))
      if (!to.length) continue
      // two nodes hit about as often would take turns at being the first
      let main = to.reduce((a, b) => (b.count > a.count ? b : a))
      const was = to.find((q) => q.name === first.current.get(key))
      if (was && was.count > main.count * 0.6) main = was
      mains.set(key, main.name)
      for (const q of to) ways[x.kind].push({ n: q.count, p: x, key, node: q.name, main: q === main, age })
    }
    first.current = mains
    const arcs: Arc[] = []
    for (const k of KINDS) {
      ways[k].sort((a, b) => b.n - a.n)
      const most = Math.max(1, ways[k][0]?.n || 1)
      ways[k].forEach((w, rank) => {
        const must = w.main || w.key === pickedKey || w.node === pickedNode
        if (!must && rank >= EXTRA * 1.5) return
        const from: [number, number] = [w.p.lon, w.p.lat]
        const to = at.get(w.node)!
        if (Math.abs(from[0] - to[0]) + Math.abs(from[1] - to[1]) < 0.1) return
        const [a, b] = k === 'out' ? [to, from] : [from, to]
        arcs.push({ key: `${w.key}|${w.node}`, kind: k, a, b, spot: w.key, node: w.node, w: Math.sqrt(w.n / most), rank, must, age: w.age, life: life(k) })
      })
    }
    e.traffic.set(e.globe, arcs, dots, { lines: STANDING, extra: EXTRA, fade })
  }, [points, nodes, pickedKey, pickedNode, liveFor, outFor, fade, epoch])

  useEffect(() => {
    const e = engine.current
    if (!e) return
    e.names.pick(e.names.list.find((t) => t.n.id === pickedNode)?.n ?? null)
    e.traffic.show(pickedKey ? { key: pickedKey } : pickedNode ? { id: pickedNode } : null)
  }, [pickedKey, pickedNode, nodes, epoch])

  useEffect(() => {
    const e = engine.current
    if (!e) return
    if (heat) e.globe.heat.set(heat)
    e.globe.heat.on = !!heat
    e.globe.dirty = true
  }, [heat, epoch])

  useEffect(() => {
    const e = engine.current
    if (!e) return
    const { globe, traffic, still } = e
    const colors = layerColors(visual)
    const look = { crowdsec: visual.tracer || 'comet', guard: visual.tracer || 'comet', list: visual.tracer || 'comet', client: visual.clientTracer || 'flow', out: visual.outTracer || 'wave' } as const
    traffic.colors = KINDS.map((k) => calm(colors[k]))
    traffic.tracer = Object.fromEntries(KINDS.map((k) => [k, TRACERS.indexOf(look[k])])) as Record<MapKind, number>
    traffic.lights = visual.arcs && !still
    traffic.show()
    traffic.bright = visual.glow / 100
    globe.spin = visual.spin && !still
    globe.pace = PACE[visual.spinSpeed] ?? 1
    globe.lazy = visual.economy
    for (const k of ['weather', 'aurora', 'moon', 'iss', 'fire', 'road'] as const) globe.look[k] = visual.economy ? 0 : 1
    globe.look.ground = visual.landColor ? 1 : 0
    globe.look.borders = visual.borders ? 1 : 0
    traffic.places.on = [visual.countries ? 1 : 0, visual.cities ? 1 : 0]
    globe.dirty = true
  }, [visual, epoch])

  useEffect(() => {
    const e = engine.current
    if (e) e.globe.space.iss = iss ? orbit(iss.line1, iss.line2) : null
  }, [iss, epoch])

  // The Earth stands between the filters and the journal.
  useEffect(() => {
    const e = engine.current
    if (e) e.globe.lift = bottom ? Math.max(0, bottom - top) : 0
  }, [top, bottom, epoch])

  useImperativeHandle(p.ref, () => {
    const fly = (lon: number, lat: number, zoom: number, ms?: number) => {
      const e = engine.current
      if (!e) return
      if (e.still) {
        e.globe.fly(lon, lat, zoom, 1)
      } else e.globe.fly(lon, lat, zoom, ms)
    }
    return {
      fly,
      visit: (lon, lat) => {
        const z = engine.current?.globe.zoom ?? 1
        fly(lon, lat, Math.max(now.current.bottom ? 2.2 : 3.2, Math.min(z, 7)))
      },
      turn: (lon, lat) => fly(lon, clamp(lat, -60, 60), Math.max(1, engine.current?.globe.zoom ?? 1)),
      whole: () => {
        const g = engine.current?.globe
        const box = host.current
        if (!g || !box) return
        const { top, bottom } = now.current
        const w = box.clientWidth
        const h = box.clientHeight
        const fit = bottom ? Math.min(w, h - bottom - top) / Math.min(w, h) : 1
        fly(g.lon, clamp(g.lat, -55, 55), clamp(fit, 0.42, 1), 700)
      },
      near: () => (engine.current?.globe.zoom ?? 1) > 1.35,
      event: (ev) => {
        const e = engine.current
        const n = now.current.nodes.find((x) => x.id === ev.node && x.placed)
        if (e && n && !document.hidden) e.traffic.fly(ev.kind, [ev.lon, ev.lat], [n.lon, n.lat], true)
      },
      flash: (key, seconds) => engine.current?.traffic.flash(key, seconds),
      wire: (at, box, wait, last) => {
        const t = performance.now()
        wire.current = { at, box, from: t + wait, until: t + wait + last }
      },
      unwire: (box) => {
        if (wire.current?.box === box) wire.current.until = Math.min(wire.current.until, performance.now() + 300)
      },
    }
  }, [])

  return (
    <>
      <EarthGhost gone={there} text={slow ? 'Земля загружается' : ''} />
      <div className="earth-pad" ref={host} />
      <div className="earth-tip glass" ref={tipBox} hidden={!tip}>
        {tip && p.renderTip(tip)}
      </div>
    </>
  )
}
