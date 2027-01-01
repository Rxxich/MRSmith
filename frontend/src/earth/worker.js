// Fetches a picture, unpacks its grey panes and hands over plain bytes ready for the video card.
import { SIDE, TOWNS, grain, patches } from './grain.js'
import { Reader, learnt, walk } from './lines.js'
const T = 1354
let cv, cx
const open = async (url) => {
  const r = await fetch(url)
  if (!r.ok)
    throw new Error(url + ' ' + r.status)
  return createImageBitmap(await r.blob(), { colorSpaceConversion: 'none', premultiplyAlpha: 'none' })
}
const size = (w, h) => {
  if (!cv || cv.width !== w || cv.height !== h) {
    cv = new OffscreenCanvas(w, h)
    cx = cv.getContext('2d', { willReadFrequently: true })
    cx.globalCompositeOperation = 'copy'
  }
}
const pane = (b, k, w, h, W = w, H = h) => {
  cx.drawImage(b, 0, k * h, w, h, 0, 0, W, H)
  return cx.getImageData(0, 0, W, H).data
}
const mix = (to, k, n, from) => { for (let i = 0, j = k, q = 0; q < from.length; i++, j += n, q += 4)
  to[j] = from[q] }
const DIM = 0.6 // the shadows lie in the pieces that much fainter, so that they weigh less (dim= in dark.py)
const SHADE = Uint8Array.from({ length: 256 }, (_, v) => Math.max(0, 255 - (255 - v) / DIM)), FAR = Uint8Array.from({ length: 256 }, (_, v) => Math.min(255, v / DIM))
/** light: for a phone everything goes to the card at half the size; the first pieces lie so in a folder of their own. */
const tile = async (key, dir, name, light) => {
  const b = await open(dir + (light && +name[2] < 2 ? 's/' : '') + name), P = b.width, N = light ? T / 2 : T, H = light ? 339 : T / 2, n = N * N, rel = new Uint8Array(n * 4), hgt = new Uint8Array(n * 2), far = new Uint8Array(H * H * 4)
  size(N, N)
  for (const [k, to, at, by] of [[0, rel, 0, 4], [1, rel, 1, 4], [2, rel, 2, 4], [4, rel, 3, 4], [5, hgt, 0, 2], [3, hgt, 1, 2]])
    mix(to, at, by, pane(b, k, P, P, N, N))
  for (let i = 2; i < rel.length; i += 4)
    rel[i] = SHADE[rel[i]]
  const h = P >> 1 // the last pane holds four small ones
  for (let k = 0; k < 4; k++) {
    cx.drawImage(b, (k & 1) * h, 6 * P + (k >> 1) * h, h, h, 0, 0, H, H)
    const p = cx.getImageData(0, 0, H, H).data
    for (let j = k, q = 0; j < far.length; j += 4, q += 4)
      far[j] = k < 3 ? FAR[p[q]] : p[q]
  }
  b.close()
  postMessage({ key, rel, hgt, far }, [rel.buffer, hgt.buffer, far.buffer])
}
const lights = async (key, url, light) => {
  const b = await open(url), N = light ? T / 2 : T
  size(N, N)
  const one = new Uint8Array(N * N)
  mix(one, 0, 1, pane(b, 0, T, T, N, N))
  b.close()
  postMessage({ key, one }, [one.buffer])
}
const whole = async (dir, light) => {
  const W = light ? 1800 : 3600, Y = W / 2, out = []
  size(W, Y)
  for (const i of [0, 1, 2, 3]) {
    const b = await open(`${dir}${light ? 's/' : ''}m_${i}.avif`), a = new Uint8Array(W * Y * 4)
    for (let k = 0; k < 4; k++)
      mix(a, k, 4, pane(b, k, W, Y))
    b.close()
    out.push(a)
  }
  const high = new Uint8Array(3600 * 1800), k = W / 3600
  for (let y = 0, i = 0; y < 1800; y++)
    for (let x = 0; x < 3600; x++, i++)
      high[i] = out[0][(((y * k) | 0) * W + ((x * k) | 0)) * 4 + 3]
  postMessage({ key: 'whole', all: out, w: W, h: Y, high }, [...out.map((a) => a.buffer), high.buffer])
}
// The heat as a picture of the whole Earth: soft hills around the places, added up, then bent so that a busy month does not run over the top
const W = 1024
const Y = 512
const f32 = new Float32Array(1)
const u32 = new Uint32Array(f32.buffer)
const half = (v) => {
  if (v < 6e-5)
    return 0
  f32[0] = v
  const x = u32[0]
  return ((((x >> 23) & 255) - 112) << 10) | ((x >> 13) & 1023)
}
const hills = (a, seq) => {
  const s = new Float32Array(W * Y), k = 360 / W
  for (let i = 0; i < a.length; i += 4) {
    const [lon, lat, q, exact] = a.subarray(i, i + 4)
    const r = (exact ? 4 : 6.5) + 8.5 * q
    const top = 0.05 + 0.85 * q ** 1.3
    const cy = (90 - lat) / k - 0.5
    const cx = (lon + 180) / k - 0.5
    const h = r / k
    const c = Math.max(0.12, Math.cos((lat * Math.PI) / 180))
    const wide = h / c
    for (let y = Math.max(0, Math.ceil(cy - h)); y <= Math.min(Y - 1, cy + h); y++) {
      const dy = (y - cy) / h, m = 1 - dy * dy
      for (let x = Math.ceil(cx - wide); x <= cx + wide; x++) {
        const dx = (x - cx) / wide, v = m - dx * dx
        if (v > 0)
          s[y * W + ((x % W) + W) % W] += top * v * v * v
      }
    }
  }
  const out = new Uint16Array(W * Y)
  for (let i = 0; i < out.length; i++)
    if (s[i])
      out[i] = half(1 - Math.exp(-s[i] * 0.95))
  postMessage({ key: 'heat', heat: out, seq }, [out.buffer])
}
/** The roofs of a city are as high as they are light, more or less: every fourth number is filled. */
const roofs = (lit, N) => {
  const o = new Uint8ClampedArray(N * N * 4), f = new Float32Array(N * N), t = new Uint8Array(1025), M = N - 1
  let m = 0, s = 0
  for (let y = 0, i = 0; y < N; y++) {
    const a = ((y + M) & M) * N, b = y * N, c = ((y + 1) & M) * N
    for (let x = 0; x < N; x++, i++) {
      const l = (x + M) & M, r = (x + 1) & M, v = (lit[(a + l) * 4] + lit[(a + r) * 4] + lit[(c + l) * 4] + lit[(c + r) * 4] + 2 * (lit[(a + x) * 4] + lit[(c + x) * 4] + lit[(b + l) * 4] + lit[(b + r) * 4]) + 4 * lit[(b + x) * 4]) / 16
      f[i] = v
      m += v
      s += v * v
    }
  }
  m /= N * N
  s = Math.sqrt(s / (N * N) - m * m)
  for (let i = 0; i < 1025; i++)
    t[i] = 127.5 + 127.5 * Math.tanh((i / 4 - m) / s / 1.8)
  for (let i = 0; i < f.length; i++)
    o[i * 4] = t[(f[i] * 4 + 0.5) | 0]
  return o
}
const ground = async (dir, list, N) => {
  for (const k of list) {
    const b = await open(`${dir}${N < SIDE ? 's/' : ''}g_${k}.avif`)
    size(N, N)
    const lit = pane(b, 0, N, N), a = grain(k, lit, TOWNS.includes(k) ? roofs(lit, N) : pane(b, 1, N, N), N)
    b.close()
    postMessage({ key: 'grain', grain: a, from: k }, [a.buffer])
  }
  if (list.includes(0)) {
    const r = await fetch(dir + 'towns.bin')
    if (!r.ok)
      throw new Error('towns ' + r.status)
    const a = patches(new Uint8Array(await r.arrayBuffer()))
    postMessage({ key: 'grain', patches: a }, [a.buffer])
  }
}
/** What lines.js has to know beforehand: once for every worker. */
let known
const know = (dir) => (known ||= (async () => {
  const r = await fetch(dir + 'lines.bin')
  if (!r.ok)
    throw new Error(`lines ${r.status}`)
  return learnt(new Uint8Array(await new Response(r.body.pipeThrough(new DecompressionStream('deflate-raw'))).arrayBuffer()))
})().catch((e) => {
  known = null
  throw e
}))
/** Roads, streets and rivers. In the file: uint32 points, uint16 length of the lists of files and the lists themselves (ways.bin alone has them), then the lines, packed by lines.js.
 * They go to the card as 8 bytes a point: east, north (the side of the square is 65535), the way along the line in 50 m (65535: it ends here), root of the height, light around or width of the river. */
