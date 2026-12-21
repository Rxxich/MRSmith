// Rare sights on the map, with "Редкие события" on: meteors, a rocket
// launch from a real launch site, a thunderstorm on the night side, a comet
// passing in space beside the globe. None has anything to do with the data
// and none answers the pointer.

type LL = [number, number]

/** A point on screen; z: depth on the globe, > 0 on the near side. */
export interface Pt {
  x: number
  y: number
  z: number
}

/** What one frame gives the sights to draw with. */
export interface SightFrame {
  ctx: CanvasRenderingContext2D
  t: number
  dt: number
  w: number
  h: number
  cx: number
  cy: number
  R: number
  globe: boolean
  zoom: number
  /** Brightness of glows, 1 = normal. */
  glow: number
  /** A place in degrees at a height in globe radii: where it is on screen, or null when the globe hides it. */
  at: (lon: number, lat: number, lift: number) => Pt | null
  /** How deep in the night a place is: > 0 at night, 1 at midnight. */
  night: (lon: number, lat: number) => number
}

const RAD = Math.PI / 180
const TAU = Math.PI * 2
const rnd = Math.random

// Seconds of the map on screen until the next of each. They count only
// while the map is shown and live outside the component, so leaving the
// page and coming back neither resets nor fires them.
const rare = {
  rocket: 300 + rnd() * 600,
  meteor: 30 + rnd() * 60,
  storm: 60 + rnd() * 120,
  comet: 900 + rnd() * 900,
}

// sights called up anew: the one on screen goes and a new one comes
const recall = new Set<string>()

/** Calls a sight up now (from the console in development). */
export function callSight(k: string) {
  if (!(k in rare)) return
  rare[k as keyof typeof rare] = 0
  recall.add(k)
}

// Launch sites and the usual direction of their launches (degrees from north).
const LAUNCH_SITES: { lat: number; lon: number; az: number }[] = [
  { lat: 45.92, lon: 63.34, az: 64 }, // Baikonur
  { lat: 51.88, lon: 128.33, az: 52 }, // Vostochny
  { lat: 62.93, lon: 40.58, az: 15 }, // Plesetsk
  { lat: 28.49, lon: -80.58, az: 90 }, // Cape Canaveral
  { lat: 34.74, lon: -120.57, az: 190 }, // Vandenberg
  { lat: 5.24, lon: -52.77, az: 90 }, // Kourou
  { lat: 40.96, lon: 100.29, az: 140 }, // Jiuquan
  { lat: 19.61, lon: 110.95, az: 110 }, // Wenchang
  { lat: 30.4, lon: 130.97, az: 100 }, // Tanegashima
  { lat: 13.72, lon: 80.23, az: 135 }, // Sriharikota
  { lat: 25.99, lon: -97.15, az: 95 }, // Boca Chica
  { lat: -39.26, lon: 177.86, az: 90 }, // Mahia
]

/** The place d degrees away from lon/lat at a bearing (degrees from north). */
export function dest(lon: number, lat: number, az: number, d: number): LL {
  const f1 = lat * RAD
  const b = az * RAD
  const dd = d * RAD
  const f2 = Math.asin(Math.sin(f1) * Math.cos(dd) + Math.cos(f1) * Math.sin(dd) * Math.cos(b))
  const l2 = lon * RAD + Math.atan2(Math.sin(b) * Math.sin(dd) * Math.cos(f1), Math.cos(dd) - Math.sin(f1) * Math.sin(f2))
  return [((((l2 / RAD + 180) % 360) + 360) % 360) - 180, f2 / RAD]
}

function smooth(a: number, b: number, x: number) {
  const k = Math.min(1, Math.max(0, (x - a) / (b - a)))
  return k * k * (3 - 2 * k)
}

function clamp01(x: number) {
  return x < 0 ? 0 : x > 1 ? 1 : x
}

/** A soft round light to stamp; `soft` makes the falloff gentle (smoke, clouds). */
function sprite(rgb: string, size = 64, soft = false) {
  const c = document.createElement('canvas')
  c.width = c.height = size
  const g = c.getContext('2d')!
  const r = size / 2
  const grad = g.createRadialGradient(r, r, 0, r, r, r)
  if (soft) {
    grad.addColorStop(0, `rgba(${rgb},1)`)
    grad.addColorStop(0.4, `rgba(${rgb},0.7)`)
    grad.addColorStop(0.75, `rgba(${rgb},0.22)`)
    grad.addColorStop(1, `rgba(${rgb},0)`)
  } else {
    grad.addColorStop(0, `rgba(${rgb},1)`)
    grad.addColorStop(0.3, `rgba(${rgb},0.45)`)
    grad.addColorStop(1, `rgba(${rgb},0)`)
  }
  g.fillStyle = grad
  g.fillRect(0, 0, size, size)
  return c
}

function stamp(ctx: CanvasRenderingContext2D, img: HTMLCanvasElement, x: number, y: number, r: number, a: number) {
  if (a <= 0.004 || r <= 0.1) return
  ctx.globalAlpha = Math.min(1, a)
  ctx.drawImage(img, x - r, y - r, r * 2, r * 2)
}

