// The Moon where it is now, lit by the same Sun; the space station.
const RAD = Math.PI / 180
const TWO = 2 * Math.PI
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const step = (a, b, v) => {
  const t = clamp((v - a) / (b - a), 0, 1)
  return t * t * (3 - 2 * t)
}
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const cross = (a, b) => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
const unit = (a) => {
  const l = Math.hypot(...a) || 1
  return a.map((x) => x / l)
}
const MU = 398600.4418
const RE = 6378.137
const J2 = 1.08263e-3
const day = (ms) => ms / 864e5 - 10957.5
const turned = (ms) => (280.46061837 + 360.98564736629 * day(ms)) * RAD // how far the Earth has turned
/** The Moon seen from the Earth's middle, on axes that turn with the Earth; within about a third of a degree. */

/** The Moon seen from the Earth's middle, on axes that turn with the Earth; within about a third of a degree. */
export function moonAt(ms) {
  const n = day(ms)
  const s = (a) => Math.sin(a * RAD)
  const M = 134.963 + 13.064993 * n
  const D = 297.85 + 12.190749 * n
  const F = 93.272 + 13.22935 * n
  const S = 357.528 + 0.9856003 * n
  const e = 23.439 * RAD
  const l = (218.316 + 13.176396 * n + 6.289 * s(M) + 1.274 * s(2 * D - M) + 0.658 * s(2 * D) + 0.214 * s(2 * M) - 0.186 * s(S) - 0.114 * s(2 * F)) * RAD
  const b = (5.128 * s(F) + 0.281 * s(M + F) + 0.278 * s(M - F) + 0.173 * s(2 * D - F)) * RAD
  const x = Math.cos(b) * Math.cos(l)
  const y = Math.cos(b) * Math.sin(l)
  const z = Math.sin(b)
  const Y = y * Math.cos(e) - z * Math.sin(e)
  const Z = y * Math.sin(e) + z * Math.cos(e)
  const g = turned(ms)
  return [x * Math.cos(g) + Y * Math.sin(g), Y * Math.cos(g) - x * Math.sin(g), Z]
}
/** The Moon in the background: the ray p + d*t against a ball; part of the shader of the air, so its glow lies over the Moon. */
export const MOON = `uniform sampler2D uMoonT; uniform vec3 uMoon, uMs, uMx, uMy, uMz; uniform float uMr, uMoonOn;
vec3 moon(vec3 eye, vec3 d, vec3 sun, vec3 back, float px){
  vec3 q=eye-uMoon; float b=dot(q,d),h=length(q-d*b); if(b>0.||uMoonOn<.01||h>uMr*1.6)return back; float s=sqrt(max(uMr*uMr-h*h,0.)); vec3 n=normalize(q+d*(-b-s)); float e=px*-b, edge=smoothstep(uMr+e*.7,uMr-e*.7,h);
  float lo=atan(dot(n,uMy),dot(n,uMx)), la=asin(clamp(dot(n,uMz),-1.,1.)); float lod=log2(max(e/uMr*2048./6.2832,1e-3)); vec3 t=textureLod(uMoonT,vec2(lo/6.2831853+.5,.5-la/3.14159265),max(lod-.3,0.)).rgb; t=mix(vec3(dot(t,vec3(.3,.5,.2))),t,.35);
  float l=dot(n,sun), f=max(l,0.), lit=smoothstep(-.015,.10,l)*(.30+.70*sqrt(f))*mix(1.,.86,pow(1.-max(-dot(n,d),0.),3.)); vec3 c=pow(t,vec3(1.5))*vec3(1.02,1.,.95)*lit*1.75+t*vec3(.075,.088,.112);   // the dark side has only the light of the Earth
  c=c/(1.+c*.12); float halo=exp(-max(h-uMr,0.)/uMr*7.)*.045*smoothstep(-.6,.9,dot(normalize(q-d*b+1e-5),sun)); return mix(back+halo*vec3(.8,.9,1.)*uMoonOn,mix(back,max(c,back*.82),uMoonOn),edge);
}
`
const CAM = `uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; vec4 see(vec3 p){p-=uEye;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}
`
// The way of the station: fades out behind it
const WAY_VS = (L) => L + CAM + `layout(location=0) in vec2 a; uniform vec3 uX, uY; uniform float uRad, uLong; uniform vec2 uHalf; uniform float uWide; out float vF, vS;
void main(){float g=-a.x*uLong; vec3 p=uRad*(cos(g)*uX+sin(g)*uY),q=uRad*(cos(g-uLong*.02)*uX+sin(g-uLong*.02)*uY); vec4 c=see(p),e=see(q); vec2 t=(e.xy/e.w-c.xy/c.w)*uHalf; t=length(t)>1e-5?normalize(t):vec2(1.,0.); c.xy+=vec2(-t.y,t.x)*a.y*uWide/uHalf*c.w; gl_Position=c.w<uK.z?vec4(2.,2.,2.,1.):c; vF=1.-a.x; vS=a.y;}`
const WAY_FS = (L) => L + `in float vF, vS; out vec4 o; uniform float uOn; void main(){o=vec4(vec3(.55,.78,1.)*(1.-smoothstep(.35,1.,abs(vS)))*vF*vF*1.05*uOn,0.);}`
// The station: boxes, put together along its true plan, many times larger than life
const ISS_VS = (L) => L + CAM + `layout(location=0) in vec3 a; layout(location=1) in vec3 n; layout(location=2) in float m; uniform vec3 uP, uX, uY, uZ; uniform float uSize; out vec3 vN, vQ; flat out float vM; void main(){vec3 p=uP+(a.x*uX+a.y*uY+a.z*uZ)*uSize;vN=n.x*uX+n.y*uY+n.z*uZ;vQ=a;vM=m;gl_Position=see(p);}`
const ISS_FS = (L) => L + `in vec3 vN, vQ; flat in float vM; out vec4 o; uniform vec3 uSun, uEye, uP; uniform float uLit, uOn; void main(){vec3 n=normalize(vN),v=normalize(uEye-uP); float l=max(dot(n,uSun),0.); if(vM>.5&&vM<1.5)l=max(l,abs(dot(n,uSun))*.8);
  vec3 b=vM<.5?vec3(.82,.84,.87):vM<1.5?vec3(.80,.50,.16):vec3(.62,.66,.72); if(vM>.5&&vM<1.5){vec2 g=abs(fract(vec2(vQ.x*30.,vQ.y*9.))-.5);b*=.72+.28*smoothstep(.02,.12,min(.5-g.x,.5-g.y));}
  vec3 c=b*(l*uLit*1.5+.16+.10*max(dot(n,v),0.)); o=vec4(pow(vec3(1.)-exp(-c*1.7),vec3(1./2.2))*uOn,uOn);}`
