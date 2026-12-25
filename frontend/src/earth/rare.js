// Rare things: red sprites, which stand over a thunderstorm for a blink after a strong flash, and meteors. Both only where it is night.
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
const CAM = `uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; vec4 see(vec3 p){p-=uEye;float w=dot(p,uD);return vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);}
`
// A sprite: a row of glowing columns, wide and red on top, thin violet threads below
const SPRITE_VS = (L) => L + CAM + `layout(location=0) in vec2 a; uniform vec3 uP; uniform float uLow, uHigh, uWide; out vec2 vB; void main(){vec3 s=normalize(cross(uP,uEye-uP));vB=a;gl_Position=see(uP*(1.+uLow+uHigh*(a.y*.5+.5))+s*a.x*uWide);}`
const SPRITE_FS = (L) => L + `in vec2 vB; out vec4 o; uniform float uSeed, uLit, uPx, uAge;
float h(float x){return fract(sin(x*91.345+uSeed*7.13)*47453.5);} float n(float x,float s){float i=floor(x),f=x-i;f=f*f*(3.-2.*f);return mix(h(i+s),h(i+1.+s),f);}
void main(){float y=vB.y*.5+.5, red=0., low=0.; for(int k=0;k<7;k++){float z=float(k),c=(z-3.)*.235+(h(z)-.5)*.13,on=step(.22,h(z+20.)),top=.80+.17*h(z+40.)-.05*abs(z-3.),x=abs(vB.x-c-(n(y*4.,z*9.)-.5)*.07);
    float up=max(y-.52,0.), head=smoothstep(.36,.52,y)*exp(-up*4.6)*(1.-smoothstep(top-.22,top,y)), w=max(.022+.20*up,uPx*1.2); red+=on*head*exp(-x*x/(w*w))*(.62+.38*n((vB.x-c)*70.,z*5.));
    for(int j=0;j<3;j++){float q=float(j)-1.,t=abs(vB.x-c-q*(.62-y)*.13-(n(y*11.,z*9.+q*3.+5.)-.5)*.05),v=max(.011,uPx);low+=on*.5*exp(-t*t/(v*v))*smoothstep(.05,.40,y)*(1.-smoothstep(.56,.68,y));}}
  float halo=exp(-vB.x*vB.x*3.2)*smoothstep(.30,.80,y)*(1.-smoothstep(.80,1.,y))*.22, down=smoothstep(0.,.35,uAge); vec3 c=vec3(1.,.16,.13)*(red*.90+halo)+mix(vec3(1.,.20,.24),vec3(.46,.24,1.),smoothstep(.55,.15,y))*low*down*.8;
  o=vec4(c*uLit*smoothstep(1.,.75,abs(vB.x)),0.);}`
// A meteor: a bright head and a tail that cools behind it
const FALL_VS = (L) => L + CAM + `layout(location=0) in vec2 a; uniform vec3 uA, uB; uniform vec4 uS; uniform vec2 uHalf; uniform float uWide; out vec2 vT;
vec3 at(float s){return (uA*cos(s*uS.z)+uB*sin(s*uS.z))*(1.+mix(uS.w,uS.w*.38,s));}
void main(){float s=mix(uS.x,uS.y,a.x);vec4 c=see(at(s)),e=see(at(s+.01));vec2 t=(e.xy/e.w-c.xy/c.w)*uHalf;t=length(t)>1e-5?normalize(t):vec2(1.,0.);c.xy+=(vec2(-t.y,t.x)*a.y+t*max(a.x-.96,0.)*18.)*uWide/uHalf*c.w;gl_Position=c.w<uK.z?vec4(2.,2.,2.,1.):c;vT=vec2(a.x,a.y);}`
const FALL_FS = (L) => L + `in vec2 vT; out vec4 o; uniform float uLit; void main(){float s=vT.x,x=abs(vT.y),core=exp(-x*x*mix(15.,7.,s)),head=smoothstep(.80,.99,s); vec3 c=mix(vec3(1.,.42,.16),vec3(.55,1.,.80),smoothstep(.25,.80,s)); c=mix(c,vec3(1.),head*.85);
  o=vec4(c*(core*(.95*pow(s,1.7)+.9*head)+exp(-x*x*2.6)*head*.45)*uLit*smoothstep(1.,.96,s)*(1.-smoothstep(.8,1.,x)),0.);}`
