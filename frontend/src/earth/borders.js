// The borders of countries (Natural Earth): quiet lines on the ground, thin at every zoom. What is argued about is dashed. The file comes only when they are switched on.
import { CALM } from './volcano.js'
const RAD = Math.PI / 180, ROW = 20
/** A packed file as plain bytes. */
export const unpack = async (url) => {
  const r = await fetch(url)
  if (!r.ok)
    throw new Error(`${url} ${r.status}`)
  return new Response(r.body.pipeThrough(new DecompressionStream('deflate-raw')))
}
/** How far off each point of a line is still needed: 2 from everywhere, 1 from the middle, 0 only close up. */
function thin(xy, keep, a, b) {
  keep[a] = keep[b] = 2
  const todo = [[a, b]]
  while (todo.length) {
    const [s, e] = todo.pop(), x = xy[s * 2], y = xy[s * 2 + 1], dx = xy[e * 2] - x, dy = xy[e * 2 + 1] - y, l = dx * dx + dy * dy
    let far = -1, at = 0
    for (let i = s + 1; i < e; i++) {
      const px = xy[i * 2] - x, py = xy[i * 2 + 1] - y, t = l ? Math.min(1, Math.max(0, (px * dx + py * dy) / l)) : 0, d = Math.hypot(px - t * dx, py - t * dy)
      if (d > far) {
        far = d
        at = i
      }
    }
    if (far < 0.012)
      continue
    keep[at] = far > 0.075 ? 2 : 1
    todo.push([s, at], [at, e])
  }
}
const VS = (L) => L + CALM + `
layout(location=0) in vec2 a; layout(location=1) in vec4 p0; layout(location=2) in float s0; layout(location=3) in vec4 p1; layout(location=4) in float s1;
uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; uniform vec2 uHalf; uniform float uUp, uWide, uDist, uZoom; out vec3 vA; out vec3 vB;
vec4 see(vec3 p){p=(p-uEye)*.991;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}   // a little nearer to the eye than the ground it lies on
void main(){
  gl_Position=vec4(2.,2.,2.,1.); vA=vec3(0.); vB=vec3(0.); if(s0<0.||dot(p0.xyz,uEye)<1.004||dot(p1.xyz,uEye)<1.004)return;
  float k=step(1.5,p0.w), h0=p0.w-2.*k, h1=p1.w-2.*k; vec4 c0=see(p0.xyz*(1.+calm(p0.xyz,h0*h0*9000./6371000.*uUp)+.00006)), c1=see(p1.xyz*(1.+calm(p1.xyz,h1*h1*9000./6371000.*uUp)+.00006)); if(c0.w<uK.z||c1.w<uK.z)return;
  vec2 q0=c0.xy/c0.w*uHalf, q1=c1.xy/c1.w*uHalf, t=q1-q0; float l=length(t); t=l>1e-4?t/l:vec2(1.,0.); vec4 c=a.x<.5?c0:c1; float al=a.x<.5?-.5:l+.5;
  vec2 q=q0+t*al+vec2(-t.y,t.x)*a.y*uWide; gl_Position=vec4(q/uHalf*c.w,c.z,c.w); vec3 d=a.x<.5?p0.xyz:p1.xyz;
  float far=length(d-uEye)/uDist, rim=dot(d,normalize(uEye-d)); vA=vec3(a.y*uWide,mix(s0,s1<0.?-s1:s1,a.x),k)*vec3(c.w,1.,1.); vB=vec3(c.w,smoothstep(.02,.30,rim)*(1.-.80*(1.-exp(-max(far-1.25,0.)*.55*smoothstep(3.,9.,uZoom)))),0.);
}`
const FS = (L) => L + `in vec3 vA, vB; out vec4 o; uniform float uCore, uShow, uDash;
void main(){
  float d=abs(vA.x/vB.x), line=1.-smoothstep(uCore-.6,uCore+.6,d), dark=exp(-d*d/(uCore*uCore*9.)), f=fract(vA.y/uDash), on=vA.z>.5?smoothstep(.0,.08,f)*smoothstep(.62,.54,f):1.;
  float a=line*.62*on, b=dark*.30*mix(.6,1.,on); vec2 m=vec2(a,b*(1.-a))*uShow*vB.y; o=vec4(vec3(.66,.76,.92)*m.x+vec3(.02,.024,.032)*m.y,m.x+m.y);   // a light line with a soft dark edge, so that it can be seen on snow too
}`
export class Borders {
  constructor(globe, lib) {
    this.o = globe
    this.p = null
    this.lib = lib
    this.k = 0
  }
  async load() {
    const o = this.o, d = new DataView(await (await unpack(o.dir + 'borders.bin')).arrayBuffer()), lines = []
    let n = 0, p = 4
    for (let i = d.getUint32(0, true); i--; p += 3) {
      lines.push([d.getUint8(p), d.getUint16(p + 1, true)])
      n += lines.at(-1)[1]
    }
    const all = new Float32Array((n + 1) * (ROW / 4)), flat = new Float32Array(n * 2), keep = new Uint8Array(n), X = p, Y = p + n * 2, H = p + n * 4
    let i = 0
    for (const [kind, many] of lines) {
      let x = 0, y = 0, way = 0
      const first = i
      for (let j = 0; j < many; j++, i++) {
        const a = d.getInt16(X + i * 2, true), b = d.getInt16(Y + i * 2, true)
        if (j) {
          way += (Math.hypot(a * Math.cos((y / 500) * RAD), b) / 500) * 111.2
          x += a
          y += b
        }
        else {
          x = Math.round((a / 180) * 500)
          y = Math.round((b / 180) * 500)
        }
        const lon = (x / 500) * RAD, lat = (y / 500) * RAD, c = Math.cos(lat)
        flat[i * 2] = (x / 500) * c
        flat[i * 2 + 1] = y / 500
        all.set([c * Math.cos(lon), c * Math.sin(lon), Math.sin(lat), d.getUint8(H + i) / 255 + kind * 2, j === many - 1 ? -1 - way : way], i * 5) // below zero: here it ends
      }
      thin(flat, keep, first, i - 1)
    }
    // From far off small bends are finer than a point of the screen and would only make the line ragged: three levels, one after another
    const out = [], parts = this.parts = []
    for (let level = 0; level < 3; level++) {
      const from = out.length / 5
      for (let j = 0; j < n; j++)
        if (keep[j] >= level)
          for (let v = 0; v < 5; v++)
            out.push(all[j * 5 + v])
      parts.push([from, out.length / 5 - from - 1])
    }
    out.push(0, 0, 0, 0, -1)
    o.later(() => {
      const g = o.g
      this.vao = o.vao(new Float32Array([0, -1, 1, -1, 0, 1, 1, 1]), 2)
      g.bindVertexArray(this.vao)
      g.bindBuffer(g.ARRAY_BUFFER, g.createBuffer())
      this.buf = g.getParameter(g.ARRAY_BUFFER_BINDING)
      g.bufferData(g.ARRAY_BUFFER, new Float32Array(out), g.STATIC_DRAW)
      for (let at = 1; at < 5; at++) {
        g.enableVertexAttribArray(at)
        g.vertexAttribDivisor(at, 1)
      }
      this.level = -1
      g.bindVertexArray(null)
      this.n = n - 1
      o.dirty = true
    })
  }
  draw(look, c, dt) {
    const o = this.o, g = this.g || (this.g = o.g), on = o.now.borders
    if (on < 0.01)
      return
    if (!this.asked) {
      this.asked = true
      this.p = o.prog(VS(this.lib), FS(this.lib))
      this.load().catch((e) => {
        console.error('borders', e)
        setTimeout(() => { this.asked = false }, 15000)
      })
    }
    if (!this.n || !o.ok(this.p)) {
      o.dirty = true
      return
    }
    if (this.k < 1) {
      this.k = Math.min(1, this.k + dt * 1.6 + (o.still ? 1 : 0))
      o.dirty = true
    }
    const near = Math.min(1, Math.log(o.zoom) / Math.log(30)), core = (0.5 + 0.22 * near) * o.dpr, km = (c.D * 6371) / c.F
    g.useProgram(this.p)
    const u = this.p.u
    look(u)
    o.fire.calm(u)
    g.uniform2f(u.uHalf, o.cv.width / 2, o.H / 2)
    g.uniform1f(u.uUp, o.up)
    g.uniform1f(u.uDist, c.D)
    g.uniform1f(u.uZoom, o.zoom)
    g.uniform1f(u.uCore, core)
    g.uniform1f(u.uWide, core * 6 + 1)
    g.uniform1f(u.uShow, on * this.k * (0.62 + 0.38 * near))
    g.uniform1f(u.uDash, 2 ** Math.round(Math.log2(km * 9)))
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
    g.bindVertexArray(this.vao)
    const level = km > 9 ? 2 : km > 2.4 ? 1 : 0, [first, n] = this.parts[level]
    if (this.level !== level) {
      this.level = level
      g.bindBuffer(g.ARRAY_BUFFER, this.buf)
      for (const [at, n, s] of [[1, 4, 0], [2, 1, 16], [3, 4, ROW], [4, 1, ROW + 16]])
        g.vertexAttribPointer(at, n, g.FLOAT, false, ROW, first * ROW + s)
    }
    g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, n)
    g.disable(g.BLEND)
    g.depthMask(true)
  }
}