const DOT_VS = (L) => L + CAM + `layout(location=0) in float a; uniform vec3 uP; uniform float uPx; void main(){gl_Position=see(uP);gl_PointSize=uPx;}`
const DOT_FS = (L) => L + `out vec4 o; uniform float uOn, uT; void main(){float d=length(gl_PointCoord*2.-1.),p=.75+.25*sin(uT*2.4);o=vec4(vec3(.62,.82,1.)*(exp(-d*d*5.)*.42+exp(-d*d*42.)*.5)*p*uOn*smoothstep(1.,.7,d),0.);}`
function station() {
  const out = []
  const box = (x, y, z, w, d, h, m) => {
    const c = [x, y, z], s = [w / 2, d / 2, h / 2]
    for (let i = 0; i < 3; i++)
      for (const k of [-1, 1]) {
        const u = (i + 1) % 3, v = (i + 2) % 3, q = [[-1, -1], [1, -1], [1, 1], [-1, -1], [1, 1], [-1, 1]]
        for (const [a, b] of q) {
          const p = [0, 0, 0]
          p[i] = c[i] + k * s[i]
          p[u] = c[u] + a * s[u]
          p[v] = c[v] + b * s[v]
          const n = [0, 0, 0]
          n[i] = k
          out.push(...p, ...n, m)
        }
      }
  }
  box(0, 0, 0, 1, 0.035, 0.035, 0)
  for (const x of [-0.46, -0.33, 0.33, 0.46])
    for (const y of [-0.19, 0.19])
      box(x, y, 0.012, 0.095, 0.315, 0.006, 1)
  for (const x of [-0.13, 0.13])
    box(x, -0.10, -0.03, 0.10, 0.17, 0.008, 2)
  box(0, 0.10, -0.045, 0.046, 0.36, 0.046, 0)
  box(0, -0.18, -0.045, 0.05, 0.24, 0.05, 0)
  box(0, 0.24, -0.045, 0.21, 0.05, 0.05, 0)
  box(0.0, -0.26, -0.045, 0.24, 0.04, 0.006, 1)
  box(0, -0.05, -0.10, 0.04, 0.04, 0.10, 0)
  return new Float32Array(out)
}
export class Space {
  constructor(globe, lib, dir) {
    this.o = globe
    const g = (this.g = globe.g)
    this.pw = globe.prog(WAY_VS(lib), WAY_FS(lib))
    this.pi = globe.prog(ISS_VS(lib), ISS_FS(lib))
    this.pd = globe.prog(DOT_VS(lib), DOT_FS(lib))
    this.t = 0
    const w = []
    for (let i = 0; i <= 160; i++)
      w.push(i / 160, -1, i / 160, 1)
    this.way = globe.vao(new Float32Array(w), 2)
    const m = station()
    this.body = globe.vao(m, 3)
    this.parts = m.length / 7
    for (const [i, n, at] of [[0, 3, 0], [1, 3, 12], [2, 1, 24]]) {
      g.enableVertexAttribArray(i)
      g.vertexAttribPointer(i, n, g.FLOAT, false, 28, at)
    }
    this.one = globe.vao(new Float32Array([0]), 1)
    const img = new Image()
    img.onload = () => globe.later(() => {
      const t = g.createTexture()
      g.bindTexture(g.TEXTURE_2D, t)
      g.pixelStorei(g.UNPACK_FLIP_Y_WEBGL, false)
      g.texImage2D(g.TEXTURE_2D, 0, g.RGB8, g.RGB, g.UNSIGNED_BYTE, img)
      g.generateMipmap(g.TEXTURE_2D)
      for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.REPEAT], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]])
        g.texParameteri(g.TEXTURE_2D, k, v)
      this.face = t
      globe.dirty = true
    })
    img.onerror = () => console.error('moon')
    img.src = dir + 'moon.webp'
  }
  /** Where the station is: on axes that turn with the Earth, in radii of the Earth. */
  station(ms) {
    const s = this.iss
    const d = (ms - s.t) / 864e5
    const n = s.n * TWO
    const a = Math.cbrt(MU / (n / 86400) ** 2)
    const k = 1.5 * J2 * (RE / a) ** 2 * n
    const M = s.m + (n + k * (1 - 1.5 * Math.sin(s.i) ** 2)) * d + s.dn * TWO * d * d
    const w = s.w + k * (2 - 2.5 * Math.sin(s.i) ** 2) * d
    const o = s.o - k * Math.cos(s.i) * d - turned(ms)
    const u = w + M + 2 * s.e * Math.sin(M)
    const r = (a * (1 - s.e * Math.cos(M))) / RE
    const at = (v) => {
      const c = Math.cos(v), q = Math.sin(v) * Math.cos(s.i)
      return [Math.cos(o) * c - Math.sin(o) * q, Math.sin(o) * c + Math.cos(o) * q, Math.sin(v) * Math.sin(s.i)]
    }
    const X = at(u)
    return { r, X, Y: at(u + Math.PI / 2), lon: Math.atan2(X[1], X[0]) / RAD, lat: Math.asin(X[2]) / RAD }
  }
  /** For the shader of the background. It hangs much nearer than in life, so it is turned to show the face and the phase seen from the Earth. */
  moon(u, c, sun) {
    const g = this.g, o = this.o, M = moonAt(o.date().getTime()), on = this.face ? o.now.moon * step(0, 0.25, dot(M, c.Z)) : 0
    g.uniform1f(u.uMoonOn, on)
    if (on < 0.01)
      return // not while the true Moon is behind the viewer
    const far = 2.6 + 3.4 * step(0.3, 2.2, Math.log(o.zoom))
    const X = M.map((x) => -x)
    const Z = unit([-M[2] * M[0], -M[2] * M[1], 1 - M[2] * M[2]])
    const Y = cross(Z, X)
    const to = unit(M.map((x, i) => x * far - c.eye[i]))
    const k = cross(M, to)
    const turn = (v) => {
      const p = cross(k, v), q = cross(k, p)
      return v.map((x, i) => x + p[i] + q[i] / (1 + dot(M, to)))
    }
    g.uniform3fv(u.uMs, turn(sun))
    g.uniform3fv(u.uMoon, M.map((x) => x * far))
    g.uniform1f(u.uMr, 0.2)
    g.uniform3fv(u.uMx, turn(X))
    g.uniform3fv(u.uMy, turn(Y))
    g.uniform3fv(u.uMz, turn(Z))
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, this.face)
    g.uniform1i(u.uMoonT, 0)
  }
  /** Where to stand to see the Moon beside the Earth, or above it on a narrow screen. */
  view() {
    const M = moonAt(this.o.date().getTime()), wide = Math.min(1, this.o.w / this.o.h / 1.6), dec = Math.asin(M[2]) / RAD
    if (this.o.w < this.o.h * 0.8)
      return [Math.atan2(M[1], M[0]) / RAD + 180, 48 - dec]
    return [Math.atan2(M[1], M[0]) / RAD + 180 + (34 + 14 * wide), clamp(-dec * 0.55, -30, 30)]
  }
  /** Where to stand to have the station in the middle: it hangs over the ground, and the camera leans. */
  over(zoom) {
    const o = this.o, s = this.station(o.date().getTime()), P = s.X.map((x) => x * s.r)
    let best = [1e9, s.lat]
    for (let d = -4; d < 26; d += 0.25) {
      const lat = s.lat + d
      if (lat > 82)
        break
      const q = o.put(o.cam(s.lon, lat, zoom), P)
      if (q && Math.abs(q[1]) < best[0])
        best = [Math.abs(q[1]), lat]
    }
    return [s.lon, best[1], zoom]
  }
  draw(look, sun, c, dt) {
    const o = this.o, g = this.g, on = o.now.iss
    if (!this.iss || on < 0.01)
      return
    const now = o.date().getTime(), z = Math.log(o.zoom)
    this.t += dt
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE)
    const q = this.station(now), P = q.X.map((x) => x * q.r), v = P.map((x, i) => x - c.eye[i]), w = dot(v, c.Z)
    if (w > c.D * 0.27 && o.ok(this.pw) && o.ok(this.pi) && o.ok(this.pd)) {
      const face = (dot(q.X, c.eye) * q.r - 1) / (Math.hypot(...c.eye) - 1)
      const b = dot(c.eye, unit(v))
      const hid = dot(q.X, c.eye) < 1 && Math.sqrt(Math.max(dot(c.eye, c.eye) - b * b, 0)) < 1
      const k = w / c.F
      const size = k * (30 + 46 * step(0.7, 3.2, z))
      let u = this.pw.u
      g.useProgram(this.pw)
      look(u)
      g.uniform3fv(u.uX, q.X)
      g.uniform3fv(u.uY, q.Y)
      g.uniform1f(u.uRad, q.r)
      g.uniform1f(u.uLong, Math.min(0.45, 180 * k)) /* as long on the screen from afar as close up */
      g.uniform2f(u.uHalf, o.cv.width / 2, o.H / 2)
      g.uniform1f(u.uWide, 1.7 * o.dpr)
      g.uniform1f(u.uOn, on)
      g.bindVertexArray(this.way)
      g.drawArrays(g.TRIANGLE_STRIP, 0, 322)
      if (!hid) {
        const s = dot(P, sun), lit = s > 0 ? 1 : step(0.985, 1.012, Math.hypot(...P.map((x, i) => x - s * sun[i])))
        g.useProgram(this.pd)
        u = this.pd.u
        look(u)
        g.uniform3fv(u.uP, P)
        g.uniform1f(u.uPx, (34 + 26 * step(0.7, 3.2, z)) * o.dpr)
        g.uniform1f(u.uT, this.t)
        g.uniform1f(u.uOn, on * (0.55 + 0.45 * lit))
        g.bindVertexArray(this.one)
        g.drawArrays(g.POINTS, 0, 1)
        g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
        g.depthMask(true)
        g.useProgram(this.pi)
        u = this.pi.u
        look(u)
        g.uniform3fv(u.uP, P)
        g.uniform3fv(u.uX, cross(q.Y, q.X))
        g.uniform3fv(u.uY, q.Y)
        g.uniform3fv(u.uZ, q.X)
        g.uniform1f(u.uSize, size)
        g.uniform3fv(u.uSun, sun)
        g.uniform1f(u.uLit, 0.12 + 0.88 * lit)
        g.uniform1f(u.uOn, on)
        g.bindVertexArray(this.body)
        g.drawArrays(g.TRIANGLES, 0, this.parts)
      }
    }
    g.depthMask(true)
    g.disable(g.BLEND)
  }
}
