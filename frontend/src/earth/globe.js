// A dark Earth on WebGL2: pieces of a sphere raised by real heights, lit by one lamp with real shadows of the mountains, cities as lights.
// Day and night follow the real Sun. Clouds and storms are in weather.js, the northern lights in aurora.js, roads in roads.js, volcanoes in volcano.js, the Moon and the station in space.js, depth, plankton and ice in sea.js, sprites and meteors in rare.js.
// The camera hangs over a place and leans as it comes nearer, so mountains are seen from the side.
import { Weather, SKY } from './weather.js'
import { Aurora } from './aurora.js'
import { Roads } from './roads.js'
import { Volcanoes, CALM } from './volcano.js'
import { Space, MOON } from './space.js'
import { Sea, SEA } from './sea.js'
import { Rare } from './rare.js'
import { Heat, HEAT } from './heat.js'
const STEPS = [[0, 1], [1, 1], [1, 0.84], [1, 0.71], [1, 0.6], [1, 0.5]] // light or full, and how sharp
const T = 1354, CORE = 1350, PAD = 2, TOP = 3, DEEP = 7, GRID = 128, RAD = Math.PI / 180, MAXT = 16, FAR = 1, NEAR = 90, LENS = 2
const LIB = `#version 300 es
precision highp float; precision highp sampler2D;
const float PI=3.141592653589793;
vec3 dir(vec2 l){return vec3(cos(l.y)*cos(l.x),cos(l.y)*sin(l.x),sin(l.y));}
uniform vec4 uHue; vec3 hue(vec3 c, float k){return mix(vec3(dot(c,vec3(.2126,.7152,.0722))),c,k);}   // how much colour: x air, y sea and ice, z plankton, w the rest; 0 plain graphite, 1 full, the light stays the same
`
const VS = LIB + CALM + `
layout(location=0) in vec3 a;
uniform vec4 uBox, uA, uB; uniform float uMix, uUp, uGrid; uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; uniform sampler2D hA, hB;
out vec2 vS; out vec3 vP, vW;
float up(sampler2D t, vec4 b){float v=textureLod(t,b.xy+a.xy*b.zw,max(0.,log2(1354.*b.z/uGrid))).r;return v*v;}
void main(){
  vec2 l=uBox.xy+a.xy*uBox.zw; vec3 d=dir(l); vS=a.xy; vP=d;
  float h=calm(d,mix(up(hB,uB),up(hA,uA),uMix)*9000./6371000.*uUp);
  vec3 p=d*(1.+h-a.z*uBox.z*.02); vW=p; p-=uEye; float w=dot(p,uD);   // a.z: a skirt that hides the cracks between coarse and fine pieces
  gl_Position=vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);
}`
const FS = LIB + `
in vec2 vS; in vec3 vP, vW; out vec4 o;
uniform vec4 uA, uB; uniform float uMix, uEx, uExM, uCity, uZoom, uDist, uAO, uGlow, uShade, uFm; uniform vec3 uEye, uL, uSun, uBack; uniform vec4 uF, uG; uniform float uGm;
uniform sampler2D rA, rB, hA, hB, fA, fB, mA, mB, lA, lB;
${SKY}${SEA}
vec2 slope(vec2 v){v=(v*255.-127.5)/127.5;v=clamp(v,-.98,.98);return .12*v/(1.-abs(v));}
vec3 rise(vec3 v){v=min(v,.985);return .10*v/(1.-v);}
// When a point of the data is wider than a point of the screen: a smooth curve through the data instead of squares
vec4 soft(sampler2D t, vec2 u, vec2 n){
  vec2 p=u*n-.5,f=fract(p);p-=f;vec2 f2=f*f,f3=f2*f,w0=(1.-3.*f+3.*f2-f3)/6.,w1=(4.-6.*f2+3.*f3)/6.,w3=f3/6.,w2=1.-w0-w1-w3,g0=w0+w1,g1=w2+w3;
  vec2 a=(p-.5+w1/g0)/n,b=(p+1.5+w3/g1)/n;
  return (textureLod(t,a,0.)*g0.x+textureLod(t,vec2(b.x,a.y),0.)*g1.x)*g0.y+(textureLod(t,vec2(a.x,b.y),0.)*g0.x+textureLod(t,b,0.)*g1.x)*g1.y;
}
vec4 take(sampler2D t, vec2 u, float n, float k){vec4 c=texture(t,u);return k>0.?mix(c,soft(t,u,vec2(n)),k):c;}
float h1(vec3 p){p=fract(p*.1031);p+=dot(p,p.zyx+31.32);return fract((p.x+p.y)*p.z);}
float h2(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
vec3 rough(vec3 x){   // the slope of a random surface
  vec3 i=floor(x),w=fract(x),u=w*w*w*(w*(w*6.-15.)+10.),du=30.*w*w*(w*(w-2.)+1.);
  float a=h1(i),b=h1(i+vec3(1,0,0)),c=h1(i+vec3(0,1,0)),d=h1(i+vec3(1,1,0)),e=h1(i+vec3(0,0,1)),f=h1(i+vec3(1,0,1)),g=h1(i+vec3(0,1,1)),h=h1(i+vec3(1));
  float k1=b-a,k2=c-a,k3=e-a,k4=a-b-c+d,k5=a-c-e+g,k6=a-b-e+f,k7=-a+b+c-d+e-f-g+h;
  return du*vec3(k1+k4*u.y+k6*u.z+k7*u.y*u.z,k2+k5*u.z+k4*u.x+k7*u.z*u.x,k3+k6*u.x+k5*u.y+k7*u.x*u.y);
}
vec3 gully(vec3 x, vec3 d){vec3 i=floor(x),f=x-i,g=vec3(0);float t=0.;for(int k=0;k<8;k++){vec3 c=vec3(k&1,(k>>1)&1,k>>2),q=f-c;float w=exp(-dot(q,q)*2.6),h=h1(i+c);g+=w*sin(6.2832*(dot(q,d)*(.8+.5*h)+h*7.))*d;t+=w;}return g/t;}
// One lamp: how much of it a slope gets, and whether a mountain stands in the way
float lamp(vec3 L, vec3 n, vec3 n0, vec3 E, vec3 N, vec3 hz){
  float se=dot(n0,L); vec2 t=vec2(-dot(E,L),dot(N,L)); float tl=max(length(t),1e-3), a=atan(t.y,t.x)/(PI*.5), u=clamp(a,0.,1.), off=min(abs(a-u),1.);
  float z=u<.5?mix(hz.x,hz.y,u*2.):mix(hz.y,hz.z,u*2.-1.);
  float sh=1.-smoothstep(-.10,.16,z-se/tl)*(1.-smoothstep(.15,.6,off));
  return max(dot(n,L),0.)*mix(sh,1.,.10)*smoothstep(-.10,.10,se);
}
${HEAT}
// Streets: districts some 8 km wide, each with its own straight streets turned its own way, avenues between them. pk: kilometres in a point of the screen
float town(vec2 l, float pk){
  const float W=8.; float k=6371./W,y=l.y*k,i=floor(y),a=9.,b=9.;vec2 q=vec2(0.),id=vec2(0.);
  for(int j=-1;j<2;j++){float r=i+float(j),x=l.x*cos(r/k)*k,c=floor(x);for(int m=-1;m<2;m++){vec2 n=vec2(c+float(m),r),d=vec2(x,y)-n-.12-.76*vec2(h2(n+13.),h2(n+29.));float e=dot(d,d);if(e<a){b=a;a=e;q=d;id=n;}else if(e<b)b=e;}}
  float t=h2(id+5.)*1.57,s=mix(.95,1.5,h2(id+41.)),w=max(.055,pk*.7),v=max(.10,pk*.8),e=(sqrt(b)-sqrt(a))*.5*W; q=mat2(cos(t),sin(t),-sin(t),cos(t))*q*W; q+=.16*sin(q.yx*.9+id);
  vec2 n=floor(q/s+.5),d=abs(q-n*s),z=smoothstep(vec2(w+pk*.6),vec2(w-pk*.6),d)*vec2(.35+.65*h2(vec2(n.x,id.x+id.y*7.)),.35+.65*h2(vec2(n.y+91.,id.y+id.x*5.)));
  return max(max(z.x,z.y)*min(1.,.055/w*1.5)*smoothstep(.42,.20,pk),smoothstep(v+pk*.6,v-pk*.6,e)*min(1.,.10/v*1.4));
}
void main(){
  vec2 ua=uA.xy+vS*uA.zw, ub=uB.xy+vS*uB.zw; float mag=1./max(max(length(dFdx(ua)),length(dFdy(ua)))*1354.,1e-6), k=smoothstep(1.1,1.9,mag);
  vec4 r=take(rA,ua,1354.,k), f=take(fA,ua,677.,k), h=take(hA,ua,1354.,k);
  if(uMix<1.){float q=smoothstep(1.1,1.9,mag*uA.z/uB.z);r=mix(take(rB,ub,1354.,q),r,uMix);f=mix(take(fB,ub,677.,q),f,uMix);h=mix(take(hB,ub,1354.,q),h,uMix);}
  vec3 n0=normalize(vP), E=normalize(vec3(-n0.y,n0.x,1e-6)), N=cross(n0,E);
  vec2 ll=vec2(atan(n0.y,n0.x),asin(clamp(n0.z,-1.,1.))), um=vec2(ll.x/(2.*PI)+.5,.5-ll.y/PI);
  float px=length(fwidth(n0));   // radians in a point of the screen; taken here, since inside a branch it is not defined
  float lm=max(0.,log2(px*3600./(2.*PI))); vec4 ma=textureLod(mA,um,lm), mb=textureLod(mB,um,lm);
  float water=h.g, hh=h.r*h.r, tone=f.a, land=1.-water, berg=0.; plume=vec3(0.); shelf=abyss=near=0.; if(water>.01&&uSe.z>.001)berg=ocean(n0,um,px,px*6371.)*water;
  float lq=r.a; vec2 uf=uF.xy+vS*uF.zw, ug=uG.xy+vS*uG.zw; float mf=1./max(max(length(dFdx(uf)),length(dFdy(uf)))*1354.,1e-6), mg=1./max(max(length(dFdx(ug)),length(dFdy(ug)))*1354.,1e-6);
  if(uGm>0.)lq=take(lB,ug,1354.,smoothstep(1.1,1.9,mg)).r; if(uFm>0.){lq=mix(lq,take(lA,uf,1354.,smoothstep(1.1,1.9,mf)).r,uFm);}
  float li=lq*lq*4., pk=px*6371.;   // light of the cities, and how many kilometres a point of the screen is wide
  float w1=smoothstep(.55,.24,pk), st=li>.02&&w1>.01?town(ll,pk)*w1:0.;
  vec2 s0=slope(r.rg), s=s0*uEx; s+=slope(ma.rg)*.5*uExM; float flat_=water*(1.-.15*min(berg,1.)); s*=1.-flat_;   // water is level: the floor of the sea catches no light and casts no shadow
  if(mag>1.4){   // finer than the data: made up, only where the ground is rough already
    float am=smoothstep(1.4,3.5,mag)*min(length(s),2.2)*land; vec3 up=s0.x*E+s0.y*N, d=normalize(cross(n0,up)+1e-7), g=rough(n0*3100.)*.22;
    g+=gully(n0*1500.,d)*.62+gully(n0*3300.+4.,d)*.50*smoothstep(1.8,4.,mag)+gully(n0*7100.+8.,d)*.40*smoothstep(3.5,8.,mag)+rough(n0*15000.+5.)*.16*smoothstep(4.,9.,mag);
    s+=vec2(dot(g,E),dot(g,N))*am*.62;
  }
  s/=1.+.17*length(s); vec3 n=normalize(n0-s.x*E-s.y*N), V=normalize(uEye-vW);
  vec3 hz=max(rise(f.rgb)*uEx*.85,rise(mb.rgb)*uExM*.9)*(1.-flat_);
  float sky=mix(1.,pow(r.b,1.5)*pow(ma.b,mix(1.5,.6,smoothstep(1.,6.,uZoom))),uAO*(1.-flat_));
  float sl=dot(n0,uSun), day=smoothstep(-.10,.18,sl);
  // The studio lamp keeps the mountains deep on both sides; the Sun decides how much of it there is, and draws the long shadows of dawn
  float key=pow(lamp(uL,n,n0,E,N,hz),1.55)*1.3*mix(.20,.72,day)+(sl>-.12?pow(lamp(uSun,n,n0,E,N,hz),1.4)*.42*day*(1.-.8*water):0.); key*=1.-.30*water*day;
  if(uShade>.01){vec3 q=normalize(n0+(uL-n0*dot(uL,n0))*.017);key*=1.-.32*smoothstep(.12,1.,cloud(q,vec2(atan(q.y,q.x),asin(clamp(q.z,-1.,1.))),max(0.,log2(px*4096./(2.*PI)))))*uShade;}
  // Graphite: plains nearly black, everything that rises like brushed metal; the sea darker still
  float ice=smoothstep(.60,.88,tone), high=smoothstep(.16,.74,h.r), rock=smoothstep(.10,1.1,length(s));
  float alb=.0088+.0080*smoothstep(.10,.62,tone)+high*high*(.045+.150*rock)+.066*rock+.055*ice; alb=mix(alb,.0026+.0040*rock,water); alb=mix(alb,.058,berg);
  float fill=.5+.5*dot(n,normalize(uL*-.55+n0*.9)), form=smoothstep(-.35,.9,dot(n0,uL));
  float hw=mix(uHue.w,uHue.y,water); vec3 cool=hue(vec3(.74,.88,1.14),hw), warm=mix(hue(vec3(1.04,1.,.955),hw),cool,water*.8);
  vec3 col=alb*(warm*key*3.3+cool*(.30*fill+.14*form)*sky*mix(.46,1.,day)); col*=mix(1.,sky,.55)*mix(vec3(1.),hue(vec3(.80,.94,1.16),uHue.y),water);
  if(water>.01){float open=water*(1.-min(berg,1.)), li2=mix(.34,1.,day)*mix(.75,1.15,form); col*=1.-.42*abyss*open; col+=(hue(vec3(.0024,.0046,.0070),uHue.y)*shelf+hue(plume,uHue.z)*mix(.011,.027,uHue.z))*open*li2;}
  // A soft shine: the edges of ridges, and a wide one on the water
  vec3 Hv=normalize(uL+V); float nh=max(dot(n,Hv),0.), n0h=max(dot(n0,Hv),0.);
  col+=mix(warm,cool,.35)*(pow(nh,26.)*.060*(.12+high+rock*.6+ice)*land*sky+(pow(n0h,8.)*.0030+pow(n0h,70.)*.010)*water*(1.-min(berg,1.)))*mix(min(key,1.3)*1.1,1.,.10)*mix(.35,1.,day);
  // Coast: a thin bright edge, the land stands above the sea
  float co=1.-abs(water*2.-1.); col+=hue(vec3(.62,.74,.90),uHue.w)*co*co*.026*(.30+form)*(1.-smoothstep(5.,14.,uZoom)*.6);
  // Day against night: the lit side brighter towards the Sun, the dark one nearly black; a soft glint of the Sun on the water, a thin warm line where it sets
  float noon=max(sl,0.), dusk=exp(-pow((sl-.012)/.042,2.)), wet=water*(1.-min(berg,1.))*(1.-near), gn=max(dot(n0,normalize(uSun+V)),0.);
  col*=mix(mix(.30,.62,water),mix(mix(1.42,1.75,noon),1.04,max(max(wet*.55,near*water),max(.92*smoothstep(.10,.60,high),ice)*land)),smoothstep(-.07,.13,sl));
  col+=hue(vec3(.30,.50,.90),uHue.y)*wet*.0075*smoothstep(-.02,.45,sl)+hue(vec3(.72,.86,1.),uHue.y)*(pow(gn,26.)*.016+pow(gn,150.)*.030)*wet*smoothstep(-.02,.20,sl);
  col+=vec3(1.,.58,.32)*dusk*(.0010*land+.15*min(dot(col,vec3(.33)),.06));
  // Cities by day: built-up ground, darker than the land, with a net of streets
  if(uZoom>4.&&land>.5&&day>.01){float ur=smoothstep(.10,.85,li)*smoothstep(4.,12.,uZoom)*day*uCity; col*=1.-ur*.24; col+=vec3(.70,.78,.90)*st*ur*.022;}
  // Cities: only where it is night now
  if(uCity>.001&&sl<.03){
    float gl=mb.a*mb.a, far=1.-smoothstep(2.,10.,uZoom), near=smoothstep(12.,50.,uZoom), dim=uCity*(1.-smoothstep(-.17,.03,sl))*1.25;
    li*=mix(1.,1.9,far); float full=mix(1.-exp(-li*1.25),.46*pow(li/(li+1.7),1.55),near); vec3 hot=mix(mix(vec3(1.,.48,.16),vec3(1.,.40,.095),near),mix(vec3(1.,.74,.42),vec3(1.,.60,.25),near),smoothstep(.15,mix(1.6,3.2,near),li));
    full*=1.+w1*(st*2.1-.42);   // close up more of the light is in the streets
    col+=(hot*full*.95+vec3(1.,.50,.19)*gl*mix(.022,.060,far)*mix(1.,.20,near))*dim;
  }
  if(uHeat.x>.001){vec2 two=soft(uHeatT,um,vec2(1024.,512.)).rg; float q=mix(two.x,two.y,uHeat.z); col=heat(col,q,min(fwidth(q),.2),.55+.75*smoothstep(-.2,1.1,dot(n,uL)),land);}
  // Air: distance and the edge of the globe
  float z=max(dot(n0,V),0.), rim=pow(1.-z,4.8), side=smoothstep(-.45,.75,sl);
  float fog=1.-exp(-max(length(uEye-vW)/uDist-1.25,0.)*.55*smoothstep(3.,9.,uZoom)); vec3 back=pow(uBack,vec3(2.2));
  col=mix(col,back+hue(vec3(.0030,.0045,.0068),uHue.x)*side,fog*.88); col+=(hue(vec3(.34,.58,1.),uHue.x)*rim*(.030+.30*side*side)+hue(vec3(.30,.50,.90),uHue.x)*pow(1.-z,2.1)*(.0045+.026*side)*(1.-.75*smoothstep(3.,9.,uZoom)))*uGlow*(1.-fog*.6);
  col=vec3(1.)-exp(-col*2.3); col=pow(col,vec3(1./2.2));
  o=vec4(col+(h2(gl_FragCoord.xy)-.5)/255.,1.);
}`
const BG_VS = `#version 300 es
in vec2 a;void main(){gl_Position=vec4(a,.999,1.);}`
const BG_FS = LIB + `
uniform vec2 uC; uniform float uF, uThin, uGlow; uniform vec3 uEye, uR, uV, uD, uSun, uBack; out vec4 o;
float h(vec2 p){return fract(sin(dot(p,vec2(127.1,311.7)))*43758.5453);}
${MOON}void main(){   // the air around the globe: bright and wide by day, a thin cool line by night
  vec2 p=(gl_FragCoord.xy-uC)/uF; vec3 d=normalize(uD+p.x*uR+p.y*uV), c=uEye-d*dot(uEye,d); float b=length(c), e=max(b-1.,0.)*uThin, s=smoothstep(.12,.88,dot(c/b,uSun)*.5+.5);
  vec3 g=hue(vec3(.34,.58,1.),uHue.x)*(exp(-e*52.)*mix(.24,.95,s)+exp(-e*13.)*mix(.075,.30,s)+exp(-e*4.2)*mix(.022,.085,s))+hue(vec3(.78,.90,1.),uHue.x)*exp(-e*230.)*mix(.16,.95,s);
  vec3 base=moon(uEye,d,uMs,uBack,1./uF), col=base+(1.-base)*(1.-exp(-g*uGlow)); o=vec4(col+(h(gl_FragCoord.xy)-.5)/255.,1.);
}`
const ease = (t) => t * t * (3 - 2 * t)
const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const wrap = (d) => ((d + 540) % 360) - 180
const step = (a, b, v) => ease(clamp((v - a) / (b - a), 0, 1))
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const add = (a, k, b, m) => [a[0] * k + b[0] * m, a[1] * k + b[1] * m, a[2] * k + b[2] * m]
const len = (a) => Math.hypot(a[0], a[1], a[2])
const ball = (lon, lat) => {
  const a = lon * RAD, b = lat * RAD, c = Math.cos(b)
  return [c * Math.cos(a), c * Math.sin(a), Math.sin(b)]
}
export class Globe {
  /** dir: the full address of the folder with the pictures. onLost: the video card has given up, or the pictures everything starts from did not open; it has to be built anew. */
  constructor(canvas, { dir, pad = canvas, onFrame, onLost, still = false, back = [0.0627, 0.0627, 0.0667] } = {}) {
    const g = (this.g = canvas.getContext('webgl2', { antialias: false, alpha: false, powerPreference: 'high-performance' }))
    if (!g)
      throw new Error('no webgl2')
    const look = {
      relief: 0.4, city: 1, road: 1, fire: 1, weather: 1, aurora: 1, moon: 1, iss: 1, ice: 1, glow: 100 / 70, hueAir: 1, hueSea: 0.7, huePlankton: 0.3, hueRest: 0.35, lean: 1
    }
    Object.assign(this, {
      cv: canvas, pad, dir, onFrame, onLost, still, back, lon: 28, lat: 34, zoom: 1, rise: 0, lift: 0, paces: [], tier: 0, level: 0, rest: 20000, most: 120, due: 0, to: { zoom: 1 }, v: [0, 0], look, now: { ...look }, tiles: new Map(), fines: new Map(), shown: new Map(), over: new Set(), need: [], touched: -1e9, flight: null, spin: true, dirty: true, frames: [], scale: 1, slow: 0
    })
    this.clockX = g.getExtension('EXT_disjoint_timer_query_webgl2')
    try {
      const n = +localStorage.getItem('mrsmith.globe.step')
      if (n > 0 && n < STEPS.length) {
        this.level = n
        ;[this.tier, this.scale] = STEPS[n]
      }
    }
    catch { }
    this.an = g.getExtension('EXT_texture_filter_anisotropic')
    this.maxA = this.an ? Math.min(8, g.getParameter(this.an.MAX_TEXTURE_MAX_ANISOTROPY_EXT)) : 1
    this.par = g.getExtension('KHR_parallel_shader_compile')
    this.p = this.prog(VS, FS)
    this.bg = this.prog(BG_VS, BG_FS)
    this.grids = [GRID, GRID / 2].map((G) => {
      const pts = [], ix = [], n = G + 3
      for (let j = -1; j < n - 1; j++)
        for (let i = -1; i < n - 1; i++)
          pts.push(clamp(i, 0, G) / G, clamp(j, 0, G) / G, +(i < 0 || j < 0 || i > G || j > G))
      for (let j = 0; j < n - 1; j++)
        for (let i = 0; i < n - 1; i++) {
          const q = j * n + i
          ix.push(q, q + n, q + 1, q + 1, q + n, q + n + 1)
        }
      const v = this.vao(new Float32Array(pts), 3)
      g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, g.createBuffer())
      g.bufferData(g.ELEMENT_ARRAY_BUFFER, new Uint16Array(ix), g.STATIC_DRAW)
      g.bindVertexArray(null)
      return { v, n: ix.length, k: G }
    })
    this.quad = this.vao(new Float32Array([-1, -1, 3, -1, -1, 3]), 2)
    this.workers = [0, 1, 2].map(() => {
      const w = new Worker(new URL('./worker.js', import.meta.url), { type: 'module' })
      w.busy = 0
      w.onmessage = (e) => {
        w.busy--
        this.got(e.data)
      }
      return w
    })
    this.workers[0].busy++
    this.workers[0].postMessage({ key: 'whole', dir })
    this.weather = new Weather(this, LIB, dir)
    this.sea = new Sea(this, dir)
    this.rare = new Rare(this, LIB)
    this.heat = new Heat(this)
    this.aurora = new Aurora(this, LIB)
    this.roads = new Roads(this, LIB, dir + 'roads.bin')
    this.fire = new Volcanoes(this, LIB)
    this.space = new Space(this, LIB, dir)
    fetch(dir + 'l.json').then((r) => r.json()).then((j) => {
      this.lit = { 4: new Set(j[4]), 5: new Set(j[5]) }
      this.dirty = true
    }).catch((e) => console.error('lights', e))
    this.input()
    this.size()
    this.sized = new ResizeObserver(() => this.size())
    this.sized.observe(canvas)
    canvas.addEventListener('webglcontextlost', () => { if (!this.gone) onLost?.() })
    this.last = performance.now()
    this.next = requestAnimationFrame((t) => this.frame(t))
  }
  /** Leaves nothing behind: the page is closed, and the pictures take up to a gigabyte of the video card. */
  destroy() {
    this.gone = true
    cancelAnimationFrame(this.next)
    this.sized.disconnect()
    for (const w of this.workers) w.terminate()
    this.g.getExtension('WEBGL_lose_context')?.loseContext()
  }
  /** Starts building a program and does not wait for it: ok() says when it can be used. The page does not stand still meanwhile. */
  prog(vs, fs) {
    const g = this.g, p = g.createProgram()
    p.sh = [[g.VERTEX_SHADER, vs], [g.FRAGMENT_SHADER, fs]].map(([t, s]) => {
      const x = g.createShader(t)
      g.shaderSource(x, s)
      g.compileShader(x)
      g.attachShader(p, x)
      return x
    })
    g.bindAttribLocation(p, 0, 'a')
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
      console.error('shader', ...p.sh.map((x) => g.getShaderInfoLog(x) || ''), g.getProgramInfoLog(p))
      return false
    }
    p.u = {}
    for (let i = 0; i < g.getProgramParameter(p, g.ACTIVE_UNIFORMS); i++) {
      const n = g.getActiveUniform(p, i).name
      p.u[n] = g.getUniformLocation(p, n)
    }
    return true
  }
  vao(data, n) {
    const g = this.g, v = g.createVertexArray()
    g.bindVertexArray(v)
    g.bindBuffer(g.ARRAY_BUFFER, g.createBuffer())
    g.bufferData(g.ARRAY_BUFFER, data, g.STATIC_DRAW)
    g.enableVertexAttribArray(0)
    g.vertexAttribPointer(0, n, g.FLOAT, false, 0, 0)
    return v
  }
  size() {
    const b = this.cv.getBoundingClientRect(), d = Math.min(2, devicePixelRatio || 1) * this.scale
    this.w = b.width
    this.ch = b.height
    this.dpr = d
    this.cv.width = Math.round(b.width * d)
    this.cv.height = Math.round(b.height * d)
    this.raise(this.rise)
  }
  /** How far the Earth is raised for what lies over its lower part: the picture is reckoned taller by as much, and what sticks out above the canvas is not drawn. */
  raise(v) {
    this.rise = v
    this.h = this.ch + v
    this.H = Math.round(this.h * this.dpr)
    this.my = (this.ch - v) / 2
    this.dirty = true
  }
  // ---- the camera: over a place, leaning back to the south as it comes nearer
  /** How many pixels a radian of the ground takes in the middle of the screen. */
  get R() { return this.near * this.zoom }
  get near() {
    const m = Math.min(this.w, this.ch)
    return (m * LENS) / (Math.hypot(1, LENS / 0.43) - 1)
  }
  /** How much the mountains are raised: more from afar, where they would not be seen at all. */
  get up() { return this.now.relief * 36 * this.zoom ** -0.5 }
  cam(lon, lat, zoom) {
    const a = lon * RAD
    const b = lat * RAD
    const P = ball(lon, lat)
    const E = [-Math.sin(a), Math.cos(a), 0]
    const N = [-Math.sin(b) * Math.cos(a), -Math.sin(b) * Math.sin(a), Math.cos(b)]
    const q = this.now.lean * 56 * RAD * step(Math.log(1.5), Math.log(11), Math.log(zoom))
    const F = Math.min(this.w, this.ch) * LENS
    const D = F / (this.near * zoom)
    const B = add(P, Math.cos(q), N, -Math.sin(q))
    return { P, E, N, V: add(N, Math.cos(q), P, Math.sin(q)), Z: [-B[0], -B[1], -B[2]], eye: add(P, 1, B, D), D, F, lean: q }
  }
  put(c, p) {
    const q = add(p, 1, c.eye, -1), w = dot(q, c.Z)
    return w < 1e-4 ? null : [(c.F * dot(q, c.E)) / w, (c.F * dot(q, c.V)) / w]
  }
  /** The place under a point of the canvas (from its middle, y up); null beside the globe. */
  under(x, y) {
    const c = this.cam(this.lon, this.lat, this.zoom)
    const r = add(add(c.Z, c.F, c.E, x), 1, c.V, y)
    const l = len(r)
    const d = [r[0] / l, r[1] / l, r[2] / l]
    const b = dot(c.eye, d)
    const k = b * b - dot(c.eye, c.eye) + 1
    return k < 0.0004 ? null : add(c.eye, 1, d, -b - Math.sqrt(k))
  }
  /** Turns the globe so that a place lies under a point again. */
  hold(p, x, y) {
    let lon = this.lon, lat = this.lat
    const e = 0.02 / this.zoom, at = (a, b) => this.put(this.cam(a, b, this.zoom), p), most = 30 / this.zoom
    for (let i = 0; i < 8; i++) {
      const s = at(lon, lat)
      if (!s)
        return false
      const u = x - s[0], v = y - s[1]
      if (Math.hypot(u, v) < 0.02)
        break
      const a = at(lon + e, lat), b = at(lon, lat + e)
      if (!a || !b)
        return false
      const xx = (a[0] - s[0]) / e, yx = (a[1] - s[1]) / e, xy = (b[0] - s[0]) / e, yy = (b[1] - s[1]) / e, q = xx * yy - xy * yx
      if (Math.abs(q) < 1e-9)
        return false
      lon += clamp((u * yy - v * xy) / q, -most, most)
      lat += clamp((v * xx - u * yx) / q, -most, most)
      if (Math.abs(lat) > 84)
        return false
      if (i === 7) {
        const z = at(lon, lat)
        if (!z || Math.hypot(x - z[0], y - z[1]) > 1.5)
          return false
      }
    }
    const c = this.cam(lon, lat, this.zoom)
    if (dot(p, c.eye) < 1.0005)
      return false // it would have to be behind the edge
    this.lon += wrap(lon - this.lon)
    this.lat = lat
    return true
  }
  /**
  * How well a place can be held: 1 close up; 0 from afar, by a pole and by the edge. Holding a place on a whole globe tips it
  * towards the pole when the hand goes sideways, so there sideways changes only the longitude, up and down only the latitude. A zoom still heads for the place under the pointer.
  */
  grip(p, zoom) {
    if (!p)
      return 0
    const c = this.cam(this.lon, this.lat, this.zoom)
    const l = len(c.eye)
    const out = Math.hypot(p[0], p[1]) || 1e-6
    const a = this.lon * RAD
    const ahead = (p[0] * Math.cos(a) + p[1] * Math.sin(a)) / out
    return (zoom ? 1 : step(3, 7, this.zoom)) * step(0.24, 0.52, out * this.zoom) * step(0.03, 0.2, (dot(p, c.eye) - 1) / (l - 1)) * step(0, 0.3, ahead)
  }
  /** Turns the globe after the hand: a held place stays under it; by the poles the turn is steady instead, the same all the way. Returns the place to hold next. */
  pull(p, x, y, dx, dy, w) {
    const k = 57.3 / this.R
    const side = Math.max(0.6, Math.cos(this.lat * RAD))
    const lon = this.lon
    const lat = this.lat
    const sx = (-dx * k) / side
    const sy = dy * k
    const most = (2.4 * k * Math.hypot(dx, dy)) / side
    let hx = sx, hy = sy
    if (w > 0) {
      if (this.hold(p, x, y)) {
        hx = clamp(this.lon - lon, -most, most)
        hy = clamp(this.lat - lat, -most, most)
      }
      else
        this.free = w = 0
    }
    this.lon = lon + sx + (hx - sx) * w
    this.lat = clamp(lat + sy + (hy - sy) * w, -84, 84)
    return w === 1 && Math.abs(hx) < most ? p : this.under(x, y)
  }
  // ---- pieces
  want(z, x, y) {
    const key = `${z}/${x}/${y}`
    let t = this.tiles.get(key)
    if (!t) {
      const w = this.workers.reduce((a, b) => (b.busy < a.busy ? b : a))
      if (w.busy > 1)
        return null
      w.busy++
      t = { key, z, x, y, state: 0 }
      this.tiles.set(key, t)
      w.postMessage({ key, z, x, y, dir: this.dir })
    }
    t.used = this.last
    return t.state === 1 ? t : null
  }
  tex(fmt, inner, w, h, data, round, levels = round ? 11 : 6, kind = this.g.UNSIGNED_BYTE, rows = h) {
    const g = this.g, t = g.createTexture()
    g.bindTexture(g.TEXTURE_2D, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texStorage2D(g.TEXTURE_2D, levels, inner, w, h)
    g.texSubImage2D(g.TEXTURE_2D, 0, 0, 0, w, rows, fmt, kind, data)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_S, round ? g.REPEAT : g.CLAMP_TO_EDGE)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE)
    g.texParameteri(g.TEXTURE_2D, g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR)
    if (this.an && !round)
      g.texParameterf(g.TEXTURE_2D, this.an.TEXTURE_MAX_ANISOTROPY_EXT, this.maxA)
    if (rows === h)
      g.generateMipmap(g.TEXTURE_2D)
    return t
  }
  later(f) { (this.inbox ||= []).push(f) }
  got(m) {
    if (m.heat)
      return this.heat.got(m)
    const g = this.g, t = this.tiles.get(m.key) || this.fines.get(m.key)
    if (m.error) {
      console.error(m.error)
      if (m.key === 'whole' || m.key[0] === '0') return this.onLost?.()
      if (!t) return
      t.state = -1
      const from = m.key[0] === 'l' ? this.fines : this.tiles
      setTimeout(() => { from.delete(m.key); this.dirty = true }, 10000) // a coarser one stands in for it; then it is asked for again
      return
    }
    if (m.one) {
      if (t)
        (this.inbox ||= []).push(() => {
          t.l = this.tex(g.RED, g.R8, T, T, m.one)
          t.state = 1
          this.dirty = true
        })
      return
    }
    if (m.key === 'whole') {
      this.high = m.high
      ;(this.inbox ||= []).unshift(() => {
        this.whole = [this.tex(g.RGBA, g.RGBA8, 3600, 1800, m.a, true), this.tex(g.RGBA, g.RGBA8, 3600, 1800, m.b, true)]
        this.dirty = true
      })
      return
    }
    if (t)
      for (const f of [
        () => { t.r = this.tex(g.RGBA, g.RGBA8, T, T, m.rel, false, 6, g.UNSIGNED_BYTE, T / 2) }, () => {
          g.bindTexture(g.TEXTURE_2D, t.r)
          g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
          g.texSubImage2D(g.TEXTURE_2D, 0, 0, T / 2, T, T / 2, g.RGBA, g.UNSIGNED_BYTE, m.rel, T * T * 2)
          g.generateMipmap(g.TEXTURE_2D)
        }, () => { t.f = this.tex(g.RGBA, g.RGBA8, T / 2, T / 2, m.far) }, () => {
          t.h = this.tex(g.RG, g.RG8, T, T, m.hgt)
          t.state = 1
          this.dirty = true
        }
      ])
        this.later(f) // in four portions, one in a picture, or a weak card would stumble
  }
  /** The finer picture of the lights for a piece, where there is one; it is asked for on the way. */
  fine(z, x, y, t) {
    if (z < 4 || !this.lit || this.now.city < 0.01)
      return null
    let out = null
    for (const f of z > 4 ? [5, 4] : [4]) { // the coarser one too: it is needed on the way back
      const k = z - f, fx = x >> k, fy = y >> k
      if (!this.lit[f].has(fy * 2 ** (f + 1) + fx))
        continue
      const key = `l/${f}/${fx}/${fy}`
      let q = this.fines.get(key)
      if (!q) {
        const w = this.workers.reduce((a, b) => (b.busy < a.busy ? b : a))
        if (w.busy > 1)
          this.dirty = true
        else {
          w.busy++
          q = { key, z: f, x: fx, y: fy, state: 0 }
          this.fines.set(key, q)
          w.postMessage({ key, z: f, x: fx, y: fy, dir: this.dir })
        }
      }
      if (q) {
        q.used = this.last
        if (q.state === 1)
          out ||= q
        else if (!q.state && !out)
          this.late++
      }
    }
    return out
  }
  best(z, x, y) {
    for (let k = z; k >= 0; k--) {
      const t = this.tiles.get(`${k}/${x >> (z - k)}/${y >> (z - k)}`)
      if (t?.state === 1) {
        t.used = this.last
        return t
      }
    }
    return null
  }
  uv(t, z, x, y) {
    const k = 2 ** (z - t.z), c = CORE / T / k
    return [PAD / T + (x % k) * c, PAD / T + (y % k) * c, c, c]
  }
  /** Going back: until the coarser piece is here, the finer ones that are on the screen stay, or the map would blur for a moment. */
  stay(z, x, y) {
    if (z < 2 || z >= TOP)
      return false
    const key = `${z}/${x}/${y}`
    if (!this.over.has(key) || this.tiles.get(key)?.state === 1 || this.tiles.get(key)?.state === -1)
      return false
    this.need.push([z, x, y])
    return true
  }
  /** The pieces to draw: finer where the camera is near, none behind the edge or beside the screen. */
  pieces(c) {
    const out = []
    const hx = this.w / 2 / c.F
    const hy = this.h / 2 / c.F
    const nx = Math.hypot(1, hx)
    const ny = Math.hypot(1, hy)
    const eyeL = len(c.eye)
    const edge = Math.acos(1 / eyeL) + Math.acos(1 / (1 + 0.0015 * this.up))
    const most = (CORE * 1.25) / Math.min(1.5, this.dpr)
    const go = (z, x, y) => {
      const d = 180 / 2 ** z
      const lat = 90 - (y + 0.5) * d
      const m = ball(-180 + (x + 0.5) * d, lat)
      const wide = Math.cos(Math.max(0, Math.abs(lat) - d / 2) * RAD)
      const a = Math.min(Math.PI / 2, 0.5 * d * RAD * Math.hypot(1, wide))
      const r = Math.sin(a) + 0.0015 * this.up
      if (z) {
        if (Math.acos(clamp(dot(m, c.eye) / eyeL, -1, 1)) > edge + a)
          return
        const q = add(m, Math.cos(a), c.eye, -1), w = dot(q, c.Z), u = Math.abs(dot(q, c.E)), v = Math.abs(dot(q, c.V))
        if (w < -r || (u - w * hx) / nx > r || (v - w * hy) / ny > r)
          return
      }
      const far = Math.max(c.D * 0.5, len(add(m, 1, c.eye, -1)) - a)
      const e = add(c.eye, 1, m, -1), flat = Math.sqrt(clamp(dot(e, m) / len(e) + Math.sin(a), 0.12, 1))
      if (z < 1 || (z < DEEP && (d * RAD * c.F * flat) / far > most) || this.stay(z, x, y)) // seen aslant, a piece needs less detail
      {
        for (let j = 0; j < 2; j++)
          for (let i = 0; i < 2; i++)
            go(z + 1, x * 2 + i, y * 2 + j)
      }
      else
        out.push({ z, x, y, near: len(add(m, 1, c.P, -1)) })
    }
    go(0, 0, 0)
    go(0, 1, 0)
    return out.sort((a, b) => a.near - b.near)
  }
  sweep() {
    const old = [...this.fines.values()].filter((t) => t.state === 1).sort((a, b) => a.used - b.used)
    for (const t of old.slice(0, Math.max(0, old.length - 28)))
      if (t.used < this.last - 500) {
        this.g.deleteTexture(t.l)
        this.fines.delete(t.key)
      }
    const all = [...this.tiles.values()].filter((t) => t.state === 1 && t.z > 1)
    if (all.length <= MAXT)
      return
    const inUse = new Set()
    for (const s of this.shown.values()) {
      inUse.add(s.cur)
      inUse.add(s.prev)
    }
    all.sort((a, b) => a.used - b.used)
    for (const t of all.slice(0, all.length - MAXT)) {
      if (inUse.has(t) || t.used === this.last)
        continue
      for (const x of [t.r, t.f, t.h])
        this.g.deleteTexture(x)
      this.tiles.delete(t.key)
    }
  }
  // ---- hands
  input() {
    const c = this.pad, on = new Map()
    let pinch = 0, lastT = 0, far = 0
    const mid = (e) => {
      const b = this.cv.getBoundingClientRect()
      return [e.clientX - b.left - this.w / 2, this.my - (e.clientY - b.top)]
    }
    const both = () => {
      const [a, b] = [...on.values()]
      return mid({ clientX: (a[0] + b[0]) / 2, clientY: (a[1] + b[1]) / 2 })
    } // the place between two fingers stays between them
    c.addEventListener('pointerdown', (e) => {
      if (e.target === this.cv)
        c.setPointerCapture(e.pointerId)
      far = 0
      on.set(e.pointerId, [e.clientX, e.clientY])
      this.v = [0, 0]
      this.flight = null
      this.touched = performance.now()
      lastT = this.touched
      this.grab = this.under(...mid(e))
      this.two = on.size === 2
      this.pin = this.two ? this.under(...(this.at = both())) : null
      this.free = 1
      this.cv.classList.add('drag')
    })
    c.addEventListener('pointermove', (e) => {
      const p = on.get(e.pointerId)
      if (!p)
        return
      const n = performance.now(), dx = e.clientX - p[0], dy = e.clientY - p[1]
      if (!c.hasPointerCapture(e.pointerId)) {
        far += Math.hypot(dx, dy)
        if (far < 4)
          return
        c.setPointerCapture(e.pointerId)
      }
      on.set(e.pointerId, [e.clientX, e.clientY])
      this.touched = n
      if (on.size === 2) {
        const [a, b] = [...on.values()], d = Math.hypot(a[0] - b[0], a[1] - b[1])
        if (pinch)
          this.zoomTo(this.to.zoom * (d / pinch))
        pinch = d
      }
      const was = [this.lon, this.lat], m = on.size, q = m > 1 ? (this.at = both()) : mid(e), it = m > 1 ? 'pin' : 'grab'
      this.free = Math.min(this.free, this.grip(this[it]))
      this[it] = this.pull(this[it], ...q, dx / m, dy / m, this.free)
      const sx = this.lon - was[0], sy = this.lat - was[1]
      const dt = Math.max(4, n - lastT)
      lastT = n
      this.v = [this.v[0] * 0.5 + (sx / dt) * 0.5, this.v[1] * 0.5 + (sy / dt) * 0.5]
      this.dirty = true
    })
    const end = (e) => {
      on.delete(e.pointerId)
      pinch = 0
      this.two = false
      this.grab = null
      if (!on.size) {
        this.cv.classList.remove('drag')
        if (performance.now() - lastT > 70)
          this.v = [0, 0]
      }
      this.held = on.size > 0
    }
    c.addEventListener('pointerup', end)
    c.addEventListener('pointercancel', end)
    c.addEventListener('pointerdown', () => (this.held = true))
    c.addEventListener('wheel', (e) => {
      e.preventDefault()
      this.flight = null
      this.v = [0, 0]
      this.touched = performance.now()
      this.at = mid(e)
      this.pin = this.under(...this.at)
      this.zoomTo(this.to.zoom * Math.exp(-clamp(e.deltaY * (e.deltaMode ? 24 : 1), -240, 240) * 0.0016))
    }, { passive: false })
    this.cv.addEventListener('keydown', (e) => {
      const k = 14 / this.zoom, m = { ArrowLeft: [-k, 0], ArrowRight: [k, 0], ArrowUp: [0, k], ArrowDown: [0, -k] }[e.key]
      if (m)
        this.fly(this.lon + m[0], clamp(this.lat + m[1], -84, 84), this.to.zoom, 350)
      else if (e.key === '+' || e.key === '=')
        this.zoomTo(this.to.zoom * 1.4)
      else if (e.key === '-')
        this.zoomTo(this.to.zoom / 1.4)
      else
        return
      this.touched = performance.now()
      e.preventDefault()
    })
  }
  zoomTo(z) {
    this.to.zoom = clamp(z, FAR * 0.8, NEAR)
    this.dirty = true
  }
  fly(lon, lat, zoom, ms) {
    const d = Math.hypot(wrap(lon - this.lon) * Math.cos(lat * RAD), lat - this.lat), f = [this.lon, this.lat, this.zoom]
    this.v = [0, 0]
    this.pin = null
    this.touched = performance.now()
    this.flight = {
      t0: performance.now(), ms: ms ?? clamp(1100 + d * 11 + Math.abs(Math.log(zoom / this.zoom)) * 260, 1200, 3200), from: f, to: [this.lon + wrap(lon - this.lon), lat, zoom], hop: ms ? 0 : Math.min(1, d / 60)
    }
  }
  step(t, dt) {
    if (this.flight) {
      const f = this.flight, k = clamp((t - f.t0) / f.ms, 0, 1), e = k < 0.5 ? 8 * k ** 4 : 1 - (-2 * k + 2) ** 4 / 2
      const a = Math.log(f.from[2]), b = Math.log(f.to[2]), low = Math.min(a, b, Math.log(1.4))
      this.lon = f.from[0] + (f.to[0] - f.from[0]) * e
      this.lat = f.from[1] + (f.to[1] - f.from[1]) * e
      this.zoom = Math.exp(a + (b - a) * e - (Math.max(a, b) - low) * f.hop * Math.sin(Math.PI * e) * 0.75)
      this.to.zoom = f.to[2]
      if (k >= 1)
        this.flight = null
      this.dirty = true
    }
    else {
      if (Math.abs(this.to.zoom - this.zoom) > 1e-4 * this.zoom) {
        this.zoom *= Math.exp(Math.log(this.to.zoom / this.zoom) * (1 - Math.exp(-dt / 90)))
        if (this.pin && this.zoom > 0.95 && (this.two || !this.held)) {
          const w = this.grip(this.pin, true), a = this.lon, b = this.lat
          if (w > 0 && this.hold(this.pin, ...this.at)) {
            this.lon = a + (this.lon - a) * w
            this.lat = b + (this.lat - b) * w
          }
          if (w < 1)
            this.pin = this.under(...this.at)
        }
        this.dirty = true
      }
      if (!this.held && Math.abs(this.v[0]) + Math.abs(this.v[1]) > 1e-5) {
        this.lon += this.v[0] * dt
        this.lat = clamp(this.lat + this.v[1] * dt, -84, 84)
        const q = Math.exp(-dt / 320)
        this.v = [this.v[0] * q, this.v[1] * q]
        this.dirty = true
      }
      if (this.spin && !this.held && this.zoom < 1.6 && t - this.touched > 9000) {
        this.lon += dt * 0.0022 * (this.pace ?? 1) * clamp((t - this.touched - 9000) / 2500, 0, 1)
        this.dirty = true
      }
    }
    if (this.lift !== this.rise) {
      const d = this.lift - this.rise
      this.raise(Math.abs(d) < 0.4 || this.still ? this.lift : this.rise + d * (1 - Math.exp(-dt / 120)))
    }
    for (const k in this.look) {
      const d = this.look[k] - this.now[k]
      if (Math.abs(d) > 1e-3) {
        this.now[k] += d * (1 - Math.exp(-dt / 130))
        this.dirty = true
      }
      else
        this.now[k] = this.look[k]
    }
  }
  date() { return new Date(this.clock ?? Date.now()) }
  /** Where the Sun is overhead now, good to a fraction of a degree. */
  sun() {
    const n = this.date().getTime() / 864e5 - 10957.5
    const L = 280.46 + 0.9856474 * n
    const a = (357.528 + 0.9856003 * n) * RAD
    const q = (L + 1.915 * Math.sin(a) + 0.02 * Math.sin(2 * a)) * RAD
    const e = (23.439 - 4e-7 * n) * RAD
    const dec = Math.asin(Math.sin(e) * Math.sin(q)) / RAD, ra = Math.atan2(Math.cos(e) * Math.sin(q), Math.cos(q)) / RAD
    return ball(this.sunLon ?? wrap(ra - (280.46061837 + 360.98564736629 * n)), dec)
  }
  frame(t) {
    this.next = requestAnimationFrame((x) => this.frame(x))
    if (t < this.due - 1)
      return
    this.due = Math.max(this.due + 1000 / this.most, t) // never more than so many pictures a second, however fast the screen is
    const gap = t - this.last, dt = Math.min(60, gap), worked = this.drew === this.last
    this.frames.push(gap)
    if (this.frames.length > 240)
      this.frames.shift()
    this.last = t
    this.step(t, dt)
    let job
    for (let i = !this.stat?.drawn ? 6 : this.tier || gap > 12 ? 1 : 2; i > 0 && (job = this.inbox?.shift()); i--)
      job()
    if (worked && !job && gap < 400) {
      this.paced = (this.paced || 0) + gap
      if (this.paces.push(gap) >= 60 || (this.paces.length >= 20 && this.paced > 900))
        this.fit(t)
    } // only the gaps after a picture of the Earth count
    // When only the weather moves, sixty pictures a second are enough, thirty when load is to be saved
    if (!this.dirty && !this.still && this.now.weather + this.now.aurora + this.now.road + this.now.fire + this.now.iss > 0.01 && t - this.drew > (this.lazy ? 31 : 14.5))
      this.dirty = true
    if (this.dirty) {
      this.dirty = false
      this.watch(() => this.paint(t))
      this.drew = t
    }
    this.onFrame?.(t, this)
  }
  /**
  * Steps of quality for weak video cards: first what the eye hardly misses (a coarser net of triangles, a lighter aurora, no shadows of the clouds), then a little less sharp, step by step.
  * One step down when most pictures come late and it is the card that is slow, not the screen or a battery saver; one step up when the card has a third of its time to spare. The step is remembered for the next visit.
  */
  fit(t) {
    const n = this.paces.length
    const late = this.paces.filter((x) => x > 18.5).length > n / 2
    const mid = this.paces.sort((a, b) => a - b)[n >> 1]
    const ms = this.ms
    this.paces.length = this.paced = 0
    if (this.fixed)
      return
    if (late && this.level < STEPS.length - 1 && (ms === undefined || ms > 9)) {
      if (ms === undefined) {
        this.was ??= mid
        if (this.level > 1 && mid > this.was * 0.9) {
          this.fixed = true
          return this.rank(0)
        }
      }
      this.calm = t
      if (t - (this.rose ?? -1e9) < 180000)
        this.rest *= 3
      const est = (i) => (ms ?? mid) / (this.level ? 1 : 1.5) * (STEPS[i][1] / this.scale) ** 2
      let to = this.level + 1
      if (to < STEPS.length - 1 && est(to) > 14)
        to++
      this.rank(to)
    } // no clock on the card: two steps without any gain mean it is not the card
    else if (late)
      this.calm = t
    else if (this.level && ms !== undefined && ms * (STEPS[this.level - 1][1] / this.scale) ** 2 * (this.level === 1 ? 1.7 : 1.1) < 8.5 && t - (this.calm || 0) > this.rest) {
      this.calm = this.rose = t
      this.rank(this.level - 1)
    }
  }
  rank(n) {
    this.level = n
    ;[this.tier, this.scale] = STEPS[n]
    this.ms = undefined
    try {
      localStorage.setItem('mrsmith.globe.step', n)
    }
    catch { }
    this.size()
  }
  /** How long the card itself works on a picture, asked now and then. */
  watch(draw) {
    const g = this.g, x = this.clockX
    if (!x)
      return draw()
    if (this.asked) {
      if (g.getQueryParameter(this.asked, g.QUERY_RESULT_AVAILABLE)) {
        const v = g.getQueryParameter(this.asked, g.QUERY_RESULT) / 1e6
        if (!g.getParameter(x.GPU_DISJOINT_EXT) && v > 0)
          this.ms = this.ms === undefined ? v : this.ms * 0.7 + v * 0.3
        g.deleteQuery(this.asked)
        this.asked = null
      }
      return draw()
    }
    this.asked = g.createQuery()
    g.beginQuery(x.TIME_ELAPSED_EXT, this.asked)
    draw()
    g.endQuery(x.TIME_ELAPSED_EXT)
  }
  /** The picture, with smooth edges where the card can afford them: drawn on a sheet with four samples to a point and then laid on the canvas. */
  paint(t) {
    const g = this.g, w = this.cv.width, h = this.cv.height
    if (this.tier || this.plain || !w || !h) {
      this.fb = null
      g.bindFramebuffer(g.FRAMEBUFFER, null)
      return this.draw(t)
    }
    const s = (this.fine4 ||= { w: 0 }), fresh = !s.fb
    if (s.w !== w || s.h !== h) {
      if (s.fb) {
        g.deleteFramebuffer(s.fb)
        s.b.forEach((b) => g.deleteRenderbuffer(b))
      }
      s.w = w
      s.h = h
      s.fb = g.createFramebuffer()
      g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
      s.b = [[g.RGBA8, g.COLOR_ATTACHMENT0], [g.DEPTH_COMPONENT24, g.DEPTH_ATTACHMENT]].map(([f, a]) => {
        const b = g.createRenderbuffer()
        g.bindRenderbuffer(g.RENDERBUFFER, b)
        g.renderbufferStorageMultisample(g.RENDERBUFFER, 4, f, w, h)
        g.framebufferRenderbuffer(g.FRAMEBUFFER, a, g.RENDERBUFFER, b)
        return b
      })
      if (s.one)
        g.deleteFramebuffer(s.one)
      s.one = g.createFramebuffer()
      const b = g.createRenderbuffer()
      s.b.push(b)
      g.bindFramebuffer(g.FRAMEBUFFER, s.one)
      g.bindRenderbuffer(g.RENDERBUFFER, b)
      g.renderbufferStorage(g.RENDERBUFFER, g.RGBA8, w, h)
      g.framebufferRenderbuffer(g.FRAMEBUFFER, g.COLOR_ATTACHMENT0, g.RENDERBUFFER, b)
    }
    this.fb = s.fb
    g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
    this.draw(t)
    if (fresh)
      while (g.getError())
        ;
    const copy = (a, b) => {
      g.bindFramebuffer(g.READ_FRAMEBUFFER, a)
      g.bindFramebuffer(g.DRAW_FRAMEBUFFER, b)
      g.blitFramebuffer(0, 0, w, h, 0, 0, w, h, g.COLOR_BUFFER_BIT, g.NEAREST)
    }
    copy(s.fb, s.one)
    copy(s.one, null) /* four samples can only be joined on a sheet of the very same kind, and the canvas has no transparency */
    if (fresh && g.getError()) {
      this.plain = true
      this.dirty = true
    } // a card that cannot: without smooth edges
    g.bindFramebuffer(g.READ_FRAMEBUFFER, s.fb)
    g.invalidateFramebuffer(g.READ_FRAMEBUFFER, [g.COLOR_ATTACHMENT0, g.DEPTH_ATTACHMENT])
    g.bindFramebuffer(g.FRAMEBUFFER, null)
  }
  draw(t) {
    if (!this.ok(this.bg) || !this.ok(this.p)) {
      this.dirty = true
      return
    }
    const g = this.g
    const c = (this.eye = this.cam(this.lon, this.lat, this.zoom))
    const sun = this.sun()
    const l = add(add(c.E, -0.62, c.N, 0.56), 1, c.P, 0.50)
    const L = l.map((x) => x / len(l))
    const near = Math.min(1, Math.log(this.zoom) / Math.log(26))
    const w = this.weather
    const dt = this.still ? 0 : Math.min(0.1, (t - (this.drew ?? t)) / 1000)
    w.live(dt, sun)
    this.fire.live(c, dt)
    this.rare.live(dt, sun)
    this.late = 0
    g.viewport(0, 0, this.cv.width, this.H)
    g.disable(g.DEPTH_TEST)
    g.disable(g.BLEND)
    g.clear(g.DEPTH_BUFFER_BIT)
    const lookOut2 = (u) => {
      lookOut(u)
      g.uniform4f(u.uK, c.F / (this.w / 2), c.F / (this.h / 2), c.D * 0.25, c.D + 2.6)
    }
    const lookOut = (u) => {
      g.uniform3fv(u.uEye, c.eye)
      g.uniform3fv(u.uR, c.E)
      g.uniform3fv(u.uV, c.V)
      g.uniform3fv(u.uD, c.Z)
      g.uniform3fv(u.uBack, this.back)
      const n = this.now
      g.uniform4f(u.uHue, n.hueAir, n.hueSea, n.huePlankton, n.hueRest)
    }
    const air = () => {
      g.useProgram(this.bg)
      g.bindVertexArray(this.quad)
      const u = this.bg.u
      lookOut(u)
      g.uniform2f(u.uC, this.cv.width / 2, this.H / 2)
      g.uniform1f(u.uF, c.F * this.dpr)
      g.uniform1f(u.uThin, 1 + near * 3)
      g.uniform3fv(u.uSun, sun)
      g.uniform1f(u.uGlow, this.now.glow)
      this.space.moon(u, c, sun)
      g.drawArrays(g.TRIANGLES, 0, 3)
    }
    this.want(0, 0, 0)
    this.want(0, 1, 0)
    this.need = []
    const list = this.pieces(c)
    for (const q of list)
      this.want(1, q.x >> (q.z - 1), q.y >> (q.z - 1))
    for (const q of list)
      if (q.z > 1) {
        const k = Math.max(0, q.z - TOP)
        this.want(q.z - k, q.x >> k, q.y >> k)
      }
    for (const q of this.need)
      this.want(...q)
    for (const q of list)
      if (q.z >= TOP) {
        const k = q.z - TOP + 1, a = [TOP - 1, q.x >> k, q.y >> k]
        if (!this.want(...a) && !this.tiles.has(a.join('/')))
          this.dirty = true
      } // the coarser pieces round the view, for the way back
    this.stat = {
      z: list.reduce((a, q) => Math.max(a, q.z), 0), drawn: 0, waiting: 1, tiles: this.tiles.size, mb: Math.round([...this.tiles.values()].filter((q) => q.state === 1).length * 17.1 + [...this.fines.values()].filter((q) => q.state === 1).length * 2.4 + 100), pieces: list.length
    }
    if (!this.whole) {
      air()
      this.dirty = true
      return
    }
    const net = this.grids[this.tier ? 1 : 0]
    g.enable(g.DEPTH_TEST)
    g.useProgram(this.p)
    g.bindVertexArray(net.v)
    let u = this.p.u
    g.uniform1f(u.uGrid, net.k)
    lookOut(u)
    const n = this.now, up = this.up
    g.uniform4f(u.uK, c.F / (this.w / 2), c.F / (this.h / 2), c.D * 0.25, c.D + 2.6)
    g.uniform3fv(u.uL, L)
    g.uniform3fv(u.uSun, sun)
    g.uniform1f(u.uUp, up)
    this.fire.calm(u)
    g.uniform1f(u.uEx, n.relief * (16 - 7 * near))
    g.uniform1f(u.uExM, n.relief * 62 * (1 - near) ** 1.7)
    g.uniform1f(u.uGlow, n.glow)
    w.ground(u, sun, this.tier ? 0 : w.show)
    this.sea.bind(u, dt)
    this.heat.bind(u, dt, t)
    g.uniform1f(u.uCity, n.city)
    g.uniform1f(u.uAO, Math.min(1, n.relief * 1.9))
    g.uniform1f(u.uZoom, this.zoom)
    g.uniform1f(u.uDist, c.D)
    ;['rA', 'fA', 'hA', 'rB', 'fB', 'hB', 'mA', 'mB'].forEach((k, i) => g.uniform1i(u[k], i))
    const bind = (i, x) => {
      g.activeTexture(g.TEXTURE0 + i)
      g.bindTexture(g.TEXTURE_2D, x)
    }
    bind(6, this.whole[0])
    bind(7, this.whole[1])
    g.uniform1i(u.lA, 9)
    bind(9, w.blank)
    const keep = new Set()
    let drawn = 0, waiting = this.need.length
    g.uniform1i(u.lB, 13)
    bind(13, w.blank)
    for (const { z, x, y } of list) {
      const key = `${z}/${x}/${y}`, b = this.best(z, x, y)
      if (!b) {
        waiting++
        continue
      }
      if (b.z < Math.min(z, TOP))
        waiting++
      keep.add(key)
      const f = this.fine(z, x, y)
      let s = this.shown.get(key)
      if (!s) { // new on the screen. In place of a coarser piece it grows out of what was there; in place of finer ones, or from beside the screen, it is sharp at once
        let was = null
        if (!this.over.has(key))
          for (let i = 1; i < z && !was; i++)
            was = this.shown.get(`${z - i}/${x >> i}/${y >> i}`)
        const grow = was && was.cur.z < b.z, glow = was && was.f !== f
        this.shown.set(key, (s = { cur: b, prev: grow ? was.cur : b, t0: grow ? t : -1e9, f, fp: glow ? was.f : null, ft: glow ? t : -1e9 }))
      }
      else {
        if (s.cur !== b) {
          if (b.z > s.cur.z) {
            s.prev = s.cur
            s.t0 = t
          }
          else {
            s.prev = b
            s.t0 = -1e9
          }
          s.cur = b
        }
        if (s.f !== f) {
          s.fp = s.f
          s.f = f
          s.ft = t
        }
      }
      const k = clamp((t - s.t0) / 320, 0, 1), d = 180 / 2 ** z
      if (k < 1)
        this.dirty = true
      else
        s.prev = s.cur
      g.uniform4f(u.uBox, (-180 + x * d) * RAD, (90 - y * d) * RAD, d * RAD, -d * RAD)
      g.uniform4fv(u.uA, this.uv(s.cur, z, x, y))
      g.uniform4fv(u.uB, this.uv(s.prev, z, x, y))
      g.uniform1f(u.uMix, ease(k))
      const fk = clamp((t - s.ft) / 350, 0, 1)
      const fp = fk < 1 && s.fp?.state === 1 && this.fines.has(s.fp.key) ? s.fp : null
      const box = (q) => {
        const c = CORE / T / 2 ** (z - q.z), k = 2 ** (z - q.z)
        return [PAD / T + (x % k) * c, PAD / T + (y % k) * c, c, c]
      }
      if (fk < 1)
        this.dirty = true
      g.uniform1f(u.uFm, f ? ease(fk) : 0)
      if (f) {
        g.uniform4fv(u.uF, box(f))
        bind(9, f.l)
      }
      g.uniform1f(u.uGm, fp ? 1 : 0)
      if (fp) {
        fp.used = this.last
        g.uniform4fv(u.uG, box(fp))
        bind(13, fp.l)
      }
      bind(0, s.cur.r)
      bind(1, s.cur.f)
      bind(2, s.cur.h)
      bind(3, s.prev.r)
      bind(4, s.prev.f)
      bind(5, s.prev.h)
      g.drawElements(g.TRIANGLES, net.n, g.UNSIGNED_SHORT, 0)
      drawn++
    }
    g.activeTexture(g.TEXTURE0)
    this.over.clear()
    for (const k of this.shown.keys())
      if (!keep.has(k))
        this.shown.delete(k)
      else {
        let [z, x, y] = k.split('/').map(Number)
        while (z > 1)
          this.over.add(`${--z}/${(x >>= 1)}/${(y >>= 1)}`)
      }
    this.sweep()
    waiting += this.late
    if (waiting)
      this.dirty = true
    g.depthMask(false)
    air()
    g.depthMask(true) // the air behind the globe, only where the ground has left room for it
    if (!this.hot)
      this.heatUp()
    if (drawn) {
      this.fire.ground(lookOut2, L, sun, c)
      this.roads.draw(lookOut2, sun, c, dt)
      w.draw(lookOut2, L, sun)
      this.fire.air(lookOut2, L, sun, c)
      this.rare.draw(lookOut2)
      this.space.draw(lookOut2, sun, c, dt)
      this.aurora.draw(lookOut, sun, c, dt)
    }
    Object.assign(this.stat, { drawn, waiting })
  }
  /** The first use of a program costs a card two or three pictures. So each one is used once behind the curtain, one in a picture: roads, lightning, tornadoes, volcanoes and meteors then appear without a stumble. */
  heatUp() {
    const g = this.g
    const w = this.weather
    const r = this.rare
    const f = this.fire
    const strip = (n, many) => () => (many ? g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, n, many) : g.drawArrays(g.TRIANGLE_STRIP, 0, n))
    const net = (n) => () => g.drawElements(g.TRIANGLES, n, g.UNSIGNED_SHORT, 0)
    this.cold ||= [
      [this.roads.p, this.roads.dummy(), strip(4, 1), g.ONE, g.MAX], [w.pb, w.quad, strip(4), g.ONE], [w.pt, w.tube.v, net(w.tube.n), g.ONE_MINUS_SRC_ALPHA], [r.ps, r.quad, strip(4), g.ONE], [r.pf, r.way, strip(98), g.ONE], [f.pc, f.cone, net(f.n), g.ONE_MINUS_SRC_ALPHA], [f.ps, f.quad, strip(4, 64), g.ONE_MINUS_SRC_ALPHA], [f.pe, f.quad, strip(4), g.ONE], [f.pf, f.drops, () => g.drawArrays(g.POINTS, 0, 420), g.ONE]
    ]
    this.dirty = true
    const i = this.cold.findIndex((q) => q[0].bad || this.ok(q[0]))
    if (!this.cold.length) {
      this.hot = true
      return
    }
    if (i < 0)
      return
    const [p, v, draw, to, how = g.FUNC_ADD] = this.cold.splice(i, 1)[0]
    if (p.bad)
      return
    g.useProgram(p)
    g.bindVertexArray(v)
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendEquation(how)
    g.blendFunc(g.ONE, to)
    draw()
    g.blendEquation(g.FUNC_ADD)
    g.disable(g.BLEND)
    g.depthMask(true)
    g.bindVertexArray(null)
  }
  /** Height of the ground as it is drawn, in radii. */
  ground(lon, lat) {
    if (!this.high)
      return 0
    const x = Math.floor((((lon + 180) % 360) + 360) % 360 * 10)
    const y = clamp(Math.floor((90 - lat) * 10), 0, 1799)
    const v = this.high[y * 3600 + x] / 255
    return (v * v * 9000 * this.up) / 6371000
  }
  /** Where a place is on the screen, and how far it is from the edge of what is seen (0 to 1); null behind the globe. */
  spot(lon, lat, up = 0) {
    const c = this.eye
    const d = ball(lon, lat)
    const k = 1 + up + (up ? 0 : this.ground(lon, lat))
    const p = [d[0] * k, d[1] * k, d[2] * k]
    const q = add(p, 1, c.eye, -1)
    const w = dot(q, c.Z)
    if (w < 1e-4)
      return null
    const m = clamp(-dot(c.eye, q) / dot(q, q), 0, 1), a = add(c.eye, 1, q, m)
    if (m < 1 && dot(a, a) < 0.9995)
      return null
    const l = len(c.eye)
    return [this.w / 2 + (c.F * dot(q, c.E)) / w, this.my - (c.F * dot(q, c.V)) / w, clamp((dot(d, c.eye) / l - 1 / l) / (1 - 1 / l), 0, 1)]
  }
}
