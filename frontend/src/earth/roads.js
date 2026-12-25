// Highways and roads of Natural Earth as lines of light: they stay as thin as a line at every zoom. Cars run along them, far larger and faster than life.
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
uniform vec3 uEye, uR, uV, uD, uSun; uniform vec4 uK; uniform vec2 uAt, uHalf; uniform float uUp, uWide, uDist, uZoom; out vec4 vA; out vec4 vB;
vec4 see(vec3 p){p=(p-uEye)*.992;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}   // a little nearer to the eye than the ground it lies on
void main(){
  gl_Position=vec4(2.,2.,2.,1.); vA=vec4(1.); vB=vec4(0.); if(s0>65500.)return;
  vec3 d0=dir(uAt+p0*${(18 * RAD).toFixed(9)}), d1=dir(uAt+p1*${(18 * RAD).toFixed(9)}); if(dot(d0,uEye)<1.004||dot(d1,uEye)<1.004)return;
  vec4 c0=see(d0*(1.+calm(d0,k0.x*k0.x*9000./6371000.*uUp))), c1=see(d1*(1.+calm(d1,k1.x*k1.x*9000./6371000.*uUp))); if(c0.w<uK.z||c1.w<uK.z)return;
  vec2 q0=c0.xy/c0.w*uHalf, q1=c1.xy/c1.w*uHalf, t=q1-q0; float l=length(t); t=l>1e-4?t/l:vec2(1.,0.); vec2 n=vec2(-t.y,t.x); vec4 c=a.x<.5?c0:c1; float al=a.x<.5?-uWide:l+uWide;
  vec2 q=q0+t*al+n*a.y*uWide; gl_Position=vec4(q/uHalf*c.w,c.z,c.w); vA=vec4(al,a.y*uWide,l,1.)*c.w;   // in points of the screen, straight across it
  float e=s1>65500.?s0+length(d1-d0)*6371.*20.:s1<s0?s1+65000.:s1, far=length((a.x<.5?d0:d1)-uEye)/uDist; vB=vec4((a.x<.5?s0:e)*.05,a.x<.5?k0.y:k1.y,dot(d0,uSun),1.-.88*(1.-exp(-max(far-1.25,0.)*.55*smoothstep(3.,9.,uZoom))))*beside(a.x<.5?d0:d1);
}`
const FS = (L) => L + `in vec4 vA, vB; out vec4 o; uniform float uCore, uGlow, uShow, uKm, uWay, uGap;
float h1(float x){return fract(sin(x*127.1+3.7)*43758.5453);}
float bead(float km, float gap, float len, float some){float x=km/gap,i=floor(x),f=(x-i-.2-.6*h1(i))*gap;return step(h1(i+9.),some)*exp(-f*f/(len*len));}
void main(){
  vec3 p=vA.xyz/vA.w; float d=length(vec2(max(max(-p.x,p.x-p.z),0.),p.y)), line=1.-smoothstep(uCore-.55,uCore+.55,d), halo=exp(-d*d/(uGlow*uGlow)), night=1.-smoothstep(-.14,.04,vB.z), b=vB.y; vec3 col;
    float lit=.10+.90*smoothstep(.02,.55,b); col=mix(vec3(.17,.185,.21)*line*.55,vec3(1.,.60,.25)*(line*(.10+.75*lit)+halo*.13*lit),night);
    float len=max(.45,uKm*1.5), some=.18+.62*b, s=p.y>0.?1.:-1., two=smoothstep(1.1,1.7,uCore), k=smoothstep(uCore+.6,0.,d)*smoothstep(.75,.30,uKm);   // from higher up cars would only be flicker
    float w=bead(vB.x-uWay,uGap,len,some), r=bead(vB.x+uWay+37.,uGap,len,some); w*=mix(1.,step(0.,s),two); r*=mix(1.,step(s,0.),two);
    col+=(vec3(1.,.93,.80)*w+vec3(1.,.16,.07)*r)*k*mix(.35,.95,night);
  o=vec4(pow(vec3(1.)-exp(-col*uShow*vB.w*2.3),vec3(1./2.2)),1.);
}`
//           from, to: where it comes in; core and halo in points
const KINDS = [[2.4, 4.6, 0.55, 1.35], [6, 11, 0.45, 0.95], [16, 30, 0.35, 0.7]]
export class Roads {
  constructor(globe, lib, url) {
    this.o = globe
    const g = (this.g = globe.g)
    this.p = globe.prog(VS(lib), FS(lib))
    this.vao = globe.vao(new Float32Array([0, -1, 1, -1, 0, 1, 1, 1]), 2)
    this.list = []
    this.way = 0
    this.url = url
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
  /** Asked for when the globe first comes nearer: from afar no road is seen. */
  load() {
    const globe = this.o, g = this.g, url = this.url
    this.asked = true
    fetch(url).then((r) => {
      if (!r.ok)
        throw new Error(url + ' ' + r.status)
      return r.arrayBuffer()
    }).then((b) => globe.later(() => {
      const d = new DataView(b), n = d.getUint32(0, true)
      let at = 4 + n * 20
      for (let i = 0; i < n; i++) {
        const k = 4 + i * 20
        const w = d.getFloat32(k, true)
        const s = d.getFloat32(k + 4, true)
        const t = { at: [w * RAD, s * RAD], mid: ball(w + 9, s + 9), k: [] }
        for (let j = 0; j < 3; j++) {
          const m = d.getUint32(k + 8 + j * 4, true)
          t.k.push([at, m])
          at += m * 8
        }
        this.list.push(t)
      }
      this.buf = g.createBuffer()
      g.bindVertexArray(this.vao)
      g.bindBuffer(g.ARRAY_BUFFER, this.buf)
      g.bufferData(g.ARRAY_BUFFER, new Uint8Array(b), g.STATIC_DRAW)
      for (let i = 1; i < 7; i++) {
        g.enableVertexAttribArray(i)
        g.vertexAttribDivisor(i, 1)
      }
      g.bindVertexArray(null)
      globe.dirty = true
    })).catch((e) => console.error('roads', e))
  }
  draw(look, sun, c, dt) {
    const o = this.o, g = this.g, z = Math.log(o.zoom), all = o.now.road
    this.drawn = 0
    if (!this.asked && all > 0.01 && o.zoom > 1.4)
      this.load()
    if (!this.buf || all < 0.01 || o.zoom < KINDS[0][0] || !o.ok(this.p))
      return
    const km = (c.D * 6371) / (c.F * o.dpr)
    this.way = (this.way + dt * (3 + 13 * km)) % 65536 // about as fast on the screen at every zoom
    g.useProgram(this.p)
    const u = this.p.u
    look(u)
    o.fire.calm(u)
    g.uniform3fv(u.uSun, sun)
    g.uniform2f(u.uHalf, o.cv.width / 2, o.H / 2)
    g.uniform1f(u.uUp, o.up)
    g.uniform1f(u.uDist, c.D)
    g.uniform1f(u.uZoom, o.zoom)
    g.uniform1f(u.uKm, km)
    g.uniform1f(u.uWay, this.way)
    g.uniform1f(u.uGap, 32)
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendEquation(g.MAX)
    g.blendFunc(g.ONE, g.ONE)
    g.bindVertexArray(this.vao)
    g.bindBuffer(g.ARRAY_BUFFER, this.buf)
    const near = step(Math.log(6), Math.log(60), z), hx = o.w / 2 / c.F, hy = o.h / 2 / c.F, r = 0.2
    const seen = this.list.filter((t) => {
      if (dot(t.mid, c.eye) < 0.90)
        return false
      const q = [t.mid[0] - c.eye[0], t.mid[1] - c.eye[1], t.mid[2] - c.eye[2]], w = dot(q, c.Z)
      return w > -r && (Math.abs(dot(q, c.E)) - w * hx) / Math.hypot(1, hx) < r && (Math.abs(dot(q, c.V)) - w * hy) / Math.hypot(1, hy) < r
    })
    for (const [i, [from, to, core, halo]] of KINDS.entries()) {
      const on = step(Math.log(from), Math.log(to), z) * all
      if (on < 0.01)
        continue
      const w = (core + near * [1.15, 0.6, 0.3][i]) * o.dpr, h = (halo + near * [3.4, 1.6, 0.8][i]) * o.dpr
      g.uniform1f(u.uCore, w)
      g.uniform1f(u.uGlow, h)
      g.uniform1f(u.uWide, Math.max(w + 1.2, h * 1.9))
      g.uniform1f(u.uShow, on)
      for (const t of seen) {
        const [at, n] = t.k[i]
        if (n < 2)
          continue
        g.uniform2f(u.uAt, ...t.at)
        for (const q of [0, 1]) {
          const k = 1 + q * 3, s = at + q * 8
          g.vertexAttribPointer(k, 2, g.UNSIGNED_SHORT, true, 8, s)
          g.vertexAttribPointer(k + 1, 1, g.UNSIGNED_SHORT, false, 8, s + 4)
          g.vertexAttribPointer(k + 2, 2, g.UNSIGNED_BYTE, true, 8, s + 6)
        }
        g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, n - 1)
        this.drawn += n
      }
    }
    g.blendEquation(g.FUNC_ADD)
    g.disable(g.BLEND)
    g.depthMask(true)
  }
}
