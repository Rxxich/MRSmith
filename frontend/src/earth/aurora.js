// The aurora as it is: thin winding curtains of light between 100 and 300 km up, green below and violet on top, on an oval round the magnetic pole.
// Every picture a map of the curtains is drawn for each pole that is in sight, seen from straight above; then every point of the screen looks through that layer of air and adds up the light on its way.
// So from above they are winding bands, from the side curtains with rays, and at the edge of the globe a thin glow.
import { POLES } from './weather.js'
const RAD = Math.PI / 180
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
const WIDE = 0.56 // the map reaches 34 degrees from the pole
const FLAT = `#version 300 es
in vec2 a;void main(){gl_Position=vec4(a,0.,1.);}`
const MAP = (L) => L + `out vec4 o; uniform float uN, uT, uSeed; uniform vec2 uDark; uniform vec3 uM, uA, uB, uSun; uniform highp sampler3D uDust;
float n3(vec3 x){vec3 i=floor(x),f=x-i;return textureLod(uDust,(i+f*f*(3.-2.*f)+.5)/64.,0.).r;}   // smooth noise out of a small block of random numbers: one look instead of eight sums
vec2 bend(vec2 p, float k, float t){vec3 q=vec3(p*k+uSeed,t);return vec2(n3(q),n3(q+vec3(31.7,11.3,5.1)))-.5;}
void main(){
  vec2 p=(gl_FragCoord.xy/uN*2.-1.)*${WIDE}; float r=length(p); o=vec4(0.); if(r>${WIDE - 0.004}||r<.12)return;
  vec3 d=sqrt(1.-r*r)*uM+p.x*uA+p.y*uB; float dark=smoothstep(uDark.x,uDark.y,dot(d,uSun)); if(dark<=0.)return;
  float g=atan(p.y,p.x), mid=cos(g), t=uT;
  // brighter surges run along the oval, one with the night and one against it, over a slow breath
  float s1=pow(.5+.5*cos(g-t*.17+uSeed),7.), s2=pow(.5+.5*cos(g+t*.115+2.2),9.), act=clamp(.34+.16*sin(t*.21+g)+.75*s1+.62*s2,0.,1.25);
  // folds: the whole pattern drifts and is bent by three sizes of slow swirls, more where it is lively
  float a=t*.021; vec2 q=vec2(p.x*cos(a)-p.y*sin(a),p.x*sin(a)+p.y*cos(a)), w=bend(q,8.,t*.10)*.085+bend(q,24.,t*.21)*(.022+.026*act)+bend(q,68.,t*.42)*(.005+.0125*act);
  vec2 v=p+vec2(w.x*cos(a)+w.y*sin(a),-w.x*sin(a)+w.y*cos(a)); float c=asin(min(length(v),.99)), gv=atan(v.y,v.x), f=degrees(c-radians(18.+4.6*cos(gv)));
  if(f<-8.5||f>9.)return;   // nothing shines so far from the oval
  float I=0., D=0., along=gv*21.;   // along: about 57.3*sin of the oval's radius, so it counts degrees of the ground
  for(int k=0;k<4;k++){float z=float(k),at=(z-1.4)*1.55+.55*sin(gv*(2.+z)+t*.06*(z+1.)+z*2.), x=f-at, on=smoothstep(.34,.66,n3(vec3(cos(gv)*2.6+z*7.,sin(gv)*2.6,t*.085+z*3.))+.20*act+(k==1?.18:0.)-(z>1.?.10*(1.-mid):0.));
    float ray=.42+.58*smoothstep(.22,.78,n3(vec3(along*3.1+z*9.,z,t*.9))*.6+n3(vec3(along*9.7-t*1.7*(z-1.5),z+4.,t*1.6))*.4);
    I+=on*ray*(exp(-x*x/.022)+.30*exp(-abs(x)*mix(9.,2.8,step(0.,x))));}
  D=exp(-f*f/9.)*(.35+.65*n3(vec3(q*38.,t*.35)));
  I*=dark*(.30+.95*act)*(.42+.58*smoothstep(-.7,.8,mid)); o=vec4(sqrt(clamp(I*.55,0.,1.)),clamp(.25+.6*act*n3(vec3(along*1.7,2.,t*.5)),0.,1.),sqrt(clamp(D*dark*(.3+.5*act),0.,1.)),1.);
}`
const LIGHT = (L) => L + `out vec4 o; uniform sampler2D uMap; uniform vec3 uEye, uR, uV, uD, uM, uA, uB; uniform vec2 uC, uH; uniform float uF, uN, uOn, uSoft;
float hash(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
vec2 on(vec3 u){return vec2(dot(u,uA),dot(u,uB))/${(WIDE * 2).toFixed(3)}+.5;}
vec3 sum; void walk(vec3 d, float a, float b, int n){
  float s=(b-a)/float(n), thick=uH.y-uH.x, j=hash(gl_FragCoord.xy);
  for(int i=0;i<n;i++){
    vec3 x=uEye+d*(a+s*(float(i)+j)); float l=length(x), v=(l-1.-uH.x)/thick; x/=l; if(v<0.||v>1.||dot(x,uM)<.835)continue;
    float k=dot(d,x), side=s*sqrt(max(1.-k*k,0.)), lod=max(log2(side*uN/${(WIDE * 2).toFixed(3)}),0.)+uSoft; vec4 m=textureLod(uMap,on(x),min(lod,6.)); float I=m.r*m.r;
    float low=smoothstep(0.,.045,v), g=low*exp(-v*mix(8.5,3.6,m.g)), top=smoothstep(.10,.42,v)*exp(-max(v-.34,0.)*5.2)*(1.-smoothstep(.8,1.,v));
    sum+=(vec3(.10,1.,.46)*g+vec3(.03,.62,.66)*g*smoothstep(.06,.30,v)*.55+vec3(.50,.16,.86)*top*(.10+.42*m.g)+vec3(.92,.22,.50)*low*exp(-v*34.)*.30*m.g)*I*s/thick+vec3(.05,.55,.27)*low*exp(-v*7.)*m.b*m.b*.05*s/thick;
  }
}
void main(){
  vec2 p=(gl_FragCoord.xy-uC)/uF; vec3 d=normalize(uD+p.x*uR+p.y*uV); float b=dot(uEye,d), c=dot(uEye,uEye), T=1.+uH.y, B=1.+uH.x, top=b*b-c+T*T; if(top<=0.)discard;
  top=sqrt(top); float a0=max(-b-top,0.), a1=-b+top; if(a1<=0.)discard; float g=b*b-c+1., low=b*b-c+B*B; sum=vec3(0.);
  bool ground=g>0.&&-b-sqrt(g)>0.; vec3 e0=normalize(uEye+d*a0), e1=normalize(uEye+d*(ground?-b-sqrt(g):a1)), em=normalize(uEye+d*max(-b,a0)); if(dot(e0,uM)<.80&&dot(e1,uM)<.80&&(ground||dot(em,uM)<.80))discard;   // neither end is near the pole
  if(low<=0.)walk(d,a0,a1,44);
  else{low=sqrt(low);float in0=-b-low,in1=-b+low; if(ground)walk(d,a0,max(in0,a0),34); else{if(in0>a0)walk(d,a0,in0,30);walk(d,max(in1,a0),a1,30);}}
  if(ground){vec3 x=normalize(uEye+d*(-b-sqrt(g)));if(dot(x,uM)>.835){vec4 m=textureLod(uMap,on(x),5.2);sum+=vec3(.05,.52,.27)*(m.r*m.r*.10+m.b*m.b*.022);}}   // and lights the ground under it
  float far=ground?max(low>0.?-b-low:-b-sqrt(g),a0)-a0:low>0.?2.*(top-low):2.*top; sum*=uOn*2.5*pow(clamp((uH.y-uH.x)/max(far,1e-4),0.,1.),.5);   // looking along the layer there is far more of it: held back, or the edge of the globe wears a crown
  float m=max(max(sum.r,sum.g),max(sum.b,1e-4)); vec3 col=mix(1.-exp(-sum),sum*(1.-exp(-m))/m,.65); col=mix(vec3(dot(col,vec3(.2126,.7152,.0722))),col,.74+.26*uHue.w); o=vec4(pow(col,vec3(1./1.55)),0.);
}`
const PASTE = `#version 300 es
precision mediump float; uniform sampler2D uMap; uniform vec2 uC; out vec4 o; void main(){o=vec4(texture(uMap,gl_FragCoord.xy/uC).rgb,0.);}`
export class Aurora {
  constructor(globe, lib) {
    this.pp = globe.prog(FLAT, PASTE)
    this.soft = { w: 0, h: 0 }
    this.dust = this.noise(globe.g)
    const g = (this.g = globe.g)
    this.o = globe
    this.pm = globe.prog(FLAT, MAP(lib))
    this.pl = globe.prog(FLAT, LIGHT(lib))
    this.tri = globe.vao(new Float32Array([-1, -1, 3, -1, -1, 3]), 2)
    this.maps = [0, 1].map((i) => ({ m: unit(POLES[i]), n: 0, at: -1 }))
    this.t = 300 + Math.random() * 300
  }
  /** Where to stand to see the lights of a pole (0 north, 1 south): over its oval, on the side of midnight. */
  view(i, sun) {
    const m = this.maps[i].m
    const n = dot(sun, m)
    const A = unit(sun.map((x, k) => m[k] * n - x))
    const p = unit(m.map((x, k) => x * Math.cos(25 * RAD) + A[k] * Math.sin(25 * RAD)))
    return [Math.atan2(p[1], p[0]) / RAD, Math.asin(p[2]) / RAD]
  }
  room(s, n) {
    if (s.n === n)
      return
    const g = this.g
    if (s.tex) {
      g.deleteTexture(s.tex)
      g.deleteFramebuffer(s.fb)
    }
    s.n = n
    s.at = -1
    s.tex = g.createTexture()
    g.bindTexture(g.TEXTURE_2D, s.tex)
    g.texStorage2D(g.TEXTURE_2D, 8, g.RGBA8, n, n)
    for (const [k, v] of [
      [g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]
    ])
      g.texParameteri(g.TEXTURE_2D, k, v)
    s.fb = g.createFramebuffer()
    g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
    g.framebufferTexture2D(g.FRAMEBUFFER, g.COLOR_ATTACHMENT0, g.TEXTURE_2D, s.tex, 0)
    g.bindFramebuffer(g.FRAMEBUFFER, null)
  }
  noise(g) {
    const t = g.createTexture(), a = new Uint8Array(64 ** 3)
    for (let i = 0; i < a.length; i++)
      a[i] = Math.random() * 256
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_3D, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texImage3D(g.TEXTURE_3D, 0, g.R8, 64, 64, 64, 0, g.RED, g.UNSIGNED_BYTE, a)
    for (const k of [g.TEXTURE_MIN_FILTER, g.TEXTURE_MAG_FILTER])
      g.texParameteri(g.TEXTURE_3D, k, g.LINEAR)
    for (const k of [g.TEXTURE_WRAP_S, g.TEXTURE_WRAP_T, g.TEXTURE_WRAP_R])
      g.texParameteri(g.TEXTURE_3D, k, g.REPEAT)
    return t
  }
  /** The light is soft, so it is worked out on a smaller sheet and laid over the picture: four times less work and no difference to the eye. */
  sheet(w, h) {
    const s = this.soft, g = this.g
    if (s.w === w && s.h === h)
      return s
    if (s.tex) {
      g.deleteTexture(s.tex)
      g.deleteFramebuffer(s.fb)
    }
    s.w = w
    s.h = h
    s.tex = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, s.tex)
    g.texStorage2D(g.TEXTURE_2D, 1, g.RGBA8, w, h)
    for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]])
      g.texParameteri(g.TEXTURE_2D, k, v)
    s.fb = g.createFramebuffer()
    g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
    g.framebufferTexture2D(g.FRAMEBUFFER, g.COLOR_ATTACHMENT0, g.TEXTURE_2D, s.tex, 0)
    g.bindFramebuffer(g.FRAMEBUFFER, null)
    return s
  }
  draw(look, sun, c, dt) {
    const o = this.o, g = this.g, on = o.now.aurora
    this.t += dt
    this.drawn = 0
    if (!o.ok(this.pm) || !o.ok(this.pl) || !o.ok(this.pp) || on < 0.005)
      return
    const cut = [2, 3, 4][o.tier]
    const l = Math.hypot(...c.eye), near = step(Math.log(1.5), Math.log(7), Math.log(o.zoom)), hx = Math.hypot(o.w, o.h) / 2 / c.F
    for (const [i, s] of this.maps.entries()) {
      if (dot(s.m, sun) > 0.56)
        continue
      const a = Math.acos(clamp(dot(s.m, c.eye) / l, -1, 1))
      if (a > Math.acos(1 / l) + 0.31 + 34 * RAD)
        continue // in the light of its summer, or behind the globe
      if (o.zoom > 3 && Math.atan2(Math.sin(34 * RAD), 1) && a > 34 * RAD + 1.35 && hx < 0.5)
        continue
      const n = dot(sun, s.m), A = unit([-sun[0] + s.m[0] * n, -sun[1] + s.m[1] * n, -sun[2] + s.m[2] * n]), B = cross(s.m, A)
      this.room(s, near > 0.35 && o.tier < 2 ? (o.tier ? 1536 : 2048) : 1024)
      if (this.t - s.at > (o.tier ? 0.06 : 0.03) || s.at < 0 || s.at > this.t) {
        s.at = this.t
        g.bindFramebuffer(g.FRAMEBUFFER, s.fb)
        g.viewport(0, 0, s.n, s.n)
        g.disable(g.DEPTH_TEST)
        g.disable(g.BLEND)
        g.useProgram(this.pm)
        const u = this.pm.u
        g.activeTexture(g.TEXTURE0)
        g.bindTexture(g.TEXTURE_3D, this.dust)
        g.uniform1i(u.uDust, 0)
        g.uniform1f(u.uN, s.n)
        g.uniform1f(u.uT, this.t)
        g.uniform1f(u.uSeed, i * 17.3)
        g.uniform2f(u.uDark, i ? 0.10 : 0.02, i ? -0.09 : -0.17) /* the southern oval lies nearer to the light, so it shows in the dusk too */
        g.uniform3fv(u.uM, s.m)
        g.uniform3fv(u.uA, A)
        g.uniform3fv(u.uB, B)
        g.uniform3fv(u.uSun, sun)
        g.bindVertexArray(this.tri)
        g.drawArrays(g.TRIANGLES, 0, 3)
        g.bindFramebuffer(g.FRAMEBUFFER, null)
        g.activeTexture(g.TEXTURE0)
        g.bindTexture(g.TEXTURE_2D, s.tex)
        g.generateMipmap(g.TEXTURE_2D)
      }
      const q = this.sheet(Math.ceil(o.cv.width / cut), Math.ceil(o.cv.height / cut))
      g.disable(g.DEPTH_TEST)
      g.enable(g.BLEND)
      g.blendFunc(g.ONE, g.ONE)
      g.bindFramebuffer(g.FRAMEBUFFER, q.fb)
      g.viewport(0, 0, q.w, Math.round(o.H / cut))
      if (!this.drawn) {
        g.clearColor(0, 0, 0, 0)
        g.clear(g.COLOR_BUFFER_BIT)
      }
      g.useProgram(this.pl)
      const u = this.pl.u
      look(u)
      g.activeTexture(g.TEXTURE0)
      g.bindTexture(g.TEXTURE_2D, s.tex)
      g.uniform1i(u.uMap, 0)
      g.uniform3fv(u.uM, s.m)
      g.uniform3fv(u.uA, A)
      g.uniform3fv(u.uB, B)
      g.uniform2f(u.uC, o.cv.width / 2 / cut, o.H / 2 / cut)
      g.uniform1f(u.uF, (c.F * o.dpr) / cut)
      g.uniform1f(u.uN, s.n)
      g.uniform1f(u.uOn, on * (1.15 - 0.2 * near))
      g.uniform2f(u.uH, 0.0157, 0.0157 + 0.026 + 0.014 * near)
      g.uniform1f(u.uSoft, 0.5 * (1 - near))
      g.bindVertexArray(this.tri)
      g.drawArrays(g.TRIANGLES, 0, 3)
      this.drawn++
      g.bindFramebuffer(g.FRAMEBUFFER, o.fb)
    }
    g.viewport(0, 0, o.cv.width, o.H)
    if (this.drawn) {
      g.activeTexture(g.TEXTURE0)
      g.bindTexture(g.TEXTURE_2D, this.soft.tex)
      g.useProgram(this.pp)
      g.uniform1i(this.pp.u.uMap, 0)
      g.uniform2f(this.pp.u.uC, o.cv.width, o.cv.height)
      g.bindVertexArray(this.tri)
      g.drawArrays(g.TRIANGLES, 0, 3)
    }
    g.disable(g.BLEND)
  }
}
