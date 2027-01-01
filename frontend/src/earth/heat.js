// The heat: where unwanted traffic came from over the days asked for. A deep red glow in the ground itself with level lines, like heights on a map, so it is not taken for the gold of the cities. It says something about countries, not about streets: close up only a breath of it is left, and the ground is seen.
export const HEAT = `
uniform sampler2D uHeatT; uniform vec3 uHeat;   // the picture before and the one now; how much, how near, how far from one to the other
vec3 heat(vec3 col, float q, float fw, float form, float land){
  float hot=smoothstep(.22,.80,q); vec3 e=mix(vec3(.60,.016,.030),vec3(1.,.17,.075),hot);
  float f=q*5.+.12, line=(1.-smoothstep(.30,1.15,abs(fract(f)-.5)/max(fw*5.,1e-5)))*smoothstep(.06,.14,q)*(1.-smoothstep(.10,.28,fw*5.));
  float l=dot(col,vec3(.3,.5,.2)), day=smoothstep(.05,.30,l), g=smoothstep(0.,.9,q)*(.055+.115*hot)*form;   // by day the ground turns brick red instead of glowing: light on light would be pink
  col=mix(col,mix(col*vec3(.92,.42,.37)*.84,vec3(l)*vec3(.74,.15,.12),hot),smoothstep(.02,.55,q)*mix(.45,.74,day)*mix(1.,.05,uHeat.y)*uHeat.x); return col+e*(g*mix(1.,.008,uHeat.y)*(1.-.72*day)+line*(.014+.055*hot)*mix(1.,.45,uHeat.y))*uHeat.x;
}`
export class Heat {
  constructor(globe) {
    this.o = globe
    this.g = globe.g
    this.k = 0
    this.on = false
    this.cells = []
    this.seq = 0
    this.mix = 1
    this.t = null
    this.none = this.make(new Uint16Array([0, 0]), 1, 1)
  }
  make(a, w = 1024, h = 512) {
    const g = this.g, t = g.createTexture()
    g.activeTexture(g.TEXTURE0)
    g.bindTexture(g.TEXTURE_2D, t)
    g.pixelStorei(g.UNPACK_ALIGNMENT, 4)
    g.texImage2D(g.TEXTURE_2D, 0, g.RG16F, w, h, 0, g.RG, g.HALF_FLOAT, a)
    for (const [k, v] of [[g.TEXTURE_MIN_FILTER, g.LINEAR], [g.TEXTURE_MAG_FILTER, g.LINEAR], [g.TEXTURE_WRAP_S, g.REPEAT], [g.TEXTURE_WRAP_T, g.CLAMP_TO_EDGE]])
      g.texParameteri(g.TEXTURE_2D, k, v)
    return t
  }
  /** cells: { lon, lat, ips, exact }, as the panel sends them. The picture is made aside, in a worker. */
  set(cells) {
    const was = this.cells
    this.cells = cells
    if (this.seq && was.length === cells.length && cells.every((c, i) => c.lon === was[i].lon && c.lat === was[i].lat && c.ips === was[i].ips && c.exact === was[i].exact))
      return
    const most = Math.max(1, ...cells.map((c) => c.ips)), a = new Float32Array(cells.length * 4)
    cells.forEach((c, i) => a.set([c.lon, c.lat, Math.sqrt(c.ips / most), c.exact ? 1 : 0], i * 4))
    const w = this.o.workers[1]
    w.busy++
    w.postMessage({ key: 'heat', heat: a, seq: ++this.seq }, [a.buffer])
  }
  got(m) {
    if (m.seq !== this.seq)
      return
    this.next = m.heat
    this.o.dirty = true
  }
  bind(u, dt, t) {
    const g = this.g, o = this.o
    if (this.next && this.mix === 1) {
      const now = this.next, before = this.now && this.k > 0 ? this.now : now, a = new Uint16Array(now.length * 2)
      for (let i = 0; i < now.length; i++) {
        a[i * 2] = before[i]
        a[i * 2 + 1] = now[i]
      }
      if (this.t)
        g.deleteTexture(this.t)
      this.t = this.make(a)
      this.now = now
      this.next = null
      this.mix = before === now || o.still ? 1 : 0
      o.dirty = true
    }
    const want = this.on && this.t ? 1 : 0, was = this.k
    this.k = o.still ? want : this.k + Math.sign(want - this.k) * Math.min(Math.abs(want - this.k), dt * 3)
    if (this.mix < 1)
      this.mix = Math.min(1, this.mix + dt * 0.8)
    if (this.k !== was || this.mix < 1 || this.next)
      o.dirty = true
    g.activeTexture(g.TEXTURE0 + 14)
    g.bindTexture(g.TEXTURE_2D, this.t || this.none)
    g.uniform1i(u.uHeatT, 14)
    const z = Math.min(1, Math.max(0, Math.log(o.zoom / 3) / Math.log(5)))
    g.uniform3f(u.uHeat, this.k * this.k * (3 - 2 * this.k), z, this.mix * this.mix * (3 - 2 * this.mix))
  }
}
