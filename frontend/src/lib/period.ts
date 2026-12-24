/** Periods of the charts and of the traffic: the last hours and days, or dates from a calendar. */

export type Preset = 'hour' | 'day' | 'week' | 'month'

/** Whole days: `to` is the midnight after the last one. */
export interface Days {
  from: number
  to: number
}

export type Period = Preset | Days

export const PRESETS: { value: Preset; label: string }[] = [
  { value: 'hour', label: 'Час' },
  { value: 'day', label: '24 часа' },
  { value: 'week', label: '7 дней' },
  { value: 'month', label: '30 дней' },
]

const MIN = 60e3
const HOUR = 60 * MIN
const DAY = 24 * HOUR

/** The local midnight a moment belongs to, moved by some days. */
export function midnight(t: number, days = 0) {
  const d = new Date(t)
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + days).getTime()
}

export function monthStart(t: number, months = 0) {
  const d = new Date(t)
  return new Date(d.getFullYear(), d.getMonth() + months, 1).getTime()
}

/** From when to when: 7 and 30 days start at midnight, so every part is a whole day. */
export function stretch(p: Period, now = Date.now()): Days {
  if (typeof p !== 'string') return { from: p.from, to: Math.min(p.to, now) }
  if (p === 'hour') return { from: now - HOUR, to: now }
  if (p === 'day') return { from: now - DAY, to: now }
  return { from: midnight(now, p === 'week' ? -6 : -29), to: now }
}

/** Dates that are over: nothing will change there. */
export const isPast = (p: Period) => typeof p !== 'string' && p.to <= Date.now()

const dayFmt = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short' })
const yearDayFmt = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'short', year: 'numeric' })
const weekdayFmt = new Intl.DateTimeFormat('ru', { weekday: 'short', day: 'numeric', month: 'long' })
const timeFmt = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit' })

/** «Декабрь 2026» */
export function monthName(t: number) {
  const s = new Date(t).toLocaleDateString('ru', { month: 'long' })
  return s[0].toUpperCase() + s.slice(1)
}

const short = (s: string) => s.replace('.', '').replace(' г.', '').replace(' г', '')

/** «1–15 дек», «28 ноя – 3 дек», «декабрь», «2025 год» */
export function daysText({ from, to }: Days): string {
  const a = new Date(from)
  const b = new Date(midnight(to, -1))
  const now = new Date()
  const thisYear = a.getFullYear() === now.getFullYear() && b.getFullYear() === now.getFullYear()
  if (from === monthStart(from) && to === monthStart(from, 1)) return monthName(from).toLowerCase() + (thisYear ? '' : ` ${a.getFullYear()}`)
  if (from === new Date(a.getFullYear(), 0, 1).getTime() && to === new Date(a.getFullYear() + 1, 0, 1).getTime()) return `${a.getFullYear()} год`
  const f = thisYear ? dayFmt : yearDayFmt
  if (a.getTime() === b.getTime()) return short(f.format(b))
  if (a.getMonth() === b.getMonth() && a.getFullYear() === b.getFullYear()) return `${a.getDate()}–${short(f.format(b))}`
  return `${short((a.getFullYear() === b.getFullYear() ? dayFmt : f).format(a))} – ${short(f.format(b))}`
}

/** «за 24 часа», «за 1–15 дек» */
export function overText(p: Period): string {
  if (typeof p !== 'string') return `за ${daysText(p)}`
  return { hour: 'за час', day: 'за 24 часа', week: 'за 7 дней', month: 'за 30 дней' }[p]
}

/** An hour, a day or a month of a period and what it added. */
export interface Part {
  from: number
  to: number
  title: string
  values: number[]
}

/** Adds the points of a period up into parts: minutes, hours, days, weeks or months by its length. */
export function toParts<P extends { at: string }>(points: P[], step: number, { from, to }: Days, values: (p: P) => number[]): Part[] {
  const span = to - from
  const next = (t: number): number => {
    if (span <= 3 * HOUR) return (Math.floor(t / (5 * MIN)) + 1) * 5 * MIN
    if (span <= 49 * HOUR) {
      const d = new Date(t)
      return new Date(d.getFullYear(), d.getMonth(), d.getDate(), d.getHours() + 1).getTime()
    }
    if (span <= 63 * DAY) return midnight(t, 1)
    if (span <= 200 * DAY) return midnight(t, 7 - ((new Date(t).getDay() + 6) % 7))
    return monthStart(t, 1)
  }
  const out: Part[] = []
  for (let t = from; t < to; ) {
    const end = Math.max(next(t), t + 1)
    const stop = Math.min(end, to)
    let title = weekdayFmt.format(t)
    if (span <= 49 * HOUR) {
      const first = span <= 3 * HOUR ? Math.floor(t / (5 * MIN)) * 5 * MIN : new Date(t).setMinutes(0, 0, 0)
      title = `${short(dayFmt.format(t))}, ${timeFmt.format(first)}–${timeFmt.format(end)}`
    } else if (span > 200 * DAY) {
      title = `${monthName(t)} ${new Date(t).getFullYear()}`
    } else if (span > 63 * DAY) {
      title = daysText({ from: t, to: Math.max(midnight(stop - 1, 1), midnight(t, 1)) })
    }
    out.push({ from: t, to: stop, title, values: [] })
    t = end
  }
  let i = 0
  for (const p of points) {
    const mid = new Date(p.at).getTime() + step * 500
    while (i < out.length - 1 && mid >= out[i].to) i++
    values(p).forEach((v, n) => (out[i].values[n] = (out[i].values[n] || 0) + v))
  }
  return out
}
