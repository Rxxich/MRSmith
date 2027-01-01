// Names of countries and cities (Natural Earth). A country is written on the Earth itself, along its parallel, and turns away with it; a city is a point with its name upright beside it.
// Which of them are shown is settled a few times a second: the weightier first, each only where it has room, off the names of the nodes and the signs of the traffic. The file comes only when they are switched on.
import { unpack } from './borders.js'
import { HIDE, LIB, SEE } from './traffic.js'
const RAD = Math.PI / 180, W = 2048, H = 1024, MOST = 110, SEG = 20
const VS = () => LIB + SEE + HIDE + `
layout(location=0) in vec4 a0; layout(location=1) in vec4 a1; layout(location=2) in vec4 a2; layout(location=3) in vec4 a3;   // place and height; where its name is on the sheet; size, how far beside the point, strength; side (0: on the ground), latitude, longitude, kind of point
out vec2 vU; out vec2 vP; out float vA; flat out vec2 vK;
void main(){
  gl_Position=vec4(2.,2.,2.,1.); float t=float(gl_VertexID>>1)/${SEG}., e=float(gl_VertexID&1), l=length(uEye); vec3 p=a0.xyz*(1.+a0.w*uK.z+.0002); vec4 c=see(p); if(c.w<.001||a2.w<.004)return;
  vU=a1.xy+vec2(t,1.-e)*a1.zw; vK=vec2(a3.w,a3.x); vP=vec2(99.);
  if(a3.x==0.){
    float s=c.w/(uK.x*uHalf.x/uDpr), f=clamp(dot(normalize(uEye-p),a0.xyz),0.,1.), y=(e-.5)*a2.y*s*min(1./max(f,.40),1.9), x=(t-.5)*a2.x*s;   // straight on along the Earth: along a parallel it would curl up by the poles
    vec3 E=vec3(-sin(a3.z),cos(a3.z),0.), d=(a0.xyz*cos(x)+E*sin(x))*cos(y)+cross(a0.xyz,E)*sin(y), q=d*(1.+a0.w*uK.z+.0002); c=see(q); if(c.w<.001)return; gl_Position=vec4(c.xy,0.,c.w);
    float turned=dot(E,normalize(uEye-p)); vA=a2.w*open(q)*uK.w*smoothstep(.10,.38,dot(normalize(uEye-q),d))*smoothstep(.22,.42,f)*smoothstep(.62,.80,sqrt(1.-turned*turned)); return;   // near the edge of the globe a name would be squeezed into a knot: it goes out as a whole
  }
  float rim=(dot(a0.xyz,uEye)/l-1./l)/(1.-1./l); vA=a2.w*open(p)*clamp(rim*7.,0.,1.)*uK.w; if(vA<.004)return;
  vec2 o=floor(c.xy/c.w*uHalf+.5), z=a2.xy*uDpr, u=vec2(a3.x>0.?a2.z*uDpr:-a2.z*uDpr-z.x,-floor(z.y*.5)), q=mix(u,u+z,vec2(t,e)); float w=6.*uDpr; if(a3.x>0.&&t==0.)q.x=-w; if(a3.x<0.&&t==1.)q.x=w;   // the point belongs to the same piece
  vU=a1.xy+vec2((q.x-u.x)/z.x,1.-e)*a1.zw; vP=q; gl_Position=vec4((o+q)/uHalf,0.,1.);
}`
const FS = () => LIB + `in vec2 vU, vP; in float vA; flat in vec2 vK; out vec4 o; uniform sampler2D uText;
void main(){
  vec2 t=texture(uText,vU).rg; float e=uDpr, r=length(vP)/e; vec3 ink=vK.y==0.?vec3(.74,.80,.89):vec3(.87,.89,.92); if(vK.y!=0.&&(vP.x*vK.y<5.*e))t=vec2(0.);
  float fill=t.r, edge=max(t.g,fill); if(vK.y!=0.){float big=vK.x, c=big>1.5?1.-smoothstep(.3,1.,abs(r-2.5)):1.-smoothstep(1.3+.4*big,2.2+.4*big,r), s=1.-smoothstep(3.,4.6,r); fill=max(fill,c); edge=max(edge,s);}   // a capital is a ring
  float a=max(fill,edge*.66)*vA; o=vec4(mix(vec3(.030,.034,.042),ink,fill/max(max(fill,edge*.66),.001))*a,a);
}`
/** Size, weight and least zoom of a name by its rank. */
const CITY = [[12.5, 600], [12, 600], [12, 500], [11.5, 500], [11.5, 500], [11, 500], [11, 500], [11, 400], [11, 400], [11, 400], [11, 400]], FROM = [1.5, 2.1, 2.9, 4.2, 6.5, 8, 11, 18, 30, 36, 40]
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
export class Places {
  constructor(traffic) {
    this.t = traffic
    this.on = [0, 0] // countries, cities
    this.shown = new Map()
    this.sheet = new Map() // what is written on the sheet of names
    this.last = 0
  }
  async load(url) {
    const { countries, towns } = await (await unpack(url)).json(), put = (q, i, land) => {
      const c = Math.cos(q[2] * RAD)
      return { land, name: q[0], lon: q[1], lat: q[2], p: [c * Math.cos(q[1] * RAD), c * Math.sin(q[1] * RAD), Math.sin(q[2] * RAD)], rank: q[3], big: q[4], a: 0, i }
    }
    this.lands = countries.map((q, i) => put(q, i, true))
    this.towns = towns.map((q, i) => put(q, i, false))
  }
  /** Writes a name on the sheet, at a free place: the letters in red, a soft edge around them in green. */
  write(q, d) {
    const g = this.t.g, big = q.land ? clamp(16.4 - q.rank * 1.25, 10.5, 14.2) : CITY[q.rank][0], weight = q.land ? 500 : CITY[q.rank][1], k = q.land ? Math.max(2, d) : d, px = big * k, gap = q.land ? px * 0.26 : 0, text = q.land ? q.name.toUpperCase() : q.name
    const cv = (this.cv ||= document.createElement('canvas')), x = (this.cx ||= cv.getContext('2d', { willReadFrequently: true })), font = `${weight} ${px}px ${this.font}`, pad = Math.ceil(3 * k)
    x.font = font
    const letters = [...text], steps = letters.map((s) => x.measureText(s).width + gap), wide = Math.ceil(gap ? steps.reduce((a, b) => a + b, -gap) : x.measureText(text).width) + pad * 2, high = Math.ceil(px * 1.3) + pad * 2
    if (this.row === undefined || this.x + wide + 2 > W) {
      this.y = (this.y ?? 0) + (this.row ?? 0)
      this.x = 0
      this.row = 0
    }
    if (this.y + high + 2 > H)
      return false
    if (cv.width < wide || cv.height < high) {
      cv.width = Math.max(cv.width, wide)
      cv.height = Math.max(cv.height, high)
    }
    x.globalCompositeOperation = 'source-over'
    x.fillStyle = '#000'
    x.fillRect(0, 0, cv.width, cv.height)
    x.globalCompositeOperation = 'lighter'
    x.font = font
    x.textBaseline = 'middle'
    x.lineJoin = 'round'
    const each = (f) => { if (!gap) return f(text, pad); let at = pad; letters.forEach((s, i) => { f(s, at); at += steps[i] }) }, mid = high / 2 + px * 0.04
    x.strokeStyle = '#0a0'
    x.lineWidth = 2.6 * k
    each((s, at) => x.strokeText(s, at, mid))
    x.fillStyle = '#f00'
    each((s, at) => x.fillText(s, at, mid))
    const part = x.getImageData(0, 0, wide, high).data, rg = new Uint8Array(wide * high * 2)
    for (let i = 0, j = 0; j < rg.length; i += 4, j += 2) {
      rg[j] = part[i]
      rg[j + 1] = Math.min(255, part[i + 1] * 1.5)
    }
    g.bindTexture(g.TEXTURE_2D, this.tex)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texSubImage2D(g.TEXTURE_2D, 0, this.x, this.y, wide, high, g.RG, g.UNSIGNED_BYTE, rg)
    q.at = [this.x / W, this.y / H, wide / W, high / H]
    q.w = wide / k
    q.h = high / k
    q.pad = pad / k
    this.x += wide + 2
    this.row = Math.max(this.row, high + 2)
    this.sheet.set(q, 1)
    return true
  }
  clear(d) {
    const g = this.t.g
    this.dpr = d
    this.x = this.y = 0
    this.row = undefined
    for (const q of this.sheet.keys())
      q.at = null
    this.sheet.clear()
    if (!this.tex) {
      this.tex = g.createTexture()
      g.bindTexture(g.TEXTURE_2D, this.tex)
      g.texStorage2D(g.TEXTURE_2D, 1, g.RG8, W, H)
      for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]])
        g.texParameteri(g.TEXTURE_2D, k, v)
    }
    else { // what was written before would show through the gaps between the new names, as a broken line under them
      g.bindTexture(g.TEXTURE_2D, this.tex)
      g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
      g.texSubImage2D(g.TEXTURE_2D, 0, 0, 0, W, H, g.RG, g.UNSIGNED_BYTE, new Uint8Array(W * H * 2))
    }
  }
  /** Who is shown now. */
  pick(globe, names) {
    const took = [], eye = globe.eye.eye, l = Math.hypot(...eye), z = Math.log2(globe.zoom) + 2.1, yes = new Set(), X = globe.w, Y = globe.ch, free = (b) => !took.some((o) => b[0] < o[2] && b[2] > o[0] && b[1] < o[3] && b[3] > o[1])
    const nodes = []
    for (const t of names || [])
      if (t.p && t.side >= 0) {
        nodes.push(t.p)
        took.push([t.p[0] - 12, t.p[1] - 12, t.p[0] + 12, t.p[1] + 12], [t.p[0] + t.x - 6, t.p[1] + t.y - 4, t.p[0] + t.x + t.w + 6, t.p[1] + t.y + t.h + 4])
      }
    for (const q of this.t.dots.values())
      if (q.b[1]) {
        const s = globe.spot(q.lon, q.lat)
        if (s)
          took.push([s[0] + (q.off || 0) - 13, s[1] - 13, s[0] + (q.off || 0) + 13, s[1] + 13])
      }
    const lat = globe.lat * RAD, mid = [Math.cos(lat) * Math.cos(globe.lon * RAD), Math.cos(lat) * Math.sin(globe.lon * RAD), Math.sin(lat)], reach = Math.cos(Math.min(1.5, 7 / globe.zoom)), rim = 1 / l + (1 - 1 / l) * 0.14
    const seen = (q) => q.p[0] * mid[0] + q.p[1] * mid[1] + q.p[2] * mid[2] > reach && (q.p[0] * eye[0] + q.p[1] * eye[1] + q.p[2] * eye[2]) / l > rim, todo = []
    if (this.on[0])
      for (const q of this.lands)
        if (z > q.rank - (q.a ? 0.25 : 0) && seen(q))
          todo.push([q.rank - 2.4 - (q.a ? 0.4 : 0), q])
    if (this.on[1])
      for (const q of this.towns)
        if (globe.zoom > FROM[q.rank] * (q.a ? 0.93 : 1) && seen(q))
          todo.push([q.rank + (q.big ? 0 : 0.5) - (q.a ? 0.9 : 0) + q.i * 1e-4, q])
    todo.sort((a, b) => a[0] - b[0])
    let fresh = 0
    for (const [, q] of todo) {
      if (yes.size >= MOST)
        break
      const s = globe.spot(q.lon, q.lat)
      if (!s || s[0] < -60 || s[1] < -20 || s[0] > X + 60 || s[1] > Y + 20)
        continue
      if (!q.at) { // a few at a time: writing takes longer than drawing
        if (fresh++ > 10) {
          this.last = 0
          continue
        }
        if (!this.write(q, this.dpr)) {
          this.full = true
          break
        }
      }
      const w = q.w - q.pad * 2, h = q.h - q.pad * 2
      if (q.land) {
        // it lies on a ball, so its room is a row of small boxes
        const far = Math.hypot(q.p[0] - eye[0], q.p[1] - eye[1], q.p[2] - eye[2]), half = ((w / 2) * far) / globe.eye.F, n = Math.ceil(w / 26), row = []
        for (let i = 0; i <= n; i++) {
          const a = half * ((2 * i) / n - 1), c = Math.cos(a), s = Math.sin(a), v = [q.p[0] * c - Math.sin(q.lon * RAD) * s, q.p[1] * c + Math.cos(q.lon * RAD) * s, q.p[2] * c], e = globe.spot(Math.atan2(v[1], v[0]) / RAD, Math.asin(v[2]) / RAD)
          if (!e || e[2] < 0.06)
            break
          row.push([e[0] - 13, e[1] - h / 2 - 3, e[0] + 13, e[1] + h / 2 + 3])
        }
        if (row.length <= n || !row.every(free))
          continue
        took.push(...row)
      }
      else {
        if (nodes.some((n) => Math.abs(n[0] - s[0]) < 16 && Math.abs(n[1] - s[1]) < 16))
          continue // the node has the name already
        const side = (v) => (v > 0 ? [s[0] - 7, s[1] - h / 2 - 4, s[0] + 9 + w + 8, s[1] + h / 2 + 4] : [s[0] - 9 - w - 8, s[1] - h / 2 - 4, s[0] + 7, s[1] + h / 2 + 4]), was = q.a && q.side ? q.side : 1, v = [was, -was].find((v) => free(side(v)))
        if (!v)
          continue
        if (q.side !== v && q.a > 0.05)
          continue // it goes out first and comes back on the other side
        q.side = v
        took.push(side(v))
      }
      yes.add(q)
      this.shown.set(q, 1)
    }
    for (const q of this.shown.keys())
      q.want = yes.has(q) ? 1 : 0
  }
  draw(globe, names, look, T) {
    const t = this.t, g = t.g, d = Math.min(2, devicePixelRatio || 1)
    if (!this.on[0] && !this.on[1] && !this.shown.size)
      return
    if (!this.asked) {
      this.asked = true
      this.font = getComputedStyle(t.cv).fontFamily || 'sans-serif'
      this.p = t.prog(VS(), FS())
      this.list = t.list([4, 4, 4, 4])
      this.load(globe.dir + 'places.bin').catch((e) => {
        console.error('names', e)
        setTimeout(() => { this.asked = false }, 15000)
      })
      document.fonts?.load(`500 12px ${this.font}`, 'AaáłşĐ').then(() => { this.dpr = 0 }, () => {})
    }
    if (!this.towns || !t.ok(this.p))
      return
    if (this.dpr !== d || this.full) {
      this.full = false
      this.clear(d)
      this.last = 0
    }
    if (!(Math.abs(T - this.last) < 0.14)) {
      this.last = T
      this.pick(globe, names)
    }
    const dt = clamp(T - (this.was ?? T), 0, 0.1)
    this.was = T
    for (const q of this.shown.keys()) {
      q.a = t.still ? q.want : clamp(q.a + (q.want ? dt / 0.35 : -dt / 0.22), 0, 1)
      if (!q.a && !q.want)
        this.shown.delete(q)
    }
    const all = [...this.shown.keys()].filter((q) => q.at)
    t.fill(this.list, all.length, (b) => {
      let i = 0
      for (const q of all) {
        b.set(q.p, i)
        b[i + 3] = (q.high ??= t.height(globe, q.lon, q.lat))
        b.set(q.at, i + 4)
        b[i + 8] = q.w
        b[i + 9] = q.h
        b[i + 10] = 7 - q.pad
        b[i + 11] = q.a * q.a * (3 - 2 * q.a) * (q.land ? 0.80 : q.rank < 4 ? 0.92 : 0.78)
        b[i + 12] = q.land ? 0 : q.side
        b[i + 13] = q.lat * RAD
        b[i + 14] = q.lon * RAD
        b[i + 15] = q.land ? 0 : q.big ? 2 : q.rank < 3 ? 1 : 0
        i += 16
      }
    })
    if (!all.length)
      return
    const u = look(this.p)
    g.bindTexture(g.TEXTURE_2D, this.tex)
    g.uniform1i(u.uText, 0)
    g.bindVertexArray(this.list.v)
    g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, (SEG + 1) * 2, all.length)
  }
}
