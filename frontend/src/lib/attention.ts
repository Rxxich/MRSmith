import { api } from './api'
import { shared } from './live'
import type { JobKind, NodeAttack, NodeJob, NodeList, RulesetEvent } from './types'

export type AttentionLevel = 'bad' | 'warn' | 'info'

export interface AttentionItem {
  id: string
  kind: string
  level: AttentionLevel
  since?: string
  /** The node, rule set, certificate, mirror or block list it is about. */
  ref?: string
  name?: string
  error?: string
  next?: string
  until?: string
  n?: number
  m?: number
  list?: string[]
  attack?: NodeAttack
  /** Bans that hold addresses of clients. */
  bans?: AttentionBan[]
  /** Addresses of clients the block lists stop. */
  blocks?: AttentionBlock[]
  /** Put off until then. */
  later?: string
}

export interface AttentionBan {
  ip: string
  user: string
  /** The last connection from there. */
  last: string
  scenario: string
  ports?: 'all' | 'ssh'
  seen: string
  until: string
  /** The node has been asked to let it in. */
  lifting?: boolean
}

export interface AttentionBlock {
  ip: string
  user: string
  /** The last connection from there. */
  last: string
  /** The last try a list stopped. */
  hit: string
  lists: string[]
  nodes: string[]
  /** One of the lists is of state networks. */
  key?: boolean
  /** The lists on these nodes are not the panel's. */
  foreign?: boolean
}

export interface AttentionNews {
  at: string
  kind: 'attack' | 'job' | 'build'
  node?: string
  name?: string
  attack?: NodeAttack
  job?: NodeJob
  build?: RulesetEvent
}

export interface AttentionJob {
  node: string
  name: string
  id: string
  kind: JobKind
  step?: string
  done: number
  total: number
}

export interface Attention {
  items: AttentionItem[]
  jobs: AttentionJob[]
  news: AttentionNews[]
  now: {
    nodes: number
    online: number
    /** Nodes a freshly started panel has not heard from yet. */
    waiting?: number
    rx: number
    tx: number
    conns: number
    rulesets: number
    failed: number
    rules: number
    building: number
    certs: number
    certEnds?: string
    backup?: string
  }
  at: string
}

export const attention = shared(() => api.get<Attention>('attention'), 15_000)

/** The servers, with their last hour: their figures come every 10 seconds while someone looks. */
export const nodeList = shared(() => api.get<NodeList>('nodes?view=1'), 10_000)

/** The name of a node, a deleted one too while it is remembered. */
export const nameOf = (list: NodeList | undefined, id: string, or = 'нода удалена') => {
  const kept = list?.kept.find((n) => n.id === id)
  return list?.nodes.find((n) => n.id === id)?.name || (kept ? `${kept.name} (удалена)` : or)
}

/** What waits for a person: small things and what was put off do not count. */
export const waiting = (a?: Attention) => (a?.items || []).filter((x) => !x.later && x.level !== 'info')

export async function putOff(it: AttentionItem, hours: number) {
  await api.put('attention/later', { id: it.id, level: it.level, hours })
  await attention.reload()
}
