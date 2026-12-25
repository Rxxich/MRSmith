import { useLayoutEffect, useRef } from 'react'
import { fmtNum } from '../lib/format'

// The motion is the "Spinning counter" of transitions.dev, ported as is:
// each digit is a drum of 0–9 that rolls forward through the numbers to its
// target, neighbours above and below, smaller, fainter and soft; the target
// lands with an anticipation and a spring past 100%. A digit that does not
// change stays still. The page keeps React's markup and the stylesheet's
// rules (the panel's style policy forbids injected <style>); per-frame
// values are written to element styles, which that policy allows.

// A bare space would collapse inside the flex row of the counter.
const NBSP = String.fromCharCode(160)
const DIGITS = ['0', '1', '2', '3', '4', '5', '6', '7', '8', '9']

// Motion tokens (the --reel-* defaults of the original).
const T = {
  stepDur: 130,
  stagger: 90,
  sideScale: 0.7,
  sideOffset: 0.52, // em
  sideOpacity: 0.17,
  centerScale: 0.9,
  centerBlur: 0.042, // em
  anticDur: 100,
  anticScale: 0.94,
  anticLift: 0.125, // em
  landDur: 740,
  landPeak: 1.03,
}
const STEP = (50 * Math.PI) / 180 // drum angle between two digits
const ENTER_MS = 120 // rest to rolling
const FADE_END = 1.8 // steps from the middle where a digit is gone
const LAND_AT = 0.6 // steps from the middle where the target starts landing
const ARRIVE_AT = 0.29 // share of the spring where it reaches the middle
const CLEAR_MS = 200 // blur and neighbours clearing at the start of the spring

function bezier([x1, y1, x2, y2]: number[]) {
  const at = (a: number, b: number, t: number) => 3 * a * t * (1 - t) * (1 - t) + 3 * b * t * t * (1 - t) + t * t * t
  return (x: number) => {
    if (x <= 0) return 0
    if (x >= 1) return 1
    let lo = 0
    let hi = 1
    let t = x
    for (let i = 0; i < 20; i++) {
      if (at(x1, x2, t) < x) lo = t
      else hi = t
      t = (lo + hi) / 2
    }
    return at(y1, y2, t)
  }
}
const ease = bezier([0.35, -0.02, 0.43, 1])

function smooth(x: number) {
  x = Math.max(0, Math.min(1, x))
  return x * x * (3 - 2 * x)
}

// Damped wave: starts at 1, crosses 0, swings negative (the bounce), ends at 0.
function wave(s: number) {
  return s >= 1 ? 0 : Math.exp(-3 * s) * Math.cos(3 * Math.PI * s) * (1 - s)
}
const WAVE_TROUGH = (() => {
  let low = 0
  for (let i = 1; i < 400; i++) low = Math.min(low, wave(i / 400))
  return -low
})()

/** Lengths in px for the font size of the drum (the original's em tokens). */
interface Lengths {
  offset: number
  sideBlur: number
  centerBlur: number
  anticLift: number
}
function lengths(el: HTMLElement): Lengths {
  const fs = parseFloat(getComputedStyle(el).fontSize) || 16
  return {
    offset: T.sideOffset * fs,
    // --reel-side-blur: max(0.067em, 0.171em - 2.1px)
    sideBlur: Math.max(0.067 * fs, 0.171 * fs - 2.1),
    centerBlur: T.centerBlur * fs,
    anticLift: T.anticLift * fs,
  }
}

interface Col {
  el: HTMLElement
  /** The drum: ten digits, here only while it turns. At rest one is enough. */
  cells: HTMLElement[]
  digit: number
  from: number
  /** Which digit of the number it is: they start one after another. */
  order: number
  done?: boolean
  landAt?: number
  landFrom?: { angle: number; scale: number; back: number }
}

/** The drum comes in place of the digit, with `from` in sight. */
function mount(col: Col) {
  col.cells = DIGITS.map((n, d) => {
    const cell = document.createElement('span')
    cell.className = 'ctr-cell'
    cell.textContent = n
    if (d === col.from) cell.style.opacity = '1'
    else cell.style.visibility = 'hidden'
    return cell
  })
  col.el.classList.add('is-turning')
  col.el.append(...col.cells)
}

function unmount(col: Col) {
  col.el.classList.remove('is-turning')
  col.cells.forEach((c) => c.remove())
  col.cells = []
}