function line(ctx: CanvasRenderingContext2D, a: Pt, b: Pt, width: number, style: string) {
  ctx.beginPath()
  ctx.moveTo(a.x, a.y)
  ctx.lineTo(b.x, b.y)
  ctx.lineWidth = width
  ctx.strokeStyle = style
  ctx.stroke()
}

type RGB = [number, number, number]
function mix(a: RGB, b: RGB, k: number, alpha: number) {
  return `rgba(${Math.round(a[0] + (b[0] - a[0]) * k)},${Math.round(a[1] + (b[1] - a[1]) * k)},${Math.round(a[2] + (b[2] - a[2]) * k)},${clamp01(alpha)})`
}

function inside(f: SightFrame, p: Pt, m: number) {
  return p.x > f.w * m && p.x < f.w * (1 - m) && p.y > f.h * m && p.y < f.h * (1 - m)
}

/** A point on the near side of the globe (or anywhere on the flat map). */
function front(f: SightFrame, p: Pt | null, min = 0.03): p is Pt {
  return !!p && (!f.globe || p.z > min)
}

function randomPlace(maxLat = 90): LL {
  const z = Math.sin(maxLat * RAD)
  return [rnd() * 360 - 180, Math.asin((rnd() * 2 - 1) * z) / RAD]
}

// ---- meteors ---------------------------------------------------------------

interface Meteor {
  from: LL
  az: number
  len: number // degrees over the ground
  l0: number // height where it lights up
  l1: number // height where it burns out
  start: number
  life: number
  bolide: boolean
  head: RGB
  sparks: { a: number; v: number; life: number }[]
}

// The colours of the glow round the head: magnesium green, blue-white, sodium yellow.
const METEOR_HEADS: RGB[] = [
  [150, 255, 190],
  [190, 215, 255],
  [255, 232, 170],
]

// ---- the launch ------------------------------------------------------------

const IGNITION = 1.4 // seconds on the pad before it lifts off
const STAGING = 12 // seconds of flight to the first stage falling away
const COAST = 0.9 // between the stages
const BURN = 27 // seconds of flight to the end of the upper stage's burn
const LINGER = 11 // the trail stays after that

/** Distance along the climb: it gathers speed for 4 s, then keeps it. */
function climb(q: number) {
  return q < 4 ? (q * q) / 8 : q - 2
}
function rocketLift(q: number) {
  return 0.11 * (1 - Math.exp(-climb(q) / 9))
}
function rocketDown(q: number) {
  return 30 * (Math.max(0, climb(q)) / 25) ** 1.8
}
/** How hard the engines burn at a flight time, and on which stage. */
function engine(q: number): [number, 1 | 2] {
  if (q < STAGING) return [smooth(0, 0.4, q) * (1 - smooth(STAGING - 0.3, STAGING, q)), 1]
  return [smooth(STAGING + COAST, STAGING + COAST + 0.35, q) * (1 - smooth(BURN - 2.5, BURN, q)), 2]
}

interface Rocket {
  site: (typeof LAUNCH_SITES)[number]
  start: number
  smoke: { a: number; d: number; s: number }[]
}

// ---- the thunderstorm ------------------------------------------------------

interface Cell {
  dx: number
  dy: number
  puffs: { dx: number; dy: number; r: number }[] // degrees
}
interface Flash {
  t: number
  cell: number
  strokes: { o: number; d: number; k: number }[]
  bolt: [number, number][][] | null // lines in degrees from the cell
}
interface Storm {
  at: LL
  start: number
  life: number
  cells: Cell[]
  flashes: Flash[]
}

/** Branching lightning running across the cloud tops, in degrees. */
function makeBolt(): [number, number][][] {
  const lines: [number, number][][] = []
  const walk = (x: number, y: number, ang: number, len: number, n: number) => {
    // zigzags round one heading that wanders a little
    const pts: [number, number][] = [[x, y]]
    const step = len / n
    for (let i = 0; i < n; i++) {
      ang += (rnd() - 0.5) * 0.35
      const a = ang + (rnd() - 0.5) * 1.5
      x += Math.cos(a) * step
      y += Math.sin(a) * step * 0.8
      pts.push([x, y])
    }
    lines.push(pts)
    return pts
  }
  const main = walk((rnd() - 0.5) * 1.2, (rnd() - 0.5) * 1.2, rnd() * TAU, 2.6 + rnd() * 2.6, 10 + Math.floor(rnd() * 6))
  const branches = 2 + Math.floor(rnd() * 3)
  for (let i = 0; i < branches; i++) {
    const j = 1 + Math.floor(rnd() * (main.length - 2))
    const from = main[j]
    // a branch leaves at an angle to the main channel
    const along = Math.atan2(main[j + 1][1] - from[1], main[j + 1][0] - from[0])
    walk(from[0], from[1], along + (rnd() < 0.5 ? -1 : 1) * (0.4 + rnd() * 0.6), 0.9 + rnd() * 1.4, 4 + Math.floor(rnd() * 4))
  }
  return lines
}

