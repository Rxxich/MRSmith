import { type KeyboardEvent, type PointerEvent, useCallback, useEffect, useRef } from 'react'
import { flushSync } from 'react-dom'

const DROP_MS = 220
/** A press becomes a drag after this many pixels: until then it may be a click. */
const SLOP = 6
/** This close to the edge of the screen the page scrolls along. */
const EDGE = 90

interface Drag {
  id: string
  el: HTMLElement
  list: HTMLElement
  /** Rows as they stood when the drag began, from the top of the list. */
  rows: { el: HTMLElement; top: number; h: number }[]
  from: number
  to: number
  /** From the top of the row to the pointer. */
  grab: number
  y: number
  started: boolean
  dropping?: boolean
  raf: number
  end: () => void
}

function scroller(el: HTMLElement): Element {
  for (let p = el.parentElement; p; p = p.parentElement) {
    if (p.scrollHeight > p.clientHeight + 1 && /auto|scroll/.test(getComputedStyle(p).overflowY)) return p
  }
  return document.scrollingElement || document.documentElement
}

/** The same rows with one of them at another place. */
export function movedTo(ids: string[], from: number, to: number) {
  const out = [...ids]
  out.splice(to, 0, ...out.splice(from, 1))
  return out
}

/**
 * Rows of a list one can drag to another place: by the grip (mouse, finger,
 * arrow keys) or, with a mouse, by the row itself. The rows are the children
 * of one element, in the order of ids. While one is held only styles change;
 * React puts the rows in their new order once it has landed.
 */
