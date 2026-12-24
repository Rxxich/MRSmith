import { api } from './api'
import { shared } from './live'
import type { Bucket, CertsPage, Mirror, Ruleset } from './types'

/** Lists that more than one part of the panel shows. */
export const rulesetList = shared(() => api.get<Ruleset[]>('rulesets'), 20_000)
export const certList = shared(() => api.get<CertsPage>('certs'), 60_000)
export const bucketList = shared(() => api.get<Bucket[]>('buckets'), 60_000)
export const mirrorList = shared(() => api.get<Mirror[]>('mirrors'), 60_000)
