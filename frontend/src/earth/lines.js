// Lines of streets and rivers as they lie in the files of the map: every step from point to point is told by what a road does as a rule (it goes straight on, the light along it hardly changes), and only the surprise costs room.
// Bits with odds: a range coder, two counters for each place in the model, a quick one and a slow one. What roads do as a rule is learnt beforehand from all files and lies in lines.bin, so that small files are small too.
let rooms = 0
const room = (n) => (rooms += n) - n
const NUM = 15 + 14 * 4 + 14 * 12 // places for one number: how many bits, the next two, the rest
const num = (k) => {
  const a = room(NUM * k)
  return (i) => a + i * NUM
}
const A = { head: num(6), count: num(1), len: num(4), sx: num(1), sy: num(10), major: num(88), minor: num(44), high: num(8), signS: room(8), signM: room(88), signR: room(44), signH: room(8), light: room(16 * 256) }
export const PLACES = rooms
const bits = (v) => 32 - Math.clz32(v)
const size = (v) => Math.min(10, bits(Math.abs(v)))
const SLOW = /* @__PURE__ */ Float64Array.from({ length: 256 }, (_, n) => Math.max(1 / (n + 1.6), 1 / 160))
const QUICK = /* @__PURE__ */ Float64Array.from({ length: 256 }, (_, n) => Math.max(1 / (n + 1.6), 1 / 24))
/** What is known beforehand: for each place the odds (logarithm) and how firmly they are believed. */
export const learnt = (b) => {
  const p = new Float64Array(PLACES), n = new Uint8Array(PLACES)
  for (let i = 0; i < PLACES; i++) {
    p[i] = 1 / (1 + Math.exp((128 - b[i]) / 18))
    n[i] = [0, 3, 12, 40][b[PLACES + (i >> 2)] >> ((i & 3) * 2) & 3]
  }
  return { p, n }
}
export class Odds {
  constructor({ p, n }) {
    this.a = p.slice()
    this.b = p.slice()
    this.n = n.slice()
  }
  at(i) {
    const p = ((this.a[i] + this.b[i]) * 32768 + 0.5) | 0
    return p < 32 ? 32 : p > 65504 ? 65504 : p
  }
  saw(i, v) {
    const n = this.n[i]
    this.a[i] += (v - this.a[i]) * SLOW[n]
    this.b[i] += (v - this.b[i]) * QUICK[n]
    if (n < 255)
      this.n[i]++
  }
}
/** Reads the bits back. */
export class Reader extends Odds {
  constructor(known, b, at = 0) {
    super(known)
    this.d = b
    this.i = at + 4
    this.lo = 0
    this.hi = 0xffffffff
    this.x = ((b[at] << 24) | (b[at + 1] << 16) | (b[at + 2] << 8) | b[at + 3]) >>> 0
  }
  bit(i) {
    let lo = this.lo, hi = this.hi
    const mid = lo + ((hi - lo) >>> 16) * this.at(i), v = this.x <= mid ? 1 : 0
    if (v)
      hi = mid
    else
      lo = mid + 1
    while (((lo ^ hi) & 0xff000000) === 0) {
      lo = (lo << 8) >>> 0
      hi = ((hi << 8) | 255) >>> 0
      this.x = ((this.x << 8) | (this.i < this.d.length ? this.d[this.i] : 0)) >>> 0
      this.i++
    }
    this.lo = lo
    this.hi = hi
    this.saw(i, v)
    return v
  }
}
const number = (c, a, v) => {
  const m = bits(v)
  let n = 0, r = 1, k = 1
  while (n < 14 && c.bit(a + n, n < m ? 1 : 0))
    n++
  if (n < 2)
    return n
  for (let i = n - 2, e = 0; i >= 0; i--, e++) {
    const b = c.bit(e < 2 ? a + 11 + n * 4 + k : a + 59 + n * 12 + Math.min(11, i), (v >> i) & 1)
    if (e < 2)
      k = k * 2 + b
    r = r * 2 + b
  }
  return r
}
const signed = (c, a, s, v) => {
  const m = number(c, a, Math.abs(v))
  return m && c.bit(s, v < 0 ? 1 : 0) ? -m : m
}
/** The squares of a file, by the same walk for both ways: the packer's coder is given every bit, the reader's finds it out. squares: what is to be written, or nothing; point(x, y, height, light, which, of how many), begin(square), kind(square, which). */
export const walk = (c, squares, { begin, kind, point }) => {
  const q0 = squares?.length || 0, all = number(c, A.head(0), q0)
  let w = 0, s = 0, nx = 0, ny = 0, h = 0, l = 0
  for (let i = 0; i < all; i++) {
    const q = squares?.[i]
    w += signed(c, A.head(1), A.signS + 2, q ? q.w - w : 0)
    s += signed(c, A.head(2), A.signS + 3, q ? q.s - s : 0)
    nx += signed(c, A.head(3), A.signS + 4, q ? q.nx - nx : 0)
    ny += signed(c, A.head(4), A.signS + 5, q ? q.ny - ny : 0)
    const side = number(c, A.head(5), q ? q.side : 0), own = c.bit(A.signS + 6, q?.own), to = begin({ w, s, nx, ny, side, own })
    for (let k = 0; k < 4; k++) {
      const lines = q?.lines[k], many = number(c, A.count(0), lines ? lines.length : 0)
      let x = 0, y = 0
      kind(to, k)
      for (let j = 0; j < many; j++) {
        const p = lines?.[j], n = number(c, A.len(k), p ? p.length - 2 : 0) + 2
        let px = 0, py = 0, dh = 0, dl = 0
        for (let e = 0; e < n; e++) {
          const a = p?.[e], dx = a ? a[0] - x : 0, dy = a ? a[1] - y : 0
          if (!e) {
            const u = signed(c, A.sx(0), A.signS, dx)
            x += u
            y += signed(c, A.sy(Math.min(9, size(u))), A.signS + 1, dy)
          } else { // along the longer side of the last step first; the other side is then nearly known
            const turned = Math.abs(py) > Math.abs(px), pu = turned ? py : px, pv = turned ? px : py, way = pu < 0 ? -1 : 1, u0 = turned ? dy : dx, v0 = turned ? dx : dy, one = e === 1, z = one ? 0 : size(pu)
            const m = number(c, A.major(k * 22 + (e === n - 1 ? 11 : 0) + z), Math.abs(u0)), u = m && c.bit(A.signM + z * 8 + (one ? 0 : 4) + Math.min(3, Math.round((4 * Math.abs(pv)) / (Math.abs(pu) || 1))), u0 * way < 0 ? 1 : 0) ? -way * m : way * m
            const guess = pu ? Math.round((u * pv) / pu) : 0, f = size(u), r = number(c, A.minor((k > 1 ? 22 : 0) + (one ? 11 : 0) + f), Math.abs(v0 - guess))
            const v = guess + (r && c.bit(A.signR + f * 4 + (one ? 2 : 0) + (pv * way < 0 ? 1 : 0), v0 < guess ? 1 : 0) ? -r : r)
            px = turned ? v : u
            py = turned ? u : v
            x += px
            y += py
          }
          const up = a ? a[2] - h : 0, g = number(c, A.high(Math.min(2, Math.abs(dh)) + (e ? (h ? 0 : 3) : 6) - (!e && Math.abs(dh) > 1 ? 1 : 0)), Math.abs(up))
          dh = g && c.bit(A.signH + (dh < 0 ? 1 : dh > 0 ? 2 : 0) + (e ? 0 : 4), up < 0 ? 1 : 0) ? -g : g
          h += dh
          const at = A.light + ((k * 2 + (e ? 0 : 1)) * 2 + (dl ? 1 : 0)) * 256 + l * 16
          let t = 1
          for (let b = 3; b >= 0; b--)
            t = t * 2 + c.bit(at + t, a ? (a[3] >> b) & 1 : 0)
          dl = t - 16 - l
          l = t - 16
          point(x, y, h, l, e, n)
        }
      }
    }
  }
}