function makeStorm(at: LL, start: number): Storm {
  const life = 38 + rnd() * 16
  // a line of storm cells, as a squall line
  const n = 4 + Math.floor(rnd() * 3)
  const axis = rnd() * Math.PI
  const cells: Cell[] = []
  for (let i = 0; i < n; i++) {
    const along = (i - (n - 1) / 2) * (2.4 + rnd() * 1)
    const across = (rnd() - 0.5) * 2.4
    const puffs = Array.from({ length: 7 + Math.floor(rnd() * 4) }, () => ({ dx: (rnd() - 0.5) * 3.2, dy: (rnd() - 0.5) * 2.4, r: 0.8 + rnd() * 1.1 }))
    cells.push({ dx: Math.cos(axis) * along - Math.sin(axis) * across, dy: (Math.sin(axis) * along + Math.cos(axis) * across) * 0.8, puffs })
  }
  // The flashes: few at first, a busy middle, dying away; often one cell
  // sets off its neighbour a moment later.
  const flashes: Flash[] = []
  let tt = 1.2
  let cell = Math.floor(rnd() * n)
  while (tt < life - 2) {
    const act = Math.sin((Math.PI * tt) / life) ** 0.7
    const strokes: Flash['strokes'] = []
    const m = 1 + Math.floor(rnd() * 4)
    let o = 0
    for (let j = 0; j < m; j++) {
      strokes.push({ o, d: 0.05 + rnd() * 0.08, k: j === 0 ? 1 : 0.45 + rnd() * 0.5 })
      o += 0.06 + rnd() * 0.14
    }
    flashes.push({ t: tt, cell, strokes, bolt: rnd() < 0.6 ? makeBolt() : null })
    if (rnd() < 0.4) {
      tt += 0.08 + rnd() * 0.25
      cell = Math.max(0, Math.min(n - 1, cell + (rnd() < 0.5 ? -1 : 1)))
    } else {
      tt += 0.15 + (-Math.log(1 - rnd()) * 0.75) / (0.25 + act)
      cell = Math.floor(rnd() * n)
    }
  }
  return { at, start, life, cells, flashes }
}

/** Brightness of a flash at a time since it began: quick strokes, each fading fast. */
function flashLight(fl: Flash, since: number) {
  let e = 0
  for (const s of fl.strokes) {
    const q = since - s.o
    if (q < 0) continue
    e = Math.max(e, s.k * (q < 0.015 ? q / 0.015 : Math.exp(-(q - 0.015) / s.d)))
  }
  return e
}

// ---- the comet -------------------------------------------------------------

interface Comet {
  // its line in globe radii from the centre of the globe
  px: number
  py: number
  dx: number
  dy: number
  s0: number
  s1: number
  start: number
  life: number
  bend: number
}

// ---- all together ----------------------------------------------------------

export class Sights {
  private rocket: Rocket | null = null
  private meteors: Meteor[] = []
  private storm: Storm | null = null
  private comet: Comet | null = null
  private fire = sprite('255,200,140')
  private hot = sprite('255,246,228', 32)
  private ice = sprite('220,235,255')
  private bolt = sprite('175,190,255')
  private smoke = sprite('196,198,204', 64, true)
  private plume = sprite('205,220,245', 32, true)
  private cloud = sprite('6,9,15', 64, true)
  private coma = sprite('150,255,215')
  private dust = sprite('255,236,205', 64, true)
  private heads = METEOR_HEADS.map((c) => sprite(c.join(',')))

  /** Whether anything is on screen now. */
  get busy() {
    return !!(this.rocket || this.storm || this.comet || this.meteors.length)
  }

  draw(f: SightFrame) {
    if (recall.size) {
      if (recall.has('rocket')) this.rocket = null
      if (recall.has('storm')) this.storm = null
      if (recall.has('comet')) this.comet = null
      recall.clear()
    }
    if (!this.rocket) rare.rocket -= f.dt
    if (!this.storm) rare.storm -= f.dt
    if (f.globe && !this.comet) rare.comet -= f.dt
    rare.meteor -= f.dt

    if (!this.comet && f.globe && rare.comet <= 0) {
      this.comet = this.newComet(f)
      rare.comet = this.comet ? 1800 + rnd() * 1800 : 60
    }
    if (!this.storm && rare.storm <= 0) {
      this.storm = this.newStorm(f)
      rare.storm = this.storm ? 150 + rnd() * 210 : 30
    }
    if (!this.rocket && rare.rocket <= 0) {
      this.rocket = this.newRocket(f)
      rare.rocket = this.rocket ? 900 + rnd() * 900 : 60
    }
    if (rare.meteor <= 0) {
      rare.meteor = 45 + rnd() * 105
      this.newMeteors(f)
    }

    const ctx = f.ctx
    ctx.save()
    // square ends: round ones would add up into beads where the pieces of
    // a trail meet
    ctx.lineCap = 'butt'
    ctx.lineJoin = 'round'
    if (this.comet && !this.drawComet(f, this.comet)) this.comet = null
    if (this.storm && !this.drawStorm(f, this.storm)) this.storm = null
    if (this.rocket && !this.drawRocket(f, this.rocket)) this.rocket = null
    this.meteors = this.meteors.filter((m) => this.drawMeteor(f, m))
    ctx.restore()
  }

  // ---- meteors -------------------------------------------------------------

