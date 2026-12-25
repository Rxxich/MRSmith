import type { MapKind } from '../lib/types'

/** The lines of the layers' icons (Tabler Icons, MIT), to draw them on the Earth. */
export const SIGNS: Record<MapKind, string[]> = {
  crowdsec: ['M13 3l0 7l6 0l-8 11l0 -7l-6 0l8 -11'],
  guard: ['M12 3a12 12 0 0 0 8.5 3a12 12 0 0 1 -8.5 15a12 12 0 0 1 -8.5 -15a12 12 0 0 0 8.5 -3'],
  list: ['M3 12a9 9 0 1 0 18 0a9 9 0 1 0 -18 0', 'M5.7 5.7l12.6 12.6'],
  client: ['M8 7a4 4 0 1 0 8 0a4 4 0 0 0 -8 0', 'M6 21v-2a4 4 0 0 1 4 -4h4a4 4 0 0 1 4 4v2'],
  out: ['M17 7l-10 10', 'M8 7l9 0l0 9'],
}
