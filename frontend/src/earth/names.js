// Names of the nodes on the globe, as in «Орбита»: a bright point and a dark pill beside it.
// Every name finds its own side: near its point, off the other names and points, and stays there while it can. Nodes that lie on one another (one data centre, or too many on the screen) share a point and a name with a count.
const SIDES = []
for (const r of [15, 30, 46])
  for (let i = 0; i < 16; i++)
    SIDES.push([Math.cos((i * Math.PI) / 8), Math.sin((i * Math.PI) / 8), r, i % 8 === 0 ? 0 : i % 4 === 0 ? 3 : 1])
const over = (a, b, m) => Math.max(0, Math.min(a[2], b[2]) + m - Math.max(a[0], b[0])) * Math.max(0, Math.min(a[3], b[3]) + m - Math.max(a[1], b[1]))
export class Names {
  constructor(box, nodes, { onPick, still } = {}) {
    this.still = still
    this.last = 0
    this.box = box
    this.onPick = onPick
    this.turn = 0
    this.set(nodes)
    document.fonts?.ready.then(() => { this.stale = true })
  }
  /** Other nodes: what is there stays as it is, the rest comes or goes. */
  set(nodes) {
    const was = new Map((this.list || []).map((t) => [t.n.id ?? t.n, t])), picked = this.picked
    this.list = nodes.map((n) => {
      let t = was.get(n.id ?? n)
      if (t) {
        was.delete(n.id ?? n)
        t.n = n
        if (t.named !== n.name) {
          t.s.firstChild.data = t.named = n.name
          t.w = 0
        }
      }
      else {
        const b = document.createElement('button')
        const u = document.createElement('u')
        const s = document.createElement('span')
        const c = document.createElement('i')
        s.append(n.name, c)
        b.append(u, s)
        b.style.display = 'none'
        t = { n, b, s, c, named: n.name, side: -1, x: 0, y: 0, show: 0, more: 0, w: 0 }
        b.onclick = () => {
          this.pick(t.n)
          this.onPick?.(t.n, t.with)
        }
        this.box.append(b)
      }
      const cls = 'tag ' + (n.state || '') + (n === picked ? ' on' : '')
      if (t.cls !== cls)
        t.b.className = t.cls = cls
      return t
    })
    for (const t of was.values())
      t.b.remove()
  }
  pick(n) {
    this.picked = n
    for (const t of this.list)
      t.b.classList.toggle('on', t.n === n)
  }
  /** The rectangle of a name on one of its sides. */
  rect(t, i) {
    const [c, s, r] = SIDES[i], x = t.p[0] + c * r + ((c - 1) * t.w) / 2, y = t.p[1] + s * r + ((s - 1) * t.h) / 2
    return [x, y, x + t.w, y + t.h]
  }
  /** Which nodes share a point: only those on one another while there are few, wider when the screen is full. */
  group(seen) {
    const wide = seen.length > 26 ? Math.min(54, 9 + (seen.length - 26) * 0.9) : 9, heads = []
    seen.sort((a, b) => (b.n === this.picked) - (a.n === this.picked) || (b.head ? 1 : 0) - (a.head ? 1 : 0))
    for (const t of seen) {
      t.with = null
      const h = heads.find((o) => {
        const d = Math.hypot(o.p[0] - t.p[0], o.p[1] - t.p[1])
        return d < (t.of === o ? wide * 1.35 : wide)
      })
      if (h) {
        (h.with ||= []).push(t.n)
        t.of = h
        t.head = false
      }
      else {
        t.of = null
        t.head = true
        heads.push(t)
      }
    }
    for (const t of heads) {
      const m = t.with?.length || 0
      if (m !== t.more) {
        t.more = m
        t.c.textContent = m ? `+${m}` : ''
        t.w = 0
      }
    }
    return heads
  }
  place(on, w, h, all) {
    if (!on.length)
      return
    const n = all ? on.length * 3 : Math.min(on.length, 6) // a few at a time: the work is spread over the frames
    for (let k = 0; k < n; k++) {
      const t = on[this.turn++ % on.length]
      const reach = t.w / 2 + 70
      const by = on.filter((o) => o !== t && Math.abs(o.p[0] - t.p[0]) < reach + o.w + 46 && Math.abs(o.p[1] - t.p[1]) < 130).map((o) => [o.side >= 0 ? this.rect(o, o.side) : null, [o.p[0] - 8, o.p[1] - 8, o.p[0] + 8, o.p[1] + 8]])
      const own = [t.p[0] - 8, t.p[1] - 8, t.p[0] + 8, t.p[1] + 8]
      let b = t.side, v = 1e9
      const price = (i) => {
        const a = this.rect(t, i), [, , r, odd] = SIDES[i]
        let q = (r - 15) * 3.2 + odd * 5 + (i === t.side ? -24 : 0) + (i % 16 === 0 ? -6 : 0) + over(a, own, 2) * 3
        const out = Math.max(0, 8 - a[0], a[2] - w + 8) + Math.max(0, 8 - a[1], a[3] - h + 8)
        if (out)
          q += 400 + out * 60 // a cut name is worse than two close ones
        for (const [r1, p1] of by) {
          if (r1)
            q += over(a, r1, 5) * 1.1
          q += over(a, p1, 2) * 1.5
        }
        return q
      }
      if (b >= 0)
        v = price(b)
      for (let i = 0; i < SIDES.length; i++) {
        const q = price(i)
        if (q < v - 1) {
          v = q
          b = i
        }
      }
      t.side = b
    }
  }
  draw(t, g, on, cx) {
    this.box.hidden = on < 0.02
    if (this.box.hidden)
      return
    const dt = Math.min(60, t - (this.t || t))
    this.t = t, this.seen = []
    for (const q of this.list) {
      const s = q.n.hide ? null : g.spot(q.n.lon, q.n.lat)
      const seen = s && s[2] > 0.03 && s[0] > -40 && s[1] > -40 && s[0] < g.w + 40 && s[1] < g.ch + 40
      q.p = seen ? s : null
      if (seen)
        this.seen.push(q)
      else if (q.head !== false) {
        q.side = -1
        q.fresh = true
        q.head = false
      }
    }
    if (this.stale) {
      this.stale = false
      for (const q of this.list)
        q.w = 0
    }
    if (t - this.last > 90 || !this.heads) {
      this.last = t
      this.heads = this.group(this.seen.slice())
    }
    const heads = (this.heads = this.heads.filter((q) => q.p && q.head)), fresh = heads.filter((q) => !q.w || !q.show)
    for (const q of fresh)
      if (q.b.style.display)
        q.b.style.display = ''
    for (const q of fresh)
      if (!q.w) {
        q.w = q.s.offsetWidth
        q.h = q.s.offsetHeight
      }
    this.place(heads, g.w, g.ch, heads.some((q) => q.side < 0))
    for (const q of this.list) {
      if (!q.p || !q.head || q.side < 0) {
        if (q.show) {
          q.show = 0
          q.b.style.visibility = 'hidden'
          q.b.style.display = 'none'
          q.fresh = true
        }
        continue
      }
      const [x, y, z] = q.p, r = this.rect(q, q.side), k = q.fresh || this.still ? 1 : 1 - Math.exp(-dt / 85)
      q.fresh = false
      q.x += (r[0] - x - q.x) * k
      q.y += (r[1] - y - q.y) * k
      const o = on * Math.min(1, z * 7)
      const a = `translate(${x.toFixed(1)}px,${y.toFixed(1)}px)`
      const b = o.toFixed(2)
      const c = `translate(${q.x.toFixed(1)}px,${q.y.toFixed(1)}px)`
      if (q.a !== a)
        q.b.style.transform = q.a = a
      if (q.o !== b)
        q.b.style.opacity = q.o = b
      if (q.d !== c)
        q.s.style.transform = q.d = c
      if (!q.show) {
        q.show = 1
        q.b.style.visibility = 'visible'
      }
      const ax = Math.max(q.x + 8, Math.min(0, q.x + q.w - 8))
      const ay = Math.max(q.y + 6, Math.min(0, q.y + q.h - 6))
      const l = Math.hypot(ax, ay)
      if (l > 34)
        cx.line(x + (ax / l) * 11, y + (ay / l) * 11, x + ax, y + ay, o * 0.5)
    }
  }
}
