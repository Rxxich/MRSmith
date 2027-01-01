// What lies on the ground and belongs to it, drawn on a sheet of the size of the screen before the ground itself: streets, rivers and lakes with their beds, and where woods and fields are. The ground reads the sheet point by point, so all of it gets the same light, the same shadows and the same slopes, and nothing floats above the relief.
// First layer: streets by day, how well the land cover is known (and above one half: how far the city is seen as it really is), water, how deep the ground is pressed in. Second: the true light of a city, woods, fields, how much is built up. Third: how near the next road is, and the next water.
import { NIGHT, STREET } from './roads.js'
import { CALM } from './volcano.js'
const RAD = Math.PI / 180, SIDE = 256, MANY = 16, KEEP = 48, FACES = 8
/** How far, in kilometres, the ground knows of a road and of a river. */
export const VERGE = 0.9, BANK = 0.8
const step = (a, b, v) => {
  const t = Math.min(1, Math.max(0, (v - a) / (b - a)))
  return t * t * (3 - 2 * t)
}
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2]
const ball = (lon, lat) => {
  const a = lon * RAD, b = lat * RAD, c = Math.cos(b)
  return [c * Math.cos(a), c * Math.sin(a), Math.sin(b)]
}
// The land cover over the true shape of the ground (the vertex program is that of the ground), which also keeps what is behind a mountain from being seen
const LAND = (L) => L + `precision highp sampler2DArray;
in vec2 vS; in vec3 vP, vW; layout(location=0) out vec4 a; layout(location=1) out vec4 b; uniform sampler2DArray uLd, uCt, uFc; uniform vec4 uSq[${MANY}], uBx[${FACES}]; uniform vec2 uBy[${FACES}]; uniform int uN, uM; uniform float uFine;
void main(){
  vec3 n=normalize(vP); vec2 l=vec2(atan(n.y,n.x),asin(clamp(n.z,-1.,1.)))*57.29578; a=b=vec4(0.); float pt=max(length(dFdx(l)),length(dFdy(l)))*.25, lo=max(0.,log2(pt*${SIDE}.)), town=0.; vec2 lx=dFdx(l), ly=dFdy(l);
  for(int i=0;i<uN;i++){vec2 q=(l-uSq[i].xy)*.25; if(min(q.x,q.y)>=0.&&max(q.x,q.y)<1.){float z=mod(uSq[i].z,100.), k=uSq[i].w; q.y=1.-q.y; vec4 t=textureLod(uLd,vec3((q*${SIDE - 2}.+1.)/${SIDE}.,z),lo); a=vec4(0.,k*.5,0.,0.); b=vec4(0.,t.rg,0.); if(uSq[i].z>99.){b.a=textureLod(uCt,vec3(q,z),max(0.,log2(pt*uFine))).r; town=smoothstep(.03,.22,textureLod(uCt,vec3(q,z),log2(uFine/128.)).r)*step(.99,k);} break;}}
  // A city whose picture is there: as it really looks, as far as houses stand near; towards the edge of the picture it gives way to the ground around
  if(town>.0)for(int i=0;i<uM;i++){vec2 q=(l-uBx[i].xy)*uBx[i].zw; float w=1.-length(max(abs(q-.5)*2.-.30,0.))/.70; if(w>0.){w=smoothstep(0.,.62,w)*town*uBy[i].y; if(w*.5+.5>a.g&&w>.004){vec2 s=vec2(uBx[i].z,-uBx[i].w); a.g=.5+.5*w; b.r=textureGrad(uFc,vec3(q.x,1.-q.y,uBy[i].x),lx*s,ly*s).r;}}}
}`
// A river: a band on the ground as wide as the river is there, a little wider than life, and its bed on both sides. What is narrower than a point of the screen only shimmers through
const VS = (L) => L + CALM + `
layout(location=0) in vec2 a; layout(location=1) in vec2 p0; layout(location=2) in float s0; layout(location=3) in vec2 k0; layout(location=4) in vec2 p1; layout(location=5) in float s1; layout(location=6) in vec2 k1;
uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; uniform vec2 uAt; uniform float uSide, uUp, uPix, uFlow; out vec4 vA; out vec4 vB;
void main(){
  gl_Position=vec4(2.,2.,2.,1.); vA=vec4(0.); vB=vec4(0.); if(s0>65500.)return;
  vec3 d0=dir(uAt+p0*uSide), d1=dir(uAt+p1*uSide); if(dot(d0,uEye)<1.004||dot(d1,uEye)<1.004)return;
  float far=max(dot(d0-uEye,uD),.001)*uPix, h0=1.55*10./6371000.*exp2(k0.y*6.75), h1=1.55*10./6371000.*exp2(k1.y*6.75), show=smoothstep(.20,.80,max(h0,h1)*2./far)*uFlow; if(show<.01)return;
  float r0=max(h0,far*.60), r1=max(h1,far*.60), bw=max(max(r0,r1)*1.1,max(far*2.,${(0.28 / 6371).toFixed(9)})), b=max(bw,${(BANK / 6371).toFixed(9)}), R=max(r0,r1)+b; vec3 t=d1-d0; float l=length(t); if(l<1e-8)return; t/=l; vec3 n=normalize(cross(d0,t));
  float al=a.x<.5?-R:l+R; vec3 p=((d0+t*al+n*a.y*R)*(1.+calm(a.x<.5?d0:d1,(a.x<.5?k0.x*k0.x:k1.x*k1.x)*9000./6371000.*uUp))-uEye)*.992; float w=dot(p,uD);
  gl_Position=vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w); vA=vec4(al/far,a.y*R/far,l/far,show); vB=vec4(r0,r1,bw,b)/far;
}`
const FS = (L) => L + `in vec4 vA; in vec4 vB; layout(location=0) out vec4 o; layout(location=2) out vec4 e;
void main(){float r=mix(vB.x,vB.y,clamp(vA.x/max(vA.z,1e-4),0.,1.)), d=length(vec2(max(max(-vA.x,vA.x-vA.z),0.),vA.y)), px=clamp(length(vec2(dFdx(d),dFdy(d))),.4,3.); o=vec4(0.,0.,clamp((r-d)/px+.5,0.,1.)*vA.w,smoothstep(r+vB.z,r*.6,d)*vA.w); e=vec4(0.,clamp(1.-(d-r)/vB.w,0.,1.)*vA.w,0.,0.);}`
// The shore of a lake: on the land side the ground goes down to the water, on the other lies the lake itself. Where a degree ends nothing is drawn
const SHORE = (L) => L + CALM + `
layout(location=0) in vec2 a; layout(location=1) in vec2 p0; layout(location=2) in float s0; layout(location=3) in vec2 k0; layout(location=4) in vec2 p1; layout(location=5) in float s1; layout(location=6) in vec2 k1;
uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; uniform vec2 uAt; uniform float uSide, uUp, uPix, uFlow; out vec4 vA; out vec2 vB;
void main(){
  gl_Position=vec4(2.,2.,2.,1.); vA=vec4(0.); vB=vec2(0.); if(s0>65500.)return;
  vec3 d0=dir(uAt+p0*uSide), d1=dir(uAt+p1*uSide); if(dot(d0,uEye)<1.004||dot(d1,uEye)<1.004)return;
  float far=max(dot(d0-uEye,uD),.001)*uPix, wide=.25/6371.*exp2(k0.y*10.), show=smoothstep(.7,2.,wide/far)*uFlow; if(show<.01)return;
  float bw=max(min(${(0.3 / 6371).toFixed(9)},wide*.4),far*1.6), b=max(bw,${(BANK / 6371).toFixed(9)}), R=b+far*1.5; vec3 t=d1-d0; float l=length(t); if(l<1e-8)return; t/=l; vec3 n=normalize(cross(t,d0));   // n: to the land
  float al=a.x<.5?-R:l+R, y=a.y<0.?-far*1.5:R; vec3 p=((d0+t*al+n*y)*(1.+calm(d0,k0.x*k0.x*9000./6371000.*uUp))-uEye)*.992; float w=dot(p,uD);
  gl_Position=vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w); vA=vec4(al/far,y/far,l/far,show); vB=vec2(bw,b)/far;
}`
const SHORE2 = (L) => L + `in vec4 vA; in vec2 vB; layout(location=0) out vec4 o; layout(location=2) out vec4 e;
void main(){bool on=vA.x>=0.&&vA.x<=vA.z; float d=length(vec2(max(max(-vA.x,vA.x-vA.z),0.),vA.y)), q=on?vA.y:d;
  o=vec4(0.,0.,clamp(.5-q,0.,1.)*vA.w,smoothstep(vB.x,0.,q)*vA.w); e=vec4(0.,clamp(1.-q/vB.y,0.,1.)*vA.w,0.,0.);}`