  private newMeteors(f: SightFrame) {
    let first: Meteor | null = null
    for (let i = 0; i < 200 && !first; i++) first = this.meteor(f, randomPlace(), rnd() * 360, f.t)
    if (!first) return
    this.meteors.push(first)
    // now and then a shower: a few more from the same side of the sky
    if (rnd() < 0.3) {
      const n = 2 + Math.floor(rnd() * 4)
      for (let i = 0; i < n; i++) {
        for (let j = 0; j < 30; j++) {
          const m = this.meteor(f, dest(first.from[0], first.from[1], rnd() * 360, 2 + rnd() * 9), first.az + (rnd() - 0.5) * 8, f.t + 0.5 + rnd() * 5)
          if (m) {
            this.meteors.push(m)
            break
          }
        }
      }
    }
  }

  private meteor(f: SightFrame, from: LL, az: number, start: number): Meteor | null {
    const bolide = rnd() < 0.15
    const len = bolide ? 13 + rnd() * 6 : 10 + rnd() * 6
    const l0 = 0.15 + rnd() * 0.1
    const l1 = bolide ? 0.01 : 0.025
    const a = f.at(from[0], from[1], l0)
    const end = dest(from[0], from[1], az, len)
    const b = f.at(end[0], end[1], l1)
    if (!a || !b || !inside(f, a, 0.05) || !inside(f, b, 0.08)) return null
    if (f.globe && b.z < 0.15) return null
    // long enough on screen to read as a streak
    if (Math.hypot(b.x - a.x, b.y - a.y) < Math.min(f.w, f.h) * 0.14) return null
    return {
      from,
      az,
      len,
      l0,
      l1,
      start,
      life: bolide ? 1.9 + rnd() * 0.5 : 0.75 + rnd() * 0.4,
      bolide,
      head: METEOR_HEADS[Math.floor(rnd() * METEOR_HEADS.length)],
      sparks: bolide ? Array.from({ length: 5 + Math.floor(rnd() * 4) }, () => ({ a: (rnd() - 0.5) * 1.1, v: 25 + rnd() * 45, life: 0.5 + rnd() * 0.7 })) : [],
    }
  }

  private drawMeteor(f: SightFrame, m: Meteor) {
    const age = f.t - m.start
    const train = m.bolide ? 3.2 : 1.4
    if (age > m.life + train) return false
    if (age < 0) return true
    const ctx = f.ctx
    const g = f.glow
    const zs = Math.min(1.6, Math.sqrt(f.zoom))
    const wk = (m.bolide ? 1.8 : 1.1) * zs
    const pos = (q: number) => {
      const ll = dest(m.from[0], m.from[1], m.az, m.len * q)
      return f.at(ll[0], ll[1], m.l0 + (m.l1 - m.l0) * q)
    }
    const k = Math.min(1, age / m.life)
    ctx.globalCompositeOperation = 'lighter'

    // The train: the air it went through glows a little longer.
    {
      const N = 22
      let prev: Pt | null = null
      for (let j = 0; j <= N; j++) {
        const q = (k * j) / N
        const p = pos(q)
        if (p && prev) {
          const since = age - q * m.life
          const a = 0.22 * smooth(0.05, 0.35, q) * clamp01(1 - since / train) * (m.bolide ? 1.4 : 1)
          if (a > 0.004) line(ctx, prev, p, (1.2 + since * 1.6) * zs, mix([200, 215, 255], [150, 170, 220], clamp01(since / train), a * g))
        }
        prev = p
      }
    }

    // Brightness: it lights up in thicker air; a fireball flares at the end.
    const bright = smooth(0, 0.3, k) * (m.bolide ? 1 + 0.9 * smooth(0.55, 0.95, k) : 1 - 0.5 * smooth(0.8, 1, k))

    if (age <= m.life) {
      // the streak: white at the head, through yellow to a red-orange end
      const tail = (0.12 + 0.26 * smooth(0, 0.7, k)) * (m.bolide ? 1.3 : 1)
      const q0 = Math.max(0, k - tail)
      const N = 18
      const pts: (Pt | null)[] = []
      for (let j = 0; j <= N; j++) pts.push(pos(q0 + ((k - q0) * j) / N))
      for (const pass of [0, 1]) {
        for (let j = 1; j <= N; j++) {
          const a = pts[j - 1]
          const b = pts[j]
          if (!a || !b) continue
          const s = j / N // 1 at the head
          if (pass === 0) line(ctx, a, b, (1.5 + 5 * s) * wk, mix([255, 150, 80], m.head, s, 0.16 * s * s * bright * g))
          else line(ctx, a, b, (0.3 + 1.5 * s) * wk, mix([255, 120, 60], [255, 250, 235], s ** 0.7, 0.95 * s ** 1.4 * bright * g))
        }
      }
      const h = pts[N]
      if (h) {
        const img = this.heads[METEOR_HEADS.indexOf(m.head)]
        stamp(ctx, img, h.x, h.y, (3.5 + 3.5 * bright) * wk, 0.75 * bright * g)
        stamp(ctx, this.hot, h.x, h.y, 2 * wk, bright * g)
        // a fireball sheds sparks as it goes
        if (m.bolide && k > 0.4) {
          for (let i = 0; i < 3; i++) {
            const sq = k - 0.02 - rnd() * 0.08
            const sp = pos(sq)
            if (sp) stamp(ctx, this.fire, sp.x + (rnd() - 0.5) * 4 * zs, sp.y + (rnd() - 0.5) * 4 * zs, 1.6 * zs, 0.7 * g)
          }
        }
      }
    } else {
      const end = pos(1)
      if (end) {
        const since = age - m.life
        if (m.bolide) {
          // the fireball bursts and its pieces fly on, burning out
          const kf = clamp01(since / 0.6)
          stamp(ctx, this.heads[METEOR_HEADS.indexOf(m.head)], end.x, end.y, (10 + 30 * kf) * zs, (1 - kf) ** 2 * g)
          stamp(ctx, this.hot, end.x, end.y, (4 + 6 * kf) * zs, (1 - kf) * g)
          const back = pos(0.97)
          if (back) {
            const dl = Math.hypot(end.x - back.x, end.y - back.y) || 1
            const dx = (end.x - back.x) / dl
            const dy = (end.y - back.y) / dl
            for (const s of m.sparks) {
              const ks = since / s.life
              if (ks >= 1) continue
              const ca = Math.cos(s.a)
              const sa = Math.sin(s.a)
              const vx = dx * ca - dy * sa
              const vy = dx * sa + dy * ca
              const d = s.v * zs * since * (1 - ks / 2)
              const x = end.x + vx * d
              const y = end.y + vy * d
              ctx.globalAlpha = 1
              line(ctx, { x: x - vx * 5 * zs, y: y - vy * 5 * zs, z: 0 }, { x, y, z: 0 }, 1.1 * zs, `rgba(255,190,120,${0.8 * (1 - ks) * g})`)
              stamp(ctx, this.fire, x, y, 2.2 * zs, (1 - ks) * g)
            }
          }
        } else if (since < 0.2) {
          stamp(ctx, this.heads[METEOR_HEADS.indexOf(m.head)], end.x, end.y, 6 * wk, (1 - since / 0.2) * 0.6 * g)
        }
      }
    }
    ctx.globalAlpha = 1
    ctx.globalCompositeOperation = 'source-over'
    return true
  }

