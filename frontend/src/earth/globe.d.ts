import type { HeatCell } from '../lib/types'
import type { Names } from './names.js'
import type { Orbit } from './orbit'

export interface GlobeOptions {
  dir: string
  pad: HTMLElement
  onFrame: (ms: number, globe: Globe) => void
  onLost: () => void
  still: boolean
  /** For a phone: smaller pictures, a third of the memory, 60 pictures a second at the most. */
  light?: boolean
}

export class Globe {
  constructor(canvas: HTMLCanvasElement, options: GlobeOptions)
  lon: number
  lat: number
  zoom: number
  to: { zoom: number }
  /** The size of the canvas on the page. */
  w: number
  ch: number
  /** The middle of the picture from the top. */
  my: number
  /** How many pixels the Earth is raised for what covers its lower part. */
  lift: number
  spin: boolean
  /** How fast it turns by itself: 1 is the usual. */
  pace: number
  /** Fewer pictures a second while only the weather moves. */
  lazy: boolean
  dirty: boolean
  /** What is seen, 0 to 1 each. */
  look: Record<'weather' | 'aurora' | 'moon' | 'iss' | 'fire' | 'road' | 'ground' | 'borders', number>
  /** Set once there is something to look at. */
  eye?: object
  stat?: { drawn: number; waiting: number; mb: number }
  hot?: boolean
  heat: { on: boolean; set(cells: HeatCell[]): void }
  space: { iss?: Orbit | null }
  names?: Names
  size(): void
  fly(lon: number, lat: number, zoom: number, ms?: number): void
  zoomTo(zoom: number): void
  /** A place on the screen and how far it is from the edge of what is seen; null behind the globe. */
  spot(lon: number, lat: number): [number, number, number] | null
  under(x: number, y: number): number[] | null
  destroy(): void
}
