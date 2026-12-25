// The sea: shallow and deep, plankton in bloom, drifting ice. Depth is true; plankton and ice are true for the month (NASA MODIS, NSIDC), the floes and the threads of a bloom are made up.
export const SEA = `
uniform sampler2D uDp, uSeA, uSeB; uniform vec4 uSe;   // how far to the next month, ice, plankton and depth, drift
float hs(vec2 p){vec3 q=fract(vec3(p.xyx)*.1031);q+=dot(q,q.yzx+33.33);return fract((q.x+q.y)*q.z);}
float vn(vec2 p){vec2 i=floor(p),f=p-i;f=f*f*(3.-2.*f);return mix(mix(hs(i),hs(i+vec2(1,0)),f.x),mix(hs(i+vec2(0,1)),hs(i+vec2(1,1)),f.x),f.y);}
vec2 vn2(vec2 p){return vec2(vn(p),vn(p.yx+vec2(41.3,17.9)))-.5;}
// Floes: how much of a point is ice. c: share of ice here, w: a point of the screen in floes. Most cracks are frozen shut, a few stand open
float floes(vec2 p, float c, float w){
  p+=vn2(p*.9)*.95+vn2(p*2.9)*.34; vec2 i=floor(p),f=p-i;float a=9.,b=9.;vec2 id=i,ib=i; for(int y=-1;y<2;y++)for(int x=-1;x<2;x++){vec2 o=vec2(x,y),n=i+o,d=o+.08+.84*vec2(hs(n),hs(n+37.))-f;float e=dot(d,d);if(e<a){b=a;ib=id;a=e;id=n;}else if(e<b){b=e;ib=n;}}
  float e=(sqrt(b)-sqrt(a))*.5, wide=hs(id+ib), pack=smoothstep(.45,.97,c), g=mix(.10+.22*wide,.055*smoothstep(.45,1.,wide),pack);
  return mix(.72,1.,hs(id+19.))*(1.-min(1.,g/max(w,.01))*(1.-smoothstep(g-w*.7,g+w*.7+.03,e)))*smoothstep(-.12,.12,c*1.3-hs(id+71.));
}
vec3 plume; float shelf, abyss, near;   // near: ice around, open water between the floes too
// The share of ice; also leaves the light of the plankton and the depth
float ocean(vec3 d, vec2 um, float px, float pk){
  float lo=log2(px*1024./6.2831853); vec2 sw=vec2(textureLod(uSky,um*vec2(5.,2.5)+uSe.w*.6,max(lo+4.3,0.)).r,textureLod(uSky,um*vec2(5.,2.5)+vec2(.37,.21)-uSe.w*.5,max(lo+4.3,0.)).r)-.3, at=um+sw*vec2(.010,.012)*uSe.z;
  vec2 m=mix(textureLod(uSeA,at,max(lo,0.)).rg,textureLod(uSeB,at,max(lo,0.)).rg,uSe.x); float dp=textureLod(uDp,um,max(lo+1.08,0.)).r;
  float th=textureLod(uSky,um*vec2(14.,7.)+sw*.30+uSe.w,max(lo+5.8,0.)).r, b=smoothstep(.43,.86,m.r)*(.40+1.7*th); plume=mix(vec3(.10,.62,.66),vec3(.20,.74,.46),smoothstep(.62,.95,m.r))*b*uSe.z; shelf=smoothstep(.62,.93,dp)*uSe.z; abyss=smoothstep(.36,.14,dp)*uSe.z;
  float c0=mix(textureLod(uSeA,um,max(lo,0.)).g,textureLod(uSeB,um,max(lo,0.)).g,uSe.x); near=0.; if(c0*uSe.y<.004)return 0.; near=smoothstep(.04,.45,c0)*uSe.y; float s=sign(d.z),r=uSe.w*2.2*s; vec2 p=mat2(cos(r),sin(r),-sin(r),cos(r))*d.xy*6371.;
  c0+=((vn(p/210.)-.5)*.55+(vn(p/70.)-.5)*.40*smoothstep(35.,12.,pk))*4.*c0*(1.-c0); float c=smoothstep(.10,.80,c0)*uSe.y; if(c<.004)return 0.;
  float o=c; int n=uSe.y>.001?3:0;   // the count comes from a uniform on purpose: a fixed one is unrolled and the program takes twice as long to build
  for(int j=0;j<n;j++){float k=j==0?170.:j==1?41.:9.5,w=pk/k,on=smoothstep(.15,.06,w);if(on<.01)break;float f=floes(p/k+float(j)*9.,max(c,j==0?0.:j==1?.40:.55),w);o=j==0?mix(o,f,on*.92):o*mix(1.,f,on*(j==1?.70:.55));}
  return clamp(o,0.,1.)*(.80+.55*textureLod(uSky,p*.00021+.5,max(lo+1.,0.)).r);
}
`
export class Sea {
  constructor(globe, dir) {
    this.o = globe
    this.g = globe.g
    this.dir = dir
    this.t = 0
    this.months = new Map()
    const g = this.g
    this.none = this.tex(g.RG, g.RG8, 1, 1, new Uint8Array([60, 0]))
    this.flat = this.tex(g.RED, g.R8, 1, 1, new Uint8Array([110]))
    this.k = 0
    globe.weather.load('s_d.webp').then((b) => globe.later(() => {
      this.depth = this.tex(g.RED, g.R8, b.w, b.h, b.a)
      globe.dirty = true
    })).catch((e) => console.error('depth', e))
  }
  tex(f, inner, w, h, a) {
    const g = this.g, t = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
    g.texImage2D(g.TEXTURE_2D, 0, inner, w, h, 0, f, g.UNSIGNED_BYTE, a)
    g.generateMipmap(g.TEXTURE_2D)
    for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR_MIPMAP_LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.REPEAT], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]])
      g.texParameteri(g.TEXTURE_2D, k, v)
    return t
  }
  month(m) {
    const have = this.months.get(m)
    if (have)
      return have.t
    const g = this.g, s = { t: null }
    this.months.set(m, s)
    this.o.weather.load(`s_${String(m + 1).padStart(2, '0')}.webp`).then((b) => {
      const h = b.h / 2, n = b.w * h, a = new Uint8Array(n * 2)
      for (let i = 0; i < n; i++) {
        a[i * 2] = b.a[i]
        a[i * 2 + 1] = b.a[n + i]
      }
      this.o.later(() => {
        s.t = this.tex(g.RG, g.RG8, b.w, h, a)
        this.o.dirty = true
      })
    }).catch((e) => console.error('sea', e))
    return null
  }
  bind(u, dt) {
    const g = this.g
    const n = this.o.now
    const d = this.o.date()
    const pos = d.getUTCMonth() + (d.getUTCDate() - 15 + d.getUTCHours() / 24) / 30.5 + 12
    const a = Math.floor(pos)
    const A = this.month(a % 12)
    const B = this.month((a + 1) % 12)
    this.t += dt
    const ready = A && B && this.depth
    if (ready && this.k < 1) {
      this.k = Math.min(1, this.k + dt * 1.5 + (this.o.still ? 1 : 0))
      this.o.dirty = true
    }
    ;
    [[10, this.depth || this.flat, u.uDp], [11, A || this.none, u.uSeA], [12, B || this.none, u.uSeB]].forEach(([i, t, l]) => {
      g.activeTexture(g.TEXTURE0 + i)
      g.bindTexture(g.TEXTURE_2D, t)
      g.uniform1i(l, i)
    })
    g.uniform4f(u.uSe, pos - a, n.ice * this.k, this.k, this.t * 0.00022)
  }
}