  // ---- the launch ----------------------------------------------------------

  private newRocket(f: SightFrame): Rocket | null {
    const ok = (s: (typeof LAUNCH_SITES)[number]) => {
      const p = f.at(s.lon, s.lat, 0)
      if (!front(f, p, 0.15) || !inside(f, p, 0.15)) return 0
      // better when the climb is seen from the side a little and the
      // flight stays in view
      const end = dest(s.lon, s.lat, s.az, rocketDown(BURN))
      const e = f.at(end[0], end[1], rocketLift(BURN))
      return e && inside(f, e, 0.04) ? 2 : 1
    }
    const scored = LAUNCH_SITES.map((s) => ({ s, k: ok(s) })).filter((x) => x.k > 0)
    const best = scored.some((x) => x.k === 2) ? scored.filter((x) => x.k === 2) : scored
    if (!best.length) return null
    const site = best[Math.floor(rnd() * best.length)].s
    return { site, start: f.t, smoke: Array.from({ length: 9 }, () => ({ a: rnd() * TAU, d: 0.3 + rnd() * 0.9, s: 0.6 + rnd() * 0.7 })) }
  }

  private drawRocket(f: SightFrame, r: Rocket) {
    const age = f.t - r.start
    if (age > IGNITION + BURN + LINGER) return false
    const ctx = f.ctx
    const g = f.glow
    const zs = Math.min(1.7, Math.sqrt(f.zoom))
    const { site } = r
    const q = age - IGNITION // flight time
    const pos = (qq: number) => {
      const ll = dest(site.lon, site.lat, site.az, rocketDown(qq))
      return f.at(ll[0], ll[1], rocketLift(qq))
    }
    const pad = f.at(site.lon, site.lat, 0)
    const padSeen = front(f, pad)

    // Smoke and steam rolling out over the pad.
    if (padSeen && age < 18) {
      const grow = smooth(0, 9, age)
      const a = 0.3 * smooth(IGNITION - 0.6, IGNITION + 0.6, age) * (1 - smooth(7, 18, age))
      for (const p of r.smoke) {
        const rr = (2.5 + 11 * grow) * p.s * zs
        const x = pad.x + Math.cos(p.a) * rr * p.d * 1.3
        const y = pad.y + Math.sin(p.a) * rr * p.d * 0.7
        stamp(ctx, this.smoke, x, y, rr, a)
      }
    }
    ctx.globalCompositeOperation = 'lighter'
    // Ignition: the pad lights up, then the glow follows the rocket up.
    if (padSeen && age < IGNITION + 5) {
      const k = age < IGNITION ? age / IGNITION : 1 - smooth(IGNITION, IGNITION + 5, age)
      stamp(ctx, this.fire, pad.x, pad.y, (8 + 16 * k) * zs, 0.9 * k * g)
    }

    // The trail of exhaust: bright and narrow behind the rocket, wider,
    // cooler and fainter the longer it hangs in the air.
    if (q > 0) {
      const upto = Math.min(q, BURN)
      const n = Math.max(1, Math.ceil(upto / 0.3))
      let prev: Pt | null = null
      let prevQ = 0
      for (let j = 0; j <= n; j++) {
        const qi = (upto * j) / n
        const [e] = engine(qi)
        const p = e > 0.05 ? pos(qi) : null
        if (p && prev) {
          const since = q - (qi + prevQ) / 2
          const hl = rocketLift(qi) / 0.11
          const a = (0.75 * Math.exp(-since / 5) + 0.25) * (1 - smooth(BURN + 3, BURN + LINGER, q)) * e
          // a soft plume spreading as it hangs in the thin air...
          const r = (1.6 + 3.5 * hl + since * 0.45) * zs
          const L = Math.hypot(p.x - prev.x, p.y - prev.y)
          const steps = Math.max(1, Math.ceil(L / Math.max(1.2, r * 0.45)))
          const warm = clamp01(1 - since / 2.5)
          for (let i = 0; i < steps; i++) {
            const k = (i + 0.5) / steps
            const x = prev.x + (p.x - prev.x) * k
            const y = prev.y + (p.y - prev.y) * k
            stamp(ctx, this.plume, x, y, r, 0.09 * a * (1 - 0.5 * warm) * g)
            if (warm > 0) stamp(ctx, this.fire, x, y, r * 0.8, 0.12 * a * warm * g)
          }
          // ...round a thin bright thread where it is fresh
          line(ctx, prev, p, 0.9 * zs, mix([200, 215, 240], [255, 236, 200], warm, 0.55 * a * Math.exp(-since / 4) * g))
        }
        prev = p
        prevQ = qi
      }
    }

    // The first stage falls away and drops back, the upper stage lights up.
    if (q > STAGING && q < STAGING + 8) {
      const k = (q - STAGING) / 8
      const ll = dest(site.lon, site.lat, site.az, rocketDown(STAGING) + 1.4 * k)
      const p = f.at(ll[0], ll[1], rocketLift(STAGING) * (1 - 0.9 * k * k))
      if (p) {
        stamp(ctx, this.fire, p.x, p.y, 2.6 * zs, 0.75 * (1 - k) * (0.7 + 0.3 * Math.sin(f.t * 23)) * g)
        if (q < STAGING + 0.6) {
          const kk = (q - STAGING) / 0.6
          stamp(ctx, this.ice, p.x, p.y, (5 + 18 * kk) * zs, (1 - kk) ** 1.5 * g)
        }
      }
    }

    // The rocket itself.
    const head = q > 0 ? pos(q) : null
    if (head && age < IGNITION + BURN + 4) {
      // its heading on screen
      let ahead = pos(q + 0.25)
      let dx = ahead ? ahead.x - head.x : 0
      let dy = ahead ? ahead.y - head.y : 0
      if (Math.hypot(dx, dy) < 0.2) {
        // climbing straight at the viewer: show it heading away from the
        // centre of the globe (or up on the flat map)
        ahead = pos(q + 3)
        dx = f.globe ? head.x - f.cx : 0
        dy = f.globe ? head.y - f.cy : -1
        if (Math.hypot(dx, dy) < 1 && ahead) {
          dx = ahead.x - head.x
          dy = ahead.y - head.y
        }
      }
      const dl = Math.hypot(dx, dy) || 1
      dx /= dl
      dy /= dl
      const [e, stage] = engine(q)
      const hl = clamp01(rocketLift(q) / 0.11)
      const flick = 1 + 0.12 * Math.sin(f.t * 47) + 0.08 * Math.sin(f.t * 31)
      if (e > 0.01) {
        // High up the exhaust spreads into a wide glowing fan.
        const fan = (10 + 46 * smooth(0.25, 0.95, hl)) * zs
        ctx.save()
        ctx.translate(head.x, head.y)
        ctx.rotate(Math.atan2(-dy, -dx))
        ctx.scale(1, 0.32 + 0.28 * hl)
        ctx.globalAlpha = Math.min(1, (0.22 + 0.25 * hl) * e * g)
        ctx.drawImage(stage === 1 ? this.dust : this.ice, -fan * 0.12, -fan, fan * 2, fan * 2)
        ctx.restore()
        // the flame
        const L = (stage === 1 ? 13 : 9) * flick * zs * (0.6 + 0.4 * e)
        const W = (stage === 1 ? 2.8 : 2) * zs
        ctx.save()
        ctx.translate(head.x, head.y)
        ctx.rotate(Math.atan2(-dy, -dx))
        const fl = ctx.createLinearGradient(0, 0, L, 0)
        if (stage === 1) {
          fl.addColorStop(0, `rgba(255,252,235,${e})`)
          fl.addColorStop(0.25, `rgba(255,215,130,${0.9 * e})`)
          fl.addColorStop(0.65, `rgba(255,130,50,${0.45 * e})`)
        } else {
          fl.addColorStop(0, `rgba(245,250,255,${e})`)
          fl.addColorStop(0.3, `rgba(170,205,255,${0.8 * e})`)
          fl.addColorStop(0.7, `rgba(120,150,255,${0.35 * e})`)
        }
        fl.addColorStop(1, 'rgba(255,120,50,0)')
        ctx.globalAlpha = Math.min(1, g)
        ctx.fillStyle = fl
        ctx.beginPath()
        ctx.moveTo(0, -W * 0.55)
        ctx.quadraticCurveTo(L * 0.35, -W, L, 0)
        ctx.quadraticCurveTo(L * 0.35, W, 0, W * 0.55)
        ctx.closePath()
        ctx.fill()
        ctx.restore()
        stamp(ctx, stage === 1 ? this.fire : this.ice, head.x, head.y, (stage === 1 ? 8 : 6) * zs * flick, 0.8 * e * g)
      }
      // the body, pale against the night, ahead of the flame
      const B = (stage === 1 && q < STAGING ? 5.5 : 3.2) * zs
      const fade = 1 - smooth(IGNITION + BURN, IGNITION + BURN + 4, age)
      ctx.globalCompositeOperation = 'source-over'
      ctx.globalAlpha = fade
      line(ctx, head, { x: head.x + dx * B, y: head.y + dy * B, z: 0 }, (stage === 1 && q < STAGING ? 1.7 : 1.3) * zs, 'rgba(236,239,244,0.95)')
      ctx.globalCompositeOperation = 'lighter'
      if (e <= 0.01) stamp(ctx, this.ice, head.x, head.y, 2.5 * zs, 0.5 * fade * g)
    }
    ctx.globalAlpha = 1
    ctx.globalCompositeOperation = 'source-over'
    return true
  }