export class Rare {
  constructor(globe, lib) {
    this.o = globe
    const g = (this.g = globe.g)
    this.ps = globe.prog(SPRITE_VS(lib), SPRITE_FS(lib))
    this.pf = globe.prog(FALL_VS(lib), FALL_FS(lib))
    this.quad = globe.vao(new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), 2)
    const w = []
    for (let i = 0; i <= 48; i++)
      w.push(i / 48, -1, i / 48, 1)
    this.way = globe.vao(new Float32Array(w), 2)
    this.t = 0
    this.nextFall = 14 + Math.random() * 20
    this.nextSprite = 8
    this.sprite = this.fall = null
  }
  /** A sprite over a storm that has just struck. */
  strike(s) {
    this.sprite = { p: s.p, t0: this.t + 0.06, seed: Math.random() * 60 }
    this.nextSprite = this.t + 70 + Math.random() * 90
  }
  /** A meteor somewhere in sight on the night side: over the ground or beside the edge of the globe. */
  drop(sun) {
    const o = this.o
    for (let i = 0; i < 24; i++) {
      const p = o.under((Math.random() - 0.5) * o.w * 0.8, (Math.random() - 0.35) * o.h * 0.8)
      if (!p || dot(p, sun) > -0.06)
        continue
      const A = unit(p), r = [Math.random() - 0.5, Math.random() - 0.5, Math.random() - 0.5], B = unit(cross(A, r))
      const k = 1 / Math.sqrt(clamp(o.zoom, 1, 9))
      this.fall = { A, B, t0: this.t, life: 1.25 + Math.random() * 0.7, arc: (0.30 + Math.random() * 0.20) * k, high: 0.045 * k, big: 0.75 + Math.random() * 0.5 }
      return true
    }
    return false
  }
  live(dt, sun) {
    this.t += dt
    const t = this.t, o = this.o
    if (o.now.weather < 0.5)
      return
    if (t > this.nextFall) {
      this.nextFall = t + (this.drop(sun) ? 45 + Math.random() * 65 : 4)
    } // about once in a minute and a quarter, and never two at once
    if (t > this.nextSprite && !this.sprite && o.zoom > 2.6) {
      const s = o.weather.storms.find((s) => !s.twist && s.lit > 0.75 && s.k > 0.9 && dot(s.p, sun) < -0.08)
      if (s)
        this.strike(s)
    }
    if (this.sprite && t > this.sprite.t0 + 0.85)
      this.sprite = null
    if (this.fall && t > this.fall.t0 + this.fall.life + 0.5)
      this.fall = null
  }
  draw(look) {
    const o = this.o, g = this.g, on = o.now.weather, c = o.eye
    if (on < 0.01 || (!this.sprite && !this.fall))
      return
    g.enable(g.DEPTH_TEST)
    g.depthMask(false)
    g.enable(g.BLEND)
    g.blendFunc(g.ONE, g.ONE)
    const s = this.sprite, a = s ? this.t - s.t0 : -1
    if (s && a > 0 && o.ok(this.ps)) {
      const high = o.weather.high()
      const tall = high * 4.2
      const wide = tall * 0.62
      const far = Math.hypot(...s.p.map((x, i) => x - c.eye[i]))
      const px = (wide * c.F * o.dpr) / far
      const u = this.ps.u
      g.useProgram(this.ps)
      look(u)
      g.uniform3fv(u.uP, s.p)
      g.uniform1f(u.uLow, high * 1.3)
      g.uniform1f(u.uHigh, tall)
      g.uniform1f(u.uWide, wide)
      g.uniform1f(u.uSeed, s.seed)
      g.uniform1f(u.uPx, clamp(1 / px, 0.004, 0.2))
      g.uniform1f(u.uAge, a)
      g.uniform1f(u.uLit, on * step(0, 0.05, a) * Math.exp(-Math.max(a - 0.12, 0) * 5.2) * 0.95)
      g.bindVertexArray(this.quad)
      g.drawArrays(g.TRIANGLE_STRIP, 0, 4)
    }
    const f = this.fall
    if (f && o.ok(this.pf)) {
      const k = (this.t - f.t0) / f.life, head = Math.min(k, 1), tail = clamp(k - 0.42, 0, 0.98), u = this.pf.u
      if (head > tail) {
        g.useProgram(this.pf)
        look(u)
        g.uniform3fv(u.uA, f.A)
        g.uniform3fv(u.uB, f.B)
        g.uniform4f(u.uS, tail, head, f.arc, f.high)
        g.uniform2f(u.uHalf, o.cv.width / 2, o.H / 2)
        g.uniform1f(u.uWide, 4.8 * f.big * o.dpr)
        g.uniform1f(u.uLit, on * step(0, 0.12, k) * (1 - step(0.86, 1.36, k)))
        g.bindVertexArray(this.way)
        g.drawArrays(g.TRIANGLE_STRIP, 0, 98)
      }
    }
    g.depthMask(true)
    g.disable(g.BLEND)
  }
}
