// What goes on between places and nodes: arcs with running lights, points, new events in flight. All of it is drawn by the video card on a clear sheet of its own over the Earth.
// The processor only fills the lists when the data changes, so a thousand places cost it no more than ten. Hidden behind the globe is worked out here again, without the globe's own picture.
import { Places } from './places.js'
const RAD = Math.PI / 180, SEG = 40, HOUR = 1800
// A light runs its way and leaves it in RUN lengths of the way; a new one starts after CYCLE of them at the soonest. About RUNS lights are on their way at once, however many places there are.
// LOOK: how often the arcs are looked through for those with something to see, seconds. The card gets no others.
const RUN = 1.35, CYCLE = 1.4, RUNS = 135, LOOK = 0.25
export const KINDS = ['crowdsec', 'guard', 'list', 'client', 'out'], TRACERS = ['comet', 'pulse', 'dash', 'beam', 'flow', 'wave']
const ball = (lon, lat) => {
  const a = lon * RAD, b = lat * RAD, c = Math.cos(b)
  return [c * Math.cos(a), c * Math.sin(a), Math.sin(b)]
}
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const ease = (t) => t * t * (3 - 2 * t)
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const mod = (v, m) => ((v % m) + m) % m
export const LIB = `#version 300 es
precision highp float; precision highp int;
const float PI=3.14159265;
uniform vec3 uEye,uR,uV,uD; uniform vec4 uK; uniform float uT, uDpr;   // uK: how x and y are seen, how much heights are raised, all together from clear to seen
float eased(vec4 f){float k=clamp((uT-f.z)/f.w,0.,1.);return mix(f.x,f.y,k*k*(3.-2.*k));}   // from, to, since when, how long
`
export const SEE = `uniform vec2 uHalf; vec4 see(vec3 p){p-=uEye;return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,0.,dot(p,uD));}`
// a2: layer, speed, how high it bows, where its light is in its cycle (or when a flight began); a3: the line; a4: the light, the length of the cycle
const ARC_VS = LIB + SEE + `
layout(location=0) in vec4 a0; layout(location=1) in vec4 a1; layout(location=2) in vec4 a2; layout(location=3) in vec4 a3; layout(location=4) in vec4 a4; uniform float uN, uOn, uFly; uniform int uLight[5];
out vec3 vW; out vec2 vL; out float vT; flat out vec4 vH; flat out vec3 vA;
vec3 way(float t, float w, float s){return normalize((sin((1.-t)*w)*a0.xyz+sin(t*w)*a1.xyz)/s)*(1.+mix(a0.w,a1.w,t)*uK.z+a2.z*sin(PI*t)+.0004);}
void main(){
  gl_Position=vec4(2.,2.,2.,1.); float line=eased(a3), light=eased(vec4(a4.xy,a3.zw))*uOn, h=mod(uT*a2.y+a2.w,a4.z), wide=1.6; vec2 part=vec2(0.,1.); int q=uLight[int(a2.x+.5)];
  if(uFly>.5){wide=7.;h=(uT-a2.w)/1.25*1.22;if(h<0.)return;}
  else{ if(light>.004)wide=q==3?7.5:3.2; if(line<.004){ if(light<.004||h>${RUN})return; if(q!=4)part=vec2(max(h-(q==2?.5:.42),0.),min(h+.06,1.)); if(part.y<=part.x)return; } }   // where nothing but the light is seen, only its own stretch is drawn
  float w=acos(clamp(dot(a0.xyz,a1.xyz),-1.,1.)); if(uFly<.5){float px=w/max(length(uEye)-1.,.05)*uK.x*uHalf.x/uDpr,k=smoothstep(12.,34.,px)*mix(.55,1.,smoothstep(60.,260.,px));if(k<.01)return;line*=k;light*=k;}   // short on the screen: quieter, or the ground around a node is a mess
  float s=max(sin(w),1e-4),t=mix(part.x,part.y,float(gl_VertexID>>1)/uN),side=float(gl_VertexID&1)*2.-1.,d=(part.y-part.x)/uN;
  vec3 p=way(t,w,s); vec4 c=see(p),e=see(way(min(t+d,1.),w,s)),b=see(way(max(t-d,0.),w,s)); vec2 g=vec2(0.); if(c.w>.001&&e.w>.001&&b.w>.001){g=(e.xy/e.w-b.xy/b.w)*uHalf;g/=max(length(g),1e-4);}
  wide*=uDpr; gl_Position=vec4(c.xy+vec2(-g.y,g.x)*side*wide/uHalf*c.w,0.,c.w); vW=p; vL=vec2(side*wide,1.)*c.w; vT=t; vH=vec4(a2.xyw,w); vA=vec3(line,light,h);
}`
export const HIDE = `float open(vec3 p){vec3 q=p-uEye;float m=clamp(-dot(uEye,q)/dot(q,q),0.,1.);vec3 a=uEye+q*m;return m<1.?smoothstep(.9988,1.0006,dot(a,a)):1.;}`
const ARC_FS = LIB + HIDE + `
in vec3 vW; in vec2 vL; in float vT; flat in vec4 vH; flat in vec3 vA; out vec4 o; uniform vec3 uCol[5]; uniform int uLight[5]; uniform float uBright, uFly, uThin;
void main(){
  float s=open(vW)*uK.w; if(s<.004)discard; int k=int(vH.x+.5); vec3 c=uCol[k]; float d=abs(vL.x/vL.y)/uDpr, pt=max(length(vec2(dFdx(vT),dFdy(vT)))*uDpr,1e-6), l=0., h=vA.z, x=h-vT;   // pt: how much of the way a point of the screen is
  float line=1.-smoothstep(.25,1.05,d);
  if(uFly>.5){float u=x>0.?pow(max(1.-x/.30,0.),2.2):exp(x/pt/1.5); l=(u*(1.-smoothstep(.5,1.9,d))*1.15+u*exp(-d*d*.16)*.42)*vA.x; o=vec4(mix(c,vec3(1.),.45*u)*l,l*.45)*s; return;}
  if(vA.y>.004){int q=uLight[k]; float wake=x>0.?pow(max(1.-x/.40,0.),1.4):0.;
    if(q==0){float u=x>0.?pow(max(1.-x/.19,0.),1.7):exp(x/pt/1.3);l=u*(1.-smoothstep(.45,1.5,d));}
    else if(q==1){for(int j=0;j<3;j++){float r=length(vec2((x-float(j)*.036)/pt,d));l=max(l,(1.-smoothstep(1.1,2.1,r))*(1.-float(j)*.25));}}
    else if(q==2){float f=abs(fract(vT*vH.w*9.-uT*.55+fract(vH.y*91.7))-.5);l=(1.-smoothstep(.15,.22,f))*(1.-smoothstep(.4,1.3,d))*mix(smoothstep(.48,.30,x)*smoothstep(0.,.06,x),.62,clamp(vA.x*3.,0.,1.));}
    else if(q==3){float u=x>0.?pow(max(1.-x/.32,0.),1.5):exp(x/pt/1.6), r=length(vec2(x/pt,d));l=u*(exp(-d*d*.085)*.17+exp(-d*d*.42)*.36+(1.-smoothstep(.35,1.25,d))*.80)+exp(-r*r/9.)*.50;}   // neon: a glowing tube that burns towards its head
    else if(q==4){float b=vT-1.28+h;l=max(1.-smoothstep(.9,1.8,length(vec2(x/pt,d))),(1.-smoothstep(.7,1.6,length(vec2(b/pt,d))))*.85);wake=max(x>0.?pow(max(1.-x/.16,0.),1.6):0.,b>0.?pow(max(1.-b/.16,0.),1.6):0.)*1.7;}
    else{float g=(x-.17)/.075;l=exp(-g*g)*(1.-smoothstep(.4,1.3,d))*.85;}
    l=(l+line*wake*.20*(1.-clamp(vA.x*2.,0.,1.)))*vA.y;   // an arc without a standing line shows its way behind the light
  }
  float a=(line*uThin*(k==3?.75:1.)*vA.x+l*(k==3?.80:1.))*uBright; o=vec4(mix(c,vec3(1.),.28*l)*a,a*.55)*s;
}`
const DOT_VS = LIB + SEE + HIDE + `
layout(location=0) in vec4 a0; layout(location=1) in vec4 a1; layout(location=2) in vec4 a2; layout(location=3) in vec4 a3; out vec2 vP; flat out vec4 vH; flat out vec3 vF; uniform float uFlash;
void main(){
  vec2 q=vec2(gl_VertexID&1,gl_VertexID>>1)*2.-1.; vec3 p=a0.xyz*(1.+a0.w*uK.z+.0002); vec4 c=see(p); gl_Position=vec4(2.,2.,2.,1.); float l=length(uEye), rim=(dot(a0.xyz,uEye)/l-1./l)/(1.-1./l), s=open(p)*clamp(rim*7.,0.,1.)*uK.w;
  if(uFlash>.5){float v=(uT-a1.z)/.85; if(v<0.||v>1.||c.w<.001||s<.01)return; float r=(5.+v*24.)*uDpr+3.; vP=q*r; vH=vec4(a1.x,r-3.,0.,0.); vF=vec3((1.-v)*(1.-v)*s*a1.y,0.,0.); gl_Position=vec4(c.xy+vP/uHalf*c.w,0.,c.w); return;}
  float a=eased(a2)*s, b=eased(a3); if(a<.004||c.w<.001)return; float r=max(a1.y*3.6,b>.004?17.:0.)*uDpr; if(a1.w>.5)r=max(r,20.*uDpr); vP=q*r; vH=vec4(a1.x,a1.y*uDpr,b,a1.w); vF=vec3(a,0.,0.); gl_Position=vec4(c.xy+(vP+vec2(a1.z*b*uDpr,0.))/uHalf*c.w,0.,c.w);
}`
const DOT_FS = LIB + `
in vec2 vP; flat in vec4 vH; flat in vec3 vF; out vec4 o; uniform vec3 uCol[5]; uniform sampler2D uMark; uniform float uFlash;
vec4 over(vec4 a, vec4 b){return a+b*(1.-a.a);}   // light already mixed with its cover
void main(){
  int k=int(vH.x+.5); vec3 c=uCol[k]; float r=length(vP), e=uDpr; if(uFlash>.5){float w=1.-smoothstep(.6*e,1.5*e,abs(r-vH.y+e));o=vec4(c*w,w*.5)*vF.x;return;}
  float z=vH.y, b=vH.z, small=1.-smoothstep(.0,.55,b); vec4 g=vec4(0.);
  if(small>.01){float core=1.-smoothstep(z-.6*e,z+.4*e,r), rim=1.-smoothstep(z+.9*e,z+2.1*e,r), h=exp(-r*r/(z*z*3.6))*.30; g=vec4(mix(c,vec3(1.),k==3?.10:.22)*core,core); g=over(g,vec4(vec3(.055),1.)*rim*.72); g=over(g,vec4(c*h,h*.4)); g*=small;}
  if(b>.004){   // near by, or just now: a dark lens with the sign of the layer, made like the names of the nodes
    float R=mix(4.,10.5,b)*e, disc=1.-smoothstep(R-.7*e,R+.3*e,r), line=1.-smoothstep(.2*e,.95*e,abs(r-R+.6*e)); vec2 u=vP/R*.92; float m=max(abs(u.x),abs(u.y))<1.?texture(uMark,vec2((float(k)+u.x*.5+.5)/5.,.5-u.y*.5)).a:0.;
    vec4 l=vec4(mix(c,vec3(.93),.30)*m,m); l=over(l,vec4(1.)*line*.13); l=over(l,vec4(vec3(.066,.066,.070),1.)*disc*.84); float h=exp(-max(r-R,0.)*max(r-R,0.)/(20.*e*e))*.13*(1.-disc); l=over(l,vec4(c*h,h*.3)); g=over(l*smoothstep(0.,.5,b),g);
  }
  if(vH.w>.5){float w=1.-smoothstep(.5*e,1.3*e,abs(r-(b>.5?15.:max(z/e+6.,9.))*e));g=over(vec4(vec3(.95),1.)*w,g);}
  o=g*vF.x;
}`
const LINE_VS = `#version 300 es
precision highp float; layout(location=0) in vec4 a0; layout(location=1) in float a1; uniform vec2 uHalf; uniform float uDpr; out vec2 vP; flat out vec2 vH;
void main(){vec2 a=a0.xy,b=a0.zw,t=b-a;float l=length(t);t=l>1e-3?t/l:vec2(1.,0.);vec2 q=vec2(gl_VertexID&1,(gl_VertexID>>1)*2-1);vec2 p=mix(a,b,q.x)*uDpr+vec2(-t.y,t.x)*q.y*2.*uDpr;vP=vec2(q.y*2.,0.);vH=vec2(a1,0.);gl_Position=vec4(p.x/uHalf.x-1.,1.-p.y/uHalf.y,0.,1.);}`
const LINE_FS = `#version 300 es
precision highp float; in vec2 vP; flat in vec2 vH; out vec4 o; void main(){float a=(1.-smoothstep(.2,1.05,abs(vP.x)))*vH.x;o=vec4(vec3(.95)*a,a);}`
export class Traffic {
  constructor(canvas, { marks, still = false } = {}) {
    const g = (this.g = canvas.getContext('webgl2', { alpha: true, antialias: false, premultipliedAlpha: true, powerPreference: 'high-performance' }))
    if (!g)
      throw new Error('no webgl2')
    Object.assign(this, {
      cv: canvas, still, arcs: new Map(), dots: new Map(), flights: [], rings: [], lines: [], base: performance.now(), ready: 0, tracer: { crowdsec: 0, guard: 0, list: 0, client: 4, out: 5 }, lights: true, bright: 1, born: 0, aged: 0, packed: 0, thin: 1, thinned: 1, colors: KINDS.map(() => [1, 1, 1]), picked: null
    })
    this.par = g.getExtension('KHR_parallel_shader_compile')
    this.pa = this.prog(ARC_VS, ARC_FS)
    this.pd = this.prog(DOT_VS, DOT_FS)
    this.pl = this.prog(LINE_VS, LINE_FS)
    this.bA = this.list([4, 4, 4, 4, 4])
    this.bF = this.list([4, 4, 4, 4, 4])
    this.bD = this.list([4, 4, 4, 4])
    this.bR = this.list([4, 4, 4, 4])
    this.bL = this.list([4, 1])
    this.mark = this.sheet(marks)
    this.places = new Places(this)
    g.disable(g.DEPTH_TEST)
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
  }
  destroy() {
    this.g.getExtension('WEBGL_lose_context')?.loseContext()
  }
  prog(vs, fs) {
    const g = this.g, p = g.createProgram()
    p.sh = [[g.VERTEX_SHADER, vs], [g.FRAGMENT_SHADER, fs]].map(([t, s]) => {
      const x = g.createShader(t)
      g.shaderSource(x, s)
      g.compileShader(x)
      g.attachShader(p, x)
      return x
    })
    g.linkProgram(p)
    return p
  }
  ok(p) {
    if (p.u)
      return true
    const g = this.g
    if (p.bad || (this.par && !g.getProgramParameter(p, this.par.COMPLETION_STATUS_KHR)))
      return false
    if (!g.getProgramParameter(p, g.LINK_STATUS)) {
      p.bad = true
      console.error('traffic', ...p.sh.map((x) => g.getShaderInfoLog(x) || ''), g.getProgramInfoLog(p))
      return false
    }
    p.u = {}
    for (let i = 0; i < g.getProgramParameter(p, g.ACTIVE_UNIFORMS); i++) {
      const n = g.getActiveUniform(p, i).name
      p.u[n.replace('[0]', '')] = g.getUniformLocation(p, n)
    }
    return true
  }
  /** A list of things drawn at once: one buffer, a row of numbers for each. */
  list(parts) {
    const g = this.g, v = g.createVertexArray(), b = g.createBuffer(), row = parts.reduce((a, n) => a + n, 0)
    g.bindVertexArray(v)
    g.bindBuffer(g.ARRAY_BUFFER, b)
    let at = 0
    parts.forEach((n, i) => {
      g.enableVertexAttribArray(i)
      g.vertexAttribPointer(i, n, g.FLOAT, false, row * 4, at)
      g.vertexAttribDivisor(i, 1)
      at += n * 4
    })
    return { v, b, row, n: 0, data: new Float32Array(row * 64) }
  }
  fill(l, n, put) {
    if (l.data.length < n * l.row)
      l.data = new Float32Array(Math.ceil(n * 1.5) * l.row)
    put(l.data)
    l.n = n
    if (!n)
      return
    const g = this.g
    g.bindBuffer(g.ARRAY_BUFFER, l.b)
    g.bufferData(g.ARRAY_BUFFER, l.data.subarray(0, n * l.row), g.DYNAMIC_DRAW)
  }
  /** The signs of the layers as one small picture. */
  sheet(marks) {
    const g = this.g, S = 64, c = document.createElement('canvas'), x = c.getContext('2d')
    c.width = S * 5
    c.height = S
    x.strokeStyle = '#fff'
    x.lineCap = x.lineJoin = 'round'
    marks.forEach((paths, i) => {
      x.setTransform(S / 30, 0, 0, S / 30, i * S + S / 10, S / 10)
      x.lineWidth = 1.75
      for (const d of paths)
        x.stroke(new Path2D(d))
    })
    const t = g.createTexture()
    g.bindTexture(g.TEXTURE_2D, t)
    g.pixelStorei(g.UNPACK_PREMULTIPLY_ALPHA_WEBGL, true)
    g.texImage2D(g.TEXTURE_2D, 0, g.RGBA, g.RGBA, g.UNSIGNED_BYTE, c)
    g.generateMipmap(g.TEXTURE_2D)
    for (const [k, v] of [
      [g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]
    ])
      g.texParameteri(g.TEXTURE_2D, k, v)
    return t
  }
  get T() { return (performance.now() - this.base) / 1000 }
  /** Moves something from what is seen now to a new strength, in s seconds. f: from, to, since when, how long. */
  to(f, v, s = 0.35) {
    if (f[1] === v)
      return
    const T = this.T
    f[0] = this.still ? v : f[0] + (f[1] - f[0]) * ease(clamp((T - f[2]) / f[3], 0, 1))
    f[1] = v
    f[2] = T
    f[3] = s
    this.fresh = true
  }
  /** The same for an arc: its line, and its light in the last two numbers. */
  glide(f, line, light, s) {
    if (f[1] === line && f[5] === light)
      return
    const T = this.T, e = this.still ? 1 : ease(clamp((T - f[2]) / f[3], 0, 1))
    f[0] = this.still ? line : f[0] + (f[1] - f[0]) * e
    f[4] = this.still ? light : f[4] + (f[5] - f[4]) * e
    f[1] = line
    f[5] = light
    f[2] = T
    f[3] = s
    this.fresh = true
  }
  /** How often the light of an arc runs, k times the shortest cycle. A light on its way goes on from where it is, only its rest gets longer or shorter. */
  pace(q, k) {
    const P = CYCLE * clamp(k, 1, 14), run = this.T * q.sp
    if (q.P && Math.abs(P / q.P - 1) < 0.12)
      return
    let h = q.seed * P
    if (q.P) {
      h = mod(run + q.off, q.P)
      if (h > RUN)
        h = RUN + ((h - RUN) / (q.P - RUN)) * (P - RUN)
    }
    q.P = P
    q.off = mod(h - run, P)
    this.fresh = true
  }
  height(g, lon, lat) {
    if (!g.high)
      return 0
    const x = Math.floor((((lon + 180) % 360) + 360) % 360 * 10)
    const y = clamp(Math.floor((90 - lat) * 10), 0, 1799)
    const v = g.high[y * 3600 + x] / 255
    return (v * v * 9000) / 6371000
  }
  /**
   * New data. arcs: { key, kind, a: [lon, lat], b, spot, node, w, rank, must, age, life }; dots: { key, kind, lon, lat, size, n, age, life }. What was there keeps its light, what is gone fades out.
   * rank: its place among the arcs of its layer; lines: so many of them stand all the time. fade: points pale with age too.
   */
  set(globe, arcs, dots, { lines, extra, fade }) {
    this.o = globe
    this.fade = fade
    const T = this.T, seen = new Set()
    for (const r of arcs) {
      let q = this.arcs.get(r.key)
      // near the edge of what is shown the numbers swap places all the time: whoever is in stays in a little longer
      if (!r.must && r.rank >= extra * (q?.in ? 1.5 : 1))
        continue
      seen.add(r.key)
      if (!q) {
        const p = ball(...r.a), e = ball(...r.b), w = Math.acos(clamp(dot(p, e), -1, 1)), seed = (Math.abs(Math.sin(++this.born * 12.9898 + w * 78.2)) * 43758.5) % 1
        this.arcs.set(r.key, (q = {
          p, e, h: this.height(globe, ...r.a), j: this.height(globe, ...r.b), k: KINDS.indexOf(r.kind), seed, sp: 0.15 + 0.14 * ((seed * 7.31) % 1), up: Math.min(0.15, w * 0.12), lane: r.kind + [...p, ...e].map((v) => Math.round(v * 8)), f: [0, 0, 0, 1, 0, 0], P: 0, off: 0, line: false
        }))
      }
      q.line = r.rank < lines[r.kind] * (q.line ? 1.6 : 1)
      q.spot = r.spot
      q.node = r.node
      q.w = r.w
      q.last = T - r.age
      q.life = r.life
      q.in = true
    }
    for (const [k, q] of this.arcs)
      if (!seen.has(k))
        q.in = false
    const have = new Set()
    for (const r of dots) {
      have.add(r.key)
      let q = this.dots.get(r.key)
      if (!q)
        this.dots.set(r.key, (q = {
          key: r.key, p: ball(r.lon, r.lat), lon: r.lon, lat: r.lat, at: r.lon + '|' + r.lat, h: this.height(globe, r.lon, r.lat), k: KINDS.indexOf(r.kind), f: [0, 0, 0, 1], b: [0, 0, 0, 1], hot: 0
        }))
      q.size = r.size
      q.n = r.n
      q.last = T - r.age
      q.life = r.life
      q.in = true
    }
    for (const [k, q] of this.dots)
      if (!have.has(k))
        q.in = false
    this.fresh = true
    this.show(this.picked, 1.6)
  }
  /**
   * Who is seen now and how well: everything there is, or only what belongs to the picked place or node.
   * A source that has gone quiet pales: its line and its point fade, its light runs fainter and more seldom, but every point keeps one.
   */
  show(picked = this.picked, s = 0.35) {
    this.picked = picked
    this.aged = this.T
    const T = this.T, p = picked, old = (q) => clamp((T - q.last) / q.life, 0, 1)
    const lanes = new Map(), mine = p?.id ? new Set() : null
    for (const q of this.arcs.values())
      if (q.in)
        lanes.set(q.lane, (lanes.get(q.lane) || 0) + 1)
    // arcs side by side share their lights, old ones run seldom; what is left is set so that RUNS of them are on their way
    let sum = 0
    for (const q of this.arcs.values())
      if (q.in)
        sum += 1 / (q.rest = Math.sqrt(lanes.get(q.lane)) * (0.72 + 1.7 * old(q) ** 2))
    const many = Math.max(1, (0.86 * sum) / RUNS)
    let lines = 0
    for (const [k, q] of this.arcs) {
      if (!q.in && T - q.f[2] > q.f[3] + 0.1 && !q.f[1] && !q.f[5]) {
        this.arcs.delete(k)
        continue
      }
      const on = q.in && (!p || (p.key ? q.spot === p.key : q.node === p.id)), a = old(q)
      if (on && mine)
        mine.add(q.spot)
      const line = !on ? 0 : p ? 1.6 : q.line ? 0.45 + 0.55 * (1 - a) : this.lights ? 0 : 0.4
      this.glide(q.f, line, !on ? 0 : p ? 1.2 : (0.34 + 0.66 * (1 - a) ** 1.5) * (0.66 + 0.44 * q.w), s)
      if (on)
        this.pace(q, p ? 1 : many * q.rest)
      if (line)
        lines++
    }
    this.thin = clamp(Math.sqrt(150 / Math.max(1, lines)), 0.3, 1)
    for (const [k, q] of this.dots) {
      this.to(q.f, !q.in ? 0 : (!p || p.key === k || mine?.has(k) ? 1 : 0.34) * (this.fade ? 1 - 0.5 * old(q) : 1), s)
      if (!q.in)
        this.to(q.b, 0)
      if (!q.in && T - q.f[2] > q.f[3] + 0.1)
        this.dots.delete(k)
    }
  }
  /** A new event flies along its way; where it lands a ring opens. */
  fly(kind, a, b, strong) {
    if (this.still)
      return
    const T = this.T, w = ball(...a), e = ball(...b), l = Math.acos(clamp(dot(w, e), -1, 1)), g = this.o
    this.flights.push({ p: w, e, h: this.height(g, ...a), j: this.height(g, ...b), k: KINDS.indexOf(kind), up: Math.min(0.15, l * 0.12), t: T, a: strong ? 1 : 0.55 })
    if (strong) {
      this.rings.push({ p: w, h: this.height(g, ...a), k: KINDS.indexOf(kind), t: T, a: 0.55 }, { p: e, h: this.height(g, ...b), k: KINDS.indexOf(kind), t: T + 1.02, a: 1 })
    }
    if (this.flights.length > 48)
      this.flights.shift()
    if (this.rings.length > 96)
      this.rings.shift()
    this.moved = true
  }
  /** Shows the sign of a place for a while: something has just happened there. */
  flash(key, s = 6) {
    const q = this.dots.get(key)
    if (q)
      q.hot = this.T + s
  }
  line(x0, y0, x1, y1, a) { this.lines.push(x0, y0, x1, y1, a) }
  /** Which points show their sign: the picked one, the freshest, and close up all that have room. */
  signs(globe, names) {
    const T = this.T, near = clamp((globe.zoom - 2.2) / 1.2, 0, 1), took = [], W = globe.w, H = globe.ch
    for (const t of names || [])
      if (t.p && t.side >= 0) {
        took.push([t.p[0], t.p[1], 19, 19], [t.p[0] + t.x + t.w / 2, t.p[1] + t.y + t.h / 2, t.w / 2 + 13, t.h / 2 + 13])
      }
    const all = [...this.dots.values()].filter((q) => q.in && (near > 0 || q.hot > T || this.picked?.key === q.key))
    for (const q of all)
      q.rank = (this.picked?.key === q.key ? 1e6 : 0) + (q.hot > T ? 1e4 : 0) + (q.b[1] ? 60 : 0) + (q.k < 3 ? 100 : q.k === 3 ? 30 : 0) + Math.log2(1 + (q.n || 0)) * 6
    all.sort((a, b) => b.rank - a.rank)
    let n = 0
    const yes = new Set(), row = new Map()
    if (near > 0)
      for (const q of all) {
        const r = row.get(q.at)
        r ? r.push(q) : row.set(q.at, [q])
      } // several layers in one town stand side by side
    for (const q of all) {
      if (n >= 70)
        break
      const s = globe.spot(q.lon, q.lat)
      if (!s || s[0] < -20 || s[1] < -20 || s[0] > W + 20 || s[1] > H + 20)
        continue
      if (yes.has(q))
        continue
      const m = q.rank > 9e3, mates = (row.get(q.at) || [q]).sort((a, b) => a.k - b.k), half = (mates.length - 1) * 11.5
      if (!m && took.some((o) => Math.abs(o[0] - s[0]) < o[2] + half + 2 && Math.abs(o[1] - s[1]) < o[3] + 2))
        continue
      took.push([s[0], s[1], 25 + half, 25])
      mates.forEach((x, i) => {
        const v = i * 23 - half
        if (x.off !== v) {
          x.off = v
          this.fresh = true
        }
        yes.add(x)
        n++
      })
    }
    let any = false
    for (const q of this.dots.values()) {
      const v = yes.has(q) ? 1 : 0
      if (q.b[1] !== v) {
        this.to(q.b, v)
        any = true
      }
    }
    if (any)
      this.fresh = true
  }
  /** The point under the pointer, the nearest within its reach. */
  at(globe, x, y) {
    let best = null, d = 1e9
    for (const q of this.dots.values()) {
      if (!q.in || q.f[1] < 0.1)
        continue
      const s = globe.spot(q.lon, q.lat)
      if (!s || s[2] < 0.05) // at the very edge it has faded out
        continue
      const l = Math.hypot(s[0] + (q.b[1] ? q.off || 0 : 0) - x, s[1] - y) - (q.b[1] ? 11 : q.size)
      if (l < 9 && l < d) {
        d = l
        best = q
      }
    }
    return best
  }
  /** The arcs with something to see now or in a moment: a standing line, a light on its way, or either of them fading. */
  pack() {
    const T = this.T, A = []
    this.packed = T
    for (const q of this.arcs.values()) {
      const f = q.f, fades = T < f[2] + f[3]
      if (f[1] || (fades && f[0])) {
        A.push(q)
        continue
      }
      if (!this.lights || !(f[5] || fades))
        continue
      const h = mod(T * q.sp + q.off, q.P)
      if (h < RUN || (q.P - h) / q.sp < LOOK + 0.15)
        A.push(q)
    }
    this.fill(this.bA, A.length, (d) => {
      let i = 0
      for (const q of A) {
        d.set(q.p, i)
        d[i + 3] = q.h
        d.set(q.e, i + 4)
        d[i + 7] = q.j
        d[i + 8] = q.k
        d[i + 9] = q.sp
        d[i + 10] = q.up
        d[i + 11] = q.off
        d.set(q.f, i + 12)
        d[i + 18] = q.P
        i += 20
      }
    })
  }
  upload() {
    this.fresh = false
    this.pack()
    const D = [...this.dots.values()], sel = this.picked?.key
    D.sort((a, b) => a.b[1] - b.b[1] || b.k - a.k) // signs over dots, attacks over clients
    this.fill(this.bD, D.length, (d) => {
      let i = 0
      for (const q of D) {
        d.set(q.p, i)
        d[i + 3] = q.h
        d[i + 4] = q.k
        d[i + 5] = q.size
        d[i + 6] = q.off || 0
        d[i + 7] = q.key === sel ? 1 : 0
        d.set(q.f, i + 8)
        d.set(q.b, i + 12)
        i += 16
      }
    })
  }
  /** Once in half an hour the clock starts again, or after a week its small steps would be too coarse for the card. */
  rewind() {
    if (this.T < HOUR)
      return
    const T = Math.floor(this.T * 0.55) / 0.55 // whole steps of the running dashes
    this.base += T * 1000
    for (const q of this.arcs.values())
      q.off = mod(q.off + T * q.sp, q.P || 1)
    for (const q of [...this.arcs.values(), ...this.dots.values()]) {
      q.f[2] -= T
      q.last -= T
      if (q.b) {
        q.b[2] -= T
        q.hot -= T
      }
    }
    for (const q of [...this.flights, ...this.rings])
      q.t -= T
    this.checked -= T
    this.places.last = -1
    this.places.was = undefined
    this.aged -= T
    this.packed -= T
    this.fresh = this.moved = true
  }
  draw(globe, names) {
    const g = this.g
    const c = globe.eye
    const d = Math.min(2, devicePixelRatio || 1)
    const W = Math.round(globe.w * d)
    const H = Math.round(globe.ch * d)
    const V = Math.round(globe.h * d)
    if (this.cv.width !== W || this.cv.height !== H) {
      this.cv.width = W
      this.cv.height = H
    }
    if (!c || !globe.stat?.drawn) {
      this.lines.length = 0
      return
    }
    this.rewind()
    const T = this.T
    this.ready = this.still ? 1 : Math.min(1, this.ready + 0.03)
    if (!(T - this.checked < 0.2)) {
      this.checked = T
      this.signs(globe, names)
    }
    if (T - this.aged > 5)
      this.show(this.picked, 2)
    if (this.fresh)
      this.upload()
    else if (T - this.packed > LOOK)
      this.pack()
    this.thinned += (this.thin - this.thinned) * 0.03
    const nF = this.flights.length, nR = this.rings.length
    if (nF && T - this.flights[0].t > 2)
      this.moved = true
    if (this.moved) {
      this.moved = false
      this.flights = this.flights.filter((q) => T - q.t < 2)
      this.rings = this.rings.filter((q) => T - q.t < 0.9)
      this.fill(this.bF, this.flights.length, (b) => {
        let i = 0
        for (const q of this.flights) {
          b.set(q.p, i)
          b[i + 3] = q.h
          b.set(q.e, i + 4)
          b[i + 7] = q.j
          b[i + 8] = q.k
          b[i + 9] = 0
          b[i + 10] = q.up
          b[i + 11] = q.t
          b[i + 12] = b[i + 13] = q.a
          b[i + 14] = 0
          b[i + 15] = b[i + 18] = 1
          b[i + 16] = b[i + 17] = b[i + 19] = 0
          i += 20
        }
      })
      this.fill(this.bR, this.rings.length, (b) => {
        let i = 0
        for (const q of this.rings) {
          b.set(q.p, i)
          b[i + 3] = q.h
          b[i + 4] = q.k
          b[i + 5] = q.a
          b[i + 6] = q.t
          i += 16
        }
      })
    }
    g.viewport(0, 0, W, V)
    g.clearColor(0, 0, 0, 0)
    g.clear(g.COLOR_BUFFER_BIT)
    const cols = this.colors.flat()
    const look = (p) => {
      const u = p.u
      g.useProgram(p)
      g.uniform3fv(u.uEye, c.eye)
      g.uniform3fv(u.uR, c.E)
      g.uniform3fv(u.uV, c.V)
      g.uniform3fv(u.uD, c.Z)
      g.uniform4f(u.uK, c.F / (globe.w / 2), c.F / (globe.h / 2), globe.up, this.ready)
      g.uniform1f(u.uT, this.still ? 3 : T)
      g.uniform1f(u.uDpr, d)
      g.uniform2f(u.uHalf, W / 2, V / 2)
      g.uniform3fv(u.uCol, cols)
      return u
    }
    this.places.draw(globe, names, look, T)
    if (this.ok(this.pa) && (this.bA.n || this.bF.n)) {
      const u = look(this.pa)
      g.uniform1iv(u.uLight, KINDS.map((k) => this.tracer[k]))
      g.uniform1f(u.uOn, this.lights ? 1 : 0)
      g.uniform1f(u.uBright, this.bright)
      g.uniform1f(u.uThin, 0.30 * this.thinned)
      g.uniform1f(u.uN, SEG)
      if (this.bA.n) {
        g.uniform1f(u.uFly, 0)
        g.bindVertexArray(this.bA.v)
        g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, (SEG + 1) * 2, this.bA.n)
      }
      if (this.bF.n) {
        g.uniform1f(u.uFly, 1)
        g.bindVertexArray(this.bF.v)
        g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, (SEG + 1) * 2, this.bF.n)
      }
    }
    if (this.ok(this.pd) && (this.bD.n || this.bR.n)) {
      const u = look(this.pd)
      g.bindTexture(g.TEXTURE_2D, this.mark)
      if (this.bR.n) {
        g.uniform1f(u.uFlash, 1)
        g.bindVertexArray(this.bR.v)
        g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, this.bR.n)
      }
      if (this.bD.n) {
        g.uniform1f(u.uFlash, 0)
        g.bindVertexArray(this.bD.v)
        g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, this.bD.n)
      }
    }
    const L = this.lines.length / 5
    if (L && this.ok(this.pl)) {
      this.fill(this.bL, L, (b) => b.set(this.lines))
      g.viewport(0, 0, W, H)
      g.useProgram(this.pl)
      g.uniform2f(this.pl.u.uHalf, W / 2, H / 2)
      g.uniform1f(this.pl.u.uDpr, d)
      g.bindVertexArray(this.bL.v)
      g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, L)
    }
    this.lines.length = 0
  }
}