  // ---- the thunderstorm ----------------------------------------------------

  private newStorm(f: SightFrame): Storm | null {
    for (let i = 0; i < 40; i++) {
      const ll = randomPlace(32)
      if (f.night(ll[0], ll[1]) < 0.15) continue
      const p = f.at(ll[0], ll[1], 0)
      if (!front(f, p, 0.2) || !inside(f, p, 0.15)) continue
      return makeStorm(ll, f.t)
    }
    return null
  }

  private drawStorm(f: SightFrame, st: Storm) {
    const age = f.t - st.start
    if (age > st.life) return false
    const ctx = f.ctx
    const g = f.glow
    const zs = Math.min(1.6, Math.sqrt(f.zoom))
    const pxDeg = f.R * RAD
    const fade = smooth(0, 5, age) * (1 - smooth(st.life - 5, st.life, age))
    // where each cloud is on screen now
    const at = (dx: number, dy: number, lift = 0) => f.at(st.at[0] + dx / Math.max(0.3, Math.cos(st.at[1] * RAD)), st.at[1] + dy, lift)
    const cells = st.cells.map((c) => ({ c, puffs: c.puffs.map((p) => ({ p, s: at(c.dx + p.dx, c.dy + p.dy) })) }))

    // The clouds: masses dimming the lights below, their tops faintly
    // grey in the night.
    for (const { puffs } of cells) {
      for (const { p, s } of puffs) {
        if (!front(f, s)) continue
        stamp(ctx, this.cloud, s.x, s.y, p.r * pxDeg * 1.5, 0.55 * fade)
      }
    }
    ctx.globalCompositeOperation = 'lighter'
    for (const { puffs } of cells) {
      for (const { p, s } of puffs) {
        if (!front(f, s)) continue
        stamp(ctx, this.smoke, s.x, s.y, p.r * pxDeg * 1.3, 0.05 * fade * g)
      }
    }

    // Lightning lights the clouds from inside, the neighbours less.
    ctx.globalCompositeOperation = 'lighter'
    for (const fl of st.flashes) {
      const since = age - fl.t
      if (since < 0 || since > 1.2) continue
      const e = flashLight(fl, since) * fade
      if (e < 0.02) continue
      const main = st.cells[fl.cell]
      for (let i = 0; i < cells.length; i++) {
        const { c, puffs } = cells[i]
        const k = i === fl.cell ? 1 : 0.35 * Math.exp(-Math.hypot(c.dx - main.dx, c.dy - main.dy) / 1.5)
        if (k < 0.05) continue
        for (const { p, s } of puffs) {
          if (!front(f, s)) continue
          stamp(ctx, this.bolt, s.x, s.y, p.r * pxDeg * 1.4, 0.26 * e * k * g)
        }
      }
      const cs = at(main.dx, main.dy)
      if (front(f, cs)) {
        stamp(ctx, this.bolt, cs.x, cs.y, 6 * pxDeg, 0.1 * e * g)
        stamp(ctx, this.hot, cs.x, cs.y, 0.6 * pxDeg, 0.35 * e * g)
      }
      // a bolt across the cloud tops
      if (fl.bolt && e > 0.15) {
        for (const pass of [0, 1]) {
          for (const pl of fl.bolt) {
            ctx.beginPath()
            let pen = false
            for (const [x, y] of pl) {
              const p = at(main.dx + x, main.dy + y, 0.004)
              if (!front(f, p)) {
                pen = false
                continue
              }
              if (pen) ctx.lineTo(p.x, p.y)
              else ctx.moveTo(p.x, p.y)
              pen = true
            }
            ctx.lineWidth = (pass === 0 ? 4 : 1.1) * zs
            ctx.strokeStyle = pass === 0 ? `rgba(150,170,255,${0.4 * e * g})` : `rgba(248,250,255,${Math.min(1, 1.3 * e * g)})`
            ctx.globalAlpha = 1
            ctx.stroke()
          }
        }
      }
    }
    ctx.globalAlpha = 1
    ctx.globalCompositeOperation = 'source-over'
    return true
  }

