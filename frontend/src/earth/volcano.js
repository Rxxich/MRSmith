const RAD = Math.PI / 180
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const step = (a, b, v) => {
  const t = clamp((v - a) / (b - a), 0, 1)
  return t * t * (3 - 2 * t)
}
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
// Etna, Hawaii, Klyuchevskaya, Semeru: lon, lat, radius of the cone in km, the way the smoke drifts (degrees from east).
// A cone keeps its size at every zoom, while the mountains of the globe sink as it comes nearer; so the ground under a cone is laid flat: calm() gives its height, beside() is 0 under a cone and 1 away from it

// Etna, Hawaii, Klyuchevskaya, Semeru: lon, lat, radius of the cone in km, the way the smoke drifts (degrees from east).
// A cone keeps its size at every zoom, while the mountains of the globe sink as it comes nearer; so the ground under a cone is laid flat: calm() gives its height, beside() is 0 under a cone and 1 away from it
export const CALM = `uniform vec4 uHot[4]; uniform float uEdge[96], uFlat[4], uFire;
float calm(vec3 d, float h){for(int i=0;i<4;i++){vec3 q=d-uHot[i].xyz;float r=length(q)/uHot[i].w;if(r<1.15){vec3 e=normalize(vec3(-uHot[i].y,uHot[i].x,0.)),n=cross(uHot[i].xyz,e);float x=fract(atan(dot(q,n),dot(q,e))/6.28318531)*24.;int k=int(x);h=mix(h,min(h,mix(uFlat[i],mix(uEdge[i*24+k%24],uEdge[i*24+(k+1)%24],fract(x)),smoothstep(.25,1.,r))),uFire*(1.-smoothstep(.80,1.15,r)));}}return h;}
float beside(vec3 d){float s=1.;for(int i=0;i<4;i++)s=min(s,smoothstep(.70,.98,length(d-uHot[i].xyz)/uHot[i].w));return mix(1.,s,uFire);}
`
const HOT = [[14.99, 37.75, 30, 10], [-155.58, 19.47, 42, 200], [160.64, 56.06, 38, 15], [112.92, -8.1, 30, 170]]
const CAM = `uniform vec3 uEye, uR, uV, uD, uP, uE, uN; uniform vec4 uK; uniform float uT, uSeed, uRad, uTall, uBase; vec4 see(vec3 p){p-=uEye;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}
float h2(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
float n2(vec2 x){vec2 i=floor(x),f=x-i;f=f*f*(3.-2.*f);return mix(mix(h2(i),h2(i+vec2(1,0)),f.x),mix(h2(i+vec2(0,1)),h2(i+vec2(1,1)),f.x),f.y);}
float f2(vec2 p){return n2(p)*.55+n2(p*2.3+7.)*.29+n2(p*5.1+3.)*.16;}
float fine(float w){return 1.-smoothstep(.28,.75,w);}
float fb(vec2 p, float w){return .5+(n2(p)-.5)*.55*fine(w)+(n2(p*2.3+7.)-.5)*.29*fine(w*2.3)+(n2(p*5.1+3.)-.5)*.16*fine(w*5.1);}   // the same without what is finer than the screen (w: cells in a point of it), which would only flicker
`
const CONE_VS = (L) => L + CAM + `layout(location=0) in vec3 a; uniform float uRing[24]; out vec2 vQ; out vec3 vN, vW;
float edge(float g){float x=fract(g/(2.*PI))*24.;int i=int(x);return mix(uRing[i%24],uRing[(i+1)%24],fract(x));}
float high(float r, float g){vec2 q=r*vec2(cos(g),sin(g)); float c=pow(max(1.-r,0.),1.75), rib=n2(vec2(g*9.55,r*3.+uSeed))*.6+n2(vec2(g*22.28,r*6.+uSeed+9.))*.4; float h=c*(1.+(rib-.5)*.42*smoothstep(.05,.3,r)*(1.-r*.4))+(f2(q*13.+uSeed)-.5)*.055*smoothstep(.06,.2,r)*(1.-r); h-=.115*smoothstep(.070,.030,r); return h*uTall+mix(uBase,edge(g),smoothstep(.25,1.,r))-.0003*smoothstep(.9,1.,r);}
vec3 at(float r, float g){float w=r*uRad;return(cos(w)*uP+sin(w)*(cos(g)*uE+sin(g)*uN))*(1.+high(r,g));}
void main(){float r=mix(a.y*a.y,a.y,.45)+.0015,g=a.x*2.*PI;vec3 p=at(r,g);vN=normalize(cross(at(r+.010,g)-p,at(r,g+.035)-p));vQ=vec2(r,g);vW=p;gl_Position=see((p-uEye)*.996+uEye);}`
const HEAT = `vec3 heat(float t){return vec3(smoothstep(.02,.50,t)*1.5,pow(smoothstep(.20,1.05,t),1.7)*1.05,pow(smoothstep(.66,1.25,t),2.)*.85);}
`
const CONE_FS = (L) => L + CAM + HEAT + `in vec2 vQ; in vec3 vN, vW; out vec4 o; uniform vec3 uL, uSun, uBack; uniform float uOn, uDist, uZoom;
// The crust moves faster in the middle of a stream. Two layers take turns, each starts anew every six seconds: one layer alone would be drawn out into ever finer threads
float flow(vec2 p, float v, float w){float t=uT/6.,a=fract(t),b=fract(t+.5);return mix(fb(p-vec2(0.,v*6.*b)+floor(t+.5)*3.7+11.,w),fb(p-vec2(0.,v*6.*a)+floor(t)*3.7,w),1.-abs(2.*a-1.));}
float cracks(vec2 p){vec2 i=floor(p),f=p-i;float a=9.,b=9.;for(int y=-1;y<2;y++)for(int x=-1;x<2;x++){vec2 c=vec2(x,y),q=c+vec2(h2(i+c+uSeed),h2(i+c+uSeed+17.))-f;float d=dot(q,q);if(d<a){b=a;a=d;}else if(d<b)b=d;}return sqrt(b)-sqrt(a);}
void main(){
  float r=vQ.x,g=vQ.y; vec2 q=r*vec2(cos(g),sin(g)); vec3 n=normalize(vN),V=normalize(uEye-vW); float px=length(fwidth(q));
  vec3 b=vec3(fb(q*46.+uSeed,px*46.),fb(q*46.+uSeed+vec2(.6,0.),px*46.),fb(q*46.+uSeed+vec2(0.,.6),px*46.)); n=normalize(n+(uE*(b.x-b.y)+uN*(b.x-b.z))*.9*smoothstep(.022,.004,px));
  float sl=dot(uP,uSun),day=smoothstep(-.10,.18,sl),night=1.-day, key=pow(max(dot(n,uL),0.),1.3)*mix(.20,.72,day)+max(dot(n,uSun),0.)*.45*day; float ash=f2(q*9.+uSeed*3.);
  vec3 col=mix(vec3(.0085,.0080,.0085),vec3(.024,.022,.022),ash)*(.25+3.6*key)+vec3(.62,.74,.92)*pow(1.-max(dot(n,V),0.),4.)*.018*(.2+day);
  // rivers of lava: they leave the crater, wind down the slope, crust over and end in a lobe
  float glow=0.,mask=0.,T=0.; float rough=(fb(q*30.+uSeed,px*30.)-.5)*.022;
  for(int i=0;i<6;i++){
    float k=float(i),s=k*7.31+uSeed*3.1,way=k*1.0472+.55*sin(s*3.7)+(.42*sin(r*4.6+s)+.17*sin(r*12.+s*2.1)+.06*sin(r*29.+s*1.3))*(1.-.35*r),d=mod(g-way+PI,2.*PI)-PI; if(cos(d)<0.&&r>.05)continue; d=d*r+rough;
    float len=.50+.48*h2(vec2(k,uSeed)),w=mix(.0085,.030,smoothstep(.06,.85,r))*(1.+1.3*smoothstep(len-.26,len-.06,r)),u=d/w,e=max(px*1.2,w*.22);
    float m=smoothstep(w+e*.5,w-e*.5,abs(d))*smoothstep(len,len-.035,r+rough); float down=r/len, crust=flow(vec2(d*46.+k*9.,r*17.),.30*(1.-.55*min(u*u,1.)),px*46.),t=1.18-down*.62-smoothstep(.40,.66,crust)*(.20+.62*down)-.22*u*u;
    if(m*max(t,.12)>mask*T){mask=m;T=max(t,.12);} glow+=exp(-d*d/(.0035+.004*r))*smoothstep(len+.06,len-.12,r)*(1.15-down*.55);
  }
  // the field at the foot: black crust, fire in a few long cracks that open and close
  float field=smoothstep(.50,.66,f2(q*4.2+uSeed*5.)+.14*smoothstep(.3,.7,r)-.08)*smoothstep(.30,.50,r)*smoothstep(.95,.72,r); if(field>.01){vec2 z=q*11.+(vec2(fb(q*9.+3.,px*9.),fb(q*9.+40.,px*9.))-.5)*2.4;float c=cracks(z),wd=max(.06,px*11.*1.1),open=smoothstep(.42,.66,f2(q*7.+vec2(uT*.02,uSeed))+.10*sin(uT*.5+q.x*20.));col*=mix(1.,.6,field);float f=smoothstep(wd+.03,wd*.25,c)*field*open*smoothstep(.045,.016,px);col+=heat(.44)*f*.7+vec3(1.,.2,.03)*exp(-c*9.)*field*open*.035;glow+=field*open*.05;}
  float pit=smoothstep(.052,.036,r); if(pit>0.){mask=max(mask,pit);T=max(T*(1.-pit),.72+.50*fb(q*42.+vec2(uT*.16,uT*.11),px*42.));glow+=pit;}
  glow+=exp(-r*r/.012)*1.3; col+=vec3(1.,.24,.035)*glow*(.016+.075*night); col=mix(col,heat(T)*(.85+.35*night),mask);
  float fog=1.-exp(-max(length(uEye-vW)/uDist-1.25,0.)*.55*smoothstep(3.,9.,uZoom)); col=mix(col,pow(uBack,vec3(2.2))+vec3(.0030,.0045,.0068)*smoothstep(-.45,.75,sl),fog*.75);
  float al=(1.-smoothstep(.78,.98,r+(f2(q*11.+uSeed)-.5)*.22))*uOn; o=vec4(pow(vec3(1.)-exp(-col*2.3),vec3(1./2.2))*al,al);
}`
// Drops of the fountain: thrown up, falling back, cooling on the way
const FIRE_VS = (L) => L + CAM + `layout(location=0) in float a; uniform float uPx, uDot; out float vT, vA;
void main(){float s=a*1.618,T=1.5+1.5*h2(vec2(a,1.)),n=uT/T+h2(vec2(a,2.)),i=floor(n),t=n-i,r1=h2(vec2(a,i)),r2=h2(vec2(i,a+5.)),r3=h2(vec2(a+9.,i)); float at=uT-t*T,gust=.62+.38*sin(at*.8+uSeed)*sin(at*1.9+uSeed*2.);
  float g=r1*2.*PI,out_=.17*sqrt(r2)*t,up=(5.0*t-5.0*t*t)*(.30+.70*r3)*gust; vec3 p=uP*(1.+uBase+uTall*(.90+.62*up))+(cos(g)*uE+sin(g)*uN)*uRad*(out_+.012*r2); gl_Position=see(p); gl_PointSize=clamp(uDot*(.6+.9*r2)*(1.-.45*t),1.,14.); vT=1.25-t*.85*(.6+.6*r1); vA=smoothstep(0.,.05,t)*(1.-smoothstep(.82,1.,t));}`
