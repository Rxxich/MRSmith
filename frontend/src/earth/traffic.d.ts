import type { MapKind, Tracer } from '../lib/types'
import type { Globe } from './globe.js'
import type { Names } from './names.js'

export const KINDS: MapKind[]
export const TRACERS: Tracer[]

export interface Arc {
  key: string
  kind: MapKind
  a: [number, number]
  b: [number, number]
  /** The key of its place and the id of its node. */
  spot: string
  node: string
  /** How busy it is, 0 to 1, and its place among the arcs of its layer. */
  w: number
  rank: number
  /** Shown whatever its place is. */
  must: boolean
  /** Seconds since the last event, and after how many of them it is old. */
  age: number
  life: number
}

export interface Dot {
  key: string
  kind: MapKind
  lon: number
  lat: number
  n: number
  size: number
  age: number
  life: number
}

export interface Rules {
  /** How many arcs of each layer keep a standing line, and how many a layer has besides one for each point. */
  lines: Record<MapKind, number>
  extra: number
  /** Points pale with age. */
  fade: boolean
}

export type Picked = { key: string } | { id: string } | null

export class Traffic {
  constructor(canvas: HTMLCanvasElement, options: { marks: string[][]; still: boolean })
  colors: number[][]
  tracer: Record<MapKind, number>
  lights: boolean
  bright: number
  /** Names of countries and of cities: 1 where they are shown. */
  places: { on: [number, number] }
  /** From clear to seen, 0 to 1. */
  ready: number
  set(globe: Globe, arcs: Arc[], dots: Dot[], rules: Rules): void
  show(picked?: Picked, seconds?: number): void
  fly(kind: MapKind, a: [number, number], b: [number, number], strong: boolean): void
  flash(key: string, seconds?: number): void
  line(x0: number, y0: number, x1: number, y1: number, a: number): void
  at(globe: Globe, x: number, y: number): { key: string } | null
  draw(globe: Globe, names: Names['list']): void
  destroy(): void
}
