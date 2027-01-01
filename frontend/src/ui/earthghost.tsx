import '../styles/earthghost.css'

/** Meridians and parallels of a globe leant a little to the eye, as paths in a circle of radius 100. */
const LINES = (() => {
  const lean = 0.5
  const at = (lon: number, lat: number) => {
    const c = Math.cos(lat)
    const z = c * Math.cos(lon)
    return [c * Math.sin(lon), Math.sin(lat) * Math.cos(lean) - z * Math.sin(lean), Math.sin(lat) * Math.sin(lean) + z * Math.cos(lean)]
  }
  const path = (f: (t: number) => number[]) => {
    let d = ''
    let on = false
    for (let i = 0; i <= 90; i++) {
      const [x, y, z] = f(i / 90)
      if (z > 0) d += `${on ? 'L' : 'M'}${(x * 100).toFixed(1)} ${(-y * 100).toFixed(1)}`
      on = z > 0
    }
    return d
  }
  const out: string[] = []
  for (let i = 0; i < 12; i++) out.push(path((t) => at((i / 12) * 2 * Math.PI + 0.2, (t - 0.5) * Math.PI)))
  for (const lat of [-60, -30, 0, 30, 60]) out.push(path((t) => at((t - 0.5) * 2 * Math.PI + Math.PI, (lat / 180) * Math.PI)))
  return out.join('')
})()

/** Stands where the Earth is going to be, as large as it, until it has been loaded. */
export function EarthGhost({ gone = false, text = '' }: { gone?: boolean; text?: string }) {
  return (
    <div className={`earth-ghost${gone ? ' is-gone' : ''}`} role={gone ? undefined : 'status'} aria-hidden={gone || undefined}>
      <div>
        <svg viewBox="-100 -100 200 200" aria-hidden>
          <path d={LINES} />
        </svg>
        <i aria-hidden />
      </div>
      <p className={text ? undefined : 'sr-only'}>{text || 'Карта загружается…'}</p>
    </div>
  )
}

/** The page of the map while its program is on the way: the globe and the filters over it. */
export function EarthGhostPage() {
  return (
    <div className="earth-ghost-page">
      <EarthGhost />
      <div className="earth-ghost-bars" aria-hidden>
        <i />
        <i />
        <i />
      </div>
    </div>
  )
}