const FIRE_FS = (L) => L + HEAT + `in float vT, vA; out vec4 o; uniform float uOn; void main(){float d=length(gl_PointCoord*2.-1.);vec3 c=heat(vT)*exp(-d*d*3.)*vA*uOn;o=vec4((1.-exp(-c*1.8))*.42,0.);}`
// Smoke: puffs that rise, swell and drift with the wind; the oldest are drawn first
const PUFF_VS = (L) => L + CAM + `layout(location=0) in vec2 a; uniform float uMany; uniform vec2 uWind; out vec2 vQ; flat out float vAge, vId;
void main(){float x=uT/26.*uMany,k=float(gl_InstanceID),age=(uMany-1.-k+fract(x))/uMany,id=floor(x)-(uMany-1.-k); id=mod(id,4096.); float r1=h2(vec2(id,uSeed)),r2=h2(vec2(uSeed,id+3.)),r3=h2(vec2(id+7.,uSeed));
  float rise=1.-exp(-age*2.7),drift=pow(age,1.55); vec3 w=uE*uWind.x+uN*uWind.y,z=cross(uP,w),p=uP*(1.+uBase+uTall*(.93+2.5*rise+.10*(r3-.5)*age))+(w*(drift*2.5+(r1-.5)*.10*(.2+age))+z*((r2-.5)*.62*age+.10*sin(age*9.+uSeed+uT*.1)*age))*uRad;
  float size=uRad*(.050+.52*pow(age,.8))*(.8+.45*r3); vQ=a;vAge=age;vId=id;gl_Position=see(p+(uR*a.x+uV*a.y)*size);}`