  // ---- the comet -----------------------------------------------------------

  private newComet(f: SightFrame): Comet | null {
    const hw = f.w / 2 / f.R
    const hh = f.h / 2 / f.R
    for (let i = 0; i < 40; i++) {
      const ang = rnd() * TAU
      const dx = Math.cos(ang)
      const dy = Math.sin(ang)
      // its closest approach to the centre: beside the globe, now and then
      // behind it
      const off = (rnd() < 0.5 ? -1 : 1) * (0.55 + rnd() * 1.1)
      const px = -dy * off
      const py = dx * off
      // the stretch of its line on screen
      let s0 = -Infinity
      let s1 = Infinity
      for (const [p, d, lim] of [
        [px, dx, hw],
        [py, dy, hh],
      ]) {
        if (Math.abs(d) < 1e-6) {
          if (Math.abs(p) > lim) s1 = -Infinity
          continue
        }
        const a = (-lim - p) / d
        const b = (lim - p) / d
        s0 = Math.max(s0, Math.min(a, b))
        s1 = Math.min(s1, Math.max(a, b))
      }
      if (!(s1 - s0 > 1.2)) continue
      // enough of its way in open space, clear of the globe and of the
      // edges of the map
      let open = 0
      for (let j = 0; j < 40; j++) {
        const s = s0 + ((s1 - s0) * (j + 0.5)) / 40
        const x = px + dx * s
        const y = py + dy * s
        if (Math.hypot(x, y) > 1.15 && Math.abs(x) < hw - 0.08 && Math.abs(y) < hh - 0.08) open++
      }
      if (((s1 - s0) * open) / 40 < 1.1) continue
      const tail = 0.75
      return { px, py, dx, dy, s0: s0 - 0.08, s1: s1 + tail, start: f.t, life: 42 + rnd() * 14, bend: rnd() < 0.5 ? -1 : 1 }
    }
    return null
  }

