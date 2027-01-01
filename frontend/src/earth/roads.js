// Roads and streets as lines of light: they stay as thin as a line at every zoom. Cars run along the large ones, far larger and faster than life.
// ways.bin holds the large roads of the whole Earth and comes when the globe is first brought nearer. For the streets (OpenStreetMap) there is a file for every four degrees, st/<column>_<row>.bin, asked for close by; its large roads then take the place of the rough ones.
import { CALM } from './volcano.js'
const RAD = Math.PI / 180
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const step = (a, b, v) => {
  const t = clamp((v - a) / (b - a), 0, 1)
  return t * t * (3 - 2 * t)
}
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const ball = (lon, lat) => {
  const a = lon * RAD, b = lat * RAD, c = Math.cos(b)
  return [c * Math.cos(a), c * Math.sin(a), Math.sin(b)]
}
const VS = (L) => L + CALM + `
layout(location=0) in vec2 a; layout(location=1) in vec2 p0; layout(location=2) in float s0; layout(location=3) in vec2 k0; layout(location=4) in vec2 p1; layout(location=5) in float s1; layout(location=6) in vec2 k1;
uniform vec3 uEye, uR, uV, uD, uSun; uniform vec4 uK; uniform vec2 uAt, uHalf; uniform highp sampler2D uMine; uniform float uSharp, uRough, uSide, uUp, uWide, uDist, uZoom, uCars, uLay; out vec4 vA; out vec4 vB;
vec4 see(vec3 p){p=(p-uEye)*.992;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}   // a little nearer to the eye than the ground it lies on
void main(){
  gl_Position=vec4(2.,2.,2.,1.); vA=vec4(1.); vB=vec4(0.); if(s0>65500.)return;
  vec3 d0=dir(uAt+p0*uSide), d1=dir(uAt+p1*uSide); if(dot(d0,uEye)<1.004||dot(d1,uEye)<1.004)return;
  float s2=dot(d0,uSun), s3=dot(d1,uSun); if(uLay>.99&&uCars<.5&&min(s2,s3)>.04)return;   // by day a street is in the ground, by night it is a light above it
  float known=0.; if(uRough>.5){float m0=texelFetch(uMine,ivec2(((uAt+p0*uSide)*57.29578+vec2(180.,90.))*.25),0).r*uSharp, m1=texelFetch(uMine,ivec2(((uAt+p1*uSide)*57.29578+vec2(180.,90.))*.25),0).r*uSharp; if(min(m0,m1)>.99)return; known=smoothstep(.5,1.,a.x<.5?m0:m1);}   // the rough line goes as the real one comes
  vec4 c0=see(d0*(1.+calm(d0,k0.x*k0.x*9000./6371000.*uUp))), c1=see(d1*(1.+calm(d1,k1.x*k1.x*9000./6371000.*uUp))); if(c0.w<uK.z||c1.w<uK.z)return;
  vec2 q0=c0.xy/c0.w*uHalf, q1=c1.xy/c1.w*uHalf, t=q1-q0; float l=length(t); t=l>1e-4?t/l:vec2(1.,0.); vec2 n=vec2(-t.y,t.x); vec4 c=a.x<.5?c0:c1; float al=a.x<.5?-uWide:l+uWide;
  vec2 q=q0+t*al+n*a.y*uWide; gl_Position=vec4(q/uHalf*c.w,c.z,c.w); vA=vec4(al,a.y*uWide,l,1.)*c.w;   // in points of the screen, straight across it
  float e=s1>65500.?s0+length(d1-d0)*6371.*20.:s1<s0?s1+65000.:s1, far=length((a.x<.5?d0:d1)-uEye)/uDist; vB=vec4((a.x<.5?s0:e)*.05,a.x<.5?k0.y:k1.y,dot(d0,uSun),1.-.88*(1.-exp(-max(far-1.25,0.)*.55*smoothstep(3.,9.,uZoom))))*beside(a.x<.5?d0:d1)*(1.-known);
}`
const FS = (L) => L + `in vec4 vA, vB; out vec4 o; uniform vec2 uAt; uniform float uCore, uGlow, uShow, uKm, uWay, uGap, uCars, uFade, uLay;   // uLay: how much of this is on the sheet and so a part of the ground
float h1(float x){return fract(sin(x*127.1+3.7)*43758.5453);}
float bead(float km, float gap, float len, float some){float x=km/gap,i=floor(x),f=(x-i-.2-.6*h1(i))*gap;return step(h1(i+9.+dot(floor(uAt*57.3+.5),vec2(3.7,11.3))),some)*exp(-f*f/(len*len));}
void main(){
  vec3 p=vA.xyz/vA.w; float d=length(vec2(max(max(-p.x,p.x-p.z),0.),p.y)), line=1.-smoothstep(uCore-.55,uCore+.55,d), halo=exp(-d*d/(uGlow*uGlow)), night=1.-smoothstep(-.14,.04,vB.z), b=vB.y; vec3 col;
  // By day this is seen only until the ground is there, which has the roads in itself: faint, or it would be a chart
  // a street does not break off where the town ends, it goes out
  float lit=(.10+.90*smoothstep(.02,.55,b))*mix(1.,smoothstep(.30,.72,b),uFade), sun=mix(.34,.95,smoothstep(.35,.95,b))*mix(1.,smoothstep(.24,.50,b),uFade);
  col=mix(vec3(.040,.044,.050)*line*sun*(1.-uLay),vec3(1.,.60,.25)*(line*(.10+.75*lit)+halo*.13*lit)*(1.-smoothstep(.6,1.,uLay)),night);
    float len=max(.45,uKm*1.5), some=(.032+.084*b)*mix(.45,1.,night), s=p.y>0.?1.:-1., two=smoothstep(1.1,1.7,uCore), k=smoothstep(uCore+.6,0.,d)*smoothstep(.75,.30,uKm)*uCars;   // from higher up cars would only be flicker
    float w=bead(vB.x-uWay,uGap,len,some), r=bead(vB.x+uWay+37.,uGap,len,some); w*=mix(1.,step(0.,s),two); r*=mix(1.,step(s,0.),two);
    col+=(vec3(1.,.93,.80)*w+vec3(1.,.16,.07)*r)*k*mix(.10,.95,night);   // by day a car is only a faint glint, and every second one is not seen at all
  o=vec4(pow(vec3(1.)-exp(-col*mix(pow(uShow,.6)*1.2,uShow,night)*vB.w*2.3),vec3(1./2.2)),1.);
}`
/** By night, for the sheet: how bright a street is and its glow on both sides, as roots, so that the faint end keeps its steps. Out in the country, where no lamps stand, only uWild of it is left. */
export const NIGHT = (L) => L + `in vec4 vA, vB; layout(location=0) out vec4 o; layout(location=2) out vec4 e; uniform float uCore, uGlow, uShow, uFade, uWild;
void main(){
  vec3 p=vA.xyz/vA.w; float d=length(vec2(max(max(-p.x,p.x-p.z),0.),p.y)), line=1.-smoothstep(uCore-.55,uCore+.55,d), halo=exp(-d*d/(uGlow*uGlow)), b=vB.y;
  float lit=(.10+.90*smoothstep(.02,.55,b))*mix(1.,smoothstep(.30,.72,b),uFade), m=uShow*vB.w*(1.-smoothstep(-.14,.04,vB.z))*mix(uWild,1.,smoothstep(.22,.62,b));
  o=vec4(0.); e=vec4(0.,0.,sqrt(line*(.10+.75*lit)*m),sqrt(halo*lit*m));
}`
export { VS as STREET }
// From which zoom to which a kind comes in; core and halo in points, and how much is added to them close up; how bright
const HIGH = [2.4, 4.6, 0.52, 1.30, 0.62, 2.6, 1], MAIN = [7, 15, 0.44, 0.92, 0.34, 1.3, 0.62]
const ROUGH = [HIGH, [6, 11, 0.45, 0.95, 0.6, 1.6, 1], [16, 30, 0.35, 0.7, 0.3, 0.8, 1]] // where no streets are known
const FINE = [HIGH, MAIN, [12, 24, 0.38, 0.78, 0.24, 0.7, 0.36], [18, 38, 0.32, 0.60, 0.16, 0.4, 0.22]] // highways, main, secondary, tertiary
// On a weak card the streets come in later, when there are fewer of them on the screen
const EASY = [HIGH, MAIN, [20, 34, ...FINE[2].slice(2)], [38, 62, ...FINE[3].slice(2)]]
/** Half the width of a road by day, kilometres. */
const BAND = [0.105, 0.075, 0.055, 0.042]
/** How much of the ground a road hides by day: a lane is half lost in it. */
const PALE = [1, 0.85, 0.66, 0.5]
/** What is left of the light of a road where no lamps stand, seen from close by. */
const WILD = [0.50, 0.34, 0.20, 0.12]
const KEEP = 48, MANY = 24, CLOSE = 200
export class Roads {
  constructor(globe, lib) {
    this.o = globe
    this.g = globe.g
    this.p = globe.prog(VS(lib), FS(lib))
    this.vao = globe.vao(new Float32Array([0, -1, 1, -1, 0, 1, 1, 1]), 2)
    this.way = 0
    this.files = new Map()
    this.mine = new Uint8Array(90 * 45) // how far the streets of every file have come in
    const g = this.g
    this.mask = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, this.mask)
    g.texStorage2D(g.TEXTURE_2D, 1, g.R8, 90, 45)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MIN_FILTER, g.NEAREST)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MAG_FILTER, g.NEAREST)
  }
  /** One road of no length, to get the card ready before there are any. */
  dummy() {
    const g = this.g, v = this.o.vao(new Float32Array([0, -1, 1, -1, 0, 1, 1, 1]), 2)
    g.bindBuffer(g.ARRAY_BUFFER, g.createBuffer())
    g.bufferData(g.ARRAY_BUFFER, new Uint8Array(24), g.STATIC_DRAW)
    for (const q of [0, 1])
      for (const [i, n, kind, unit, at] of [[0, 2, g.UNSIGNED_SHORT, true, 0], [1, 1, g.UNSIGNED_SHORT, false, 4], [2, 2, g.UNSIGNED_BYTE, true, 6]]) {
        const k = 1 + q * 3 + i
        g.enableVertexAttribArray(k)
        g.vertexAttribDivisor(k, 1)
        g.vertexAttribPointer(k, n, kind, unit, 8, q * 8 + at)
      }
    g.bindVertexArray(null)
    return v
  }
  ask(id) {
    const o = this.o, w = o.workers.reduce((a, b) => (b.busy < a.busy ? b : a))
    w.busy++
    w.postMessage({ key: 'ways', dir: o.dir, z: id })
  }
  got(m) {
    const g = this.g, o = this.o, t = m.id ? this.files.get(m.id.slice(3)) : (this.far = { k: 0 })
    if (t)
      o.later(() => {
        t.buf = g.createBuffer()
        g.bindBuffer(g.ARRAY_BUFFER, t.buf)
        g.bufferData(g.ARRAY_BUFFER, m.data, g.STATIC_DRAW)
        t.squares = m.squares.map((q) => ({ ...q, mid: ball(q.at[0] + q.side / 2, q.at[1] + q.side / 2), r: q.side * RAD * 0.72 }))
        if (!m.id) {
          o.sheet.know(m.list)
          for (let i = 0; i < 90 * 45; i++)
            if (m.list[i >> 3] >> (i & 7) & 1) {
              const x = i % 90, y = (i / 90) | 0
              this.files.set(x + '_' + y, { mid: ball(x * 4 - 178, y * 4 - 88), r: 0.05, k: 0, used: 0, i })
            }
        }
        o.dirty = true
      })
  }
  /** How near the camera may come: nearer over a city, where there is something to see. */
  limit(usual) {
    const o = this.o, k = Math.cos(o.lat * RAD)
    let sum = 0, all = 0
    for (const t of this.files.values())
      if (t.squares && dot(t.mid, ball(o.lon, o.lat)) > 0.998)
        for (const q of t.squares)
          for (let i = 0; q.dense && i < 64; i++) {
            const d = Math.hypot((q.at[0] + ((i & 7) + 0.5) / 8 - o.lon) * k, q.at[1] + ((i >> 3) + 0.5) / 8 - o.lat) * 111
            if (d < 30) {
              const w = (1 - (d / 30) ** 2) ** 2
              sum += w * q.dense[i] / (194 * k)
              all += w
            }
          }
    return all ? usual * (CLOSE / usual) ** step(0.35, 0.9, sum / all) : usual
  }
  /** Is a round place of the Earth on the screen? */
  sees(c, m, r) {
    const o = this.o, hx = o.w / 2 / c.F, hy = o.h / 2 / c.F, q = [m[0] - c.eye[0], m[1] - c.eye[1], m[2] - c.eye[2]], w = dot(q, c.Z)
    return w > -r && (Math.abs(dot(q, c.E)) - w * hx) / Math.hypot(1, hx) < r && (Math.abs(dot(q, c.V)) - w * hy) / Math.hypot(1, hy) < r
  }
  /** Before every picture: asks for the streets in sight, and forgets those not seen for long. */
  step(dt, usual) {
    const o = this.o
    if (!o.flight && o.to.zoom > usual)
      o.to.zoom = Math.min(o.to.zoom, this.limit(usual))
    if (!this.asked && o.now.road > 0.01 && o.zoom > 1.4) {
      this.asked = true
      this.ask('')
    }
    this.now = []
    if (o.zoom < (o.tier ? 19 : 13) || o.now.road < 0.01 || !o.eye)
      return
    const from = ball(o.lon, o.lat)
    for (const [id, t] of this.files)
      if (dot(t.mid, from) > 0.985 && this.sees(o.eye, t.mid, t.r))
        this.now.push([id, t, dot(t.mid, from)])
    this.now = this.now.sort((a, b) => b[2] - a[2]).slice(0, MANY)
    for (const [id, t] of this.now) {
      t.used = ++this.clock || (this.clock = 1)
      if (!t.asked) {
        t.asked = true
        this.ask('st/' + id)
      }
      if (t.squares && t.k < 1) {
        t.k = Math.min(1, t.k + dt * 1.4 + (o.still ? 1 : 0))
        this.mine[t.i] = t.k * 255
        this.fresh = true
        o.dirty = true
      }
    }
    const have = [...this.files.values()].filter((t) => t.squares)
    if (have.length > KEEP) {
      const t = have.sort((a, b) => a.used - b.used)[0]
      this.g.deleteBuffer(t.buf)
      Object.assign(t, { squares: null, buf: null, asked: false, k: 0 })
      this.mine[t.i] = 0
      this.fresh = true
    }
  }
  /** The lines of one kind in a square. */
  lines(u, q, i) {
    const g = this.g, [first, n] = q.k[i] || [0, 0]
    if (n < 2)
      return
    g.uniform2f(u.uAt, q.at[0] * RAD, q.at[1] * RAD)
    g.uniform1f(u.uSide, q.side * RAD)
    for (const e of [0, 1]) {
      const v = 1 + e * 3, s = (first + e) * 8
      g.vertexAttribPointer(v, 2, g.UNSIGNED_SHORT, true, 8, s)
      g.vertexAttribPointer(v + 1, 1, g.UNSIGNED_SHORT, false, 8, s + 4)
      g.vertexAttribPointer(v + 2, 2, g.UNSIGNED_BYTE, true, 8, s + 6)
    }
    g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, n - 1)
    this.drawn += n
  }
  strips() {
    const g = this.g
    g.bindVertexArray(this.vao)
    for (let i = 1; i < 7; i++) {
      g.enableVertexAttribArray(i)
      g.vertexAttribDivisor(i, 1)
    }
  }
  /** part: for the sheet, as a part of the ground (1 by day, 2 by night), or over the ground: cars, and everything as long as there is no sheet. */
  draw(look, sun, c, dt, part = 0) {
    const o = this.o, g = this.g, z = Math.log(o.zoom), all = o.now.road, p = [this.p, o.sheet.b, o.sheet.n][part]
    this.drawn = 0
    if (!this.far?.buf || all < 0.01 || o.zoom < HIGH[0] || !o.ok(p))
      return
    const km = (c.D * 6371) / (c.F * o.dpr)
    if (!part)
      this.way = (this.way + dt * (3 + 13 * km)) % 65536 // about as fast on the screen at every zoom
    g.useProgram(p)
    const u = p.u
    look(u)
    o.fire.calm(u)
    g.uniform3fv(u.uSun, sun)
    g.uniform2f(u.uHalf, o.cv.width / 2, o.H / 2)
    g.uniform1f(u.uUp, o.up)
    g.uniform1f(u.uDist, c.D)
    g.uniform1f(u.uZoom, o.zoom)
    g.uniform1f(u.uKm, km)
    g.uniform1f(u.uWay, this.way)
    g.uniform1f(u.uGap, 80) // kilometres of road for one car at the most
    g.uniform1f(u.uPix, 1 / (c.F * o.dpr))
    g.uniform1f(u.uLay, part ? 1 : o.sheet.show[0])
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendEquation(g.MAX)
    g.blendFunc(g.ONE, g.ONE)
    this.strips()
    const near = step(Math.log(6), Math.log(60), z), wild = step(Math.log(14), Math.log(48), z), only = !part && o.sheet.show[0] >= 1, cars = km < 0.75, exact = o.tier ? step(Math.log(19), Math.log(27), z) : step(Math.log(13), Math.log(20), z), sharp = this.now.filter((e) => e[1].squares), whole = sharp.length > 0 && sharp.length === this.now.length && sharp.length < MANY && exact >= 1 && sharp.every((e) => e[1].k >= 1)
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, this.mask)
    if (this.fresh)
      g.texSubImage2D(g.TEXTURE_2D, 0, 0, 0, 90, 45, g.RED, g.UNSIGNED_BYTE, this.mine)
    this.fresh = false
    g.uniform1i(u.uMine, 0)
    g.uniform1f(u.uSharp, exact)
    const fine = o.tier ? EASY : FINE
    const seen = (t) => t.squares.filter((q) => dot(q.mid, c.eye) > 0.90 && this.sees(c, q.mid, q.r))
    const far = seen(this.far)
    for (const [t, squares, kinds, k] of [[this.far, far.filter((q) => !q.own), ROUGH, 1], [this.far, whole ? [] : far.filter((q) => q.own), fine, 1], ...sharp.map((e) => [e[1], seen(e[1]), fine, step(0, 0.5, e[1].k * exact)])]) {
      if (!squares.length)
        continue
      g.bindBuffer(g.ARRAY_BUFFER, t.buf)
      g.uniform1f(u.uRough, t === this.far && kinds === fine ? 1 : 0)
      for (const [i, [from, to, core, halo, more, wide, light]] of kinds.entries()) {
        const on = step(Math.log(from), Math.log(to), z) * all * k * (part === 1 ? 1 : light)
        if (on < 0.01 || (only && (i > 1 || !cars)))
          continue
        const w = (core + near * more) * o.dpr, h = (halo + near * wide) * o.dpr
        g.uniform1f(u.uCore, w)
        g.uniform1f(u.uGlow, h)
        g.uniform1f(u.uWide, Math.max(w + 1.2, h * 1.9))
        g.uniform1f(u.uShow, on)
        g.uniform1f(u.uBand, BAND[i])
        g.uniform1f(u.uPale, PALE[i])
        g.uniform1f(u.uWild, 1 - wild * (1 - WILD[i]))
        g.uniform1f(u.uCars, !part && i < 2 ? 1 : 0)
        g.uniform1f(u.uFade, t !== this.far && i > 1 ? 1 : 0)
        for (const q of squares)
          this.lines(u, q, i)
      }
    }
    g.blendEquation(g.FUNC_ADD)
    g.disable(g.BLEND)
    g.depthMask(true)
  }
}