const PUFF_FS = (L) => L + CAM + `in vec2 vQ; flat in float vAge, vId; out vec4 o; uniform vec3 uL, uSun; uniform float uOn;
void main(){float l=length(vQ);if(l>1.)discard; float an=vId*2.4+uT*.05*(h2(vec2(vId,3.))-.5),c=cos(an),s=sin(an); vec2 q=vec2(vQ.x*c-vQ.y*s,vQ.x*s+vQ.y*c); float k=1.3+.4*h2(vec2(vId,5.)),w=length(fwidth(vQ))*k; vec2 u=q*k+vec2(h2(vec2(vId,1.)),h2(vec2(vId,2.)))*40.; u+=(vec2(n2(u*1.3+uT*.05),n2(u*1.3+17.-uT*.04))-.5)*.9*fine(w*1.3);
  float b=mix(.42,abs(n2(u*2.4+5.)*2.-1.),fine(w*2.4))*.65+mix(.42,abs(n2(u*4.7+9.)*2.-1.),fine(w*4.7))*.35,n=clamp(fb(u*1.25,w*1.25)*.72+b*.42,0.,1.);
  float body=1.-smoothstep(.15,1.,l+.45*(.5-n)), a=body*smoothstep(0.,.03,vAge)*(1.-smoothstep(.55,1.,vAge))*(.62+.50*n); vec2 li=normalize(vec2(dot(uL,uR),dot(uL,uV))); float key=clamp(.42+.42*dot(vQ,li)+.5*(n-.4),0.,1.), day=smoothstep(-.10,.18,dot(uP,uSun));
  vec3 col=mix(vec3(.012,.012,.014),vec3(.150,.148,.155),key)*mix(.55,1.,day); col+=vec3(1.,.27,.05)*exp(-vAge*13.)*(.60-.40*vQ.y)*mix(.55,.35,day); a*=uOn*.9; o=vec4(pow(vec3(1.)-exp(-col*2.3),vec3(1./2.2))*a,a);}`