function look(dist: number, middle: number) {
  const angle = Math.min(dist * STEP, Math.PI / 2)
  // 1 in the middle, 0 at one step away, below 0 further back.
  const face = (Math.cos(angle) - Math.cos(STEP)) / (1 - Math.cos(STEP))
  return {
    angle,
    scale: T.sideScale + (middle - T.sideScale) * face,
    back: dist <= 1 ? 1 + (T.sideOpacity - 1) * dist : T.sideOpacity * (1 - (dist - 1) / (FADE_END - 1)),
  }
}

interface Land {
  scale: number
  lift: number
  opacity: number
  arrive: number
}

function place(col: Col, pos: number, spread: number, middle: number, o: Lengths, land: Land | null) {
  const radius = o.offset / Math.sin(STEP)
  col.cells.forEach((cell, d) => {
    let p = (((d - pos) % 10) + 10) % 10
    if (p > 5) p -= 10
    const dist = Math.abs(p)
    // Most of the drum is out of sight at any moment: it is not drawn at all.
    const gone = dist >= FADE_END
    cell.style.visibility = gone ? 'hidden' : 'visible'
    if (gone) return
    const l = look(dist, middle)
    // Upcoming digits sit above the middle, so the drum turns downward.
    let y = (p < 0 ? 1 : -1) * radius * Math.sin(l.angle)
    const blur = (o.centerBlur + (o.sideBlur - o.centerBlur) * Math.min(dist, 1)) * spread
    const away = Math.max(0, Math.min(1, (dist - 0.3) / 0.5))
    let opacity = l.back * (1 - (1 - spread) * away)
    let scale = l.scale
    let z = 100 - Math.round(dist * 10)
    if (land && d === col.digit) {
      y = y * land.arrive + land.lift
      scale = land.scale
      opacity = land.opacity
      z = 200
    }
    cell.style.transform = `translateY(${y.toFixed(2)}px) scale(${scale.toFixed(4)})`
    cell.style.filter = blur > 0.01 ? `blur(${blur.toFixed(2)}px)` : 'none'
    cell.style.opacity = opacity.toFixed(3)
    cell.style.zIndex = String(z)
  })
}

interface Turn {
  el: HTMLElement
  cols: Col[]
  o: Lengths
  t0: number
}

/** One frame of a number. False when it has come to rest. */
function step({ cols, o, t0 }: Turn, now: number): boolean {
  const t = now - t0
  let running = false
  cols.forEach((c) => {
    if (c.done) return
    const local = t - c.order * T.stagger
    if (local <= 0) {
      running = true
      return
    }
    const total = (c.digit - c.from + 10) % 10
    // Time per number is fixed, so a longer roll takes longer.
    const pos = c.from + total * ease(local / (total * T.stepDur))
    const enter = Math.min(1, local / ENTER_MS)
    if (c.landAt === undefined && c.from + total - pos < LAND_AT) c.landAt = t
    const since = c.landAt === undefined ? -1 : t - c.landAt
    if (since >= T.anticDur + T.landDur) {
      unmount(c)
      c.done = true
      return
    }
    running = true
    const middle = 1 + (T.centerScale - 1) * enter
    let spread = enter
    let land: Land | null = null
    if (since >= 0) {
      // Start from how the target looks right now, so nothing jumps.
      if (!c.landFrom) c.landFrom = look(c.from + total - pos, middle)
      const arrive = 1 - smooth(since / (T.anticDur + T.landDur * ARRIVE_AT))
      if (since < T.anticDur) {
        // Anticipation: eases to the antic scale, pulling back against the roll.
        const a = smooth(since / T.anticDur)
        land = {
          scale: c.landFrom.scale + (T.anticScale - c.landFrom.scale) * a,
          lift: -o.anticLift * a,
          opacity: c.landFrom.back + (1 - c.landFrom.back) * a,
          arrive,
        }
      } else {
        // Spring: snaps into the middle, past 100%, then settles.
        const sp = since - T.anticDur
        const sn = sp / T.landDur
        const w = wave(sn)
        land = {
          scale: sn < 1 / 6 ? 1 + (T.anticScale - 1) * w : 1 - ((T.landPeak - 1) * w) / WAVE_TROUGH,
          lift: -o.anticLift * w,
          opacity: 1,
          arrive,
        }
        spread = 1 - Math.min(1, sp / CLEAR_MS)
      }
    }
    place(c, pos, spread, middle, o, land)
  })
  return running
}