  private drawComet(f: SightFrame, c: Comet) {
    const age = f.t - c.start
    if (age > c.life || !f.globe) return false
    const ctx = f.ctx
    const g = f.glow
    const R = f.R
    const k = age / c.life
    const s = c.s0 + (c.s1 - c.s0) * k
    const x = f.cx + (c.px + c.dx * s) * R
    const y = f.cy + (c.py + c.dy * s) * R
    const fade = smooth(0, 3, age) * (1 - smooth(c.life - 3, c.life, age))
    // the tails trail behind it; the dust tail bends a little to one side
    const tx = -c.dx
    const ty = -c.dy
    const nx = -ty * c.bend
    const ny = tx * c.bend

    ctx.save()
    // it is far beyond the globe: hidden where the globe is
    ctx.beginPath()
    ctx.rect(0, 0, f.w, f.h)
    ctx.arc(f.cx, f.cy, R * 1.004, 0, TAU, true)
    ctx.clip('evenodd')
    ctx.globalCompositeOperation = 'lighter'

    // The ion tail: long, straight, thin and blue, in a few strands.
    const Li = R * 0.95
    for (const [da, wd, a] of [
      [0, 1.4, 0.38],
      [0.035, 0.9, 0.2],
      [-0.03, 0.8, 0.16],
      [0, 7, 0.06],
    ]) {
      const ca = Math.cos(da)
      const sa = Math.sin(da)
      const ex = x + (tx * ca - ty * sa) * Li
      const ey = y + (tx * sa + ty * ca) * Li
      const grad = ctx.createLinearGradient(x, y, ex, ey)
      grad.addColorStop(0, `rgba(140,190,255,${a * fade * g})`)
      grad.addColorStop(0.4, `rgba(120,170,255,${a * 0.5 * fade * g})`)
      grad.addColorStop(1, 'rgba(120,170,255,0)')
      ctx.beginPath()
      ctx.moveTo(x, y)
      ctx.lineTo(ex, ey)
      ctx.lineWidth = wd
      ctx.strokeStyle = grad
      ctx.stroke()
    }

    // The dust tail: broad, warm, curving, fading out.
    const Ld = R * 0.66
    const N = 64
    for (let j = N; j >= 1; j--) {
      const q = j / N
      const px = x + tx * Ld * q + nx * Ld * 0.26 * q * q
      const py = y + ty * Ld * q + ny * Ld * 0.26 * q * q
      const r = 2 + R * 0.12 * q ** 0.75
      stamp(ctx, this.dust, px, py, r, 0.13 * (1 - q) ** 1.3 * fade * g)
    }

    // The head: a green-blue coma round a bright core.
    const tw = 1 + 0.05 * Math.sin(f.t * 3.1)
    stamp(ctx, this.coma, x, y, R * 0.05 * tw, 0.55 * fade * g)
    stamp(ctx, this.dust, x + tx * R * 0.01, y + ty * R * 0.01, R * 0.022, 0.6 * fade * g)
    stamp(ctx, this.hot, x, y, Math.max(2.5, R * 0.009), fade * g)
    ctx.restore()
    return true
  }
}
