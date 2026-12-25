import type { MapNode } from '../lib/types'
import type { Globe } from './globe.js'

/** state: 'bad' (under attack), 'off' (no connection) or ''. */
export type NamedNode = MapNode & { state: string }

export class Names {
  constructor(box: HTMLElement, nodes: NamedNode[], options: { still: boolean; onPick: (n: NamedNode, near?: NamedNode[]) => void })
  list: { n: NamedNode }[]
  set(nodes: NamedNode[]): void
  pick(n: NamedNode | null): void
  draw(ms: number, globe: Globe, seen: number, pen: { line(x0: number, y0: number, x1: number, y1: number, a: number): void }): void
}
