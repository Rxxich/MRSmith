import type { PackageUpdate } from './types'

export type Change = 'major' | 'minor' | 'patch'

/** The version of the program itself: no epoch, no revision of the package. */
function upstream(v: string): string {
  const s = v.replace(/^\d+:/, '')
  const i = s.lastIndexOf('-')
  return i > 0 ? s.slice(0, i) : s
}

/** How far an update goes, by the first number that differs. */
export function changeOf(from: string, to: string): Change {
  const a = (upstream(from).match(/\d+/g) || []).map(Number)
  const b = (upstream(to).match(/\d+/g) || []).map(Number)
  if (!a.length || a[0] > 1900) return 'patch' // a date, not a version
  const i = a.findIndex((n, k) => n !== b[k])
  return i === 0 ? 'major' : i === 1 ? 'minor' : 'patch'
}

/** Drops the ending that only names the distribution: ~debian.13~trixie. */
export const shortVersion = (v: string) => v.replace(/~(debian|ubuntu)\.[\w.]+(~[a-z]+)?$/, '')

/** Splits a new version into the same start, what changed, and the same end. */
export function versionDiff(from: string, to: string): [string, string, string] {
  // Compare by pieces, so that 9.3 → 10.2 is not shown as "same 9".
  const cut = (v: string) => v.match(/\d+|[a-z]+|[^a-z\d]+/gi) || []
  const a = cut(from)
  const b = cut(to)
  let s = 0
  while (s < a.length && s < b.length && a[s] === b[s]) s++
  let e = 0
  while (e < a.length - s && e < b.length - s && a[a.length - 1 - e] === b[b.length - 1 - e]) e++
  return [b.slice(0, s).join(''), b.slice(s, b.length - e).join(''), b.slice(b.length - e).join('')]
}

const weight = (p: PackageUpdate) => (p.security ? 0 : p.effect === 'node' ? 1 : p.effect === 'reboot' ? 2 : 3)
const CHANGE_ORDER: Record<Change, number> = { major: 0, minor: 1, patch: 2 }

export type PackageSort = 'weight' | 'name' | 'change'

export function sortPackages(list: PackageUpdate[], by: PackageSort): PackageUpdate[] {
  const size = (p: PackageUpdate) => CHANGE_ORDER[changeOf(p.from, p.to)]
  return [...list].sort((a, b) => (by === 'weight' ? weight(a) - weight(b) : by === 'change' ? size(a) - size(b) : 0) || a.name.localeCompare(b.name))
}
