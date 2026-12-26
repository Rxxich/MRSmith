import { useEffect, useRef, useState } from 'react'
import {
  geoCircle,
  geoContains,
  geoDistance,
  geoGraticule10,
  geoInterpolate,
  geoNaturalEarth1,
  geoOrthographic,
  geoPath,
  geoRotation,
  type GeoPermissibleObjects,
} from 'd3-geo'
import { feature, mesh } from 'topojson-client'
import type { GeometryCollection, Topology } from 'topojson-specification'
import { degreesLat, degreesLong, eciToGeodetic, gstime, propagate, twoline2satrec, type SatRec } from 'satellite.js'
import worldUrl from 'world-atlas/countries-110m.json?url'
import type { HeatCell, MapEvent, MapKind, MapNode, MapPoint, MapVisual, Tracer } from '../lib/types'
import { layerColors } from '../lib/security'
import cityLights from './citylights.json'
import { LOOK, SHAPE, type Bow } from './arcsgl'
import { CITY_LIMB, GlobeGL, cssRGB } from './globegl'
import { Sights, callSight } from './sights'

type LonLat = [number, number]

/** The ISS where its orbit puts it now. */
export interface ISSInfo {
  lat: number
  lon: number
  alt: number // km
}

export type MapItem =
  | { type: 'node'; node: MapNode }
  | { type: 'point'; point: MapPoint }
  | { type: 'heat'; cell: HeatCell }
  | { type: 'iss'; iss: ISSInfo }

/** Everything on, as the panel's defaults. */
export const DEFAULT_VISUAL: MapVisual = {
  nightLights: true,
  atmosphere: true,
  spin: true,
  spinSpeed: 2,
  arcs: true,
  heat: true,
  heatDays: 7,
  iss: true,
  glow: 100,
  maxBursts: 40,
  economy: false,
  tracer: 'comet',
  clientTracer: 'flow',
  outTracer: 'wave',
  events: false,
}

/** The looks of the lights running along arcs. */
export const TRACERS: { value: Tracer; label: string; hint: string }[] = [
  { value: 'comet', label: 'Кометы', hint: 'огонёк с хвостом' },
  { value: 'pulse', label: 'Импульсы', hint: 'пакеты по три точки' },
  { value: 'dash', label: 'Поток', hint: 'бегущий пунктир по всей дуге' },
  { value: 'beam', label: 'Неон', hint: 'светящийся луч с ореолом' },
  { value: 'flow', label: 'Обмен', hint: 'пакеты в обе стороны' },
  { value: 'wave', label: 'Волна', hint: 'мягкая волна света' },
]

/** Degrees a second the globe turns by itself: slow, normal, fast. */
const SPIN_SPEED = [0, 1, 2.1, 4.5]

/** The point where the Sun is overhead now (an approximation good to a fraction of a degree). */
function subsolar(d: Date): LonLat {
  const n = d.getTime() / 86400000 + 2440587.5 - 2451545.0
  const rad = Math.PI / 180
  const L = 280.46 + 0.9856474 * n
  const g = (357.528 + 0.9856003 * n) * rad
  const lambda = (L + 1.915 * Math.sin(g) + 0.02 * Math.sin(2 * g)) * rad
  const eps = (23.439 - 0.0000004 * n) * rad
  const decl = Math.asin(Math.sin(eps) * Math.sin(lambda))
  const ra = Math.atan2(Math.cos(eps) * Math.sin(lambda), Math.cos(lambda)) / rad
  const gmst = 280.46061837 + 360.98564736629 * n
  const lon = ((((ra - gmst) % 360) + 540) % 360) - 180
  return [lon, decl / rad]
}

/** A soft round glow to stamp: drawImage is far cheaper than a gradient per point. */
function makeSprite(color: string, size = 64) {
  const c = document.createElement('canvas')
  c.width = c.height = size
  const g = c.getContext('2d')!
  const grad = g.createRadialGradient(size / 2, size / 2, 0, size / 2, size / 2, size / 2)
  grad.addColorStop(0, color)
  grad.addColorStop(
    0.35,
    color.replace(/[\d.]+\)$/, (a) => `${parseFloat(a) * 0.45})`),
  )
  grad.addColorStop(1, color.replace(/[\d.]+\)$/, '0)'))
  g.fillStyle = grad
  g.fillRect(0, 0, size, size)
  return c
}

/**
 * The ISS as it is known: a long truss with two pairs of tall solar wings at
 * each end, well apart from the modules in the middle. A thin dark rim keeps
 * it apart from the lights and arcs under it.
 */
function drawISS(ctx: CanvasRenderingContext2D, x: number, y: number, axes: [number, number, number, number], size: number, hull: string) {
  const wings = [-7.9, -5.8, 4.2, 6.3]
  const parts = (pad: number, wing: string, body: string) => {
    ctx.fillStyle = body
    ctx.fillRect(-7.9 - pad, -0.45 - pad, 15.8 + pad * 2, 0.9 + pad * 2) // the truss
    ctx.fillRect(-0.9 - pad, -3.4 - pad, 1.8 + pad * 2, 6.2 + pad * 2) // the modules along the flight
    ctx.fillRect(-2.3 - pad, -1.9 - pad, 4.6 + pad * 2, 1.2 + pad * 2) // and across it
    ctx.fillStyle = wing
    for (const dx of wings) {
      ctx.fillRect(dx - pad, -5.4 - pad, 1.6 + pad * 2, 4.5 + pad * 2)
      ctx.fillRect(dx - pad, 0.9 - pad, 1.6 + pad * 2, 4.5 + pad * 2)
    }
  }
  ctx.save()
  ctx.transform(...axes, x, y)
  ctx.scale(size, size)
  parts(0.7, 'rgba(8, 11, 15, 0.6)', 'rgba(8, 11, 15, 0.6)')
  ctx.globalAlpha = 0.92
  parts(0, '#6d9ad8', hull)
  ctx.restore()
}

/** Where the ISS is at a time (null when the orbit cannot be computed). */
function issAt(sat: SatRec, d: Date): ISSInfo | null {
  const pv = propagate(sat, d)
  const pos = pv && typeof pv === 'object' ? (pv as { position?: unknown }).position : null
  if (!pos || typeof pos !== 'object') return null
  const geo = eciToGeodetic(pos as Parameters<typeof eciToGeodetic>[0], gstime(d))
  return { lat: degreesLat(geo.latitude), lon: degreesLong(geo.longitude), alt: geo.height }
}

const CITIES = cityLights as [number, number, number][]

// Seconds of the map on screen until the next UFO. It counts only while the
// map is shown and lives outside the component, so leaving the page or the
// browser tab and coming back neither resets nor fires it.
let ufoLeft = 60 + Math.random() * 120

// In development a sight can be called up from the console:
// __mapSights('comet' | 'rocket' | 'meteor' | 'storm' | 'ufo').
if (import.meta.env.DEV) {
  ;(window as unknown as { __mapSights: (k: string) => void }).__mapSights = (k) => {
    if (k === 'ufo') ufoLeft = 0
    else callSight(k)
  }
}

const RAD = Math.PI / 180

/** A point of the sphere as a unit vector: visibility and night are dot products. */
function unit(lon: number, lat: number): [number, number, number] {
  const cl = Math.cos(lat * RAD)
  return [cl * Math.cos(lon * RAD), cl * Math.sin(lon * RAD), Math.sin(lat * RAD)]
}

const CITY_VEC = (() => {
  const a = new Float32Array(CITIES.length * 3)
  CITIES.forEach(([lon, lat], i) => a.set(unit(lon, lat), i * 3))
  return a
})()

// ---- atmosphere and aurora ----------------------------------------------------

const ATMO = (a: number) => `rgba(118, 176, 255, ${a})`

/**
 * One auroral curtain: green low down, teal higher, a trace of violet at the
 * top, soft at the sides. The top row of the image is the foot of the
 * curtain.
 */
function makeCurtain() {
  const c = document.createElement('canvas')
  c.width = 32
  c.height = 96
  const g = c.getContext('2d')!
  const v = g.createLinearGradient(0, 0, 0, 96)
  v.addColorStop(0, 'rgba(120, 255, 175, 0)')
  v.addColorStop(0.07, 'rgba(110, 255, 170, 0.95)')
  v.addColorStop(0.3, 'rgba(80, 240, 185, 0.6)')
  v.addColorStop(0.58, 'rgba(70, 210, 220, 0.28)')
  v.addColorStop(0.82, 'rgba(150, 120, 255, 0.12)')
  v.addColorStop(1, 'rgba(150, 120, 255, 0)')
  g.fillStyle = v
  g.fillRect(0, 0, 32, 96)
  g.globalCompositeOperation = 'destination-in'
  const hz = g.createLinearGradient(0, 0, 32, 0)
  hz.addColorStop(0, 'rgba(0,0,0,0)')
  hz.addColorStop(0.5, 'rgba(0,0,0,1)')
  hz.addColorStop(1, 'rgba(0,0,0,0)')
  g.fillStyle = hz
  g.fillRect(0, 0, 32, 96)
  return c
}

/** The auroral ovals lie around the geomagnetic poles, about 21° from them. */
const AURORA_POLES = (
  [
    [-72.7, 80.8, 0.0],
    [107.3, -80.8, 2.1],
  ] as const
).map(([lon, lat, seed]) => {
  const p = unit(lon, lat)
  // two directions across the pole
  const ref = Math.abs(p[2]) < 0.9 ? [0, 0, 1] : [1, 0, 0]
  const e1 = [p[1] * ref[2] - p[2] * ref[1], p[2] * ref[0] - p[0] * ref[2], p[0] * ref[1] - p[1] * ref[0]]
  const n1 = Math.hypot(e1[0], e1[1], e1[2])
  e1[0] /= n1
  e1[1] /= n1
  e1[2] /= n1
  const e2 = [p[1] * e1[2] - p[2] * e1[1], p[2] * e1[0] - p[0] * e1[2], p[0] * e1[1] - p[1] * e1[0]]
  return { p, e1, e2, seed }
})
const AURORA_N = 260
// more samples overlap more: this keeps the brightness of 150 of them
const AU_DENS = 150 / AURORA_N
// per-frame scratch for the samples of one oval
const AU_X = new Float32Array(AURORA_N)
const AU_Y = new Float32Array(AURORA_N)
const AU_I = new Float32Array(AURORA_N)
const AU_H = new Float32Array(AURORA_N)
const AU_B = new Uint8Array(AURORA_N) // behind the edge of the globe
const AU_L = new Float32Array(AURORA_N) // strength of the band over the horizon

function smooth(a: number, b: number, x: number) {
  const k = Math.min(1, Math.max(0, (x - a) / (b - a)))
  return k * k * (3 - 2 * k)
}

/** A small glowing dot with a hard core: the stamp of the heat clouds. */
function makeDot(color: string, size = 24) {
  const c = document.createElement('canvas')
  c.width = c.height = size
  const g = c.getContext('2d')!
  const grad = g.createRadialGradient(size / 2, size / 2, 0, size / 2, size / 2, size / 2)
  grad.addColorStop(0, color)
  grad.addColorStop(0.22, color.replace(/[\d.]+\)$/, '0.85)'))
  grad.addColorStop(0.5, color.replace(/[\d.]+\)$/, '0.22)'))
  grad.addColorStop(1, color.replace(/[\d.]+\)$/, '0)'))
  g.fillStyle = grad
  g.fillRect(0, 0, size, size)
  return c
}