// From afar only an ember is seen, close up the glow in the air above the crater
const EMBER_VS = (L) => L + CAM + `layout(location=0) in vec2 a; uniform float uSize; out vec2 vQ; void main(){vQ=a;gl_Position=see(uP*(1.+uBase+uTall*1.02)+(uR*a.x+uV*a.y)*uSize);gl_Position.z=-gl_Position.w*.0+see(uP*(1.+uBase+uTall*1.6)).z;}`
const EMBER_FS = (L) => L + `in vec2 vQ; out vec4 o; uniform float uOn, uT, uSeed, uFar; void main(){float d=dot(vQ,vQ),p=.82+.18*sin(uT*2.1+uSeed*5.)*sin(uT*3.7+uSeed);vec3 c=vec3(1.,.27,.05)*exp(-d*5.)*mix(.22,.55,uFar)+vec3(1.,.62,.25)*exp(-d*46.)*mix(.20,1.,uFar);o=vec4(c*uOn*p*(1.-smoothstep(.7,1.,d)),0.);}`
export class Volcanoes {
  constructor(globe, lib) {
    this.o = globe
    const g = (this.g = globe.g)
    this.t = 100 + Math.random() * 100
    this.pc = globe.prog(CONE_VS(lib), CONE_FS(lib))
    this.pf = globe.prog(FIRE_VS(lib), FIRE_FS(lib))
    this.ps = globe.prog(PUFF_VS(lib), PUFF_FS(lib))
    this.pe = globe.prog(EMBER_VS(lib), EMBER_FS(lib))
    const p = [], ix = [], nx = 240, ny = 110
    for (let j = 0; j <= ny; j++)
      for (let i = 0; i <= nx; i++)
        p.push(i / nx, j / ny, 0)
    for (let j = 0; j < ny; j++)
      for (let i = 0; i < nx; i++) {
        const q = j * (nx + 1) + i
        ix.push(q, q + nx + 1, q + 1, q + 1, q + nx + 1, q + nx + 2)
      }
    this.cone = globe.vao(new Float32Array(p), 3)
    g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, g.createBuffer())
    g.bufferData(g.ELEMENT_ARRAY_BUFFER, new Uint16Array(ix), g.STATIC_DRAW)
    this.n = ix.length
    this.drops = globe.vao(Float32Array.from({ length: 420 }, (_, i) => i), 1)
    this.quad = globe.vao(new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), 2)
    this.all = HOT.map(([lon, lat, km, wind], i) => {
      const a = lon * RAD, b = lat * RAD, c = Math.cos(b), s = Math.sin(b)
      return {
        lon, lat, km, seed: 1.7 + i * 2.9, wind: [Math.cos(wind * RAD), Math.sin(wind * RAD)], P: [c * Math.cos(a), c * Math.sin(a), s], E: [-Math.sin(a), Math.cos(a), 0], N: [-s * Math.cos(a), -s * Math.sin(a), c]
      }
    })
  }
  raw(lon, lat) {
    const h = this.o.high
    const x = ((((lon + 180) % 360) + 360) % 360) * 10 - 0.5
    const y = clamp((90 - lat) * 10 - 0.5, 0, 1798.999)
    const i = Math.floor(x)
    const j = Math.floor(y)
    const at = (a, b) => {
      const v = h[b * 3600 + ((a + 3600) % 3600)] / 255
      return (v * v * 9000) / 6371000
    }
    const u = x - i
    const w = y - j
    return (at(i, j) * (1 - u) + at(i + 1, j) * u) * (1 - w) + (at(i, j + 1) * (1 - u) + at(i + 1, j + 1) * u) * w
  }
  /** The ground round each cone, once: 24 heights on its rim and their middle. */
  survey() {
    this.hot = new Float32Array(16)
    this.rim = new Float32Array(96)
    this.mid = new Float32Array(4)
    for (const [i, v] of this.all.entries()) {
      v.rad = v.km / 6371
      v.tall = v.rad * 0.4
      const deg = v.rad / RAD
      const s = Array.from({ length: 24 }, (_, k) => {
        const g = (k / 24) * 2 * Math.PI
        return this.raw(v.lon + (deg * Math.cos(g)) / Math.cos(v.lat * RAD), v.lat + deg * Math.sin(g))
      })
      for (let k = 0; k < 24; k++)
        this.rim[i * 24 + k] = (s[(k + 23) % 24] + 2 * s[k] + s[(k + 1) % 24]) / 4
      this.mid[i] = s.reduce((a, b) => a + b) / 24
      this.hot.set([...v.P, v.rad], i * 4)
    }
  }
  calm(u) {
    const g = this.g, o = this.o, k = o.up
    if (!this.hot && o.high)
      this.survey()
    g.uniform1f(u.uFire, this.hot ? o.now.fire : 0)
    if (!this.hot) {
      g.uniform4fv(u['uHot[0]'], new Float32Array(16).fill(9))
      return
    }
    g.uniform4fv(u['uHot[0]'], this.hot)
    g.uniform1fv(u['uEdge[0]'], this.rim.map((x) => x * k))
    g.uniform1fv(u['uFlat[0]'], this.mid.map((x) => x * k))
  }
  /** Called first in a picture: where each stands, how large, how much of it is seen. */
  live(c, dt) {
    const o = this.o, z = Math.log(o.zoom), far = 1 - step(Math.log(3), Math.log(16), z), l = Math.hypot(...c.eye)
    this.t += dt
    this.seen = []
    if (o.now.fire < 0.01 || !o.high)
      return
    if (!this.hot)
      this.survey()
    for (const [i, v] of this.all.entries()) {
      const face = (dot(v.P, c.eye) - 1) / (l - 1)
      if (face < 0.01)
        continue
      const q = [v.P[0] - c.eye[0], v.P[1] - c.eye[1], v.P[2] - c.eye[2]], w = dot(q, c.Z)
      if (w < 1e-3)
        continue
      const r = 0.05
      if (Math.abs(dot(q, c.E)) > (w * o.w) / 2 / c.F + r || Math.abs(dot(q, c.V)) > (w * o.h) / 2 / c.F + r)
        continue
      v.ring = this.rim.slice(i * 24, i * 24 + 24).map((x) => x * o.up)
      v.base = this.mid[i] * o.up
      v.on = o.now.fire * step(0.01, 0.12, face)
      v.air = o.now.fire * step(0.10, 0.34, face) * step(Math.log(3), Math.log(8), z)
      v.px = (v.rad * c.F * o.dpr) / w
      v.w = w
      v.far = far
      this.seen.push(v)
    }
  }
  set(u, v, look) {
    const g = this.g
    look(u)
    g.uniform3fv(u.uP, v.P)
    g.uniform3fv(u.uE, v.E)
    g.uniform3fv(u.uN, v.N)
    g.uniform1f(u.uT, this.t)
    g.uniform1f(u.uSeed, v.seed)
    g.uniform1f(u.uRad, v.rad)
    g.uniform1f(u.uTall, v.tall)
    g.uniform1f(u.uBase, v.base)
  }
  ground(look, L, sun, c) {
    const g = this.g, o = this.o, on = this.seen.filter((v) => v.px > 5)
    if (!on.length || !o.ok(this.pc))
      return
    g.useProgram(this.pc)
    const u = this.pc.u
    g.bindVertexArray(this.cone)
    g.enable(g.DEPTH_TEST)
    g.depthMask(true)
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
    for (const v of on) {
      this.set(u, v, look)
      g.uniform3fv(u.uL, L)
      g.uniform3fv(u.uSun, sun)
      g.uniform1f(u.uOn, v.on * step(5, 12, v.px))
      g.uniform1f(u.uDist, c.D)
      g.uniform1f(u.uZoom, o.zoom)
      g.uniform1fv(u['uRing[0]'], v.ring)
      g.drawElements(g.TRIANGLES, this.n, g.UNSIGNED_SHORT, 0)
    }
    g.disable(g.BLEND)
  }
  air(look, L, sun, c) {
    const g = this.g, o = this.o
    if (!this.seen?.length || !o.ok(this.ps) || !o.ok(this.pe) || !o.ok(this.pf))
      return
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    for (const v of this.seen) {
      if (v.air > 0.01) {
        g.blendFunc(g.ONE, g.ONE_MINUS_SRC_ALPHA)
        g.useProgram(this.ps)
        const u = this.ps.u
        this.set(u, v, look)
        g.uniform3fv(u.uL, L)
        g.uniform3fv(u.uSun, sun)
        g.uniform1f(u.uOn, v.air)
        g.uniform1f(u.uMany, 64)
        g.uniform2f(u.uWind, ...v.wind)
        g.bindVertexArray(this.quad)
        g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, 64)
      }
      g.blendFunc(g.ONE, g.ONE)
      {
        g.useProgram(this.pe)
        const u = this.pe.u
        this.set(u, v, look)
        g.uniform1f(u.uSize, Math.max(v.rad * 1.25, (5.5 * o.dpr * v.w) / (c.F * o.dpr)))
        g.uniform1f(u.uOn, v.on)
        g.uniform1f(u.uFar, v.far)
        g.bindVertexArray(this.quad)
        g.drawArrays(g.TRIANGLE_STRIP, 0, 4)
      }
      if (v.px > 14) {
        g.useProgram(this.pf)
        const u = this.pf.u
        this.set(u, v, look)
        g.uniform1f(u.uOn, v.on * step(14, 40, v.px))
        g.uniform1f(u.uDot, clamp(v.px * 0.028, 1.6 * o.dpr, 7 * o.dpr))
        g.bindVertexArray(this.drops)
        g.drawArrays(g.POINTS, 0, 420)
      }
    }
    g.depthMask(true)
    g.disable(g.BLEND)
  }
}
