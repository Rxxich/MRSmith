// Fetches a picture, unpacks its grey panes and hands over plain bytes ready for the video card.
const T = 1354, H = 677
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
const pane = (b, k, w, h) => {
  cx.drawImage(b, 0, k * h, w, h, 0, 0, w, h)
  return cx.getImageData(0, 0, w, h).data
}
const mix = (to, k, n, from) => { for (let i = 0, j = k, q = 0; q < from.length; i++, j += n, q += 4)
  to[j] = from[q] }
const tile = async (key, url) => {
  const b = await open(url), n = T * T, rel = new Uint8Array(n * 4), hgt = new Uint8Array(n * 2), far = new Uint8Array(H * H * 4)
  size(T, T)
  for (const [k, to, at, by] of [[0, rel, 0, 4], [1, rel, 1, 4], [2, rel, 2, 4], [4, rel, 3, 4], [5, hgt, 0, 2], [3, hgt, 1, 2]])
    mix(to, at, by, pane(b, k, T, T))
  const p = pane(b, 6, T, T)
  for (let y = 0, j = 0; y < H; y++)
    for (let x = 0; x < H; x++, j += 4) {
      const a = (y * T + x) * 4, c = ((y + H) * T + x) * 4, r = H * 4
      far[j] = p[a]
      far[j + 1] = p[a + r]
      far[j + 2] = p[c]
      far[j + 3] = p[c + r]
    }
  b.close()
  postMessage({ key, rel, hgt, far }, [rel.buffer, hgt.buffer, far.buffer])
}
const lights = async (key, url) => {
  const b = await open(url)
  size(T, T)
  const one = new Uint8Array(T * T)
  mix(one, 0, 1, pane(b, 0, T, T))
  b.close()
  postMessage({ key, one }, [one.buffer])
}
const whole = async (dir) => {
  const W = 3600, Y = 1800, out = []
  size(W, Y)
  for (const i of [0, 1]) {
    const b = await open(`${dir}m_${i}.webp`), a = new Uint8Array(W * Y * 4)
    for (let k = 0; k < 4; k++)
      mix(a, k, 4, pane(b, k, W, Y))
    b.close()
    out.push(a)
  }
  const high = new Uint8Array(W * Y)
  for (let i = 0; i < high.length; i++)
    high[i] = out[0][i * 4 + 3]
  postMessage({ key: 'whole', a: out[0], b: out[1], high }, [out[0].buffer, out[1].buffer, high.buffer])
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
let queue = Promise.resolve()
onmessage = ({ data: { key, z, x, y, dir, heat, seq } }) => {
  queue = queue.then(() => (key === 'heat' ? hills(heat, seq) : key === 'whole' ? whole(dir) : key[0] === 'l' ? lights(key, `${dir}l_${z}_${x}_${y}.avif`) : tile(key, `${dir}d_${z}_${x}_${y}.avif`))).catch((e) => postMessage({ key, error: String(e) }))
}
;