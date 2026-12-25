const RAD = Math.PI / 180

/** The orbit of the station as space.js reckons with it: angles in radians, turns a day. */
export interface Orbit {
  /** When it was measured, ms. */
  t: number
  i: number
  o: number
  e: number
  w: number
  m: number
  n: number
  dn: number
}

/** Reads the two lines CelesTrak gives for a satellite. */
export function orbit(line1: string, line2: string): Orbit | null {
  const year = Number(line1.slice(18, 20))
  const day = Number(line1.slice(20, 32))
  const at = (a: number, b: number) => Number(line2.slice(a, b))
  const got = {
    t: Date.UTC(year < 57 ? 2000 + year : 1900 + year, 0, 1) + (day - 1) * 864e5,
    i: at(8, 16) * RAD,
    o: at(17, 25) * RAD,
    e: Number(`0.${line2.slice(26, 33).trim()}`),
    w: at(34, 42) * RAD,
    m: at(43, 51) * RAD,
    n: at(52, 63),
    dn: Number(line1.slice(33, 43)),
  }
  return Object.values(got).every(Number.isFinite) && got.n > 0 ? got : null
}