/** A stable pseudo-random sequence for a place: its cloud of dots stays put. */
function seeded(seed: number) {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

// Dots of all heat clouds together: hundreds of places from many nodes
// share them, so a busy month stays a picture and not a white smear.
const HEAT_DOTS = 8000

/** The heat as clouds of small dots around each place, denser and brighter
 * where more addresses came from: lon, lat, radius, alpha, x, y, z per dot. */
function heatCloud(cells: HeatCell[]) {
  const max = Math.max(1, ...cells.map((c) => c.ips))
  // a dot for every address (up to 150 a place), fewer when there are many
  const want = cells.map((c) => Math.min(150, Math.round(c.ips * 1.2) + 2))
  const total = want.reduce((a, n) => a + n, 0)
  const share = Math.min(1, HEAT_DOTS / Math.max(1, total))
  const out: number[] = []
  cells.forEach((c, ci) => {
    const k = Math.sqrt(c.ips / max)
    const rnd = seeded(Math.round((c.lat + 90) * 1000) * 360000 + Math.round((c.lon + 180) * 1000))
    const n = Math.max(2, Math.round(want[ci] * share))
    // a city spreads a little, a country centre (the city is unknown) wider
    const spread = (c.exact ? 0.6 : 2) * (0.8 + Math.log2(1 + c.ips) * 0.25)
    const cosLat = Math.max(0.2, Math.cos(c.lat * RAD))
    const push = (lon: number, lat: number, r: number, a: number) => out.push(lon, lat, r, a, ...unit(lon, lat))
    push(c.lon, c.lat, 1.6 + 2.6 * k, 0.55 + 0.45 * k) // the core
    for (let i = 0; i < n; i++) {
      const ang = rnd() * Math.PI * 2
      const d = spread * Math.sqrt(-Math.log(1 - rnd() * 0.97)) * 0.55
      push(c.lon + (d * Math.cos(ang)) / cosLat, c.lat + d * Math.sin(ang), 0.8 + rnd() * 1 + k, 0.35 + rnd() * 0.5)
    }
  })
  return new Float32Array(out)
}

/** A spot of land 30–58° from the centre of the view (so the saucer is seen
 * at a slant, its shape readable) and well inside the map on screen, or
 * null when none turns up. Spots in the upper half of the disc come first:
 * there the saucer stands the way people expect, dome up. */
function landingSpot(land: GeoPermissibleObjects, centre: LonLat, onScreen: (ll: LonLat) => boolean): LonLat | null {
  const f1 = centre[1] * RAD
  for (let i = 0; i < 120; i++) {
    const d = (30 + Math.random() * 28) * RAD
    // northwards first (up on screen), then any way
    const b = i < 80 ? (Math.random() - 0.5) * 0.8 * Math.PI : Math.random() * TAU
    const f2 = Math.asin(Math.sin(f1) * Math.cos(d) + Math.cos(f1) * Math.sin(d) * Math.cos(b))
    const l2 = centre[0] * RAD + Math.atan2(Math.sin(b) * Math.sin(d) * Math.cos(f1), Math.cos(d) - Math.sin(f1) * Math.sin(f2))
    const ll: LonLat = [((((l2 / RAD + 180) % 360) + 360) % 360) - 180, f2 / RAD]
    if (Math.abs(ll[1]) < 70 && onScreen(ll) && geoContains(land, ll)) return ll
  }
  return null
}

// The saucer's shape, in its half width: the half thickness of the hull,
// the dome's radius and how high its base sits over the middle of the hull.
const HULL = 0.27
const DOME = 0.44
const DOME_UP = 0.13

/**
 * The saucer, half width W, drawn at the origin of a frame turned so that
 * its "up" (away from the ground under it) points to the top of the
 * screen. `nz` is how much that "up" faces the viewer: 0 seen from the
 * side, 1 seen from straight above. Drawn as the solid it is: a flattened
 * hull, a glass dome on top, lights round the rim.
 */
function drawSaucer(ctx: CanvasRenderingContext2D, glow: HTMLCanvasElement, W: number, t: number, alpha: number, halo: number, nz: number) {
  const s = Math.sqrt(Math.max(0, 1 - nz * nz))
  // the outline of the hull, a flattened sphere: as wide as it is, as deep
  // as its rim circle seen at a slant plus its thickness seen from the side
  const hy = Math.hypot(W * nz, W * HULL * s)
  ctx.save()
  ctx.globalAlpha = alpha * halo
  ctx.globalCompositeOperation = 'lighter'
  const gh = W * (1.7 + 0.9 * nz)
  ctx.drawImage(glow, -W * 2.6, -gh, W * 5.2, gh * 2)
  ctx.drawImage(glow, -W * 1.3, -gh / 2, W * 2.6, gh)
  ctx.globalAlpha = alpha
  ctx.globalCompositeOperation = 'source-over'
  // the hull: lit from above, its top showing more the more it is seen from above
  const hull = ctx.createLinearGradient(0, -hy, 0, hy)
  hull.addColorStop(0, '#e9eef2')
  hull.addColorStop(0.5, nz > 0.6 ? '#b4bdc6' : '#8d98a3')
  hull.addColorStop(1, nz > 0.6 ? '#7c8792' : '#353c44')
  ctx.beginPath()
  ctx.ellipse(0, 0, W, hy, 0, 0, TAU)
  ctx.fillStyle = hull
  ctx.fill()
  ctx.strokeStyle = 'rgba(0,0,0,0.35)'
  ctx.lineWidth = Math.max(0.6, W * 0.025)
  ctx.stroke()
  // the rim: the near half of the edge circle
  ctx.beginPath()
  ctx.ellipse(0, 0, W * 0.97, W * 0.97 * nz, 0, 0, Math.PI)
  ctx.strokeStyle = 'rgba(255,255,255,0.28)'
  ctx.lineWidth = Math.max(0.6, W * 0.03)
  ctx.stroke()
  // the belly light, seen only from low down
  const belly = 1 - nz * 2.5
  if (belly > 0) {
    ctx.globalAlpha = alpha * belly
    ctx.beginPath()
    ctx.ellipse(0, W * HULL * s * 0.75, W * 0.3, W * 0.07, 0, 0, TAU)
    ctx.fillStyle = 'rgba(170,255,220,0.8)'
    ctx.fill()
    ctx.globalAlpha = alpha
  }
  // running lights round the rim; the far ones hide behind the hull
  for (let i = 0; i < 10; i++) {
    const a = (i / 10) * TAU + t * 2.4
    if (Math.sin(a) * s < -0.05) continue
    const on = (i + Math.floor(t * 6)) % 3 === 0
    ctx.beginPath()
    ctx.arc(Math.cos(a) * W * 0.84, Math.sin(a) * W * 0.84 * nz + W * 0.03 * s, Math.max(0.8, W * 0.065), 0, TAU)
    ctx.fillStyle = on ? '#fff4b8' : '#76e3bd'
    ctx.fill()
  }
  // the glass dome: half a sphere standing on the hull, so its outline is
  // the upper half of a circle and the near half of its base ring
  const by = -W * DOME_UP * s
  const rd = W * DOME
  const dome = ctx.createRadialGradient(-rd * 0.35, by - rd * 0.55, rd * 0.08, 0, by - rd * 0.3, rd * 1.25)
  dome.addColorStop(0, 'rgba(225,255,242,0.97)')
  dome.addColorStop(1, 'rgba(70,190,160,0.82)')
  ctx.beginPath()
  ctx.arc(0, by, rd, Math.PI, TAU)
  ctx.ellipse(0, by, rd, rd * nz, 0, 0, Math.PI)
  ctx.closePath()
  ctx.fillStyle = dome
  ctx.fill()
  ctx.strokeStyle = 'rgba(0,0,0,0.25)'
  ctx.lineWidth = Math.max(0.5, W * 0.02)
  ctx.stroke()
  ctx.restore()
}


interface Props {
  nodes: MapNode[]
  points: MapPoint[]
  /** Live events, newest first. */
  events: MapEvent[]
  /** Events just let out (by key): each runs along its arc once. */
  fresh?: Set<string>
  mode: 'globe' | 'flat'
  /** Seconds a source counts as active: its arc runs, its feed events fly. */
  liveFor: number
  /** The same for what the nodes connect to: it ages sooner. */
  outFor: number
  /** Points fade as their last event gets older (the map shows only active sources). */
  fade: boolean
  /** Where unwanted traffic came from over the heat days. */
  heat: HeatCell[]
  visual: MapVisual
  /** Orbital elements of the ISS (null: none to show). */
  iss?: { line1: string; line2: string } | null
  /** Fly to a place; a new key starts a new flight. */
  focus?: { lon: number; lat: number; key: number }
  /** A place to point at for a while: rings, a label and a run to its node. */
  mark?: { lon: number; lat: number; kind: MapKind; label: string; node?: string; key: number }
  selected?: MapItem | null
  onSelect: (item: MapItem | null) => void
  renderTip: (item: MapItem) => React.ReactNode
}

interface World {
  land: GeoPermissibleObjects
  borders: GeoPermissibleObjects
}

let worldCache: Promise<World> | null = null

function loadWorld(): Promise<World> {
  worldCache ??= fetch(worldUrl)
    .then((r) => (r.ok ? (r.json() as Promise<Topology<{ countries: GeometryCollection }>>) : Promise.reject(new Error(String(r.status)))))
    .then((topo) => ({
      land: feature(topo, topo.objects.countries),
      borders: mesh(topo, topo.objects.countries, (a, b) => a !== b),
    }))
    .catch((e) => {
      worldCache = null // the next visit tries again
      throw e
    })
  return worldCache
}

const graticule = geoGraticule10()
const SPHERE = { type: 'Sphere' } as const

/** Reads the colours the canvas needs from the CSS tokens. */
function readColors() {
  const cs = getComputedStyle(document.documentElement)
  const v = (n: string, d: string) => cs.getPropertyValue(n).trim() || d
  return {
    sea: v('--map-sea', '#0f1317'),
    land: v('--map-land', '#232b32'),
    border: v('--map-border', '#313b44'),
    chalk: v('--map-chalk', '#e8e3d6'),
    ash: v('--map-ash', '#8c959d'),
    font: v('--ui', 'system-ui, sans-serif'),
  }
}

/** A stable 0..1 number for a string: spreads the tracers apart. */
function hash01(s: string) {
  let h = 2166136261
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619)
  return ((h >>> 0) % 10000) / 10000
}

/** A colour moved part of the way to white (the hot core of a light). */
function towardWhite(hex: string, t: number) {
  const m = /^#([0-9a-f]{6})$/i.exec(hex)
  if (!m) return hex
  const n = parseInt(m[1], 16)
  const ch = (v: number) => Math.round(v + (255 - v) * t)
  return `rgb(${ch(n >> 16)}, ${ch((n >> 8) & 255)}, ${ch(n & 255)})`
}

/** The same, as a hex colour. */
function lighter(hex: string, t: number) {
  const n = parseInt(hex.slice(1), 16)
  const ch = (v: number) =>
    Math.round(v + (255 - v) * t)
      .toString(16)
      .padStart(2, '0')
  return `#${ch(n >> 16)}${ch((n >> 8) & 255)}${ch(n & 255)}`
}
const pales = new Map<string, string>()

function withAlpha(hex: string, a: number) {
  const m = /^#([0-9a-f]{6})$/i.exec(hex)
  if (!m) return hex
  const n = parseInt(m[1], 16)
  return `rgba(${n >> 16}, ${(n >> 8) & 255}, ${n & 255}, ${a})`
}

const ARC_N = 48 // segments of an arc
// The busiest arcs of a layer. The nodes' own connections are many and say
// little one by one.
const MAX_ARCS: Record<MapKind, number> = { crowdsec: 120, guard: 120, list: 120, client: 120, out: 60 }
// Lights run on the busiest and freshest arcs only, the rest show as quiet
// lines. Between places close on screen a few lights are enough: more of
// them run into one bright patch.
const SHORT = 220 // pixels: an arc shorter than this is a short one
const TOUCH = 24 // shorter than this the point stands next to its node: no arc
const LONG_LIT = { all: 64, kind: 24, lane: 2 }
const SHORT_LIT = { all: 14, kind: 5, lane: 1 }
const SHORT_FLASHES = 5
const ARCS_A_STROKE = 24
const SHAPES_A_PATH = 40
const BURST_TRAVEL = 1.8 // seconds along the arc
const BURST_RIPPLE = 1.4
// Only events this fresh fly (on opening, and when a layer comes back on):
// later ones fly as they come.
const REPLAY_FOR = 3 * 60
const TAU = Math.PI * 2

// ---- projection -----------------------------------------------------------

/**
 * The view of one frame, for projecting by hand: the same maths as d3's
 * orthographic and Natural Earth projections with their rotation, without
 * arrays and calls for every point (hundreds of arcs by fifty points a
 * frame).
 */
interface View {
  globe: boolean
  cx: number
  cy: number
  R: number
  w: number
  cl: number
  sl: number
  cp: number
  sp: number
  lam: number
}

// The result of the last projection.
let PX = 0
let PY = 0
let PZ = 0 // depth on the globe: > 0 on the near side

function neA(p: number) {
  const p2 = p * p
  return 0.8707 + p2 * (-0.131979 + p2 * (-0.013791 + p2 * p2 * p2 * (0.003971 - 0.001529 * p2)))
}
function neY(p: number) {
  const p2 = p * p
  const p4 = p2 * p2
  return p * (1.007226 + p2 * (0.015085 + p4 * (-0.044475 + 0.028874 * p2 - 0.005916 * p4)))
}

/** A point of the globe as a unit vector, at a height: whether it is seen. */
function projXYZ(v: View, x: number, y: number, z: number, lift: number) {
  const x1 = x * v.cl - y * v.sl
  const y1 = x * v.sl + y * v.cl
  const xr = x1 * v.cp - z * v.sp
  const zr = z * v.cp + x1 * v.sp
  const k = 1 + lift
  PX = v.cx + y1 * v.R * k
  PY = v.cy - zr * v.R * k
  PZ = xr
  return xr >= 0 || k * Math.sqrt(Math.max(0, 1 - xr * xr)) >= 1
}

/** A place in radians at a height: whether it is seen. */
function projRad(v: View, lon: number, lat: number, lift: number) {
  if (v.globe) {
    const c = Math.cos(lat)
    return projXYZ(v, c * Math.cos(lon), c * Math.sin(lon), Math.sin(lat), lift)
  }
  let l = lon + v.lam
  l -= TAU * Math.floor((l + Math.PI) / TAU)
  PX = v.cx + l * neA(lat) * v.R
  PY = v.cy - neY(lat) * v.R - lift * v.R * 0.9
  PZ = 1
  return true
}

/** A place in degrees on the near side (with a small margin), flat: always. */
function projFront(v: View, ll: LonLat) {
  return projRad(v, ll[0] * RAD, ll[1] * RAD, 0) && (!v.globe || PZ > 0.02)
}

/**
 * How something flying level from one place to another lies on screen: its
 * right side and its nose as the axes of a canvas transform. It keeps to the
 * globe, not to the screen, so it leans over towards the edge; never so far
 * that nothing is left of it.
 */
function level(v: View, from: LonLat, to: LonLat): [number, number, number, number] {
  const p = unit(to[0], to[1])
  const q = unit(from[0], from[1])
  const k = p[0] * q[0] + p[1] * q[1] + p[2] * q[2]
  let nose = [p[0] * k - q[0], p[1] * k - q[1], p[2] * k - q[2]]
  const len = Math.hypot(nose[0], nose[1], nose[2]) || 1
  nose = nose.map((a) => a / len)
  if (!v.globe) {
    const east = nose[1] * Math.cos(to[0] * RAD) - nose[0] * Math.sin(to[0] * RAD)
    const north = nose[2] / Math.max(0.01, Math.cos(to[1] * RAD))
    return [north, east, east, -north]
  }
  const side = [nose[1] * p[2] - nose[2] * p[1], nose[2] * p[0] - nose[0] * p[2], nose[0] * p[1] - nose[1] * p[0]]
  projXYZ(v, p[0], p[1], p[2], 0)
  const f = PZ // 1 in the middle of the globe, 0 at its edge
  const out = Math.hypot(PX - v.cx, PY - v.cy) || 1
  const nx = (PX - v.cx) / out
  const ny = (PY - v.cy) / out
  const axis = (d: number[]) => {
    projXYZ(v, d[0], d[1], d[2], 0)
    const x = (PX - v.cx) / v.R
    const y = (PY - v.cy) / v.R
    const flat = x * nx + y * ny // its part towards the edge, as foreshortened
    const more = (flat * f - PZ * (out / v.R)) * Math.max(f, 0.45) - flat
    return [x + nx * more, y + ny * more]
  }
  const [a, b] = axis(side)
  const [c, d] = axis(nose)
  return [a, b, c, d]
}

/** A great-circle arc between two places, lifted in the middle. */
interface Path {
  n: number
  xyz: Float32Array
  ll: Float32Array // radians
  lift: Float32Array
  sx: Float32Array
  sy: Float32Array
  ok: Uint8Array
  at: number // the frame it was projected for
}

/** How high an arc goes: short ones stay low, so they do not bulge. */
const arcLift = (angle: number) => Math.min(0.32, 0.05 + angle * 0.16, angle * 0.35)

/** An arc for the video card. */
function makeBow(from: LonLat, to: LonLat): Bow {
  const [ax, ay, az] = unit(from[0], from[1])
  const [bx, by, bz] = unit(to[0], to[1])
  const angle = geoDistance(from, to)
  return { ax, ay, az, bx, by, bz, angle, lift: arcLift(angle) }
}

function makePath(from: LonLat, to: LonLat, n = ARC_N): Path {
  const it = geoInterpolate(from, to)
  const lift = arcLift(geoDistance(from, to))
  const p: Path = {
    n,
    xyz: new Float32Array((n + 1) * 3),
    ll: new Float32Array((n + 1) * 2),
    lift: new Float32Array(n + 1),
    sx: new Float32Array(n + 1),
    sy: new Float32Array(n + 1),
    ok: new Uint8Array(n + 1),
    at: -1,
  }
  for (let i = 0; i <= n; i++) {
    const [lon, lat] = it(i / n)
    p.ll[i * 2] = lon * RAD
    p.ll[i * 2 + 1] = lat * RAD
    p.xyz.set(unit(lon, lat), i * 3)
    p.lift[i] = Math.sin((Math.PI * i) / n) * lift
  }
  return p
}

function projectPath(p: Path, v: View, frame: number) {
  if (p.at === frame) return
  p.at = frame
  for (let i = 0; i <= p.n; i++) {
    const seen = v.globe ? projXYZ(v, p.xyz[i * 3], p.xyz[i * 3 + 1], p.xyz[i * 3 + 2], p.lift[i]) : projRad(v, p.ll[i * 2], p.ll[i * 2 + 1], p.lift[i])
    p.sx[i] = PX
    p.sy[i] = PY
    p.ok[i] = seen ? 1 : 0
  }
}

/** Whether segment i can be drawn: both ends seen, no jump across the flat map. */
function segOK(p: Path, v: View, i: number) {
  return p.ok[i] === 1 && p.ok[i + 1] === 1 && (v.globe || Math.abs(p.sx[i + 1] - p.sx[i]) < v.w * 0.4)
}

/** The point at u (0..1) along a projected path into PX, PY. */
function pathAt(p: Path, v: View, u: number) {
  const f = Math.max(0, Math.min(1, u)) * p.n
  const i = Math.min(p.n - 1, Math.floor(f))
  if (!segOK(p, v, i)) return false
  const t = f - i
  PX = p.sx[i] + (p.sx[i + 1] - p.sx[i]) * t
  PY = p.sy[i] + (p.sy[i + 1] - p.sy[i]) * t
  return true
}