// The inside of it: three-cornered pieces from one point of the ring to all others. Where an odd number of them lies over a place, it is water
const FILL = (L) => L + CALM + `
layout(location=0) in vec2 a; layout(location=1) in vec2 k0;
uniform vec3 uEye, uR, uV, uD; uniform vec4 uK; uniform vec2 uAt; uniform float uSide, uUp, uPix, uFlow; out float vA;
void main(){
  vec3 d=dir(uAt+a*uSide), p=(d*(1.+calm(d,k0.x*k0.x*9000./6371000.*uUp))-uEye)*.992; float w=dot(p,uD); vA=smoothstep(.7,2.,.25/6371.*exp2(k0.y*10.)/(max(w,.001)*uPix))*uFlow;
  gl_Position=vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w);
}`
const FILL2 = (L) => L + `in float vA; layout(location=0) out vec4 o; layout(location=2) out vec4 e; void main(){o=vec4(0.,0.,vA,vA); e=vec4(0.,vA,0.,0.);}`
// A road by day: a band on the ground as wide as a road is, somewhat wider than life. Narrower than a point of the screen it only gives the point as much as it covers of it, so from afar the net of them melts into the land
const ROAD = (L) => L + CALM + `
layout(location=0) in vec2 a; layout(location=1) in vec2 p0; layout(location=2) in float s0; layout(location=3) in vec2 k0; layout(location=4) in vec2 p1; layout(location=5) in float s1; layout(location=6) in vec2 k1;
uniform vec3 uEye, uR, uV, uD, uSun; uniform vec4 uK; uniform highp sampler2D uMine; uniform vec2 uAt; uniform float uSharp, uRough, uSide, uUp, uPix, uShow, uFade, uBand, uPale; out vec4 vA; out vec2 vB;
void main(){
  gl_Position=vec4(2.,2.,2.,1.); vA=vec4(0.); vB=vec2(1.); if(s0>65500.)return;
  vec3 d0=dir(uAt+p0*uSide), d1=dir(uAt+p1*uSide); if(dot(d0,uEye)<1.004||dot(d1,uEye)<1.004)return;
  float s2=dot(d0,uSun);
  float known=0.; if(uRough>.5){float m0=texelFetch(uMine,ivec2(((uAt+p0*uSide)*57.29578+vec2(180.,90.))*.25),0).r*uSharp, m1=texelFetch(uMine,ivec2(((uAt+p1*uSide)*57.29578+vec2(180.,90.))*.25),0).r*uSharp; if(min(m0,m1)>.99)return; known=smoothstep(.5,1.,a.x<.5?m0:m1);}
  float far=max(dot(d0-uEye,uD),.001)*uPix, h=uBand/6371., r=max(h,far*.55), b=max(${(VERGE / 6371).toFixed(9)},far*2.2), R=max(b,r+far); vec3 t=d1-d0; float l=length(t); if(l<1e-8)return; t/=l; vec3 n=normalize(cross(d0,t));
  float al=a.x<.5?-R:l+R; vec3 p=((d0+t*al+n*a.y*R)*(1.+calm(a.x<.5?d0:d1,(a.x<.5?k0.x*k0.x:k1.x*k1.x)*9000./6371000.*uUp))-uEye)*.992; float w=dot(p,uD), lit=a.x<.5?k0.y:k1.y, day=smoothstep(-.14,.04,s2);
  gl_Position=vec4(dot(p,uR)*uK.x,dot(p,uV)*uK.y,(w*(uK.w+uK.z)-2.*uK.w*uK.z)/(uK.w-uK.z),w); float on=uShow*(1.-known)*mix(1.,smoothstep(.20,.46,lit),uFade);
  vA=vec4(al,a.y*R,l,0.)/far; vA.w=on; vB=vec2(min(1.,h/r)*day*on*uPale,0.); vB.y=b/far;
}`
const ROAD2 = (L) => L + `in vec4 vA; in vec2 vB; uniform float uBand; layout(location=0) out vec4 o; layout(location=2) out vec4 e;
void main(){float d=length(vec2(max(max(-vA.x,vA.x-vA.z),0.),vA.y)), r=max(vB.y*uBand/${VERGE.toFixed(2)},.55), px=clamp(length(vec2(dFdx(d),dFdy(d))),.4,3.); o=vec4(clamp((r-d)/px+.5,0.,1.)*vB.x,0.,0.,0.); e=vec4(clamp(1.-d/vB.y,0.,1.)*vA.w,0.,0.,0.);}`
export class Sheet {
  constructor(globe, lib, ground) {
    this.o = globe
    this.g = globe.g
    this.p = globe.prog(ground, LAND(lib))
    this.r = globe.prog(VS(lib), FS(lib))
    this.b = globe.prog(ROAD(lib), ROAD2(lib))
    this.s = globe.prog(SHORE(lib), SHORE2(lib))
    this.f = globe.prog(FILL(lib), FILL2(lib))
    this.fan = globe.g.createVertexArray()
    this.n = globe.prog(STREET(lib), NIGHT(lib))
    this.squares = new Map() // four degrees each, where there is a file of rivers or of land
    this.k = 0
    this.towns = new Set() // the squares with a picture of their towns (l.json)
    this.faces = [] // cities with a picture of their own (l.json)
    this.sharp = globe.light ? 512 : 1024
    this.fine = globe.tier ? 1024 : 2048
    this.show = new Float32Array(4) // how much of the sheet is believed, and of its look close up
    this.paper = this.array(1, 1, 3)
    this.at = new Float32Array(MANY * 4)
    this.box = new Float32Array(FACES * 4)
    this.lay = new Float32Array(FACES * 2)
  }
  /** The lists of files behind that of the streets in ways.bin: rivers, then land. What is not there counts as asked for already. */
  know(list) {
    const n = 90 * 45, at = Math.ceil(n / 8), there = (k, i) => (list[at * k + (i >> 3)] >> (i & 7)) & 1
    for (let i = 0; i < n; i++)
      if (there(1, i) || there(2, i)) {
        const x = i % 90, y = (i / 90) | 0, w = x * 4 - 180, s = y * 4 - 90
        this.squares.set(x + '_' + y, { w, s, mid: ball(w + 2, s + 2), r: 0.05, k: 0, layer: -1, used: 0, river: !there(1, i), land: !there(2, i) })
      }
  }
  array(w, h, n, levels = 1, kind = this.g.RGBA8) {
    const g = this.g, t = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D_ARRAY, t)
    g.texStorage3D(g.TEXTURE_2D_ARRAY, levels, kind, w, h, n)
    for (const [k, v] of [[g.TEXTURE_MIN_FILTER, levels > 1 ? g.LINEAR_MIPMAP_LINEAR : g.NEAREST], [g.TEXTURE_MAG_FILTER, levels > 1 ? g.LINEAR : g.NEAREST], [g.TEXTURE_WRAP_S, g.CLAMP_TO_EDGE], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]])
      g.texParameteri(g.TEXTURE_2D_ARRAY, k, v)
    return t
  }
  ask(key, id, fine) {
    const o = this.o, w = o.workers.reduce((a, b) => (b.busy < a.busy ? b : a))
    w.busy++
    w.postMessage({ key, dir: o.dir, z: id, fine, light: o.light })
  }
  got(m) {
    const g = this.g, o = this.o, t = this.squares.get(String(m.id).split('/').pop())
    o.later(() => {
      if (m.key === 'face') {
        const q = this.faces[m.id]
        if (!this.skin) {
          this.skin = this.array(this.sharp, this.sharp, FACES, Math.log2(this.sharp) + 1, g.R8)
          if (o.an)
            g.texParameterf(g.TEXTURE_2D_ARRAY, o.an.TEXTURE_MAX_ANISOTROPY_EXT, o.tier ? 2 : 8)
        }
        const have = this.faces.filter((e) => e.layer >= 0)
        if (have.length >= FACES) {
          const old = have.sort((a, b) => a.used - b.used)[0]
          q.layer = old.layer
          Object.assign(old, { layer: -1, k: 0, asked: false })
        }
        else
          q.layer = [...Array(FACES).keys()].find((i) => !have.some((e) => e.layer === i))
        g.activeTexture(g.TEXTURE0)
        g.bindTexture(g.TEXTURE_2D_ARRAY, this.skin)
        g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
        for (const [i, v] of m.parts.entries())
          g.texSubImage3D(g.TEXTURE_2D_ARRAY, i, 0, 0, q.layer, this.sharp >> i, this.sharp >> i, 1, g.RED, g.UNSIGNED_BYTE, v)
      }
      else if (m.key === 'ways') {
        t.buf = g.createBuffer()
        g.bindBuffer(g.ARRAY_BUFFER, t.buf)
        g.bufferData(g.ARRAY_BUFFER, m.data, g.STATIC_DRAW)
        const where = (q) => ({ ...q, mid: ball(q.at[0] + q.side / 2, q.at[1] + q.side / 2), r: q.side * RAD * 0.72 })
        t.rivers = m.squares.map(where)
        if (m.water?.squares.length) {
          t.shore = g.createBuffer()
          g.bindBuffer(g.ARRAY_BUFFER, t.shore)
          g.bufferData(g.ARRAY_BUFFER, m.water.data, g.STATIC_DRAW)
          t.fans = g.createBuffer()
          g.bindVertexArray(this.fan)
          g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, t.fans)
          g.bufferData(g.ELEMENT_ARRAY_BUFFER, m.water.fan, g.STATIC_DRAW)
          g.bindVertexArray(null)
          t.lakes = m.water.squares.map(where)
        }
      }
      else {
        this.land ||= this.array(SIDE, SIDE, MANY, Math.log2(SIDE) + 1)
        const have = [...this.squares.values()].filter((q) => q.layer >= 0)
        if (have.length >= MANY) {
          const old = have.sort((a, b) => a.used - b.used)[0]
          t.layer = old.layer
          Object.assign(old, { layer: -1, k: 0, land: false })
        }
        else
          t.layer = [...Array(MANY).keys()].find((i) => !have.some((q) => q.layer === i))
        g.activeTexture(g.TEXTURE0)
        g.bindTexture(g.TEXTURE_2D_ARRAY, this.land)
        g.pixelStorei(g.UNPACK_ALIGNMENT, 1)
        g.texSubImage3D(g.TEXTURE_2D_ARRAY, 0, 0, 0, t.layer, SIDE, SIDE, 1, g.RGBA, g.UNSIGNED_BYTE, m.land)
        g.generateMipmap(g.TEXTURE_2D_ARRAY)
        t.town = m.towns.length > 0
        if (t.town) {
          this.city ||= this.array(this.fine, this.fine, MANY, Math.log2(this.fine) + 1, g.R8)
          g.bindTexture(g.TEXTURE_2D_ARRAY, this.city)
          for (const [i, v] of m.towns.entries())
            g.texSubImage3D(g.TEXTURE_2D_ARRAY, i, 0, 0, t.layer, this.fine >> i, this.fine >> i, 1, g.RED, g.UNSIGNED_BYTE, v)
        }
      }
      o.dirty = true
    })
  }
  /** The sheet itself, as large as the screen. */
  size(w, h) {
    const g = this.g
    if (this.w === w && this.h === h)
      return
    if (this.fb) {
      g.deleteFramebuffer(this.fb)
      g.deleteRenderbuffer(this.deep)
    }
    g.deleteTexture(this.paper)
    Object.assign(this, { w, h, was: null, paper: this.array(w, h, 3), fb: g.createFramebuffer(), deep: g.createRenderbuffer() })
    g.bindFramebuffer(g.FRAMEBUFFER, this.fb)
    for (const i of [0, 1, 2])
      g.framebufferTextureLayer(g.FRAMEBUFFER, g.COLOR_ATTACHMENT0 + i, this.paper, 0, i)
    g.bindRenderbuffer(g.RENDERBUFFER, this.deep)
    g.renderbufferStorage(g.RENDERBUFFER, g.DEPTH24_STENCIL8, w, h)
    g.framebufferRenderbuffer(g.FRAMEBUFFER, g.DEPTH_STENCIL_ATTACHMENT, g.RENDERBUFFER, this.deep)
  }
  /** Lakes: what is broad enough to be seen from here. First the insides are counted out, then painted, then come the shores. */
  lakes(look, c, list) {
    const o = this.o, g = this.g, roads = o.roads, km = (c.D * 6371) / (c.F * o.dpr), least = Math.max(0, Math.min(15, Math.ceil(1.5 * Math.log2((0.7 * km) / 0.25)))), near = []
    for (const t of list)
      for (const q of t.lakes || [])
        if (q.ends[least][1] && dot(q.mid, c.eye) > 1.006 && roads.sees(c, q.mid, q.r))
          near.push([t, q])
    if (!near.length)
      return
    const begin = (p) => {
      g.useProgram(p)
      look(p.u)
      o.fire.calm(p.u)
      g.uniform1f(p.u.uUp, o.up)
      g.uniform1f(p.u.uPix, 1 / (c.F * o.dpr))
      return p.u
    }
    let u = begin(this.f)
    g.bindVertexArray(this.fan)
    g.enableVertexAttribArray(0)
    g.enableVertexAttribArray(1)
    g.enable(g.STENCIL_TEST)
    g.stencilMask(1)
    for (const [t, q] of near) {
      g.bindBuffer(g.ARRAY_BUFFER, t.shore)
      g.bindBuffer(g.ELEMENT_ARRAY_BUFFER, t.fans)
      g.vertexAttribPointer(0, 2, g.UNSIGNED_SHORT, true, 8, 0)
      g.vertexAttribPointer(1, 2, g.UNSIGNED_BYTE, true, 8, 6)
      g.uniform2f(u.uAt, q.at[0] * RAD, q.at[1] * RAD)
      g.uniform1f(u.uSide, q.side * RAD)
      g.uniform1f(u.uFlow, t.flow || 0)
      g.disable(g.DEPTH_TEST)
      g.colorMask(false, false, false, false)
      g.stencilFunc(g.ALWAYS, 0, 1)
      g.stencilOp(g.KEEP, g.KEEP, g.INVERT)
      g.drawElements(g.TRIANGLES, q.ends[least][1], g.UNSIGNED_INT, q.from * 4)
      g.enable(g.DEPTH_TEST)
      g.colorMask(true, true, true, true)
      g.stencilFunc(g.NOTEQUAL, 0, 1)
      g.stencilOp(g.KEEP, g.ZERO, g.ZERO)
      g.drawElements(g.TRIANGLES, q.ends[least][1], g.UNSIGNED_INT, q.from * 4)
    }
    g.disable(g.STENCIL_TEST)
    u = begin(this.s)
    roads.strips()
    for (const [t, q] of near) {
      g.bindBuffer(g.ARRAY_BUFFER, t.shore)
      g.uniform1f(u.uFlow, t.flow || 0)
      roads.lines(u, { at: q.at, side: q.side, k: [[q.first, q.ends[least][0]]] }, 0)
    }
  }
  /** Before the ground: jobs are the pieces of ground in sight. Drawn only when something has changed. */
  draw(look, sun, c, dt, jobs, net) {
    const o = this.o, g = this.g, roads = o.roads, z = Math.log(o.zoom)
    this.show[0] = 0
    if (o.p !== o.full || o.zoom < 2.3 || !o.ok(this.p) || !o.ok(this.r) || !o.ok(this.b) || !o.ok(this.s) || !o.ok(this.f) || !o.ok(this.n) || !o.ok(roads.p))
      return
    if (this.k < 1) {
      this.k = Math.min(1, this.k + dt * 1.5 + (o.still ? 1 : 0))
      o.dirty = true
    }
    const near = step(Math.log(13.5), Math.log(23), z) * o.now.life, from = ball(o.lon, o.lat), list = []
    this.show.set([this.k, near, roads.now.length ? 1 : 0, o.now.road])
    if (o.zoom > 6) {
      const seen = []
      for (const [id, t] of this.squares) {
        const d = dot(t.mid, from)
        if (d > 0.97 && roads.sees(c, t.mid, t.r))
          seen.push([id, t, d])
      }
      seen.sort((a, b) => b[2] - a[2])
      this.clock = (this.clock || 0) + 1
      for (const [n, [id, t]] of seen.entries()) {
        t.used = this.clock - n / 1000
        if (!t.river && o.now.road > 0.01) {
          t.river = true
          this.ask('ways', 'rv/' + id)
        }
        if (!t.land && o.zoom > 11 && n < MANY) {
          t.land = true
          this.ask('land', id, this.towns.has(id) ? this.fine : 0)
        }
        if (t.layer >= 0 && t.k < 1) {
          t.k = Math.min(1, t.k + dt * 1.4 + (o.still ? 1 : 0))
          o.dirty = true
        }
        if (t.rivers && !(t.flow >= 1)) {
          t.flow = Math.min(1, (t.flow || 0) + dt * 1.4 + (o.still ? 1 : 0))
          o.dirty = true
        }
        list.push(t)
      }
      for (const [i, q] of this.faces.entries()) {
        q.near = dot(q.mid, from)
        if (q.near < 0.985 || !roads.sees(c, q.mid, q.r))
          continue
        q.used = this.clock + q.near
        if (!q.asked && o.zoom > 9) {
          q.asked = true
          this.ask('face', i, this.sharp)
        }
        if (q.layer >= 0 && q.k < 1) {
          q.k = Math.min(1, q.k + dt * 1.4 + (o.still ? 1 : 0))
          o.dirty = true
        }
      }
      const have = [...this.squares.values()].filter((t) => t.buf && t.used <= this.clock - 1)
      if (have.length > KEEP) { // out of sight
        const t = have.sort((a, b) => a.used - b.used)[0]
        for (const b of [t.buf, t.shore, t.fans])
          if (b)
            g.deleteBuffer(b)
        Object.assign(t, { buf: null, shore: null, fans: null, rivers: null, lakes: null, river: false, flow: 0 })
      }
    }
    const w = o.cv.width, h = o.H, key = [w, o.cv.height, h, o.up, o.now.road, near, ...c.eye, ...c.Z, ...sun.map((v) => v.toFixed(4)), roads.now.map((e) => e[0] + e[1].k), roads.far?.buf ? 1 : 0, list.map((t) => `${t.w}${t.s}${t.k}${t.flow}`), this.faces.map((q) => (q.layer < 0 ? '' : q.k)).join(''), jobs.map((j) => j.key + j.mix + j.a + j.b)].join()
    this.size(w, o.cv.height)
    if (key === this.was)
      return
    this.was = key
    g.bindFramebuffer(g.FRAMEBUFFER, this.fb)
    const [A, B, C] = [0, 1, 2].map((i) => g.COLOR_ATTACHMENT0 + i)
    g.drawBuffers([A, B, C])
    g.viewport(0, 0, w, h)
    g.clearColor(0, 0, 0, 0)
    g.disable(g.BLEND)
    g.enable(g.DEPTH_TEST)
    g.depthMask(true)
    g.clearStencil(0)
    g.stencilMask(1)
    g.clear(g.COLOR_BUFFER_BIT | g.DEPTH_BUFFER_BIT | g.STENCIL_BUFFER_BIT)
    g.drawBuffers([A, B, g.NONE])
    let u = this.p.u
    g.useProgram(this.p)
    look(u)
    o.fire.calm(u)
    g.uniform1f(u.uUp, o.up)
    g.uniform1f(u.uGrid, net.k)
    const laid = list.filter((t) => t.layer >= 0).slice(0, MANY)
    laid.forEach((t, i) => this.at.set([t.w, t.s, t.layer + (t.town ? 100 : 0), t.k], i * 4))
    g.uniform4fv(u['uSq[0]'], this.at)
    g.uniform1i(u.uN, near > 0 ? laid.length : 0)
    const shown = this.faces.filter((q) => q.layer >= 0)
    shown.forEach((q, i) => {
      this.box.set([q.w, q.s, 1 / q.dx, 1 / q.dy], i * 4)
      this.lay.set([q.layer, q.k], i * 2)
    })
    g.uniform4fv(u['uBx[0]'], this.box)
    g.uniform2fv(u['uBy[0]'], this.lay)
    g.uniform1i(u.uM, near > 0 ? shown.length : 0)
    g.uniform1i(u.uFc, 3)
    g.activeTexture(g.TEXTURE3)
    g.bindTexture(g.TEXTURE_2D_ARRAY, this.skin || (this.none ||= this.array(1, 1, 1)))
    g.uniform1i(u.uLd, 0)
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D_ARRAY, this.land || this.paper)
    if (!this.land)
      g.bindTexture(g.TEXTURE_2D_ARRAY, (this.none ||= this.array(1, 1, 1)))
    g.uniform1i(u.uCt, 1)
    g.uniform1f(u.uFine, this.fine)
    g.activeTexture(g.TEXTURE1)
    g.bindTexture(g.TEXTURE_2D_ARRAY, this.city || (this.none ||= this.array(1, 1, 1)))
    g.activeTexture(g.TEXTURE0)
    g.uniform1i(u.hA, 2)
    g.uniform1i(u.hB, 5)
    g.bindVertexArray(net.v)
    for (const j of jobs) {
      g.uniform4fv(u.uBox, j.box)
      g.uniform4fv(u.uA, j.a)
      g.uniform4fv(u.uB, j.b)
      g.uniform1f(u.uMix, j.mix)
      g.activeTexture(g.TEXTURE2)
      g.bindTexture(g.TEXTURE_2D, j.hA)
      g.activeTexture(g.TEXTURE5)
      g.bindTexture(g.TEXTURE_2D, j.hB)
      g.drawElements(g.TRIANGLES, net.n, g.UNSIGNED_SHORT, 0)
    }
    g.depthMask(false)
    g.enable(g.BLEND)
    g.drawBuffers([A, g.NONE, C])
    g.blendEquation(g.MAX)
    g.blendFunc(g.ONE, g.ONE)
    this.lakes(look, c, list)
    g.useProgram(this.r)
    u = this.r.u
    look(u)
    o.fire.calm(u)
    g.uniform1f(u.uUp, o.up)
    g.uniform1f(u.uPix, 1 / (c.F * o.dpr))
    roads.strips()
    for (const t of list)
      if (t.rivers) {
        g.bindBuffer(g.ARRAY_BUFFER, t.buf)
        g.uniform1f(u.uFlow, t.flow || 0)
        for (const q of t.rivers)
          if (roads.sees(c, q.mid, q.r))
            for (const i of [0, 1, 2])
              roads.lines(u, q, i)
      }
    roads.draw(look, sun, c, dt, 1)
    roads.draw(look, sun, c, dt, 2)
    g.blendEquation(g.FUNC_ADD)
    g.disable(g.BLEND)
    g.depthMask(true)
    g.drawBuffers([A, B, C])
    g.activeTexture(g.TEXTURE0)
    g.bindFramebuffer(g.FRAMEBUFFER, o.fb)
    g.viewport(0, 0, o.cv.width, o.H)
  }
  /** Its programs for the globe to use once ahead of time, in the very shape they are used in later: [program, vertices, draw, what is painted on]. */
  cold() {
    const g = this.g, strip = this.o.roads.dummy(), fan = g.createVertexArray(), all = [0, 1, 2].map((i) => g.COLOR_ATTACHMENT0 + i)
    g.bindVertexArray(fan)
    g.bindBuffer(g.ARRAY_BUFFER, g.createBuffer())
    g.bufferData(g.ARRAY_BUFFER, 64, g.STATIC_DRAW)
    for (const [i, kind, at] of [[0, g.UNSIGNED_SHORT, 0], [1, g.UNSIGNED_BYTE, 6]]) {
      g.enableVertexAttribArray(i)
      g.vertexAttribPointer(i, 2, kind, true, 8, at)
    }
    g.bindVertexArray(null)
    const use = (n, draw) => () => {
      this.size(this.o.cv.width, this.o.cv.height)
      this.was = null
      g.bindFramebuffer(g.FRAMEBUFFER, this.fb)
      g.drawBuffers(all.map((a, i) => (n & (1 << i) ? a : g.NONE)))
      draw()
      g.drawBuffers(all)
      g.bindFramebuffer(g.FRAMEBUFFER, this.o.fb)
    }
    const lines = use(5, () => g.drawArraysInstanced(g.TRIANGLE_STRIP, 0, 4, 1))
    return [...[this.b, this.n, this.r, this.s].map((p) => [p, strip, lines, g.ONE, g.MAX]), [this.f, fan, use(5, () => g.drawArrays(g.TRIANGLES, 0, 3)), g.ONE, g.MAX]]
  }
  bind(u) {
    const g = this.g
    g.activeTexture(g.TEXTURE0 + 12)
    g.bindTexture(g.TEXTURE_2D_ARRAY, this.paper)
    g.uniform1i(u.uPaper, 12)
    g.uniform4fv(u.uTown, this.show)
  }
}
