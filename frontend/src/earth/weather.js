// The living part of the Earth: clouds, thunderstorms, cyclones, tornadoes and waterspouts. The aurora is in aurora.js.
// Where and when they appear follows the real climate; each one is made up and drawn far larger than life, this is not a weather report.
const RAD = Math.PI / 180
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const ease = (t) => t * t * (3 - 2 * t)
const step = (a, b, v) => ease(clamp((v - a) / (b - a), 0, 1))
const ball = (lon, lat) => {
  const a = lon * RAD, b = lat * RAD, c = Math.cos(b)
  return [c * Math.cos(a), c * Math.sin(a), Math.sin(b)]
}
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const cross = (a, b) => [a[1] * b[2] - a[2] * b[1], a[2] * b[0] - a[0] * b[2], a[0] * b[1] - a[1] * b[0]]
const unit = (a) => {
  const l = Math.hypot(...a) || 1
  return a.map((x) => x / l)
}
// Where lightning strikes most, as seen from orbit: lon, lat, weight

// Where lightning strikes most, as seen from orbit: lon, lat, weight
const STORMS = [
  [-71.7, 9.7, 3], [-75.3, 7.9, 2], [27.9, -1.9, 3], [25.8, -3.2, 2], [20.9, -0.3, 2], [9.4, 5.3, 2], [72.6, 34.3, 1.6], [91.5, 24.9, 1.6], [106.8, -6.6, 2], [101.7, 3.1, 2], [113.5, 0.2, 1.8], [121, -2.5, 1.2], [-81, 26.6, 1.8], [-90.5, 30.2, 1.4], [-82.4, 22.7, 1.6], [-104.4, 21.6, 1.5], [-91.2, 14.8, 1.4], [-58.3, -27, 2], [-62, -4.5, 1.6], [-50, -13, 1.4], [47, -18.6, 1.5], [28.2, -26.4, 1.5], [131.2, -12.4, 1.7], [128.7, -15.9, 1.5], [12.2, 45.7, 1.2], [-97, 35.6, 1.5], [8, 10.2, 1.4], [36.6, 7.2, 1.2], [41.6, 42.2, 1.1], [112.6, 23, 1.3], [101.5, 15.2, 1.2], [35, -13.5, 1.4], [145.6, -6, 1.4], [19.6, 41.5, 1]
]
// Basins of tropical cyclones: way from, way to, months (0 is January)
const BASINS = [
  [[143, 12.5], [127, 20], [4, 5, 6, 7, 8, 9, 10, 11]], [[-47, 15], [-70, 26], [6, 7, 8, 9, 10]], [[-106, 14], [-124, 20], [5, 6, 7, 8, 9]], [[89.5, 9.5], [86.5, 16.5], [3, 4, 9, 10, 11]], [[66, 11], [61.5, 17], [4, 5, 9, 10]], [[80, -11.5], [60, -19], [10, 11, 0, 1, 2, 3]], [[121, -13.5], [112, -20.5], [11, 0, 1, 2, 3]], [[172, -13], [176, -22], [10, 11, 0, 1, 2, 3]]
]
// Where tornadoes touch down, and (1) waterspouts: lon, lat
const TWISTS = [
  [-97.6, 35.4, 0], [-99.4, 38.3, 0], [-88.6, 33.6, 0], [-81.6, 28.2, 0], [-61, -32.6, 0], [90, 24.1, 0], [29.3, -27.6, 0], [42.5, 56.4, 0], [19.6, 51.4, 0], [10.9, 45.2, 0], [147, -33.6, 0], [119, 33.4, 0], [140, 36.3, 0], [-81.9, 24.1, 1], [16.6, 42.4, 1], [38.4, 43.5, 1], [19, 37.6, 1], [-81.2, 42.2, 1], [99.6, 4.4, 1], [-88, 27.6, 1], [8, 43.2, 1], [154.2, -28.2, 1], [33.4, 33.6, 1]
]
export const POLES = [[-72.7, 80.8], [107.3, -80.8]].map((p) => ball(...p)) // geomagnetic, 2025
/** Clouds over a place: shared by the ground, which gets their shadow, and by the layer itself. */
export const SKY = `
uniform sampler2D uSky; uniform float uT; uniform vec4 uCy[6]; uniform vec3 uCq[6]; uniform vec4 uSt[8]; uniform int uCyN, uStN;
float whirl;   // how much of a cloud belongs to a cyclone
float sheet(vec2 l, float lod){
  vec2 u=vec2(l.x/6.2831853+.5-uT*.00026+.011*sin(uT*.019+l.y*4.)+.006*sin(uT*.012-l.y*9.+2.*l.x),.5-l.y/3.14159265+.0045*sin(uT*.016+3.*l.x)); float c=textureLod(uSky,u,lod).r;
  if(lod<-.5){float k=smoothstep(-.5,-2.5,lod),y=.14+.72*abs(fract(u.y*3.)*2.-1.);c=clamp(c+(textureLod(uSky,vec2(u.x*6.+.21,y),lod+2.6).r*.6+textureLod(uSky,vec2(u.x*17.+.4,.14+.72*abs(fract(u.y*8.5)*2.-1.)),lod+4.1).r*.4-.24)*.75*k*smoothstep(.02,.35,c),0.,1.);}   // close up: finer than the picture
  return c;
}
float cloud(vec3 d, vec2 l, float lod){
  float c=sheet(l,lod); whirl=0.;
  for(int i=0;i<uCyN;i++){ float R=uCy[i].w,k=dot(d,uCy[i].xyz); if(k<1.-R*R*2.2)continue; vec3 e=normalize(vec3(-uCy[i].y,uCy[i].x,1e-5)),n=cross(uCy[i].xyz,e); float s=sign(uCy[i].z); vec2 p=vec2(dot(d,e),dot(d,n)*s)/R; float r=length(p)+1e-4, w=exp2(lod+1.)*.00153/R;   // w: how much of the cyclone a point of the screen covers
    // a round ragged shield with a small eye, heavier on one side; one long band winds out of it, thin broken ones between, and all of it fades into the clouds around
    float t=atan(p.y,p.x)-uCq[i].x, lr=log(r+.05), a=t+3.8*lr, b=t+1.15*lr, sd=uCq[i].z, l2=max(lod-1.7,0.), rr=r*(1.+.20*cos(t-1.1)); vec2 q=r*vec2(cos(b),sin(b));
    float f=textureLod(uSky,vec2(.31+sd+.03*q.x,.62+.05*q.y),max(lod-1.,0.)).r, g=textureLod(uSky,vec2(.62+sd,.36)+q*vec2(.055,.11),l2).r, h=textureLod(uSky,vec2(.18+sd,.40)+q*vec2(.15,.30),l2+1.2).r, k2=textureLod(uSky,vec2(a*.159155+.1,.30+r*.05),lod+1.4-log2(R*max(r,.06))).r;
    float h3=textureLod(uSky,vec2(.44+sd,.63)+q*vec2(.42,.84),l2+2.6).r, puff=g*.46+h*.32+h3*.22, pn=smoothstep(.03,.46,puff), far=exp(-w*w*60.), b1=.5+.5*cos(a+2.4*(f-.4)+1.2*(g-.4))*far, b2=.5+.5*cos(2.*t+5.4*lr+1.7+3.*(g-.4))*far;
    float disc=smoothstep(.62,.20,rr-(pn-.5)*.34), band=(smoothstep(.10,.95,b1)*.85+smoothstep(.35,1.,b2)*.45)*exp(-rr*rr*1.9)*(.22+.95*pn)*smoothstep(.10,.42,rr), body=max(disc,band)+.45*min(disc,band);
    float v=mix(.30+.70*smoothstep(.008,.040,r),.85,smoothstep(.015,.08,w))*mix(smoothstep(.08,1.0,body)*(.80+.22*pn+.34*(smoothstep(.02,.45,h3*.6+h*.4)-.5))+.10*k2*exp(-r*r*2.2),1.02+.55*(k2-.35)+.30*(pn-.5),.85*smoothstep(.40,.10,r)), m=uCq[i].y*(1.-smoothstep(.95,1.45,r)); v=1.-exp(-1.75*v); c=mix(c,max(c*smoothstep(.45,1.1,r),v),m); whirl=max(whirl,m*smoothstep(.02,.2,v));
}
  return c;
}
float cell(vec3 d, vec2 l, float lod){
  float c=0.; for(int i=0;i<uStN;i++){ float k=2.*(1.-dot(d,uSt[i].xyz)); if(k<.01){vec2 q=l-vec2(atan(uSt[i].y,uSt[i].x),asin(uSt[i].z));q.x*=cos(l.y);float s=float(i)*.13,n=textureLod(uSky,q*.55+vec2(.2+s,.42),max(lod-1.8,0.)).r*.6+textureLod(uSky,q*1.7+vec2(.6+s,.55),max(lod-.2,0.)).r*.4;c=max(c,uSt[i].w*.96*smoothstep(.16,1.10,exp(-k*1500.)*(.42+1.15*n)));} }
  return c;
}`
const CAM = `uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; vec4 see(vec3 p){p-=uEye;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}
`
const NOISE = `float h2(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
float n1(float x,float s){float i=floor(x),f=x-i;f=f*f*(3.-2.*f);return mix(h2(vec2(i,s)),h2(vec2(i+1.,s)),f);}
`
const CLOUD_VS = (L) => L + CAM + `layout(location=0) in vec3 a; uniform float uHigh; out vec3 vD, vW; void main(){vec3 d=dir(vec2((a.x*2.-1.)*PI,(.5-a.y)*PI));vD=d;vW=d*(1.+uHigh);gl_Position=see(vW);}`
const CLOUD_FS = (L) => L + `in vec3 vD, vW; out vec4 o; uniform vec3 uEye, uL, uSun; uniform float uShow, uWx; uniform float uFl[8];` + SKY + `
void main(){
  vec3 d=normalize(vD), V=normalize(uEye-vW); float lod=log2(length(fwidth(d))*4096./(2.*PI))-1., z=dot(d,V); vec2 l=vec2(atan(d.y,d.x),asin(clamp(d.z,-1.,1.)));
  float sl=dot(d,uSun), day=smoothstep(-.12,.16,sl), c=cloud(d,l,lod); vec3 q=normalize(d+(uL-d*dot(uL,d))*.011); float c2=cloud(q,vec2(atan(q.y,q.x),asin(clamp(q.z,-1.,1.))),lod);
  float s=cell(d,l,lod), a=smoothstep(.15,1.,c)*mix(uShow,uWx,whirl), lit=clamp(.80+(c-c2)*.95,.40,1.30); if(s>.01){float s2=cell(q,l+vec2(uL.x,-uL.y)*.004,lod);lit=mix(lit,.72+(s-s2)*1.2,s);} a=max(a,s*.92*uWx); a*=smoothstep(.02,.34,z);
  float edge=1.-smoothstep(.10,.62,z); lit=mix(lit,.86,edge*.6); a*=1.-.50*edge*whirl;   // the air before the far clouds: they pale and turn blue, cyclones too
  vec3 col=mix(hue(vec3(.048,.054,.066),uHue.w)*(1.+1.6*s),vec3(.76,.785,.815),day)*lit; col+=vec3(.15,.080,.040)*exp(-pow((sl-.02)/.05,2.))*lit;   /* the last light on the clouds */ col=mix(col,hue(vec3(.19,.27,.40),uHue.x)*(.22+.78*smoothstep(-.45,.75,sl)),edge*.62); a*=mix(mix(.42,.80,s),mix(.58,.80,s),day); vec3 add=vec3(0.); for(int i=0;i<uStN;i++){float k=2.*(1.-dot(d,uSt[i].xyz)); if(uFl[i]>.004&&k<.02)add+=vec3(.66,.78,1.)*uFl[i]*(exp(-k*2200.)*.95*(.18+s)+exp(-k*420.)*.30*(.14+max(s,c)));}
  o=vec4(col*a+add*smoothstep(.0,.2,z)*uWx,a);
}`
// A flash: a quad standing on the ground, turned to the eye
const BOLT_VS = (L) => L + CAM + NOISE + `layout(location=0) in vec2 a; uniform vec3 uP; uniform float uHigh, uWide; out vec2 vB; void main(){vec3 s=normalize(cross(uP,uEye-uP));vB=a;gl_Position=see(uP*(1.+uHigh*(a.y*.5+.5)*1.04)+s*a.x*uWide);}`
const BOLT_FS = (L) => L + NOISE + `in vec2 vB; out vec4 o; uniform float uSeed, uLit, uPx;
float way(float y,float s){float x=0.,k=.34,f=2.6;for(int i=0;i<4;i++){x+=(n1(y*f,s+float(i)*7.)-.5)*k;k*=.52;f*=2.3;}return x;}
void main(){float y=vB.y*.5+.5,x=vB.x; float m=way(y,uSeed),t=abs(x-m), v=1.4*uPx/(t+uPx)*(1.-smoothstep(.12,.42,t))+exp(-t*t*60.)*.20*smoothstep(0.,.35,y)*smoothstep(1.,.6,y); float c=.62-.3*h2(vec2(uSeed,3.)); if(y<c){float e=abs(x-(way(c,uSeed)+(c-y)*(h2(vec2(uSeed,9.))>.5?.75:-.75)+way(y,uSeed+40.)-way(c,uSeed+40.)));v+=.8*uPx/(e+uPx)*smoothstep(0.,.25,y);}
  v*=smoothstep(1.,.55,abs(x))*smoothstep(1.,.93,y); o=vec4(vec3(.74,.84,1.)*v*uLit,0.);}`