export function useReorder(ids: string[], onOrder: (ids: string[], moved: string) => void, motion: (on: boolean) => void) {
  const drag = useRef<Drag | null>(null)
  const now = useRef({ ids, onOrder, motion })
  now.current = { ids, onOrder, motion }

  /** Leaves the rows as React knows them. */
  const settle = useCallback(() => {
    const d = drag.current
    if (!d) return
    drag.current = null
    cancelAnimationFrame(d.raf)
    d.end()
    d.list.classList.remove('is-sorting')
    d.el.classList.remove('is-lifted', 'is-landing')
    for (const r of d.rows) r.el.style.transform = ''
    if (d.started) requestAnimationFrame(() => drag.current || now.current.motion(true))
  }, [])

  const follow = useCallback(() => {
    const d = drag.current
    if (!d || !d.started || d.dropping) return
    // Near the edge the page goes along, the faster the closer.
    const over = d.y < EDGE ? d.y - EDGE : d.y > window.innerHeight - EDGE ? d.y - window.innerHeight + EDGE : 0
    if (over) scroller(d.list).scrollTop += Math.sign(over) * Math.min(14, Math.abs(over) / 6)
    const { from, rows } = d
    const own = rows[from]
    const last = rows[rows.length - 1]
    const top = Math.max(-own.h / 3, Math.min(last.top + last.h - own.h * 0.67, d.y - d.list.getBoundingClientRect().top - d.grab))
    own.el.style.transform = `translateY(${(top - own.top).toFixed(1)}px)`
    let to = from
    rows.forEach((r, i) => {
      const mid = r.top + r.h / 2
      if (i > from && top + own.h > mid) to = Math.max(to, i)
      if (i < from && top < mid) to = Math.min(to, i)
    })
    if (to !== d.to) {
      d.to = to
      rows.forEach((r, i) => {
        if (i === from) return
        const by = i > from && i <= to ? -own.h : i < from && i >= to ? own.h : 0
        r.el.style.transform = by ? `translateY(${by}px)` : ''
      })
    }
    d.raf = requestAnimationFrame(follow)
  }, [])

  const lift = useCallback((d: Drag) => {
    const at = d.list.getBoundingClientRect().top
    d.rows = [...d.list.children].map((c) => {
      const r = c.getBoundingClientRect()
      return { el: c as HTMLElement, top: r.top - at, h: r.height }
    })
    d.from = d.to = d.rows.findIndex((r) => r.el === d.el)
    if (d.from < 0 || d.rows.length !== now.current.ids.length) return settle()
    d.started = true
    now.current.motion(false)
    d.list.classList.add('is-sorting')
    d.el.classList.add('is-lifted')
    d.raf = requestAnimationFrame(follow)
  }, [])

  const drop = useCallback((keep: boolean) => {
    const d = drag.current
    if (!d || d.dropping) return
    if (!d.started) return settle()
    d.dropping = true
    cancelAnimationFrame(d.raf)
    const { rows, from } = d
    const to = keep ? d.to : from
    if (!keep) rows.forEach((r) => r.el !== d.el && (r.el.style.transform = ''))
    const top = to > from ? rows[to].top + rows[to].h - rows[from].h : rows[to].top
    d.el.classList.add('is-landing')
    d.el.style.transform = `translateY(${top - rows[from].top}px)`
    window.setTimeout(() => {
      if (drag.current !== d) return
      const { ids, onOrder } = now.current
      const moved = to !== from && ids[from] === d.id
      // In one go: styles let go of the rows and React puts them where they already seem to be.
      settle()
      if (moved) flushSync(() => onOrder(movedTo(ids, from, to), d.id))
    }, matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : DROP_MS)
  }, [])

  // A server came or went meanwhile: the places are not what they were.
  const key = ids.join()
  useEffect(() => settle, [key])

  const onPointerDown = (id: string) => (e: PointerEvent<HTMLElement>) => {
    const grip = !!(e.target as HTMLElement).closest('[data-grip]')
    if (e.button !== 0 || !e.isPrimary || drag.current || (!grip && (e.pointerType !== 'mouse' || e.ctrlKey || e.metaKey || e.shiftKey))) return
    const el = e.currentTarget
    const { pointerId, clientX, clientY } = e
    const move = (m: globalThis.PointerEvent) => {
      if (m.pointerId !== pointerId || !drag.current) return
      drag.current.y = m.clientY
      if (!drag.current.started && Math.hypot(m.clientX - clientX, m.clientY - clientY) > (grip ? 2 : SLOP)) {
        lift(drag.current)
      }
    }
    const up = (m: globalThis.PointerEvent) => {
      if (m.pointerId !== pointerId) return
      if (drag.current?.started) {
        // The end of a drag is not a click on the row.
        const no = (c: MouseEvent) => {
          c.preventDefault()
          c.stopPropagation()
        }
        window.addEventListener('click', no, { capture: true, once: true })
        window.setTimeout(() => window.removeEventListener('click', no, true), 0)
      }
      drop(m.type === 'pointerup')
    }
    const esc = (k: globalThis.KeyboardEvent) => {
      if (k.key !== 'Escape' || !drag.current?.started) return
      k.preventDefault()
      k.stopPropagation()
      drop(false)
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
    window.addEventListener('pointercancel', up)
    window.addEventListener('keydown', esc, true)
    drag.current = {
      id, el, list: el.parentElement!, rows: [], from: 0, to: 0, grab: clientY - el.getBoundingClientRect().top, y: clientY, started: false, raf: 0,
      end: () => {
        window.removeEventListener('pointermove', move)
        window.removeEventListener('pointerup', up)
        window.removeEventListener('pointercancel', up)
        window.removeEventListener('keydown', esc, true)
      },
    }
  }

  const onKeyDown = (id: string) => (e: KeyboardEvent<HTMLElement>) => {
    const by = e.key === 'ArrowUp' ? -1 : e.key === 'ArrowDown' ? 1 : 0
    if (!by || drag.current) return
    e.preventDefault()
    e.stopPropagation()
    const from = ids.indexOf(id)
    if (from < 0 || from + by < 0 || from + by >= ids.length) return
    const grip = e.currentTarget
    flushSync(() => onOrder(movedTo(ids, from, from + by), id))
    // A row put elsewhere in the page loses the focus.
    grip.focus()
  }

  return { row: (id: string) => ({ onPointerDown: onPointerDown(id) }), grip: (id: string) => ({ 'data-grip': '', onKeyDown: onKeyDown(id) }) }
}