/** Adds the seen parts of a projected path to the current canvas path. */
function tracePath(ctx: CanvasRenderingContext2D, p: Path, v: View) {
  let pen = false
  for (let i = 0; i < p.n; i++) {
    if (!segOK(p, v, i)) {
      pen = false
      continue
    }
    if (!pen) ctx.moveTo(p.sx[i], p.sy[i])
    ctx.lineTo(p.sx[i + 1], p.sy[i + 1])
    pen = true
  }
}

interface Arc {
  id: string
  pk: string // the point it comes from: kind|lat|lon
  kind: MapKind
  from: LonLat
  to: LonLat
  bow: Bow
  path: Path | null // worked out only without a video card
  crowd: number // arcs that run side by side with it on screen, itself included
  weight: number // 0..1 among its kind, as drawn: eases to target
  target: number
  phase: number
  period: number
  // seconds into the current run of the light: a run takes period, then
  // the light rests longer and longer as the source gets older
  clock: number
  last: number // ms, the newest event behind the arc
  lit: boolean // among the arcs that get lights
  on: boolean // its light runs this cycle (changes only between runs)
}

interface Burst {
  kind: MapKind
  from: LonLat
  to: LonLat | null
  bow: Bow | null
  path: Path | null
  start: number
  /** Whether it runs along its arc: known when it starts. */
  runs?: boolean
}

function makeBurst(kind: MapKind, from: LonLat, to: LonLat | null, start: number): Burst {
  return { kind, from, to, bow: to && makeBow(from, to), path: null, start }
}

/** Where the name of a node stands: which spot, and how far it has moved there. '' holds when they were last arranged. */
interface Tag {
  spot: number
  x: number
  y: number
  since: number
  hidden?: boolean
}

interface Hit {
  x: number
  y: number
  r: number
  item: MapItem
}

/** The layers in the order they are drawn: attacks on top. */
const KINDS: MapKind[] = ['out', 'client', 'list', 'guard', 'crowdsec']

const pointKey = (p: MapPoint) => `${p.kind}|${p.lat}|${p.lon}`
const eventKey = (e: MapEvent) => `${e.kind}|${e.node}|${e.ip}|${e.at}`

function makeArc(id: string, pk: string, kind: MapKind, from: LonLat, to: LonLat, weight: number, last: number): Arc {
  return {
    id,
    pk,
    kind,
    from,
    to,
    bow: makeBow(from, to),
    path: null,
    crowd: 1,
    weight,
    target: weight,
    phase: hash01(id),
    clock: 0,
    // busier arcs run a little faster
    period: 3.4 - weight * 1.4,
    last,
    lit: true,
    on: true,
  }
}

/**
 * Picks the arcs that get lights: the busiest and freshest live ones, a few
 * for every lane (arcs that run side by side on screen, R pixels being the
 * radius of the globe) and layer. The turn changes now and then, so others
 * get their go.
 */
function pickLit(arcs: Arc[], now: number, lifeOf: (k: MapKind) => number, R: number) {
  const cell = 48 / R
  const spot = (x: number, y: number, z: number) => `${Math.round(x / cell)},${Math.round(y / cell)},${Math.round(z / cell)}`
  const lanes = new Map<string, number>()
  const live: { a: Arc; lane: string; score: number }[] = []
  const turn = Math.floor(now / 12000)
  for (const a of arcs) {
    a.lit = false
    a.crowd = 1
    const age = (now - a.last) / 1000 / lifeOf(a.kind)
    if (age >= 1 || a.bow.angle * R < TOUCH) continue
    const f = spot(a.bow.ax, a.bow.ay, a.bow.az)
    const t = spot(a.bow.bx, a.bow.by, a.bow.bz)
    const lane = f < t ? `${f}|${t}` : `${t}|${f}`
    lanes.set(lane, (lanes.get(lane) || 0) + 1)
    live.push({ a, lane, score: a.target + 1 - age + 0.6 * hash01(`${turn}${a.id}`) })
  }
  live.sort((x, y) => y.score - x.score)
  const used = new Map<string, number>()
  const take = (key: string, max: number) => (used.get(key) || 0) < max
  for (const { a, lane } of live) {
    a.crowd = lanes.get(lane)!
    const short = a.bow.angle * R < SHORT
    const cap = short ? SHORT_LIT : LONG_LIT
    const keys = [`${short}`, `${short}${a.kind}`, lane]
    if (!take(keys[0], cap.all) || !take(keys[1], cap.kind) || !take(keys[2], cap.lane)) continue
    a.lit = true
    for (const k of keys) used.set(k, (used.get(k) || 0) + 1)
  }
}

// ---- names of the nodes ---------------------------------------------------------

type Box = [number, number, number, number]

/**
 * The spots around a node where its name may stand, the best first: right
 * and left of it, then round it, then further out with a thin lead.
 */
const SPOTS = (() => {
  const out: { dx: number; dy: number; far: boolean }[] = []
  const ring = (d: number, angles: number[]) => {
    for (const a of angles) out.push({ dx: Math.cos(a * RAD) * d, dy: Math.sin(a * RAD) * d, far: d > 20 })
  }
  ring(11, [0, 180])
  ring(16, [35, -35, 145, -145, 90, -90])
  for (const d of [22, 30, 40, 52, 66, 82]) ring(d, [0, 180, 25, -25, 155, -155, 50, -50, 130, -130, 75, -75, 105, -105])
  return out
})()

/** The box of a name w wide at a spot: the text begins at its left edge + 2. */
function spotBox(i: number, x: number, y: number, w: number): Box {
  const { dx, dy } = SPOTS[i]
  const c = dx / Math.hypot(dx, dy)
  const left = x + dx - (c > 0.4 ? 0 : c < -0.4 ? w : w / 2)
  return [left - 2, y + dy - 8, left + w + 2, y + dy + 8]
}

const touches = (a: Box, b: Box, gap: number) => a[0] - gap < b[2] && a[2] + gap > b[0] && a[1] - gap < b[3] && a[3] + gap > b[1]

/** How far a place is from a box. */
const apart = (b: Box, x: number, y: number) => Math.hypot(Math.max(b[0] - x, 0, x - b[2]), Math.max(b[1] - y, 0, y - b[3]))

/** How far a place is from the piece of a line a-b. */
function toSegment(x: number, y: number, ax: number, ay: number, bx: number, by: number) {
  const dx = bx - ax
  const dy = by - ay
  const k = Math.max(0, Math.min(1, ((x - ax) * dx + (y - ay) * dy) / (dx * dx + dy * dy || 1)))
  return Math.hypot(x - ax - k * dx, y - ay - k * dy)
}

interface Named {
  id: string
  x: number
  y: number
  w: number
}

const BAD = 150 // from here on a name covers something
const DEAR = 10 // a name this dear stands far out or in the way

/**
 * Puts the names of the nodes so that none covers another name or a node,
 * and each is plainly the name of its own node. Every spot has a price (far
 * from the node, towards its neighbours, across a lead). Names move to
 * cheaper spots in turns; where that leaves one far out, it takes a near
 * spot and its neighbours look for new ones. A name keeps its spot while it
 * is fine, so nothing jumps as the globe turns. What fits nowhere is left
 * out: it shows on hover.
 */
function placeNames(list: Named[], tags: Map<string, Tag>, t: number, w: number, h: number) {
  const ids = new Set(list.map((n) => n.id))
  for (const id of tags.keys()) if (id && !ids.has(id)) tags.delete(id)
  const n = list.length
  const S = SPOTS.length
  const boxes: Box[] = new Array(n * S)
  const own = new Float64Array(n * S).fill(-1) // what a spot costs by itself
  const boxOf = (i: number, spot: number) => (boxes[i * S + spot] ||= spotBox(spot, list[i].x, list[i].y, list[i].w))
  // does the lead of a (to its name c) run over the box b
  const across = (b: Box, a: Named, c: Box) => {
    const ex = Math.max(c[0], Math.min(c[2], a.x))
    const ey = Math.max(c[1], Math.min(c[3], a.y))
    for (let k = 1; k <= 5; k++) {
      const x = a.x + ((ex - a.x) * k) / 6
      const y = a.y + ((ey - a.y) * k) / 6
      if (x > b[0] - 2 && x < b[2] + 2 && y > b[1] - 2 && y < b[3] + 2) return true
    }
    return false
  }
  const alone = (i: number, spot: number) => {
    const at = i * S + spot
    if (own[at] >= 0) return own[at]
    const a = list[i]
    const b = boxOf(i, spot)
    if (b[0] < 0 || b[1] < 0 || b[2] > w || b[3] > h) return (own[at] = 1000)
    const { dx, dy, far } = SPOTS[spot]
    const d = Math.hypot(dx, dy)
    const gap = apart(b, a.x, a.y)
    const ex = Math.max(b[0], Math.min(b[2], a.x))
    const ey = Math.max(b[1], Math.min(b[3], a.y))
    let sum = spot < 2 ? spot : far ? 4 + (gap * gap) / 50 : 3
    for (let k = 0; k < n; k++) {
      if (k === i) continue
      const o = list[k]
      const od = Math.hypot(o.x - a.x, o.y - a.y) || 1
      if (od < 80) sum += (3 * Math.max(0, (dx * (o.x - a.x) + dy * (o.y - a.y)) / (d * od)) * (80 - od)) / 80
      if (b[0] < o.x + 8 && b[2] > o.x - 8 && b[1] < o.y + 8 && b[3] > o.y - 8) sum += BAD
      else if (apart(b, o.x, o.y) < gap + 3) sum += far ? 4 : 10
      if (far && toSegment(o.x, o.y, a.x, a.y, ex, ey) < 9) sum += 15
    }
    return (own[at] = sum)
  }
  // what two names cost each other
  const pair = (i: number, si: number, k: number, sk: number) => {
    const b = boxOf(i, si)
    const c = boxOf(k, sk)
    let sum = touches(b, c, 0) ? BAD : 0
    if (SPOTS[si].far && across(c, list[i], b)) sum += 20
    if (SPOTS[sk].far && across(b, list[k], c)) sum += 20
    return sum
  }
  const price = (i: number, spot: number, spots: number[], most = Infinity) => {
    let sum = alone(i, spot)
    for (let k = 0; k < n && sum < most; k++) if (k !== i && spots[k] >= 0) sum += pair(i, spot, k, spots[k])
    return sum
  }
  const total = (spots: number[]) => {
    let sum = 0
    for (let i = 0; i < n; i++) {
      sum += spots[i] < 0 ? 2 * BAD : alone(i, spots[i])
      for (let k = i + 1; k < n; k++) if (spots[i] >= 0 && spots[k] >= 0) sum += pair(i, spots[i], k, spots[k])
    }
    return sum
  }
  /** The cheapest spot of a name among the others; its own is `stay` cheaper. */
  const cheapest = (i: number, spots: number[], stay: number) => {
    let best = spots[i]
    let least = best < 0 ? 1e9 : price(i, best, spots) - stay
    for (let k = 0; k < S; k++) {
      if (k === spots[i] || alone(i, k) >= least) continue
      const p = price(i, k, spots, least)
      if (p < least - 0.01) {
        least = p
        best = k
      }
    }
    return best
  }
  // names move to cheaper spots in turns until none wants to
  const settle = (spots: number[], stay: number) => {
    for (let pass = 0, moved = true; pass < 4 && moved; pass++) {
      moved = false
      for (let i = 0; i < n; i++) {
        const best = cheapest(i, spots, stay)
        if (best !== spots[i]) moved = true
        spots[i] = best
      }
    }
    return spots
  }
  // a dear name takes a near spot, whoever stands there moves on
  const improve = (spots: number[]) => {
    let sum = total(spots)
    for (let round = 0; round < 5; round++) {
      const before = sum
      const dear = spots.map((spot, i) => ({ i, p: spot < 0 ? 2 * BAD : price(i, spot, spots) })).filter((x) => x.p > DEAR)
      dear.sort((x, y) => y.p - x.p)
      for (const { i } of dear.slice(0, 8)) {
        const near = SPOTS.map((_, k) => k).filter((k) => k !== spots[i] && alone(i, k) < DEAR * 2.5)
        near.sort((x, y) => alone(i, x) - alone(i, y))
        for (const spot of near.slice(0, 12)) {
          const next = [...spots]
          next[i] = spot
          const queue = next.map((_, k) => k).filter((k) => k !== i && next[k] >= 0 && pair(i, spot, k, next[k]) > 0)
          for (let q = 0; q < queue.length && q < 16; q++) {
            const k = queue[q]
            const to = cheapest(k, next, 0)
            if (to === next[k]) continue
            next[k] = to
            for (let o = 0; o < n; o++) if (o !== i && o !== k && next[o] >= 0 && pair(k, to, o, next[o]) > 0) queue.push(o)
          }
          const now = total(next)
          if (now < sum - 0.5) {
            sum = now
            spots = next
          }
        }
      }
      if (sum > before - 0.5) break
    }
    return spots
  }
  let spots = list.map((a) => tags.get(a.id)?.spot ?? -1)
  const last = tags.get('')
  // the same picture as at the last look: nothing to do
  const seen = list.reduce((sum, a, i) => sum + (a.x + a.y * 1.7 + a.w) * (i + 1), w + h)
  if (n && (!last || Math.abs(seen - last.x) > 0.5)) {
    const hit = spots.some((spot, i) => spot < 0 || price(i, spot, spots) >= BAD)
    if (t - (last?.since ?? -1e9) > (hit ? 0.25 : 1)) {
      const fresh = improve(settle(new Array<number>(n).fill(-1), 0))
      spots = settle([...spots], hit ? 2 : 6)
      if (total(fresh) < total(spots) - 12) spots = fresh
      tags.set('', { spot: -1, x: seen, y: 0, since: t })
    }
  }
  spots.forEach((spot, i) => {
    const a = list[i]
    if (spot < 0) return
    const tag = tags.get(a.id)
    // what still covers another name goes, the later of the two
    const c = spotBox(spot, a.x, a.y, a.w)
    const bad = spots.some((o, k) => k < i && o >= 0 && touches(c, spotBox(o, list[k].x, list[k].y, list[k].w), -2))
    if (bad) spots[i] = -1
    if (!tag) tags.set(a.id, { spot, x: c[0] - a.x, y: c[1] - a.y, since: t, hidden: bad })
    else {
      tag.spot = spot
      tag.hidden = bad
    }
  })
}

/** Moves markers that would cover each other a little apart. */
function spread(list: { x: number; y: number }[], gap: number) {
  for (let pass = 0; pass < 6; pass++) {
    let moved = false
    for (let i = 0; i < list.length; i++) {
      for (let j = i + 1; j < list.length; j++) {
        const a = list[i]
        const b = list[j]
        let dx = b.x - a.x
        let dy = b.y - a.y
        let d = Math.hypot(dx, dy)
        if (d >= gap - 0.01) continue
        if (d < 0.01) {
          // the same place: apart along a direction of their own
          const ang = (i * 2.4 + j) % TAU
          dx = Math.cos(ang)
          dy = Math.sin(ang)
          d = 1
        }
        const push = (gap - Math.min(d, gap)) / 2 / d
        a.x -= dx * push
        a.y -= dy * push
        b.x += dx * push
        b.y += dy * push
        moved = true
      }
    }
    if (!moved) return
  }
}

const reduceMotion = () => typeof window !== 'undefined' && window.matchMedia('(prefers-reduced-motion: reduce)').matches