// A tornado: a spinning funnel from the cloud down to the ground, with dust or spray at its foot
const TWIST_VS = (L) => L + CAM + `layout(location=0) in vec3 a; uniform vec3 uP; uniform vec4 uTw; uniform float uT; out vec2 vQ; out vec3 vN, vW;
void main(){float y=a.y,g=a.x*2.*PI,H=uTw.x,R=uTw.y,s=uTw.z;vec3 e=normalize(vec3(-uP.y,uP.x,1e-5)),n=cross(uP,e),o=cos(g)*e+sin(g)*n;
  vec2 b=vec2(sin(y*2.4+uT*.45+s),cos(y*2.0-uT*.37+s*2.))*.22*(1.-y)*H+vec2(sin(y*8.-uT*2.1+s),cos(y*7.-uT*1.8))*.030*H*(1.-y*.6);
  float r=R*(.075+.16*y+.95*pow(y,3.2)+.62*exp(-y*20.))*(1.+.07*sin(3.*g+y*16.-uT*5.)); vec3 p=uP*(1.+uTw.w+H*y)+e*b.x+n*b.y+o*r; vQ=vec2(g,y);vN=o;vW=p;gl_Position=see(p);}`
const TWIST_FS = (L) => L + `in vec2 vQ; in vec3 vN, vW; out vec4 o; uniform sampler2D uSky; uniform vec3 uEye, uL, uSun, uP; uniform vec4 uTw; uniform float uT, uLit, uWet, uFade;
void main(){
  float y=vQ.y,k=1./(2.*PI); vec3 n=normalize(vN),V=normalize(uEye-vW); float f=texture(uSky,vec2(vQ.x*k+y*1.1-uT*.42,.30+y*.09+uTw.z),1.).r,f2=texture(uSky,vec2(vQ.x*k*2.+y*2.3-uT*.95,.55+y*.12),1.).r, v=abs(dot(n,V));
  float body=smoothstep(.05,.55,v), a=body*(.72+.5*f+.3*f2)*(1.-smoothstep(.55,1.,y+.35*(f-.4))); a=mix(a,(.10+1.1*f2)*body*.85,smoothstep(.13,.0,y)); float day=smoothstep(-.12,.16,dot(uP,uSun)),key=clamp(.5+.62*dot(n,uL),0.,1.), band=smoothstep(.12,.62,f*.7+f2*.45);
  vec3 col=mix(vec3(.055,.058,.066),vec3(.56,.58,.61),key*key*(.25+.95*band)); col=mix(col,col*vec3(1.12,1.0,.86),(1.-uWet)*smoothstep(.35,.0,y)); col*=mix(.50,1.,day); col+=vec3(.55,.68,.95)*uLit*.35*(.4+band); a=clamp(a*uFade,0.,.97); o=vec4(min(col,vec3(1.))*a,a);
}`
export class Weather {
  constructor(globe, lib, dir) {
    const g = globe.g
    this.o = globe
    this.g = g
    this.dir = dir
    this.t = Math.random() * 400
    this.ready = false
    this.storms = []
    this.cyclones = []
    this.pc = globe.prog(CLOUD_VS(lib), CLOUD_FS(lib))
    this.pb = globe.prog(BOLT_VS(lib), BOLT_FS(lib))
    this.pt = globe.prog(TWIST_VS(lib), TWIST_FS(lib))
    this.blank = globe.tex(g.RED, g.R8, 1, 1, new Uint8Array([0]), false, 1)
    const mesh = (nx, ny, nz) => {
      const p = [], ix = []
      for (let k = 0; k < nz; k++)
        for (let j = 0; j <= ny; j++)
          for (let i = 0; i <= nx; i++)
            p.push(i / nx, j / ny, k)
      for (let k = 0; k < nz; k++)
        for (let j = 0; j < ny; j++)
          for (let i = 0; i < nx; i++) {
            const q = k * (nx + 1) * (ny + 1) + j * (nx + 1) + i
            ix.push(q, q + nx + 1, q + 1, q + 1, q + nx + 1, q + nx + 2)
          }
      const v = globe.vao(new Float32Array(p), 3)
      g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, g.createBuffer())
      g.bufferData(g.ELEMENT_ARRAY_BUFFER, new Uint16Array(ix), g.STATIC_DRAW)
      return { v, n: ix.length }
    }
    this.ball = mesh(256, 128, 1)
    this.tube = mesh(40, 48, 1)
    this.quad = globe.vao(new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), 2)
    this.load('sky.webp').then((b) => {
      globe.later(() => {
        this.sky = globe.tex(g.RED, g.R8, b.w, b.h, b.a, true, 13)
        this.ready = true
        globe.dirty = true
      })
    }).catch((e) => console.error('clouds', e))
  }
  /** A grey picture as bytes; unpacked off the main thread by the browser, read back in one go. */
  async load(name) {
    const r = await fetch(this.dir + name)
    if (!r.ok)
      throw new Error(name + ' ' + r.status)
    const b = await createImageBitmap(await r.blob(), { colorSpaceConversion: 'none', premultiplyAlpha: 'none' })
    const w = b.width
    const h = b.height
    const c = new OffscreenCanvas(w, h).getContext('2d', { willReadFrequently: true })
    c.drawImage(b, 0, 0)
    b.close()
    const p = new Uint32Array(c.getImageData(0, 0, w, h).data.buffer), a = new Uint8Array(w * h)
    for (let i = 0; i < a.length; i++)
      a[i] = p[i]
    return { a, w, h }
  }
  // ---- what happens, and where
  seen(p) {
    const s = this.o.spot(p[0], p[1]), o = this.o
    return s && s[0] > 0 && s[1] > 0 && s[0] < o.w && s[1] < o.ch ? s[2] : 0
  }
  live(dt, sun, night) {
    this.t += dt
    const t = this.t
    const o = this.o
    const sunLon = Math.atan2(sun[1], sun[0]) / RAD
    const dec = Math.asin(sun[2]) / RAD
    const month = o.date().getUTCMonth()
    // Storms: more of them in the local evening and in the hemisphere where it is summer
    
    // Storms: more of them in the local evening and in the hemisphere where it is summer
    this.storms = this.storms.filter((s) => t < s.end && t > s.t0 - 1)
    this.pause = (this.pause || 0) - dt
    if (o.zoom > 3 && this.storms.length < 8 && this.storms.filter((s) => s.twist).length < 2 && this.pause < 0 && t > (this.nextTwist || 0)) {
      const free = TWISTS.filter((h) => !this.storms.some((s) => s.of === h) && this.seen(h) > 0.12)
      const h = free[Math.floor(Math.random() * free.length)]
      this.nextTwist = t + (h ? 11 : 2)
      if (h)
        this.touch(h)
    }
    if (this.storms.length < 7 && this.pause < 0) {
      this.pause = 0.45
      const free = STORMS.filter((h) => !this.storms.some((s) => s.of === h)).map((h) => {
        const e = this.seen(h)
        const hour = (((12 + (h[0] - sunLon) / 15) % 24) + 24) % 24
        const late = Math.min(Math.abs(hour - 18.5), 24 - Math.abs(hour - 18.5))
        const warm = h[1] * dec > 0 || Math.abs(h[1]) < 12 ? 1 : clamp(1.15 - Math.abs(h[1]) / 36, 0.05, 1)
        return [h, e > 0.05 ? h[2] * warm * (0.22 + Math.exp(-((late / 4.5) ** 2))) : 0]
      })
      let sum = free.reduce((a, x) => a + x[1], 0) * Math.random()
      const h = sum > 0 ? free.find((x) => x[1] > 0 && (sum -= x[1]) <= 0)?.[0] : null
      if (h) {
        const life = 24 + Math.random() * 20
        this.storms.push({
          of: h, p: ball(h[0] + (Math.random() - 0.5) * 3, h[1] + (Math.random() - 0.5) * 3), t0: t, end: t + life, next: t + 2 + Math.random() * 2, hits: [], seed: Math.random() * 90
        })
      }
    }
    for (const s of this.storms) {
      if (s.slot === undefined)
        s.slot = [0, 1, 2, 3, 4, 5, 6, 7].find((i) => !this.storms.some((x) => x.slot === i)) // its own place in the shader for life: the shape of the cloud hangs on it
      if (t < s.end - 5 && !this.seen(s.of))
        s.end = t + 5 // left behind: make room for one in sight
      if (t > s.next && t < s.end - 2) {
        s.hits = Array.from({ length: 1 + Math.floor(Math.random() * 3.4) }, (_, i) => [t + i * (0.07 + Math.random() * 0.09), 0.5 + Math.random() * 0.5])
        s.zig = Math.random() * 90
        s.next = t + 1.6 + Math.random() * 3.6
      }
      s.lit = s.hits.reduce((a, [h, k]) => a + (t < h ? 0 : k * Math.min(1, (t - h) / 0.018) * Math.exp(-(t - h) / 0.10)), 0)
      s.k = step(0, 5, t - s.t0) * step(0, 5, s.end - t)
      if (s.twist) {
        const b = (t - s.t0) * 0.02
        s.p = ball(s.at[0] + b * s.go[0], s.at[1] + b * s.go[1])
      }
    }
    // Cyclones: only in the season of their sea, each a couple of minutes long
    this.cyclones = BASINS.map((b, i) => [...b, i]).filter((b) => b[2].includes(month)).map(([a, b, , i]) => {
      const life = t / 170 + i * 0.37, k = life % 1, s = Math.sign(a[1])
      return {
        p: ball(a[0] + (b[0] - a[0]) * k, a[1] + (b[1] - a[1]) * k ** 1.3), r: (7.2 + ((i * 2.3) % 1.9)) * RAD, a: t * 0.028, seed: (i * 0.137 + Math.floor(life) * 0.291) % 1, /* a pattern of its own for life: by its place in the list it changed whenever another one died */ k: step(0, 0.12, k) * step(0, 0.14, 1 - k), s
      }
    }).filter((c) => c.k > 0.001).slice(0, 6)
  }
  /** A tornado comes down at one of its places: a storm of its own that walks. */
  touch(h) {
    const t = this.t, at = [h[0] + (Math.random() - 0.5) * 0.8, h[1] + (Math.random() - 0.5) * 0.6]
    this.storms.push({
      of: h, twist: true, wet: h[2], at, go: [0.6 + Math.random() * 0.6, Math.random() * 0.7 - 0.2], p: ball(...at), t0: t, end: t + 34 + Math.random() * 14, next: t + 3, hits: [], seed: Math.random() * 6
    })
  }
  /** What the clouds' own code needs, on any program that has it. */
  bindSky(u, slot) {
    const g = this.g, f = (a, n, w) => {
      const o = new Float32Array(n * w)
      a.forEach((x, i) => o.set(x, i * w))
      return o
    }
    g.activeTexture(g.TEXTURE0 + slot)
    g.bindTexture(g.TEXTURE_2D, this.sky || this.blank)
    g.uniform1i(u.uSky, slot)
    g.uniform1f(u.uT, this.t)
    g.uniform4fv(u['uCy[0]'], f(this.cyclones.map((c) => [...c.p, c.r]), 6, 4))
    g.uniform3fv(u['uCq[0]'], f(this.cyclones.map((c) => [c.a % (Math.PI * 2), c.k, c.seed]), 6, 3))
    g.uniform1i(u.uCyN, this.cyclones.length)
    g.uniform4fv(u['uSt[0]'], f([0, 1, 2, 3, 4, 5, 6, 7].map((i) => {
      const s = this.storms.find((x) => x.slot === i)
      return s ? [...s.p, s.k] : [0, 0, 0, 0]
    }), 8, 4))
    g.uniform1i(u.uStN, 8)
  }
  ground(u, sun, show) {
    const g = this.g, n = this.o.now
    this.bindSky(u, 8)
    g.uniform1f(u.uShade, this.ready ? show : 0)
  }
  /** Clouds fade as you come down to the mountains. */
  get show() {
    return this.o.now.weather * (1 - 0.80 * step(Math.log(3.5), Math.log(26), Math.log(this.o.zoom)))
  }
  high() { return 0.0085 + 0.0002 * this.o.up }
  draw(look, L, sun) {
    const g = this.g, o = this.o, n = o.now
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
    const high = this.high()
    const show = this.show
    const sky = (u) => {
      g.activeTexture(g.TEXTURE0)
      g.bindTexture(g.TEXTURE_2D, this.sky)
      g.uniform1i(u.uSky, 0)
      g.uniform1f(u.uT, this.t)
      g.uniform3fv(u.uL, L)
      g.uniform3fv(u.uSun, sun)
    }
    g.depthMask(false)
    if (this.ready && show > 0.005 && o.ok(this.pc)) {
      g.useProgram(this.pc)
      const u = this.pc.u
      look(u)
      g.uniform1f(u.uHigh, high)
      g.uniform3fv(u.uL, L)
      g.uniform3fv(u.uSun, sun)
      g.uniform1f(u.uShow, show)
      g.uniform1f(u.uWx, n.weather)
      this.bindSky(u, 0)
      const f = new Float32Array(8)
      this.storms.forEach((s) => (f[s.slot] = (s.lit || 0) * s.k * (s.twist ? 0.35 : 1)))
      g.uniform1fv(u['uFl[0]'], f)
      g.enable(g.CULL_FACE)
      g.cullFace(g.BACK)
      g.bindVertexArray(this.ball.v)
      g.drawElements(g.TRIANGLES, this.ball.n, g.UNSIGNED_SHORT, 0)
      g.disable(g.CULL_FACE)
    }
    const hit = n.weather > 0.01 ? this.storms.filter((s) => s.lit > 0.02 && (dot(s.p, o.eye.eye) - 1) / (Math.hypot(...o.eye.eye) - 1) > 0.08) : []
    if (hit.length && o.ok(this.pb)) {
      g.useProgram(this.pb)
      const u = this.pb.u, tall = high * 1.7, wide = tall * 0.5
      look(u)
      g.bindVertexArray(this.quad)
      g.uniform1f(u.uHigh, tall)
      g.uniform1f(u.uWide, wide)
      for (const s of hit) {
        const far = Math.hypot(...s.p.map((x, i) => x - o.eye.eye[i])), px = (wide * o.eye.F * o.dpr) / far
        g.uniform3fv(u.uP, s.p)
        g.uniform1f(u.uSeed, s.zig || 0)
        g.uniform1f(u.uPx, clamp(0.9 / px, 0.012, 0.4))
        g.uniform1f(u.uLit, s.lit * s.k * n.weather * clamp(px / 7, 0.25, 1))
        g.drawArrays(g.TRIANGLE_STRIP, 0, 4)
      }
    }
    const tw = this.ready && n.weather > 0.01 && o.ok(this.pt) ? this.storms.filter((s) => {
      if (!s.twist)
        return false
      s.near = s.k * step(Math.log(3), Math.log(5.5), Math.log(o.zoom)) * step(0.16, 0.34, (dot(s.p, o.eye.eye) - 1) / (Math.hypot(...o.eye.eye) - 1))
      return s.near > 0.01
    }) : [] /* never from space, nor over the edge of the globe */
    if (tw.length) {
      g.useProgram(this.pt)
      const u = this.pt.u
      look(u)
      sky(u)
      g.enable(g.CULL_FACE)
      g.cullFace(g.BACK)
      g.bindVertexArray(this.tube.v)
      for (const s of tw) {
        g.uniform3fv(u.uP, s.p)
        const H = high * (2.7 - 1.1 * step(Math.log(6), Math.log(40), Math.log(o.zoom))) * (s.wet ? 0.9 : 1)
        g.uniform4f(u.uTw, H, H * (s.wet ? 0.20 : 0.34), s.seed, s.wet ? 0 : o.ground(Math.atan2(s.p[1], s.p[0]) / RAD, Math.asin(s.p[2]) / RAD))
        g.uniform1f(u.uLit, s.lit * s.k)
        g.uniform1f(u.uWet, s.wet)
        g.uniform1f(u.uFade, s.near * n.weather)
        g.drawElements(g.TRIANGLES, this.tube.n, g.UNSIGNED_SHORT, 0)
      }
      g.disable(g.CULL_FACE)
    } /* left on, it swallowed what is drawn next: the trail of the station */
    g.depthMask(true)
    g.disable(g.BLEND)
  }
}
