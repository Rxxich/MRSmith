// The patterns of the ground, 30 grey pictures (g_0 … g_29.avif), each the light of a place above and its height below (of a city only the light: worker.js makes the height out of it); they close on themselves. Sand, stone, steppe, tundra, snow, ice and crags are made from real pictures
// of Sentinel-2 and Landsat, leafy woods, firs, jungle and the quarters of cities are built as bodies in Blender and seen from above under an even sky, savanna and bushes are built tuft by tuft, the lamps one by one; fields are plots laid out by a script, the waves come from the spectrum of a windy sea, the films on the water from a flow that was left to stir a dye (the scripts are not here). Out of the height come the slopes: a pattern is slope to the right, slope down, light (a half on the average), height.
export const SIDE = 1024
export const KINDS = 30
/** The patterns of built-up ground, each cut out of a real city: Paris, Madrid, Berlin, Moscow, Minsk, Chicago, Los Angeles, Tokyo, Beijing, Cairo, Mexico, Riyadh. They are asked for when one comes nearer. */
export const TOWNS = [15, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29]
const STEEP = [4.2, 3.0, 5.6, 2.0, 1.6, 2.6, 2.2, 2.6, 1.9, 1.9, 1.9, 2.4, 2.0, 1.2, 0, 1.6, 1.8, 1.0, 2.6]
/** lit, high: what the picture holds, every fourth number of them. */
export const grain = (k, lit, high, N = SIDE) => {
  const out = new Uint8Array(N * N * 4), deep = ((STEEP[k] ?? 1.6) / 2) * (N / SIDE)
  for (let y = 0, q = 0; y < N; y++) {
    const up = ((y + N - 1) % N) * N, dn = ((y + 1) % N) * N, me = y * N
    for (let x = 0; x < N; x++, q += 4) {
      const a = 127.5 + (high[(me + ((x + 1) % N)) * 4] - high[(me + ((x + N - 1) % N)) * 4]) * deep * 2, b = 127.5 + (high[(dn + x) * 4] - high[(up + x) * 4]) * deep * 2
      out[q] = a < 0 ? 0 : a > 255 ? 255 : a + 0.5
      out[q + 1] = b < 0 ? 0 : b > 255 ? 255 : b + 0.5
      out[q + 2] = lit[q]
      out[q + 3] = high[q]
    }
  }
  return out
}
/** The globe is covered with uneven patches, and in each the patterns lie their own way: nowhere is there a straight joint, and no place looks like another. The table says which four patches are the nearest to a place; its last line is where their middles are and how each is turned. */
export const PATCHES = [256, 128]
/** Below the patches the same table tells of the towns: where they are (ROW[0]), what the looks are like (ROW[1]), and which town every quarter of a degree belongs to (ROW[2]). */
export const ROW = [129, 161, 162]
export const ROWS = 162 + Math.ceil((1440 * 720) / 1024)
/** How wide a pattern of a city is laid, in kilometres: three times its true size, or its blocks could not be seen. */
export const TOWN = 62
// red, green, blue and how light it is; then where the middle of the real city lies in the pattern
const LOOKS = [
  [1.0, 1.0, 0.99, 1.0, 0.547, 0.547], [1.12, 1.02, 0.86, 1.06, 0.459, 0.488], [1.0, 1.01, 0.95, 0.84, 0.537, 0.527], [1.03, 1.0, 0.92, 0.82, 0.212, 0.424], [1.02, 1.01, 0.92, 0.80, 0.547, 0.547], [0.99, 1.0, 0.98, 0.88, 0.863, 0.566],
  [1.04, 1.01, 0.91, 1.02, 0.586, 0.586], [0.97, 1.0, 1.03, 0.98, 0.635, 0.586], [1.01, 0.99, 0.97, 0.88, 0.547, 0.547], [1.12, 1.04, 0.80, 1.10, 0.586, 0.654], [1.08, 1.0, 0.90, 0.94, 0.547, 0.557], [1.10, 1.05, 0.84, 1.22, 0.527, 0.586]
]
/** list: towns.bin, five bytes a town. Every town has a middle, a look, a turn and a shift of its own. */
const towns = (out, list) => {
  const W = PATCHES[0], n = list.length / 5, at = [], view = new DataView(list.buffer, list.byteOffset), rad = Math.PI / 180, who = new Int32Array(1440 * 720), near = new Float32Array(1440 * 720)
  let seed = 417
  const rnd = () => {
    seed = (seed * 16807) % 2147483647
    return seed / 2147483647
  }
  const put = (lon, lat, k, home) => {
    const a = lon * rad, b = lat * rad, c = [Math.cos(b) * Math.cos(a), Math.cos(b) * Math.sin(a), Math.sin(b)], l = Math.hypot(c[0], c[1]) || 1, e = [-c[1] / l, c[0] / l, 0], up = [-c[2] * e[1], c[2] * e[0], c[0] * e[1] - c[1] * e[0]]
    // streets that go north and west stay so
    const turn = home ? 1e-4 : k === 5 || k === 6 || k === 8 ? 1e-4 + Math.floor(rnd() * 4) * (Math.PI / 2) : 0.01 + rnd() * 6.26, flip = !home && rnd() < 0.5 ? -1 : 1, s = home ? LOOKS[k].slice(4) : [rnd(), rnd()], co = Math.cos(turn), si = Math.sin(turn), z = TOWN / 6371
    const u = e.map((v, i) => v * co + up[i] * si), v = [u[1] * c[2] - u[2] * c[1], u[2] * c[0] - u[0] * c[2], u[0] * c[1] - u[1] * c[0]], m = c.map((q, i) => q - u[i] * s[0] * z - v[i] * s[1] * z * flip), d = Math.hypot(...m)
    out.set([m[0] / d, m[1] / d, m[2] / d, (turn + 8 * k) * flip], (ROW[0] * W + at.length) * 4)
    at.push(c)
  }
  for (let y = 0; y < 18; y++) // far from any town each ten degrees have a middle of their own
    for (let x = 0; x < 36; x++)
      put(x * 10 - 175, y * 10 - 85, [4, 9, 10, 11][Math.floor(rnd() * 4)], false)
  for (let y = 0, i = 0; y < 720; y++)
    for (let x = 0; x < 1440; x++, i++) {
      who[i] = (17 - Math.floor(y / 40)) * 36 + Math.floor(x / 40)
      near[i] = 0.0027 // three degrees, squared
    }
  for (let i = 0; i < n; i++) {
    const lon = (view.getUint16(i * 5, true) / 65535) * 360 - 180, lat = (view.getUint16(i * 5 + 2, true) / 65535) * 180 - 90, k = list[i * 5 + 4]
    const me = at.length, X = (lon + 180) * 4, Y = (90 - lat) * 4, r = Math.min(700, Math.ceil(12 / Math.max(0.02, Math.cos(lat * rad)))), c = Math.cos(lat * rad)
    put(lon, lat, k & 127, k > 127)
    for (let y = Math.max(0, Math.floor(Y) - 12); y <= Math.min(719, Math.floor(Y) + 12); y++)
      for (let x = Math.floor(X) - r; x <= Math.floor(X) + r; x++) {
        const a = (x + 0.5 - X) * 0.25 * rad * c, b = (y + 0.5 - Y) * 0.25 * rad, d = a * a + b * b, q = y * 1440 + ((x + 1440) % 1440)
        if (d < near[q]) {
          near[q] = d
          who[q] = me
        }
      }
  }
  LOOKS.forEach((l, i) => out.set(l.slice(0, 4), (ROW[1] * W + i) * 4))
  out.set(who, ROW[2] * W * 4)
}
export const patches = (list) => {
  const [W, H] = PATCHES, M = 240, out = new Float32Array(W * ROWS * 4), at = []
  let seed = 9
  const rnd = () => {
    seed = (seed * 16807) % 2147483647
    return seed / 2147483647
  }
  for (let i = 0; i < M; i++) { // a spiral from pole to pole, every step a little aside
    const z = 1 - (2 * i + 1) / M, a = i * 2.39996323, r = Math.sqrt(1 - z * z), v = [r * Math.cos(a), r * Math.sin(a), z].map((e) => e + (rnd() - 0.5) * 0.13), l = Math.hypot(...v), c = v.map((e) => e / l), lon = Math.atan2(c[1], c[0])
    at.push(c)
    out.set([...c, 0.45 * Math.sin(lon * 2 + c[2] * 3) + 0.3 * (rnd() - 0.5)], (H * W + i) * 4)
  }
  for (let y = 0, q = 0; y < H; y++)
    for (let x = 0; x < W; x++, q += 4) {
      const t = ((y + 0.5) / H) * Math.PI, a = ((x + 0.5) / W - 0.5) * 2 * Math.PI, X = Math.sin(t) * Math.cos(a), Y = Math.sin(t) * Math.sin(a), Z = Math.cos(t), best = [-9, -9, -9, -9], who = [0, 0, 0, 0]
      for (let i = 0; i < M; i++) {
        const c = at[i], d = c[0] * X + c[1] * Y + c[2] * Z
        if (d <= best[3])
          continue
        let k = 3
        for (; k > 0 && d > best[k - 1]; k--) {
          best[k] = best[k - 1]
          who[k] = who[k - 1]
        }
        best[k] = d
        who[k] = i
      }
      out.set(who, q)
    }
  towns(out, list)
  return out
}