export function WorldMap({ nodes, points, events, fresh, mode, liveFor, outFor, fade, heat, visual, iss, focus, mark, selected, onSelect, renderTip }: Props) {
  const wrap = useRef<HTMLDivElement>(null)
  const canvas = useRef<HTMLCanvasElement>(null)
  const glCanvas = useRef<HTMLCanvasElement>(null)
  const [world, setWorld] = useState<World | null>(null)
  const [failed, setFailed] = useState(false)
  const [tip, setTip] = useState<{ x: number; y: number; item: MapItem } | null>(null)

  // Everything the frame loop reads lives in one ref, so the loop never restarts.
  const st = useRef({
    w: 600,
    h: 420,
    rot: [-40, -40] as LonLat, // projection rotation: the view centre is [-rot[0], -rot[1]]
    zoom: 1,
    panY: 0,
    vel: [0, 0] as LonLat,
    drag: null as null | { x: number; y: number; moved: number },
    // fingers on the map, for a pinch
    touches: new Map<number, { x: number; y: number }>(),
    pinch: 0,
    inside: false,
    lastTouch: 0,
    flight: null as null | { from: LonLat; to: LonLat; start: number },
    arcs: [] as Arc[],
    litAt: 0,
    litR: 0,
    tags: new Map<string, Tag>(),
    pointsVer: 0,
    cost: 0, // of a frame, ms on average
    pace: { at: 0, gap: 16, since: 0, res: 1, was: 0, done: false },
    nodes: [] as MapNode[],
    points: [] as MapPoint[],
    pointLast: new Float64Array(0),
    maxBy: {} as Record<string, number>,
    bursts: [] as Burst[],
    seen: new Set<string>(),
    primed: false,
    mode,
    liveFor,
    outFor,
    fade,
    heat: [] as HeatCell[],
    heatMax: 1,
    heatDots: new Float32Array(0),
    heatVer: 0,
    visible: true,
    visual,
    sat: null as SatRec | null,
    issNow: null as ISSInfo | null,
    issTrail: [] as LonLat[],
    issAt: 0,
    sun: [0, 0] as LonLat,
    sunAt: 0,
    ufo: null as null | { target: LonLat; start: number; side: number },
    mark: null as null | { at: LonLat; kind: MapKind; label: string; start: number },
    lastDraw: 0,
    lastT: 0,
    selected: null as MapItem | null,
    colors: readColors(),
    centred: false,
    // what the last frame showed, for pointing at things between frames
    view: null as View | null,
    heatShown: false,
    nodeXY: [] as Hit[],
    extraHits: [] as Hit[],
  })

  useEffect(() => {
    loadWorld().then(setWorld, () => setFailed(true))
  }, [])

  useEffect(() => {
    st.current.mode = mode
    st.current.zoom = 1
    st.current.panY = 0
  }, [mode])
  useEffect(() => {
    st.current.liveFor = liveFor
    st.current.outFor = Math.min(outFor, liveFor)
    st.current.fade = fade
  }, [liveFor, outFor, fade])
  useEffect(() => {
    st.current.heat = heat
    st.current.heatMax = Math.max(1, ...heat.map((h) => h.ips))
    st.current.heatDots = heatCloud(heat)
    st.current.heatVer++
  }, [heat])

  // Nothing is drawn while the map is scrolled away.
  useEffect(() => {
    const el = wrap.current
    if (!el || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(([e]) => {
      st.current.visible = e.isIntersecting
    })
    io.observe(el)
    return () => io.disconnect()
  }, [])
  useEffect(() => {
    st.current.visual = visual
  }, [visual])
  useEffect(() => {
    try {
      st.current.sat = iss ? twoline2satrec(iss.line1, iss.line2) : null
    } catch {
      st.current.sat = null
    }
    st.current.issAt = 0
  }, [iss])
  useEffect(() => {
    st.current.selected = selected || null
  }, [selected])

  // Data → arcs.
  useEffect(() => {
    const s = st.current
    s.nodes = nodes
    s.points = points
    s.pointsVer++
    s.pointLast = Float64Array.from(points, (p) => Date.parse(p.last) || 0)
    const maxBy: Record<string, number> = {}
    for (const p of points) maxBy[p.kind] = Math.max(maxBy[p.kind] || 1, p.n)
    s.maxBy = maxBy
    const at = new Map(nodes.filter((n) => n.placed).map((n) => [n.id, [n.lon, n.lat] as LonLat]))
    // New data must not restart the lights: an arc that was there keeps its
    // path, speed and the place of its light, and eases to its new weight.
    const old = new Map(s.arcs.map((a) => [a.id, a]))
    const arcs: Arc[] = []
    // One arc per place and node it hit: a place shared by many nodes is
    // one point with an arc to each.
    for (const kind of KINDS) {
      const pairs = points
        .filter((p) => p.kind === kind)
        .flatMap((p) => (p.nodes?.length ? p.nodes : [{ name: p.node, count: p.n }]).map((n) => ({ p, node: n.name, n: n.count })))
        .filter((x) => at.has(x.node))
        .sort((a, b) => b.n - a.n)
        .slice(0, MAX_ARCS[kind])
      const max = Math.max(1, ...pairs.map((x) => x.n))
      for (const { p, node, n } of pairs) {
        const to = at.get(node)!
        const place: LonLat = [p.lon, p.lat]
        if (Math.abs(p.lon - to[0]) < 0.05 && Math.abs(p.lat - to[1]) < 0.05) continue
        const id = `${kind}|${node}|${p.lat}|${p.lon}|${to[0]}|${to[1]}`
        const weight = Math.sqrt(n / max)
        const last = Date.parse(p.last) || 0
        const o = old.get(id)
        if (o) {
          o.target = weight
          o.last = last
          o.pk = pointKey(p)
          arcs.push(o)
        } else {
          arcs.push(makeArc(id, pointKey(p), kind, kind === 'out' ? to : place, kind === 'out' ? place : to, weight, last))
        }
      }
    }
    s.arcs = arcs
    s.litAt = 0
    // The first data centres the view on the nodes (their middle on the
    // sphere, so nodes on both sides of the 180th meridian do not average
    // out to the other side of the world).
    const placed = nodes.filter((n) => n.placed)
    if (!s.centred && placed.length) {
      let x = 0
      let y = 0
      let z = 0
      for (const n of placed) {
        const u = unit(n.lon, n.lat)
        x += u[0]
        y += u[1]
        z += u[2]
      }
      const len = Math.hypot(x, y, z)
      const [lon, lat] = len > 0.2 ? [Math.atan2(y, x) / RAD, Math.asin(z / len) / RAD] : [placed[0].lon, placed[0].lat]
      s.rot = [-lon, -Math.max(-60, Math.min(60, lat)) * 0.8]
      s.centred = true
    }
  }, [nodes, points])

  // A new event in the feed flies along its arc once, however late its
  // node reported it. On opening only the last few minutes fly (spread
  // out), so old events never look like a live attack; a hidden layer that
  // comes back on brings no flights.
  const freshRef = useRef(fresh)
  freshRef.current = fresh
  useEffect(() => {
    const s = st.current
    const at = new Map(nodes.filter((n) => n.placed).map((n) => [n.id, [n.lon, n.lat] as LonLat]))
    const now = performance.now() / 1000
    const first = !s.primed
    const within = Math.min(REPLAY_FOR, s.liveFor) * 1000
    const justOut = freshRef.current
    const flying = events.filter((e) => {
      const k = eventKey(e)
      if (s.seen.has(k)) return false
      return first || !justOut ? Date.now() - Date.parse(e.at) < within : justOut.has(k)
    })
    flying
      .slice(0, 40)
      .reverse()
      .forEach((e, i) => {
        const to = at.get(e.node) || null
        const from: LonLat = [e.lon, e.lat]
        s.bursts.push(makeBurst(e.kind, from, to, now + (first ? i * 0.45 : i * 0.25)))
      })
    // Only what is listed now can come again: the set stays small.
    s.seen = new Set(events.map(eventKey))
    s.primed = true
    // Never more flashes at once than the settings allow.
    if (s.bursts.length > s.visual.maxBursts) s.bursts = s.bursts.slice(-s.visual.maxBursts)
  }, [events, nodes])

  // Point at a place: after the flight, rings and a label, and a run along
  // the arc to the node it hit.
  useEffect(() => {
    const s = st.current
    if (!mark) {
      s.mark = null
      return
    }
    const now = performance.now() / 1000
    const from: LonLat = [mark.lon, mark.lat]
    s.mark = { at: from, kind: mark.kind, label: mark.label, start: now }
    const n = mark.node ? s.nodes.find((x) => x.id === mark.node && x.placed) : undefined
    if (n) {
      s.bursts.push({ ...makeBurst(mark.kind, from, [n.lon, n.lat], now + 0.8), runs: true })
    }
  }, [mark])

  // Fly to a place.
  useEffect(() => {
    if (!focus) return
    const s = st.current
    s.flight = { from: [...s.rot] as LonLat, to: [-focus.lon, s.mode === 'globe' ? -focus.lat * 0.8 : 0], start: performance.now() / 1000 }
    s.vel = [0, 0]
  }, [focus])

  // Size.
  useEffect(() => {
    const el = wrap.current
    if (!el) return
    const ro = new ResizeObserver(([e]) => {
      st.current.w = Math.max(280, Math.round(e.contentRect.width))
      st.current.h = Math.max(260, Math.round(e.contentRect.height))
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  // The frame loop. The video card draws the globe (sea, land, night, city
  // lights, the heat) and what runs over it (arcs, lights, points); names,
  // nodes and rare sights go on a canvas on top. Without a video card all of
  // it goes on that canvas, the globe as vectors redrawn when the view
  // turned by about a pixel. 60 frames a second or more (20 in economy),
  // none while unseen.
  useEffect(() => {
    if (!world) return
    const cv = canvas.current!
    const ctx = cv.getContext('2d')!
    const baseCv = document.createElement('canvas')
    const bctx = baseCv.getContext('2d')!
    let gl: GlobeGL | null = null
    try {
      gl = glCanvas.current ? GlobeGL.create(glCanvas.current) : null
      gl?.first(() => {
        gl!.bakeLines(world.land, world.borders)
        gl!.setCities(CITIES)
      })
    } catch {
      gl = null
    }
    let glShown = false
    let heatVer = -1
    let raf = 0
    let frameNo = 0
    const still = reduceMotion()
    const lightSprite = makeSprite('rgba(255,214,140,0.95)', 32)
    const coreSprite = makeSprite('rgba(255,240,204,1)', 16)
    // The heat in one warm hue: overlapping dots add up towards white-hot.
    const dotSprite = makeDot('rgba(255,118,72,1)')
    const haloSprite = makeSprite('rgba(255,84,60,0.55)', 64)
    const ufoGlow = makeSprite('rgba(140,255,205,0.85)', 64)
    const sights = new Sights()
    const curtain = makeCurtain()
    const auroraGlow = makeSprite('rgba(90, 255, 170, 0.8)', 32)
    const glows = new Map<string, HTMLCanvasElement>()
    const glowOf = (col: string) => {
      let g = glows.get(col)
      if (!g) {
        if (glows.size > 40) glows.clear() // shades of a colour being picked
        g = makeSprite(withAlpha(col, 0.9), 48)
        glows.set(col, g)
      }
      return g
    }
    const rgb = (() => {
      const c = st.current.colors
      return { sea: cssRGB(c.sea), land: cssRGB(c.land), border: cssRGB(c.border), chalk: cssRGB(c.chalk) }
    })()
    let baseAt = { r0: NaN, r1: NaN, zoom: 0, panY: 0, w: 0, h: 0, dpr: 0, bdpr: 0, globe: false, key: '' }
    let baseMs = 0
    const groups = new Map<string, Arc[]>()
    let pointsKey = ''
    const rgbs = new Map<string, [number, number, number]>()
    const rgbOf = (col: string) => {
      let v = rgbs.get(col)
      if (!v) {
        if (rgbs.size > 60) rgbs.clear()
        rgbs.set(col, (v = cssRGB(col)))
      }
      return v
    }

    // When frames come late though the processor has little to do, the video
    // card cannot keep up: what it draws gets coarser in two steps (names and
    // nodes stay sharp). If that changes nothing, the screen itself is slow,
    // and the detail comes back.
    const keepPace = (ms: number) => {
      const s = st.current
      const p = s.pace
      const gap = ms - p.at
      p.at = ms
      if (p.done) return
      if (gap > 250) {
        p.since = ms
        p.gap = 16
        return
      }
      p.gap += (gap - p.gap) * 0.04
      if (ms - p.since < 3000) return
      if (p.was && p.gap > p.was * 0.85) {
        p.res = Math.min(1, p.res + 0.25)
        p.done = true
      } else if (p.gap > 27 && s.cost < 8 && p.res > 0.5) {
        p.was = p.gap
        p.res -= 0.25
        p.since = ms
      } else p.was = 0
    }

    const frame = (ms: number) => {
      raf = requestAnimationFrame(frame)
      const s = st.current
      if (!s.visible || document.hidden) return
      try {
        if (gl && !gl.ready(ms)) return
      } catch {
        gl = null
      }
      keepPace(ms)
      const c = s.colors
      const t = ms / 1000
      const v = s.visual
      const interacting = !!s.drag || s.pinch > 0 || !!s.flight || Math.abs(s.vel[0]) + Math.abs(s.vel[1]) > 0.01
      const moving = interacting || s.bursts.length > 0 || !!s.ufo || !!s.mark || (v.spin && s.mode === 'globe')
      // 60 frames a second, more on a fast screen while a frame is cheap;
      // economy: 20, and once a second while nothing moves.
      const every = v.economy ? (moving ? 50 : 1000) : s.cost < 3 ? 8 : 15
      if (ms - s.lastDraw < every) return
      const began = performance.now()
      const dt = s.lastT ? Math.min(0.25, t - s.lastT) : 0
      s.lastT = t
      s.lastDraw = ms
      frameNo++
      const fancy = !v.economy && !still
      const glowK = v.glow / 100
      const dpr = Math.min(2, window.devicePixelRatio || 1)
      if (cv.width !== Math.round(s.w * dpr) || cv.height !== Math.round(s.h * dpr)) {
        cv.width = baseCv.width = Math.round(s.w * dpr)
        cv.height = baseCv.height = Math.round(s.h * dpr)
        cv.style.width = `${s.w}px`
        cv.style.height = `${s.h}px`
      }
      const globe = s.mode === 'globe'

      // Motion: a flight, inertia, or a slow turn when nobody touches it.
      let spinning = false
      if (s.flight) {
        const k = Math.min(1, (t - s.flight.start) / 0.9)
        const e = k < 0.5 ? 2 * k * k : 1 - (-2 * k + 2) ** 2 / 2
        let dl = s.flight.to[0] - s.flight.from[0]
        dl = ((((dl + 180) % 360) + 360) % 360) - 180
        s.rot = [s.flight.from[0] + dl * e, s.flight.from[1] + (s.flight.to[1] - s.flight.from[1]) * e]
        if (k >= 1) s.flight = null
      } else if (!s.drag && !s.pinch) {
        if (Math.abs(s.vel[0]) + Math.abs(s.vel[1]) > 0.01) {
          // speed is per 1/60 s, whatever the screen's own rate
          const k = dt * 60
          s.rot = [s.rot[0] + s.vel[0] * k, Math.max(-85, Math.min(85, s.rot[1] + s.vel[1] * k))]
          s.vel = [s.vel[0] * 0.93 ** k, s.vel[1] * 0.93 ** k]
        } else if (v.spin && s.mode === 'globe' && !still && !s.inside && performance.now() - s.lastTouch > 3000) {
          s.rot = [s.rot[0] + SPIN_SPEED[v.spinSpeed] * dt, s.rot[1]]
          spinning = true
        }
      }
      // keep the angle small: it only grows while the globe turns
      if (Math.abs(s.rot[0]) > 3600) s.rot = [s.rot[0] % 360, s.rot[1]]

      const w = s.w
      const h = s.h
      // the flat map pans only as far as the zoom lets it
      const panMax = Math.max(0, h * (s.zoom - 1))
      s.panY = Math.max(-panMax, Math.min(panMax, s.panY))
      const proj = globe ? geoOrthographic().clipAngle(90) : geoNaturalEarth1()
      proj.rotate(globe ? [s.rot[0], s.rot[1], 0] : [s.rot[0], 0, 0])
      if (globe) {
        proj.scale(Math.min(w, h) * 0.45 * s.zoom).translate([w / 2, h / 2])
      } else {
        proj.fitSize([w, h], SPHERE)
        proj.scale(proj.scale() * s.zoom).translate([w / 2, h / 2 + s.panY])
      }
      const R = proj.scale()
      const [cx, cy] = proj.translate()
      const view: View = {
        globe,
        cx,
        cy,
        R,
        w,
        cl: Math.cos(s.rot[0] * RAD),
        sl: Math.sin(s.rot[0] * RAD),
        cp: Math.cos((globe ? s.rot[1] : 0) * RAD),
        sp: Math.sin((globe ? s.rot[1] : 0) * RAD),
        lam: s.rot[0] * RAD,
      }
      s.view = view
      const centre: LonLat = [-s.rot[0], globe ? -s.rot[1] : 0]
      const cv3 = unit(centre[0], centre[1])
      const seenFront = (x: number, y: number, z: number, margin: number) => !globe || x * cv3[0] + y * cv3[1] + z * cv3[2] > margin

      if (t - s.sunAt > 30 || !s.sunAt) {
        s.sun = subsolar(new Date())
        s.sunAt = t
      }
      const night = v.nightLights && fancy
      const heatOn = v.heat && s.heat.length > 0
      s.heatShown = heatOn
      const anti = unit(s.sun[0] + 180, -s.sun[1])

      // The atmosphere breathes slowly; on screen the Sun is that way.
      const tt = fancy ? t : 0
      const breathe = 1 + 0.06 * Math.sin(tt * 0.33) + 0.03 * Math.sin(tt * 0.11 + 1.3)
      const sv = geoRotation([s.rot[0], s.rot[1], 0])(s.sun)
      const sx = Math.cos(sv[1] * RAD) * Math.sin(sv[0] * RAD)
      const sy = -Math.sin(sv[1] * RAD)

      const shown = !!gl && !gl.lost && gl.linesReady ? gl : null
      const useGL = !!shown
      const seen3 = { w, h, dpr: dpr * s.pace.res, globe, translate: [cx, cy] as [number, number], scale: R, rot: [s.rot[0], globe ? s.rot[1] : 0] as [number, number] }
      if (gl && useGL) {
        if (heatVer !== s.heatVer) {
          heatVer = s.heatVer
          gl.setHeat(
            s.heat.map((hc) => ({ lon: hc.lon, lat: hc.lat, k: Math.sqrt(hc.ips / s.heatMax) })),
            s.heatDots,
          )
        }
        gl.render({
          ...seen3,
          anti,
          sea: rgb.sea,
          land: rgb.land,
          border: rgb.border,
          chalk: rgb.chalk,
          glow: glowK,
          night,
          heat: heatOn,
          zs: Math.min(1.8, Math.sqrt(s.zoom)),
          air: { k: v.atmosphere ? glowK : 0, sun: [sx, sy], breath: breathe },
        })
        if (!glShown) {
          glCanvas.current!.style.visibility = 'visible'
          glShown = true
        }
        ctx.setTransform(1, 0, 0, 1, 0, 0)
        ctx.clearRect(0, 0, cv.width, cv.height)
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
        // the edge of the sphere
        ctx.beginPath()
        if (globe) ctx.arc(cx, cy, R, 0, TAU)
        else geoPath(proj, ctx)(SPHERE)
        ctx.strokeStyle = withAlpha(c.chalk, 0.12)
        ctx.lineWidth = 1
        ctx.stroke()
      } else {
        if (glShown) {
          glCanvas.current!.style.visibility = 'hidden'
          glShown = false
        }
        // The vector base: redrawn when the view moved about a pixel or the
        // look changed; while it is dragged, at a lower resolution (crisp
        // again as soon as it stops).
        const bdpr = interacting ? Math.max(0.5, dpr * 0.5) : dpr
        const key = `${night}|${heatOn}|${s.heatVer}|${s.sunAt}|${v.glow}`
        // A slow turn moves the land by a fraction of a pixel a frame. The
        // base follows once the land has moved by about 0.4 px at the
        // centre (at most 30 times a second while it spins), so it glides
        // with the arcs instead of stepping by a couple of pixels.
        const pxDeg = R * RAD
        const minTurn = interacting ? 0.001 : spinning ? (ms - baseMs < 30 ? 360 : Math.max(0.01, 0.4 / pxDeg)) : 0.25
        const turned = Math.abs(((((s.rot[0] - baseAt.r0 + 180) % 360) + 360) % 360) - 180) > minTurn || Math.abs(s.rot[1] - baseAt.r1) > minTurn
        if (
          turned ||
          Number.isNaN(baseAt.r0) ||
          baseAt.key !== key ||
          baseAt.zoom !== s.zoom ||
          baseAt.panY !== s.panY ||
          baseAt.w !== w ||
          baseAt.h !== h ||
          baseAt.dpr !== dpr ||
          baseAt.bdpr !== bdpr ||
          baseAt.globe !== globe
        ) {
          baseMs = ms
          baseAt = { r0: s.rot[0], r1: s.rot[1], zoom: s.zoom, panY: s.panY, w, h, dpr, bdpr, globe, key }
          const b = bctx
          const path = geoPath(proj, b)
          b.setTransform(1, 0, 0, 1, 0, 0)
          b.clearRect(0, 0, baseCv.width, baseCv.height)
          b.setTransform(bdpr, 0, 0, bdpr, 0, 0)
          b.beginPath()
          path(SPHERE)
          b.fillStyle = c.sea
          b.fill()
          b.beginPath()
          path(graticule)
          b.strokeStyle = withAlpha(c.chalk, 0.045)
          b.lineWidth = 0.6
          b.stroke()
          // The coastlines are dense enough as they are: no adaptive
          // resampling, which costs most of a redraw while the globe turns.
          proj.precision(0)
          b.beginPath()
          path(world.land)
          b.fillStyle = c.land
          b.fill()
          b.beginPath()
          path(world.borders)
          b.strokeStyle = c.border
          b.lineWidth = 0.6
          b.stroke()
          proj.precision(Math.SQRT1_2)
          const zs = Math.min(1.8, Math.sqrt(s.zoom))
          // Night: the side away from the Sun goes dark and its cities light up.
          if (night) {
            const antiLL: LonLat = [s.sun[0] + 180, -s.sun[1]]
            for (const [r, a] of [
              [90, 0.16],
              [87, 0.1],
              [82, 0.08],
            ] as const) {
              b.beginPath()
              path(geoCircle().center(antiLL).radius(r)())
              b.fillStyle = `rgba(3,6,14,${a})`
              b.fill()
            }
            b.globalCompositeOperation = 'lighter'
            for (let i = 0; i < CITIES.length; i++) {
              const x = CITY_VEC[i * 3]
              const y = CITY_VEC[i * 3 + 1]
              const z = CITY_VEC[i * 3 + 2]
              const dn = x * anti[0] + y * anti[1] + z * anti[2] // cos of the distance from midnight
              if (dn < -0.049) continue // daylight, beyond a short twilight
              if (!seenFront(x, y, z, 0.03)) continue
              const q = proj([CITIES[i][0], CITIES[i][1]])
              if (!q) continue
              const dark = dn > 0.17 ? 1 : (dn + 0.049) / 0.219
              const r = (1.1 + CITIES[i][2] * 0.55) * zs
              // as on the video card: brighter towards the edge, a sharp core
              const edge = globe ? 1 - (x * cv3[0] + y * cv3[1] + z * cv3[2]) : 0
              const a = Math.min(1.6, (0.16 + CITIES[i][2] * 0.06) * dark * glowK * (1 + CITY_LIMB * edge * edge))
              b.globalAlpha = Math.min(1, a)
              b.drawImage(lightSprite, q[0] - r, q[1] - r, r * 2, r * 2)
              const cr = 1.3 / bdpr
              b.globalAlpha = Math.min(1, a * 0.85)
              b.drawImage(coreSprite, q[0] - cr, q[1] - cr, cr * 2, cr * 2)
            }
            b.globalAlpha = 1
            b.globalCompositeOperation = 'source-over'
          }
          // Heat: a cloud of small glowing dots around each place unwanted
          // traffic came from; dense clouds add up to a hot core.
          if (heatOn) {
            b.globalCompositeOperation = 'lighter'
            for (const hc of s.heat) {
              const u = unit(hc.lon, hc.lat)
              if (!seenFront(u[0], u[1], u[2], 0.02)) continue
              const q = proj([hc.lon, hc.lat])
              if (!q) continue
              const k = Math.sqrt(hc.ips / s.heatMax)
              const r = (8 + 26 * k) * zs
              b.globalAlpha = Math.min(1, (0.12 + 0.3 * k) * glowK)
              b.drawImage(haloSprite, q[0] - r, q[1] - r, r * 2, r * 2)
            }
            const d = s.heatDots
            for (let i = 0; i < d.length; i += 7) {
              if (!seenFront(d[i + 4], d[i + 5], d[i + 6], 0.02)) continue
              const q = proj([d[i], d[i + 1]])
              if (!q) continue
              const r = d[i + 2] * 2 * zs
              b.globalAlpha = Math.min(1, d[i + 3] * glowK)
              b.drawImage(dotSprite, q[0] - r, q[1] - r, r * 2, r * 2)
            }
            b.globalAlpha = 1
            b.globalCompositeOperation = 'source-over'
          }
          b.beginPath()
          path(SPHERE)
          b.strokeStyle = withAlpha(c.chalk, 0.12)
          b.lineWidth = 1
          b.stroke()
        }
        ctx.setTransform(1, 0, 0, 1, 0, 0)
        ctx.clearRect(0, 0, cv.width, cv.height)
        const bw = Math.round(w * bdpr)
        const bh = Math.round(h * bdpr)
        ctx.drawImage(baseCv, 0, 0, bw, bh, 0, 0, cv.width, cv.height)
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
      }
      const extra: Hit[] = []

      // The atmosphere: a thin lit rim, thicker towards the Sun, and a haze
      // at the limb, both breathing slowly. Then the aurora.
      if (v.atmosphere) {
        if (globe && !useGL) {
          const rim = ctx.createRadialGradient(cx + sx * R * 0.05, cy + sy * R * 0.05, R * 0.99, cx, cy, R * 1.085)
          rim.addColorStop(0, ATMO(0.34 * glowK * breathe))
          rim.addColorStop(0.3, ATMO(0.12 * glowK * breathe))
          rim.addColorStop(1, ATMO(0))
          ctx.fillStyle = rim
          ctx.beginPath()
          ctx.arc(cx, cy, R * 1.085, 0, Math.PI * 2)
          ctx.arc(cx, cy, R, 0, Math.PI * 2, true)
          ctx.fill()
          const haze = ctx.createRadialGradient(cx + sx * R * 0.12, cy + sy * R * 0.12, R * 0.6, cx, cy, R)
          haze.addColorStop(0, ATMO(0))
          haze.addColorStop(0.7, ATMO(0.03 * glowK))
          haze.addColorStop(1, ATMO(0.2 * glowK * breathe))
          ctx.fillStyle = haze
          ctx.beginPath()
          ctx.arc(cx, cy, R, 0, Math.PI * 2)
          ctx.fill()
        }
        if (fancy) {
          // Curtains along the ovals, on the night side only: their shape
          // and brightness drift over tens of seconds.
          const av = anti
          const W = Math.max(6, R * 0.04)
          ctx.globalCompositeOperation = 'lighter'
          for (const pole of AURORA_POLES) {
            const { p, e1, e2, seed } = pole
            // First the samples along the oval, then the curtains: each as
            // wide as the gap to its neighbours on screen (wide where the
            // flat map stretches the poles), brightness smoothed between
            // neighbours, so the curtains blend instead of showing as teeth.
            for (let i = 0; i < AURORA_N; i++) {
              const a = (i / AURORA_N) * Math.PI * 2
              const rr = (20.5 + 1.8 * Math.sin(3 * a + tt * 0.09 + seed) + 1.1 * Math.sin(7 * a - tt * 0.05 + seed)) * RAD
              const ca = Math.cos(a)
              const sa = Math.sin(a)
              const cr = Math.cos(rr)
              const sr = Math.sin(rr)
              const x = cr * p[0] + sr * (ca * e1[0] + sa * e2[0])
              const y = cr * p[1] + sr * (ca * e1[1] + sa * e2[1])
              const z = cr * p[2] + sr * (ca * e1[2] + sa * e2[2])
              AU_I[i] = 0
              AU_L[i] = 0
              const dn = x * av[0] + y * av[1] + z * av[2]
              const nk = Math.min(1, Math.max(0, (dn + 0.2) / 0.5))
              if (nk <= 0) continue
              projRad(view, Math.atan2(y, x), Math.asin(Math.max(-1, Math.min(1, z))), 0)
              const flick = 0.5 + 0.5 * Math.sin(5 * a + tt * 0.19 + 1.7 * Math.sin(2 * a - tt * 0.07 + seed))
              const hgt = 0.03 + 0.02 * flick
              // whole sectors wax and wane slowly, so the oval is never a ring
              const act = 0.5 + 0.5 * Math.sin(2 * a + tt * 0.031 + seed * 1.7) * Math.sin(a + tt * 0.017 - seed)
              const I0 = nk * flick * flick * act * act * (0.55 + 0.45 * nk) * glowK
              AU_X[i] = PX
              AU_Y[i] = PY
              AU_H[i] = hgt
              // Behind the edge of the globe the curtain still rises above
              // the horizon: its upper part shows against space, less of it
              // the further back it stands.
              let above = 1
              AU_B[i] = 0
              if (globe && PZ < 0.02) {
                const k = (1 + hgt) * Math.sqrt(Math.max(0, 1 - PZ * PZ))
                above = Math.min(1, Math.max(0, (k - 1) / hgt))
                AU_B[i] = PZ < 0 ? 1 : 0
              }
              AU_I[i] = above > 0 ? I0 * Math.sqrt(above) : 0
              // Seen edge-on near the horizon, a curtain is a band of light
              // over it, brightest at the edge; behind the edge the band
              // sinks slowly, as an oval setting beyond the curve of the Earth.
              if (globe) AU_L[i] = I0 * (PZ >= 0 ? 1 - smooth(0, 0.3, PZ) : 1 - smooth(0, 0.45, -PZ))
            }
            // the near side first; the far side over the edge, kept off the
            // globe's disc, which hides the foot of those curtains
            for (const back of [0, 1]) {
              if (back) {
                ctx.save()
                ctx.beginPath()
                ctx.rect(0, 0, w, h)
                ctx.arc(cx, cy, R, 0, TAU)
                ctx.clip('evenodd')
              }
              for (let i = 0; i < AURORA_N; i++) {
                if (AU_B[i] !== back) continue
                const prev = (i + AURORA_N - 1) % AURORA_N
                const next = (i + 1) % AURORA_N
                const I = (AU_I[prev] + 2 * AU_I[i] + AU_I[next]) / 4
                if (I < 0.03 || AU_I[i] === 0) continue
                const qx = AU_X[i]
                const qy = AU_Y[i]
                let gap = 0
                for (const n of [prev, next]) {
                  if (AU_I[n] === 0) continue
                  const d = Math.hypot(AU_X[n] - qx, AU_Y[n] - qy)
                  if (d < w * 0.25) gap = Math.max(gap, d)
                }
                const width = Math.min(W * 5, Math.max(W, gap * 2.4))
                const thin = W / width
                const lift = AU_H[i]
                const tx = globe ? cx + (qx - cx) * (1 + lift) : qx
                const ty = globe ? cy + (qy - cy) * (1 + lift) : qy - lift * R * 0.9
                let dx = tx - qx
                let dy = ty - qy
                const L = Math.hypot(dx, dy)
                if (L > 0.01) {
                  dx /= L
                  dy /= L
                } else {
                  dx = 0
                  dy = -1
                }
                if (!back) {
                  // a faint glow on the ground under the curtain
                  ctx.globalAlpha = Math.min(1, I * 0.05 * thin * AU_DENS)
                  const gr = width * 1.5 + W
                  ctx.drawImage(auroraGlow, qx - gr, qy - gr, gr * 2, gr * 2)
                }
                // the curtain itself, stretched from the ground upwards
                const len = L + W
                ctx.globalAlpha = Math.min(1, I * 0.2 * Math.sqrt(thin) * AU_DENS)
                ctx.setTransform(
                  dpr * -dy * width,
                  dpr * dx * width,
                  dpr * dx * len,
                  dpr * dy * len,
                  dpr * (qx + (dx * L) / 2),
                  dpr * (qy + (dy * L) / 2),
                )
                ctx.drawImage(curtain, -0.5, -0.5, 1, 1)
                ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
              }
              if (back && globe) {
                // the band over the horizon, outside the disc
                const band = R * 0.05
                const along = Math.max(W * 2.5, R * 0.09)
                for (let i = 0; i < AURORA_N; i++) {
                  const prev = (i + AURORA_N - 1) % AURORA_N
                  const next = (i + 1) % AURORA_N
                  const L = (AU_L[prev] + 2 * AU_L[i] + AU_L[next]) / 4
                  if (L < 0.015) continue
                  const ang = Math.atan2(AU_Y[i] - cy, AU_X[i] - cx)
                  const ca = Math.cos(ang)
                  const sa = Math.sin(ang)
                  const r0 = R * 1.012
                  ctx.globalAlpha = Math.min(1, L * 0.55 * AU_DENS)
                  ctx.setTransform(dpr * -sa * along, dpr * ca * along, dpr * ca * band, dpr * sa * band, dpr * (cx + ca * r0), dpr * (cy + sa * r0))
                  ctx.drawImage(auroraGlow, -0.5, -0.5, 1, 1)
                }
                ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
              }
              if (back) ctx.restore()
            }
          }
          ctx.globalAlpha = 1
          ctx.globalCompositeOperation = 'source-over'
        }
      }
      const cols = layerColors(v)
      const pale = (hex: string) => {
        let out = pales.get(hex)
        if (!out) pales.set(hex, (out = lighter(hex, 0.5)))
        return out
      }
      const styleOf = (k: MapKind): Tracer =>
        k === 'client' ? v.clientTracer || 'flow' : k === 'out' ? v.outTracer || 'wave' : v.tracer || 'comet'
      // One run of a light along an arc: u is where its head is (0..1),
      // k how strong it is (weight and fading), burst a one-off flash.
      const tracer = (look: Tracer, p: Path, u: number, col: string, k: number, size: number, burst: boolean) => {
        // the looks of an exchange have no flash of their own
        const style: Tracer = burst && (look === 'flow' || look === 'wave') ? 'comet' : look
        projectPath(p, view, frameNo)
        const dot = (uu: number, r: number, fill: string) => {
          if (!pathAt(p, view, uu)) return false
          ctx.beginPath()
          ctx.arc(PX, PY, r, 0, Math.PI * 2)
          ctx.fillStyle = fill
          ctx.fill()
          return true
        }
        if (style === 'flow') {
          // packets both ways, as a connection works: three out, two lighter
          // ones back; each is a short dash that swells out of its end of
          // the arc and sinks into the other
          ctx.lineCap = 'round'
          for (let j = 0; j < 5; j++) {
            const back = j > 2
            const run = u - (back ? 0.045 + (j - 3) * 0.075 : j * 0.075)
            if (run <= 0 || run >= 1) continue
            const a = k * Math.min(1, Math.sin(Math.PI * run) * 2.2) * (back ? 0.8 : 1)
            const at = back ? 1 - run : run
            if (!pathAt(p, view, Math.max(0, at - 0.011))) continue
            const x0 = PX
            const y0 = PY
            if (!pathAt(p, view, Math.min(1, at + 0.011)) || (!globe && Math.abs(PX - x0) > w * 0.4)) continue
            ctx.beginPath()
            ctx.moveTo(x0, y0)
            ctx.lineTo(PX, PY)
            ctx.strokeStyle = withAlpha(back ? pale(col) : col, Math.min(1, 0.95 * a))
            ctx.lineWidth = (back ? 1 : 1.5) + size * 1.1
            ctx.stroke()
          }
          return
        }
        if (style === 'wave') {
          // a hump of light with no head: the line itself brightens as it
          // passes, wide and faint under, thin and clear over
          const half = 0.17
          const mid = -half + u * (1 + 2 * half)
          const N = 14
          ctx.lineCap = 'butt'
          let has = false
          let x0 = 0
          let y0 = 0
          for (let j = 0; j <= N; j++) {
            const uu = mid - half + (2 * half * j) / N
            if (uu < 0 || uu > 1 || !pathAt(p, view, uu) || (has && !globe && Math.abs(PX - x0) > w * 0.4)) {
              has = false
              continue
            }
            if (has) {
              const c1 = Math.cos((Math.PI / 2) * ((2 * (j - 0.5)) / N - 1))
              ctx.beginPath()
              ctx.moveTo(x0, y0)
              ctx.lineTo(PX, PY)
              ctx.strokeStyle = withAlpha(col, Math.min(1, 0.2 * k * c1 * c1))
              ctx.lineWidth = 4 + size * 3
              ctx.stroke()
              ctx.strokeStyle = withAlpha(col, Math.min(1, k * c1 * c1))
              ctx.lineWidth = 1 + size * 1.1
              ctx.stroke()
            }
            x0 = PX
            y0 = PY
            has = true
          }
          ctx.lineCap = 'round'
          return
        }
        if (style === 'pulse') {
          // three packets one after another, the leader brightest
          for (let j = 0; j < 3; j++) {
            const uu = u - j * 0.07
            if (uu < 0 || uu > 1) continue
            const a = k * (1 - j * 0.3)
            const r = (burst ? 2.6 : 1.3 + size) * (1 - j * 0.15)
            if (dot(uu, r + 2.2, withAlpha(col, 0.18 * a))) dot(uu, r, j === 0 && burst ? c.chalk : withAlpha(col, Math.min(1, 0.95 * a)))
          }
          return
        }
        if (style === 'dash') {
          // a dashed stream from the source up to the head
          const from = burst ? 0 : Math.max(0, u - 0.45)
          const steps = 18
          ctx.setLineDash(burst ? [6, 5] : [3, 6])
          ctx.lineDashOffset = -t * (burst ? 60 : 26)
          ctx.beginPath()
          let pen = false
          let px = 0
          for (let i = 0; i <= steps; i++) {
            if (!pathAt(p, view, from + ((u - from) * i) / steps) || (pen && !globe && Math.abs(PX - px) > w * 0.4)) {
              pen = false
              continue
            }
            if (pen) ctx.lineTo(PX, PY)
            else ctx.moveTo(PX, PY)
            pen = true
            px = PX
          }
          ctx.strokeStyle = withAlpha(col, Math.min(1, (burst ? 0.95 : 0.75) * k))
          ctx.lineWidth = burst ? 2.2 : 1 + size
          ctx.stroke()
          ctx.setLineDash([])
          dot(u, burst ? 2.6 : 1.2 + size * 0.8, burst ? c.chalk : withAlpha(col, Math.min(1, k)))
          return
        }
        if (style === 'beam') {
          // Neon: the tail is one smooth line per layer (wide glow, halo,
          // hot core), each stroked once with a gradient from nothing at
          // the tail to full at the head, so there are no seams or beads.
          const tail = burst ? 0.34 : 0.26
          const N = 28
          const xs: number[] = []
          const ys: number[] = []
          for (let j = 0; j <= N; j++) {
            const uu = u - tail + (tail * j) / N
            if (uu < 0) continue
            // keep only the run that reaches the head
            if (!pathAt(p, view, uu) || (xs.length && !globe && Math.abs(xs[xs.length - 1] - PX) > w * 0.4)) {
              xs.length = 0
              ys.length = 0
              continue
            }
            xs.push(PX)
            ys.push(PY)
          }
          if (xs.length >= 2) {
            const last = xs.length - 1
            ctx.globalCompositeOperation = 'lighter'
            ctx.lineJoin = 'round'
            const layer = (width: number, alpha: number) => {
              const g = ctx.createLinearGradient(xs[0], ys[0], xs[last], ys[last])
              g.addColorStop(0, withAlpha(col, 0))
              g.addColorStop(0.55, withAlpha(col, alpha * 0.3))
              g.addColorStop(1, withAlpha(col, alpha))
              ctx.beginPath()
              ctx.moveTo(xs[0], ys[0])
              for (let j = 1; j <= last; j++) ctx.lineTo(xs[j], ys[j])
              ctx.strokeStyle = g
              ctx.lineWidth = width
              ctx.stroke()
            }
            layer(burst ? 8 : 4.5 + size * 3.5, Math.min(1, 0.18 * k))
            layer(burst ? 3.6 : 2 + size * 1.6, Math.min(1, 0.4 * k))
            layer(burst ? 1.6 : 0.9 + size * 0.9, Math.min(1, 0.95 * k))
            const r = burst ? 14 : 7 + size * 6
            ctx.globalAlpha = Math.min(1, k)
            ctx.drawImage(glowOf(col), xs[last] - r, ys[last] - r, r * 2, r * 2)
            ctx.globalAlpha = 1
            ctx.globalCompositeOperation = 'source-over'
            ctx.lineJoin = 'miter'
          }
          dot(u, burst ? 2.4 : 1.1 + size, burst ? c.chalk : withAlpha(col, Math.min(1, 0.95 * k)))
          return
        }
        const tail = burst ? 0.25 : 0.16
        const n = burst ? 8 : 6
        for (let j = 0; j < n; j++) {
          const u0 = u - tail + (tail * j) / n
          const u1 = u - tail + (tail * (j + 1)) / n
          if (u1 <= 0) continue
          if (!pathAt(p, view, Math.max(0, u0))) continue
          const x0 = PX
          const y0 = PY
          if (!pathAt(p, view, Math.max(0, u1))) continue
          ctx.beginPath()
          ctx.moveTo(x0, y0)
          ctx.lineTo(PX, PY)
          const f = (j + 1) / n
          ctx.strokeStyle = withAlpha(col, burst ? f : f * k)
          ctx.lineWidth = burst ? 2.4 : 1 + size * 1.6
          ctx.stroke()
        }
        dot(u, burst ? 3 : 1.4 + size * 1.4, burst ? c.chalk : withAlpha(col, Math.min(1, 0.95 * k)))
      }

      // Arcs and their tracers. The lines go out in a few strokes, one per
      // colour and strength, rather than one per arc.
      const colorOf = (k: MapKind) => cols[k]
      ctx.lineCap = 'round'
      const nowMs = Date.now()
      const lifeOf = (k: MapKind) => (k === 'out' ? s.outFor : s.liveFor)
      const card = shown?.arcs
      card?.begin(rgb.chalk)
      const sel = s.selected?.type === 'point' ? s.selected.point : null
      const selKey = sel ? pointKey(sel) : ''
      const ease = Math.min(1, dt * 1.5)
      if (nowMs - s.litAt > 3000 || Math.abs(R / s.litR - 1) > 0.15) {
        pickLit(s.arcs, nowMs, lifeOf, R)
        s.litAt = nowMs
        s.litR = R
      }
      groups.clear()
      for (const a of s.arcs) {
        a.weight += (a.target - a.weight) * ease
        const age = (nowMs - a.last) / 1000
        const life = lifeOf(a.kind)
        const live = age < life
        // An arc means "going on now": older sources of a period keep their
        // point, and their arc shows only while the point is selected.
        const picked = a.pk === selKey
        const px = a.bow.angle * R
        if (!picked && (!live || px < TOUCH)) continue
        const fade = live ? 1 - age / life : 0
        // short arcs, and many side by side, are drawn fainter: together
        // they are as bright as one
        const thin = (0.5 + 0.5 * smooth(60, 260, px)) / a.crowd ** 0.35
        const alpha = picked ? 0.45 : (still ? 0.5 : (0.14 + a.weight * 0.22) * (0.4 + 0.6 * fade)) * thin
        const width = live ? 0.8 + a.weight * 1.2 : 1.2
        if (card) {
          card.line(a.bow, rgbOf(colorOf(a.kind)), alpha, width)
          continue
        }
        const base = `${colorOf(a.kind)}|${Math.round(alpha * 60)}|${Math.round(width * 5)}`
        // a stroke of many hundreds of segments drops the browser to a far
        // slower way of drawing it: a few dozen arcs a stroke at most
        let part = 0
        let g = groups.get(`${base}|0`)
        while (g && g.length >= ARCS_A_STROKE) g = groups.get(`${base}|${++part}`)
        if (!g) groups.set(`${base}|${part}`, (g = []))
        g.push(a)
      }
      // plain joins: the arcs bend little, and round ones cost the stroker
      // most of its time with hundreds of arcs
      ctx.lineJoin = 'miter'
      ctx.lineCap = 'butt'
      for (const [gk, list] of groups) {
        const [stroke, qa, qw] = gk.split('|')
        ctx.beginPath()
        for (const a of list) {
          a.path ??= makePath(a.from, a.to)
          projectPath(a.path, view, frameNo)
          tracePath(ctx, a.path, view)
        }
        ctx.strokeStyle = withAlpha(stroke, Number(qa) / 60)
        ctx.lineWidth = Number(qw) / 5
        ctx.stroke()
      }
      ctx.lineCap = 'round'

      if (!still && v.arcs) {
        for (const a of s.arcs) {
          const fade = 1 - (nowMs - a.last) / 1000 / lifeOf(a.kind)
          const px = a.bow.angle * R
          if (fade <= 0 || px < TOUCH) continue
          // The older the source, the rarer and fainter its light: fresh, it
          // runs back to back (two lights at once at first); by the end of
          // the window it rests up to eight runs between flights and is
          // barely seen. Rests grow with the square of the age, so most of
          // the window stays lively and the last minutes go quiet.
          const f = 1 - fade
          const cycle = a.period * (1 + 7.5 * f * f)
          if (!a.clock) {
            a.clock = a.phase * cycle
            a.on = a.lit
          }
          const before = a.clock
          a.clock = (a.clock + dt) % cycle
          // a light that lost (or got) its place among the lit ones goes
          // (or comes) only between runs, never halfway along the arc
          if (a.clock < before) a.on = a.lit
          if (!a.on) continue
          const col = colorOf(a.kind)
          const glow = 0.12 + 0.88 * fade ** 1.5
          const look = styleOf(a.kind)
          // on a short arc the light is smaller and quieter
          const q = smooth(60, 260, px)
          const k = (0.35 + a.weight * 0.5) * glow * (look === 'comet' ? 1 : look === 'flow' ? 1.6 : 1.3) * (0.6 + 0.4 * q)
          const size = a.weight * (0.5 + 0.5 * q) - 0.35 * (1 - q)
          const run = (u: number, k: number) => {
            if (card) card.light(a.bow, LOOK[look], rgbOf(col), rgbOf(pale(col)), u, k, size, false, px)
            else tracer(look, (a.path ??= makePath(a.from, a.to)), u, col, k, size, false)
          }
          const u = a.clock / a.period
          if (u < 1) run(u, k)
          if (f < 0.2 && q > 0.5) {
            // a second light half a run behind, fading out as the source ages
            const u2 = ((a.clock + a.period / 2) % cycle) / a.period
            if (u2 < 1) run(u2, k * (1 - f / 0.2) * 0.8)
          }
        }
      }

      // Sources are lights on the ground, like the cities: a soft glow in
      // the colour of the kind, bigger and brighter where more came from,
      // and a small bright core whose shape still tells the source (dot:
      // CrowdSec, square: nftables ban, diamond: block list, ring: client,
      // triangle: where a node connects to).
      // The cores go out in a few paths (one per step of fading), not one
      // per point: a thousand points cost as much as ten.
      let selXY: [number, number, number] | null = null
      const strength = (p: MapPoint) => Math.sqrt(p.n / (s.maxBy[p.kind] || 1))
      // Showing only active sources: a point fades as its last event gets
      // older and leaves when the window is over (0: gone, 8: fresh).
      const stepOf = (i: number) => {
        if (!s.fade) return 8
        const age = (nowMs - s.pointLast[i]) / 1000 / lifeOf(s.points[i].kind)
        return age > 1 ? 0 : Math.round(8 * (1 - 0.65 * Math.max(0, age)))
      }
      if (card) {
        // they change slowly: once a second is enough
        const key = `${s.pointsVer}|${KINDS.map(colorOf)}|${glowK}|${s.liveFor}|${s.outFor}|${s.fade ? Math.floor(nowMs / 1000) : ''}`
        if (key !== pointsKey) {
          pointsKey = key
          card.newPoints()
          for (const kind of KINDS) {
            const glow = rgbOf(colorOf(kind))
            const core = rgbOf(towardWhite(colorOf(kind), kind === 'client' ? 0.15 : 0.35))
            const shape = kind === 'list' ? SHAPE.diamond : kind === 'out' ? SHAPE.triangle : kind === 'guard' ? SHAPE.square : kind === 'client' ? SHAPE.ring : SHAPE.dot
            for (let i = 0; i < s.points.length; i++) {
              const p = s.points[i]
              const step = p.kind === kind ? stepOf(i) : 0
              if (!step) continue
              const k = strength(p)
              const [x, y, z] = unit(p.lon, p.lat)
              card.addPoint(x, y, z, shape, glow, Math.min(1, (0.2 + 0.3 * k) * glowK * (step / 8)), core, step / 8, 4 + 9 * k, 1.3 + 1.9 * k)
            }
          }
          card.donePoints()
        }
        if (sel && projFront(view, [sel.lon, sel.lat])) selXY = [PX, PY, 3.3 + 1.9 * strength(sel)]
      }
      for (const kind of card ? [] : KINDS) {
        const col = colorOf(kind)
        const core = towardWhite(col, kind === 'client' ? 0.15 : 0.35)
        const glow = glowOf(col)
        const steps = new Map<number, Path2D>()
        const filled = new Map<number, number>()
        ctx.globalCompositeOperation = 'lighter'
        for (let i = 0; i < s.points.length; i++) {
          const p = s.points[i]
          if (p.kind !== kind) continue
          const step = stepOf(i)
          if (!step) continue
          if (!projFront(view, [p.lon, p.lat])) continue
          const qx = PX
          const qy = PY
          const k = strength(p)
          const gr = 4 + 9 * k
          ctx.globalAlpha = Math.min(1, (0.2 + 0.3 * k) * glowK * (step / 8))
          ctx.drawImage(glow, qx - gr, qy - gr, gr * 2, gr * 2)
          const r = 1.3 + 1.9 * k
          // like the arcs: a few dozen shapes a path
          const n = filled.get(step) || 0
          filled.set(step, n + 1)
          const pk = step + 100 * Math.floor(n / SHAPES_A_PATH)
          let path = steps.get(pk)
          if (!path) steps.set(pk, (path = new Path2D()))
          if (kind === 'list') {
            path.moveTo(qx, qy - r * 1.25)
            path.lineTo(qx + r * 1.25, qy)
            path.lineTo(qx, qy + r * 1.25)
            path.lineTo(qx - r * 1.25, qy)
            path.closePath()
          } else if (kind === 'out') {
            path.moveTo(qx, qy - r * 1.15)
            path.lineTo(qx + r * 1.1, qy + r * 0.8)
            path.lineTo(qx - r * 1.1, qy + r * 0.8)
            path.closePath()
          } else if (kind === 'guard') {
            path.rect(qx - r * 0.85, qy - r * 0.85, r * 1.7, r * 1.7)
          } else {
            path.moveTo(qx + r, qy)
            path.arc(qx, qy, r, 0, Math.PI * 2)
          }
          if (selKey && pointKey(p) === selKey) selXY = [qx, qy, r + 2]
        }
        ctx.globalCompositeOperation = 'source-over'
        for (const [pk, path] of steps) {
          ctx.globalAlpha = (pk % 100) / 8
          if (kind === 'client') {
            ctx.strokeStyle = core
            ctx.lineWidth = 1.1
            ctx.stroke(path)
          } else {
            ctx.fillStyle = core
            ctx.fill(path)
          }
        }
        ctx.globalAlpha = 1
      }
      if (selXY) {
        ctx.beginPath()
        ctx.arc(selXY[0], selXY[1], selXY[2] + 5, 0, Math.PI * 2)
        ctx.strokeStyle = c.chalk
        ctx.lineWidth = 1.5
        ctx.stroke()
      }

      // Live events: a bright tracer and ripples.
      s.bursts = s.bursts.filter((b) => t - b.start < BURST_TRAVEL + 1.2)
      let shortRuns = 0
      for (const b of s.bursts) {
        const age = t - b.start
        if (age < 0) continue
        const col = colorOf(b.kind)
        const px = b.bow ? b.bow.angle * R : 0
        const q = b.bow ? smooth(60, 260, px) : 1
        // Between places close on screen only a few run at once; the rest
        // show as a ripple where they came from.
        if (b.runs === undefined) {
          const short = px < SHORT
          b.runs = !!b.bow && px >= TOUCH && (!short || shortRuns < SHORT_FLASHES)
        }
        if (b.runs && px < SHORT && age < BURST_TRAVEL) shortRuns++
        if (age < BURST_RIPPLE && projFront(view, b.from)) {
          const k = age / BURST_RIPPLE
          ctx.beginPath()
          ctx.arc(PX, PY, 4 + k * (9 + 13 * q), 0, Math.PI * 2)
          ctx.strokeStyle = withAlpha(col, 0.9 * (1 - k))
          ctx.lineWidth = 1.2 + 0.8 * q
          ctx.stroke()
        }
        if (b.runs && b.bow && b.to) {
          const u = Math.min(1, age / BURST_TRAVEL)
          if (u < 1 && !still) {
            const look = styleOf(b.kind)
            // the looks of an exchange have no flash of their own
            if (card) card.light(b.bow, LOOK[look === 'flow' || look === 'wave' ? 'comet' : look], rgbOf(col), rgbOf(col), u, 0.65 + 0.35 * q, 0.5 + 0.5 * q, true, px)
            else tracer(look, (b.path ??= makePath(b.from, b.to)), u, col, 1, 1, true)
          } else if (u >= 1 && projFront(view, b.to)) {
            const k = Math.min(1, (age - BURST_TRAVEL) / 1.2)
            ctx.beginPath()
            ctx.arc(PX, PY, 8 + k * (6 + 12 * q), 0, Math.PI * 2)
            ctx.strokeStyle = withAlpha(col, 0.8 * (1 - k) * (0.5 + 0.5 * q))
            ctx.lineWidth = 1.2 + 0.8 * q
            ctx.stroke()
          }
        }
      }
      if (shown) shown.arcs.draw(seen3, t)

      // The place picked in the feed: three rings run out of it, a steady
      // ring and the address stay for a few seconds, then fade.
      if (s.mark) {
        const age = t - s.mark.start
        const LIFE = 7
        if (age > LIFE) {
          s.mark = null
        } else if (projFront(view, s.mark.at)) {
          const qx = PX
          const qy = PY
          const col = colorOf(s.mark.kind)
          const fadeOut = age > LIFE - 1.2 ? (LIFE - age) / 1.2 : 1
          if (!still) {
            for (let i = 0; i < 3; i++) {
              const k = (age - 0.6 - i * 0.45) / 1.6
              if (k < 0 || k > 1) continue
              ctx.beginPath()
              ctx.arc(qx, qy, 6 + k * 34, 0, Math.PI * 2)
              ctx.strokeStyle = withAlpha(col, 0.85 * (1 - k))
              ctx.lineWidth = 2
              ctx.stroke()
            }
          }
          // a steady sight: ring and four ticks
          const pop = still ? 1 : Math.min(1, age / 0.35)
          const r = 11 + (1 - pop) * 10
          ctx.globalAlpha = fadeOut * pop
          ctx.beginPath()
          ctx.arc(qx, qy, r, 0, Math.PI * 2)
          ctx.strokeStyle = c.chalk
          ctx.lineWidth = 1.6
          ctx.stroke()
          ctx.beginPath()
          for (const [dx, dy] of [
            [1, 0],
            [-1, 0],
            [0, 1],
            [0, -1],
          ]) {
            ctx.moveTo(qx + dx * (r + 3), qy + dy * (r + 3))
            ctx.lineTo(qx + dx * (r + 8), qy + dy * (r + 8))
          }
          ctx.stroke()
          // the address on a dark tag
          ctx.font = `560 12px ${c.font}`
          const text = s.mark.label
          const tw = ctx.measureText(text).width
          const bx = Math.min(w - tw - 22, qx + r + 12)
          const by = Math.max(4, qy - r - 26)
          ctx.fillStyle = 'rgba(12,15,18,0.86)'
          ctx.beginPath()
          ctx.roundRect(bx, by, tw + 16, 22, 5)
          ctx.fill()
          ctx.strokeStyle = withAlpha(col, 0.9)
          ctx.lineWidth = 1
          ctx.stroke()
          ctx.fillStyle = c.chalk
          ctx.textBaseline = 'middle'
          ctx.fillText(text, bx + 8, by + 11)
          ctx.textBaseline = 'alphabetic'
          ctx.globalAlpha = 1
        }
      }

      // The ISS on its real orbit (the page computes it; the panel only
      // fetches the orbital elements now and then).
      if (v.iss && fancy && s.sat) {
        if (t - s.issAt > 1 || !s.issAt) {
          const now = Date.now()
          s.issNow = issAt(s.sat, new Date(now))
          s.issTrail = []
          for (let i = 24; i >= 0; i--) {
            const p = issAt(s.sat, new Date(now - i * 30_000))
            if (p) s.issTrail.push([p.lon, p.lat])
          }
          s.issAt = t
        }
        const lift = s.issNow ? s.issNow.alt / 6371 : 0.065
        // the trail, fading away from the station
        ctx.strokeStyle = c.chalk
        ctx.lineWidth = 1.1
        let pen = false
        let px = 0
        let py = 0
        for (let i = 0; i < s.issTrail.length; i++) {
          const ll = s.issTrail[i]
          const on = projRad(view, ll[0] * RAD, ll[1] * RAD, lift)
          if (on && pen && (globe || Math.abs(PX - px) < w * 0.4)) {
            ctx.globalAlpha = Math.min(0.6, 0.38 * glowK) * (i / s.issTrail.length) ** 1.5
            ctx.beginPath()
            ctx.moveTo(px, py)
            ctx.lineTo(PX, PY)
            ctx.stroke()
          }
          pen = on
          px = PX
          py = PY
        }
        ctx.globalAlpha = 1
        const from = s.issTrail[s.issTrail.length - 2]
        if (s.issNow && from && projRad(view, s.issNow.lon * RAD, s.issNow.lat * RAD, lift)) {
          const x = PX
          const y = PY
          // close up it grows a little: there is something to see then
          const size = Math.max(1, Math.min(2, 0.7 + s.zoom * 0.3))
          drawISS(ctx, x, y, level(view, from, [s.issNow.lon, s.issNow.lat]), size, c.chalk)
          extra.push({ x, y, r: 10 * size, item: { type: 'iss', iss: s.issNow } })
        }
      }

      // Rare sights, with "Редкие события" on.
      if (v.events && fancy) {
        sights.draw({
          ctx,
          t,
          dt,
          w,
          h,
          cx,
          cy,
          R,
          globe,
          zoom: s.zoom,
          glow: glowK,
          at: (lon, lat, lift) => (projRad(view, lon * RAD, lat * RAD, lift) ? { x: PX, y: PY, z: PZ } : null),
          night: (lon, lat) => {
            const u = unit(lon, lat)
            return u[0] * anti[0] + u[1] * anti[1] + u[2] * anti[2]
          },
        })
      }

      // A visitor from space, every 6–15 minutes of the map on screen: it
      // comes in from beyond the edge of the globe, small as things are at
      // this scale, hangs over a spot of land, comes down onto it with its
      // shadow growing under it, stands a few seconds with its lights
      // running, and leaves for space. It has nothing to do with the data.
      if (!still && globe) {
        if (!s.ufo) ufoLeft -= dt // dt is capped: time away does not count
        if (!s.ufo && ufoLeft <= 0) {
          // the next one is due 6–15 minutes of the map on screen from now,
          // even if this one is cut short by leaving the page
          ufoLeft = 360 + Math.random() * 540
          const target = landingSpot(world.land, centre, (ll) => projFront(view, ll) && PX > w * 0.12 && PX < w * 0.88 && PY > h * 0.15 && PY < h * 0.88)
          if (target) s.ufo = { target, start: t, side: Math.random() < 0.5 ? -1 : 1 }
        }
        const u = s.ufo
        if (u) {
          const age = t - u.start
          const IN = 3.6 // from space to over the spot
          const DOWN = 1.8
          const STAY = 3.4
          const UP = 1.1
          const OUT = 1.9
          const HOVER = 0.16 // height over the ground, in globe radii
          const tr = [u.target[0] * RAD, u.target[1] * RAD] as const
          const seen = projRad(view, tr[0], tr[1], 0) && PZ > 0.05
          const gx = PX
          const gy = PY
          // how much "up" at the spot faces the viewer
          const nz = Math.max(0.05, Math.min(1, PZ))
          if (age > IN + DOWN + STAY + UP + OUT || !seen) {
            s.ufo = null
          } else {
            // "up" at the spot on screen: away from the centre of the disc
            // (at the very centre it faces the viewer and any way will do)
            let ux = gx - cx
            let uy = gy - cy
            const ul = Math.hypot(ux, uy)
            ux = ul > 0.5 ? ux / ul : 0
            uy = ul > 0.5 ? uy / ul : -1
            const W0 = Math.max(6, Math.min(20, R * 0.034))
            const at = (lift: number) => {
              projRad(view, tr[0], tr[1], lift)
              return [PX, PY] as const
            }
            // where it comes from and leaves to: space beyond the edge
            const spaceAt = (sign: number) => {
              const ang = Math.atan2(uy, ux) + sign * 0.7
              return [cx + Math.cos(ang) * R * 1.45, cy + Math.sin(ang) * R * 1.45] as const
            }
            let x: number
            let y: number
            let scale = 1
            let alpha = 1
            let lift = HOVER
            let beam = 0
            let landed = 0
            const bez = (a: readonly [number, number], c: readonly [number, number], b: readonly [number, number], k: number) =>
              [(1 - k) ** 2 * a[0] + 2 * (1 - k) * k * c[0] + k * k * b[0], (1 - k) ** 2 * a[1] + 2 * (1 - k) * k * c[1] + k * k * b[1]] as const
            if (age < IN) {
              const k = 1 - (1 - age / IN) ** 3
              const h = at(HOVER)
              const ctrl = [cx + ux * R * 1.15, cy + uy * R * 1.15] as const
              ;[x, y] = bez(spaceAt(u.side), ctrl, h, k)
              scale = 0.55 + 0.45 * k
              alpha = Math.min(1, age / 0.5)
            } else if (age < IN + DOWN) {
              const k = (age - IN) / DOWN
              lift = HOVER * (1 - (k * k * (3 - 2 * k)))
              ;[x, y] = at(lift)
              beam = Math.sin(Math.PI * k)
            } else if (age < IN + DOWN + STAY) {
              lift = 0
              ;[x, y] = at(0)
              landed = age - IN - DOWN
            } else if (age < IN + DOWN + STAY + UP) {
              const k = (age - IN - DOWN - STAY) / UP
              lift = HOVER * k * k
              ;[x, y] = at(lift)
            } else {
              const k = (age - IN - DOWN - STAY - UP) / OUT
              const e = k * k
              const h = at(HOVER)
              const ctrl = [h[0] + ux * R * 0.3, h[1] + uy * R * 0.3] as const
              ;[x, y] = bez(h, ctrl, spaceAt(-u.side), e)
              scale = 1 - 0.6 * e
              alpha = 1 - e
            }
            const W = W0 * scale
            // It stands on the ground as a solid would: its "up" is the
            // globe's up at the spot, wherever the spot is on the disc and
            // however the globe is turned. The middle of the hull sits half
            // its thickness over the ground, which on screen is that height
            // seen at a slant.
            const side = Math.sqrt(1 - nz * nz)
            x += ux * W * HULL * side
            y += uy * W * HULL * side
            const turnUp = Math.atan2(uy, ux) + Math.PI / 2
            // the ground there, seen at a slant: round at the centre, flat at the edge
            const flat = Math.max(0.2, nz)
            // the shadow under it, sharper and darker as it comes down
            const near = age < IN ? 0 : age > IN + DOWN + STAY + UP ? 0 : 1 - lift / HOVER
            if (near > 0) {
              ctx.save()
              ctx.translate(gx, gy)
              ctx.rotate(turnUp)
              ctx.scale(1, flat)
              const sh = ctx.createRadialGradient(0, 0, 0, 0, 0, W0 * (1.6 - 0.5 * near))
              sh.addColorStop(0, `rgba(0,0,0,${0.55 * near})`)
              sh.addColorStop(1, 'rgba(0,0,0,0)')
              ctx.fillStyle = sh
              ctx.beginPath()
              ctx.arc(0, 0, W0 * (1.6 - 0.5 * near), 0, TAU)
              ctx.fill()
              ctx.restore()
            }
            // the touchdown: a ring of dust running out over the ground
            if (landed > 0 && landed < 1.4) {
              const k = landed / 1.4
              ctx.save()
              ctx.translate(gx, gy)
              ctx.rotate(turnUp)
              ctx.scale(1, flat)
              ctx.beginPath()
              ctx.arc(0, 0, W0 * (0.9 + 2.4 * k), 0, TAU)
              ctx.strokeStyle = `rgba(200,235,220,${0.55 * (1 - k)})`
              ctx.lineWidth = 1.5
              ctx.stroke()
              ctx.restore()
            }
            if (beam > 0) {
              // a soft light from its belly to the ground while it comes
              // down, and a pool of it on the ground
              ctx.save()
              ctx.globalCompositeOperation = 'lighter'
              const g = ctx.createLinearGradient(x, y, gx, gy)
              g.addColorStop(0, `rgba(160,255,215,${0.35 * beam})`)
              g.addColorStop(1, `rgba(160,255,215,${0.05 * beam})`)
              const px = -uy
              const py = ux
              ctx.beginPath()
              ctx.moveTo(x + px * W * 0.35, y + py * W * 0.35)
              ctx.lineTo(x - px * W * 0.35, y - py * W * 0.35)
              ctx.lineTo(gx - px * W * 0.9, gy - py * W * 0.9)
              ctx.lineTo(gx + px * W * 0.9, gy + py * W * 0.9)
              ctx.closePath()
              ctx.fillStyle = g
              ctx.fill()
              ctx.translate(gx, gy)
              ctx.rotate(turnUp)
              ctx.scale(1, flat)
              const pool = ctx.createRadialGradient(0, 0, 0, 0, 0, W * 1.1)
              pool.addColorStop(0, `rgba(160,255,215,${0.3 * beam})`)
              pool.addColorStop(1, 'rgba(160,255,215,0)')
              ctx.fillStyle = pool
              ctx.beginPath()
              ctx.arc(0, 0, W * 1.1, 0, TAU)
              ctx.fill()
              ctx.restore()
            }
            ctx.save()
            ctx.translate(x, y)
            ctx.rotate(turnUp)
            // landed, it lights its rim brighter
            drawSaucer(ctx, ufoGlow, W, t * (landed > 0 ? 2 : 1), alpha, landed > 0 ? 0.45 : 0.3, nz)
            ctx.restore()
          }
        }
      }

      // Nodes on top, with names. Nodes in one place (two servers in one
      // data centre) or close to each other stand a little apart; a name
      // finds a free spot around its node, further out with a thin lead.
      ctx.font = `560 12px ${c.font}`
      ctx.textBaseline = 'middle'
      const placedNodes: { n: MapNode; x: number; y: number }[] = []
      for (const n of s.nodes) {
        if (!n.placed || !projFront(view, [n.lon, n.lat])) continue
        placedNodes.push({ n, x: PX, y: PY })
      }
      spread(placedNodes, 15)
      const nodeXY: Hit[] = []
      for (const { n, x, y } of placedNodes) {
        const col = n.online ? c.chalk : c.ash
        if (n.online && fancy) {
          const k = (t % 2.4) / 2.4
          ctx.beginPath()
          ctx.arc(x, y, 6 + k * 14, 0, Math.PI * 2)
          ctx.strokeStyle = withAlpha(c.chalk, 0.45 * (1 - k))
          ctx.lineWidth = 1.5
          ctx.stroke()
        }
        ctx.beginPath()
        ctx.moveTo(x, y - 6.5)
        ctx.lineTo(x + 6.5, y)
        ctx.lineTo(x, y + 6.5)
        ctx.lineTo(x - 6.5, y)
        ctx.closePath()
        ctx.fillStyle = col
        ctx.fill()
        ctx.strokeStyle = c.sea
        ctx.lineWidth = 2
        ctx.stroke()
        if (s.selected?.type === 'node' && s.selected.node.id === n.id) {
          ctx.beginPath()
          ctx.arc(x, y, 11, 0, Math.PI * 2)
          ctx.strokeStyle = c.chalk
          ctx.lineWidth = 1.5
          ctx.stroke()
        }
        nodeXY.push({ x, y, r: 12, item: { type: 'node', node: n } })
      }
      placeNames(
        placedNodes.map(({ n, x, y }) => ({ id: n.id, x, y, w: ctx.measureText(n.name).width })),
        s.tags,
        t,
        w,
        h,
      )
      const glide = still ? 1 : Math.min(1, dt * 9)
      for (const { n, x, y } of placedNodes) {
        const tag = s.tags.get(n.id)
        if (!tag || tag.hidden) continue
        const tw = ctx.measureText(n.name).width
        const box = spotBox(tag.spot, x, y, tw)
        tag.x += (box[0] - x - tag.x) * glide
        tag.y += (box[1] - y - tag.y) * glide
        const lx = x + tag.x + 2
        const ly = y + tag.y + 8
        if (SPOTS[tag.spot].far) {
          // the lead: from the marker to the nearest edge of the name
          const ex = Math.max(lx - 3, Math.min(lx + tw + 3, x))
          const ey = Math.max(ly - 7, Math.min(ly + 7, y))
          const d = Math.hypot(ex - x, ey - y)
          if (d > 9) {
            ctx.beginPath()
            ctx.moveTo(x + ((ex - x) / d) * 8, y + ((ey - y) / d) * 8)
            ctx.lineTo(ex, ey)
            ctx.strokeStyle = withAlpha(c.sea, 0.7)
            ctx.lineWidth = 3
            ctx.stroke()
            ctx.strokeStyle = withAlpha(c.chalk, 0.55)
            ctx.lineWidth = 1
            ctx.stroke()
          }
        }
        ctx.lineWidth = 3
        ctx.strokeStyle = withAlpha(c.sea, 0.85)
        ctx.fillStyle = n.online ? c.chalk : c.ash
        ctx.strokeText(n.name, lx, ly)
        ctx.fillText(n.name, lx, ly)
      }
      ctx.textBaseline = 'alphabetic'
      s.nodeXY = nodeXY
      s.extraHits = extra
      s.cost += (performance.now() - began - s.cost) * 0.05
    }
    raf = requestAnimationFrame(frame)
    return () => cancelAnimationFrame(raf)
  }, [world])

  // Wheel zoom needs a non-passive listener.
  useEffect(() => {
    const cv = canvas.current
    if (!cv) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      zoomTo(st.current.zoom * Math.exp(-e.deltaY * 0.0015))
    }
    cv.addEventListener('wheel', onWheel, { passive: false })
    return () => cv.removeEventListener('wheel', onWheel)
  }, [world])

  const zoomTo = (z: number) => {
    const s = st.current
    s.zoom = Math.max(0.8, Math.min(8, z))
    s.lastTouch = performance.now()
  }

  /** What is under a point of the canvas, worked out from the last frame. */
  const hitAt = (x: number, y: number) => {
    const s = st.current
    const v = s.view
    if (!v) return null
    let best: Hit | null = null
    let bestD = Infinity
    const consider = (h: Hit, bias: number) => {
      const d = Math.hypot(h.x - x, h.y - y)
      // nodes win over points under them, points over the heat glow
      const score = d + bias
      if (d <= h.r && score < bestD) {
        best = h
        bestD = score
      }
    }
    for (const h of s.nodeXY) consider(h, -6)
    for (const h of s.extraHits) consider(h, 0)
    const now = Date.now()
    s.points.forEach((p, i) => {
      if (s.fade && (now - s.pointLast[i]) / 1000 > (p.kind === 'out' ? s.outFor : s.liveFor)) return
      if (!projFront(v, [p.lon, p.lat])) return
      if (Math.abs(PX - x) > 20 || Math.abs(PY - y) > 20) return
      const r = 2.2 + 5.5 * Math.sqrt(p.n / (s.maxBy[p.kind] || 1))
      consider({ x: PX, y: PY, r: Math.max(8, r + 4), item: { type: 'point', point: p } }, 0)
    })
    if (s.heatShown) {
      for (const hc of s.heat) {
        if (!projFront(v, [hc.lon, hc.lat])) continue
        if (Math.abs(PX - x) > 20 || Math.abs(PY - y) > 20) continue
        const k = Math.sqrt(hc.ips / s.heatMax)
        consider({ x: PX, y: PY, r: Math.max(5, 3 + 7 * k), item: { type: 'heat', cell: hc } }, 8)
      }
    }
    return best as Hit | null
  }

  const local = (e: React.PointerEvent) => {
    const r = canvas.current!.getBoundingClientRect()
    return [e.clientX - r.left, e.clientY - r.top] as const
  }

  const pinchSpan = () => {
    const [a, b] = [...st.current.touches.values()]
    return Math.hypot(a.x - b.x, a.y - b.y)
  }

  const endPointer = (e: React.PointerEvent) => {
    const s = st.current
    s.touches.delete(e.pointerId)
    if (s.touches.size < 2) s.pinch = 0
  }

  return (
    <div className="wm" ref={wrap}>
      {failed ? <div className="wm-note">Не удалось загрузить контуры стран.</div> : !world ? <div className="wm-note">Загрузка карты…</div> : null}
      <canvas ref={glCanvas} className="wm-gl" aria-hidden />
      <canvas
        ref={canvas}
        className="wm-canvas"
        role="img"
        aria-label="Карта: ноды, атаки, блок-листы и клиенты. Таблица под картой повторяет её данные."
        onPointerDown={(e) => {
          const [x, y] = local(e)
          const s = st.current
          s.touches.set(e.pointerId, { x, y })
          if (s.touches.size === 2) {
            // two fingers: a pinch, not a drag
            s.drag = null
            s.pinch = pinchSpan()
          } else {
            s.drag = { x, y, moved: 0 }
          }
          s.vel = [0, 0]
          s.flight = null
          s.lastTouch = performance.now()
          e.currentTarget.setPointerCapture(e.pointerId)
        }}
        onPointerMove={(e) => {
          const [x, y] = local(e)
          const s = st.current
          s.inside = true
          if (s.touches.has(e.pointerId)) s.touches.set(e.pointerId, { x, y })
          if (s.pinch && s.touches.size === 2) {
            const span = pinchSpan()
            if (span > 10) {
              zoomTo((s.zoom * span) / s.pinch)
              s.pinch = span
            }
            return
          }
          if (s.drag) {
            const dx = x - s.drag.x
            const dy = y - s.drag.y
            s.drag.moved += Math.abs(dx) + Math.abs(dy)
            const k = (s.mode === 'globe' ? 0.28 : 0.22) / s.zoom
            if (s.mode === 'globe') {
              s.vel = [dx * k, -dy * k]
              s.rot = [s.rot[0] + dx * k, Math.max(-85, Math.min(85, s.rot[1] - dy * k))]
            } else {
              s.vel = [dx * k, 0]
              s.rot = [s.rot[0] + dx * k, 0]
              s.panY = Math.max(-s.h * (s.zoom - 1), Math.min(s.h * (s.zoom - 1), s.panY + dy))
            }
            s.drag.x = x
            s.drag.y = y
            s.lastTouch = performance.now()
            setTip(null)
            return
          }
          const h = hitAt(x, y)
          setTip(h ? { x: h.x, y: h.y, item: h.item } : null)
          e.currentTarget.style.cursor = h ? 'pointer' : 'grab'
        }}
        onPointerUp={(e) => {
          const s = st.current
          const [x, y] = local(e)
          const click = s.drag && s.drag.moved < 5 && s.touches.size <= 1
          endPointer(e)
          s.drag = null
          s.lastTouch = performance.now()
          if (click) {
            const h = hitAt(x, y)
            onSelect(h ? h.item : null)
          }
        }}
        onPointerCancel={(e) => {
          endPointer(e)
          st.current.drag = null
        }}
        onPointerLeave={() => {
          st.current.inside = false
          setTip(null)
        }}
      />
      {tip && (
        <div
          className="wm-tip"
          style={tip.x > st.current.w / 2 ? { right: st.current.w - tip.x + 14, top: tip.y } : { left: tip.x + 14, top: tip.y }}
        >
          {renderTip(tip.item)}
        </div>
      )}
      <div className="wm-zoom">
        <button type="button" onClick={() => zoomTo(st.current.zoom * 1.4)} aria-label="Приблизить">
          +
        </button>
        <button type="button" onClick={() => zoomTo(st.current.zoom / 1.4)} aria-label="Отдалить">
          −
        </button>
      </div>
    </div>
  )
}