const ways = async (id, dir) => {
  const [r, rule] = await Promise.all([fetch(dir + (id ? `${id}.bin` : 'ways.bin')), know(dir)])
  if (!r.ok)
    throw new Error(`streets ${id} ${r.status}`)
  const b = new Uint8Array(await r.arrayBuffer()), d = new DataView(b.buffer), m = d.getUint16(4, true), list = b.slice(6, 6 + m), out = new Uint8Array(d.getUint32(0, true) * 8), w = new Uint16Array(out.buffer), squares = [], wet = id.startsWith('rv/') ? [] : null
  let p = 0, seed = 7, way = 0, px = 0, py = 0, q, part, many, nx, ny, km, lake, ring
  walk(new Reader(rule, b, 6 + m), null, {
    begin(s) {
      nx = s.nx
      ny = s.ny
      km = 111.2 / ny
      many = s.side < 2 ? new Float32Array(64) : null
      q = { at: [s.w, s.s], side: s.side, own: s.own, k: [], dense: many }
      squares.push(q)
      lake = null
      return q
    },
    kind(_, k) {
      q.k.push((part = [p, 0]))
      if (wet && k === 3)
        wet.push((lake = { at: q.at, side: q.side, rings: [] }))
    },
    point(x, y, high, light, i, n) {
      if (lake) { // in steps of two
        if (!i)
          lake.rings.push((ring = { p: [], high, light }))
        ring.p.push(Math.min(1, (x * 2) / nx), Math.min(1, (y * 2) / ny))
        return
      }
      if (!i) {
        seed = (seed * 16807) % 2147483647
        way = seed % 64000
      } else {
        const go = Math.hypot(x - px, y - py) * km
        way = (way + go * 20) % 65000
        if (many)
          many[Math.min(7, ((y / ny) * 8) | 0) * 8 + Math.min(7, ((x / nx) * 8) | 0)] += go
      }
      w[p * 4] = Math.round((x * 65535) / (q.side * nx))
      w[p * 4 + 1] = Math.round((y * 65535) / (q.side * ny))
      w[p * 4 + 2] = i === n - 1 ? 65535 : way
      out[p * 8 + 6] = high * 2
      out[p * 8 + 7] = light * 17
      px = x
      py = y
      p++
      part[1]++
    }
  })
  const data = out.slice(0, p * 8), water = wet && lakes(wet.filter((e) => e.rings.length))
  postMessage({ key: 'ways', id, list, squares, data, water }, [data.buffer, ...(water ? [water.data.buffer, water.fan.buffer] : [])])
}
/** A picture and all its smaller copies, each half as wide as the one before. */
const halves = (v, n, to) => {
  for (; ; n >>= 1) {
    to.push(v)
    if (n === 1)
      return
    const h = n >> 1, s = new Uint8Array(h * h)
    for (let y = 0, q = 0; y < h; y++)
      for (let x = 0, a = y * 2 * n; x < h; x++, q++, a += 2)
        s[q] = (v[a] + v[a + 1] + v[a + n] + v[a + n + 1] + 2) >> 2
    v = s
  }
}
/** What four degrees of land are covered with: a grey picture 512 by 256, woods and fields side by side, each with a margin of one point. Where there are towns, a second picture says how much of the ground is built up; it goes to the card side by side with its smaller copies, `fine` points wide. */
const land = async (id, dir, fine) => {
  const N = 256, [b, t] = await Promise.all([open(`${dir}ld/${id}.avif`), fine ? open(`${dir}ct/${id}.avif`) : null]), out = new Uint8Array(N * N * 4), towns = []
  size(N * 2, N)
  cx.drawImage(b, 0, 0)
  b.close()
  const a = cx.getImageData(0, 0, N * 2, N).data
  for (let y = 0, q = 0; y < N; y++)
    for (let x = 0; x < N; x++, q += 4) {
      out[q] = a[(y * N * 2 + x) * 4]
      out[q + 1] = a[(y * N * 2 + x + N) * 4]
    }
  if (t) {
    size(fine, fine)
    cx.drawImage(t, 0, 0, fine, fine)
    t.close()
    const v = new Uint8Array(fine * fine)
    mix(v, 0, 1, cx.getImageData(0, 0, fine, fine).data)
    halves(v, fine, towns)
  }
  postMessage({ key: 'land', id, land: out, towns }, [out.buffer, ...towns.map((v) => v.buffer)])
}
/** How a city really looks from above, only its light: side by side with its smaller copies, `n` points wide. */
const face = async (id, dir, n) => {
  const b = await open(`${dir}fc/${id}.avif`), parts = []
  size(n, n)
  cx.drawImage(b, 0, 0, n, n)
  b.close()
  const v = new Uint8Array(n * n)
  mix(v, 0, 1, cx.getImageData(0, 0, n, n).data)
  halves(v, n, parts)
  postMessage({ key: 'face', id, parts }, parts.map((q) => q.buffer))
}
/** The lakes of a file of rivers: rings that are not closed, the water to the left. Out of a ring come its shore, one point after another with a smooth line through them, and the three-cornered pieces its inside is painted with (sheet.js). The broad ones are first, so that from afar the small ones can be left out. */
const lakes = (all) => {
  let n = 0
  for (const q of all)
    for (const r of q.rings)
      n += r.p.length + 1
  const data = new Uint8Array(n * 8), w = new Uint16Array(data.buffer), fan = new Uint32Array(n * 3)
  let p = 0, f = 0
  for (const q of all) {
    const first = p, from = f, ends = []
    for (let code = 15; code >= 0; code--) {
      for (const r of q.rings)
        if (r.light === code) {
          const a = r.p, m = a.length / 2, start = p
          const put = (x, y, mark) => {
            w[p * 4] = x * 65535 + 0.5
            w[p * 4 + 1] = y * 65535 + 0.5
            w[p * 4 + 2] = mark
            data[p * 8 + 6] = r.high * 2
            data[p * 8 + 7] = code * 17
            p++
          }
          for (let i = 0; i < m; i++) {
            const [x, y, u, v] = [a[i * 2], a[i * 2 + 1], a[((i + 1) % m) * 2], a[((i + 1) % m) * 2 + 1]], cut = (x === u && (x === 0 || x === 1)) || (y === v && (y === 0 || y === 1)) // where a degree ends is no shore
            put(x, y, cut ? 65535 : 0)
            if (!cut) {
              const g = (k, c) => a[((i + k + m) % m) * 2 + c], mid = (c) => Math.min(1, Math.max(0, (9 * (g(0, c) + g(1, c)) - g(-1, c) - g(2, c)) / 16))
              put(mid(0), mid(1), 0)
            }
          }
          put(a[0], a[1], 65535)
          for (let i = start + 1; i < p - 2; i++) {
            fan[f++] = start
            fan[f++] = i
            fan[f++] = i + 1
          }
        }
      ends[code] = [p - first, f - from]
    }
    Object.assign(q, { first, from, ends, rings: null })
  }
  return { data: data.slice(0, p * 8), fan: fan.slice(0, f), squares: all }
}
let queue = Promise.resolve()
onmessage = ({ data: { key, z, x, y, dir, heat, seq, list, fine, light } }) => {
  queue = queue.then(() => (key === 'heat' ? hills(heat, seq) : key === 'grain' ? ground(dir, list, light ? SIDE / 2 : SIDE) : key === 'ways' ? ways(z, dir) : key === 'land' ? land(z, dir, fine) : key === 'face' ? face(z, light ? dir + 's/' : dir, fine) : key === 'whole' ? whole(dir, light) : key[0] === 'l' ? lights(key, `${dir}l_${z}_${x}_${y}.avif`, light) : tile(key, dir, `d_${z}_${x}_${y}.avif`, light))).catch((e) => postMessage({ key, error: String(e) }))
}
;