// All numbers of the page turn in the same frames, 60 a second at most. A
// table of servers has dozens of them: each with frames of its own, at the 180
// a second of a fast screen, took a core and a half for nothing one could see.
const FRAME_MS = 1000 / 60
const turning = new Set<Turn>()
let fresh: Turn[] = []
let raf = 0
let due = 0

function frame() {
  raf = 0
  const now = performance.now()
  // The frames of a screen are not quite even: one that comes a little early counts.
  if (now >= due - 2) {
    // Kept in step: on a screen of 144 it is 60 a second too, not 48 or 72.
    due = now - due > FRAME_MS ? now + FRAME_MS : due + FRAME_MS
    turning.forEach((t) => void (step(t, now) || turning.delete(t)))
  }
  if (turning.size) raf = requestAnimationFrame(frame)
}

/** Sizes of all new numbers are read before the first one is changed: the page is laid out once. */
function begin() {
  const list = fresh
  fresh = []
  const seen = list.filter((t) => {
    const r = t.el.getBoundingClientRect()
    if (r.bottom <= 0 || r.top >= window.innerHeight || r.right <= 0 || r.left >= window.innerWidth) return false
    t.o = lengths(t.el)
    return true
  })
  const now = performance.now()
  seen.forEach((t) => {
    t.t0 = now
    t.cols.forEach(mount)
    turning.add(t)
    step(t, now)
  })
  if (turning.size && !raf) raf = requestAnimationFrame(frame)
}

/** Rolls the columns from their `from` digits to their own. Returns a cancel, which leaves them at rest. */
function roll(el: HTMLElement, cols: Col[]): () => void {
  const turn: Turn = { el, cols, o: { offset: 0, sideBlur: 0, centerBlur: 0, anticLift: 0 }, t0: 0 }
  // still before the page is painted
  if (!fresh.length) queueMicrotask(begin)
  fresh.push(turn)
  return () => {
    fresh = fresh.filter((t) => t !== turn)
    if (turning.delete(turn)) cols.forEach(unmount)
  }
}

/** The page lies under an open drawer: nobody watches its numbers. */
const covered = (el: HTMLElement) => document.documentElement.classList.contains('is-covered') && !el.closest('.drawer, dialog, [popover]')

const reduced = () => typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches

/**
 * Text whose digits roll to their new values: "42%", "1,5 Мбит/с", "1 024".
 * Like the original, the old number is aligned from the right and padded
 * with zeros, so a number that grows a digit rolls the new one up from 0.
 * Text without digits is left as it is.
 */
export function Roll({ text, className = '' }: { text: string; className?: string }) {
  const box = useRef<HTMLSpanElement>(null)
  const prev = useRef<string | null>(null)
  const cancel = useRef<() => void>(() => {})
  const chars = [...text]

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const before = prev.current
    prev.current = text
    cancel.current()
    cancel.current = () => {}
    if (before === null || before === text || reduced() || covered(el)) return
    const all = [...el.querySelectorAll<HTMLElement>('.ctr-col')]
    const old = before.replace(/\D/g, '').padStart(all.length, '0').slice(-all.length)
    const cols = all.map((col, i): Col => ({ el: col, cells: [], digit: Number(col.dataset.d), from: Number(old[i]), order: i })).filter((c) => c.from !== c.digit)
    if (cols.length) cancel.current = roll(el, cols)
  }, [text])

  useLayoutEffect(() => () => cancel.current(), [])

  if (!chars.some((c) => c >= '0' && c <= '9')) return <>{text}</>
  return (
    <span ref={box} className={`ctr ${className}`} role="img" aria-label={text}>
      {chars.map((ch, i) => {
        const key = String(chars.length - i)
        const d = DIGITS.indexOf(ch)
        if (d < 0) {
          return (
            <span key={`s${key}`} className="ctr-sym" aria-hidden>
              {/\s/.test(ch) ? NBSP : ch}
            </span>
          )
        }
        return (
          <span key={`d${key}`} className="ctr-col" data-d={d} aria-hidden>
            <span className="ctr-digit">{ch}</span>
          </span>
        )
      })}
    </span>
  )
}

/** A count with rolling digits. */
export function Counter({ value, className }: { value: number; className?: string }) {
  return <Roll text={fmtNum(value)} className={className} />
}
