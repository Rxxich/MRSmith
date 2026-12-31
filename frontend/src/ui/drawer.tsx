import { type ReactNode, createContext, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

interface DrawerProps {
  open: boolean
  onClose: () => void
  /** Controls in the bar at the top. */
  bar: ReactNode
  /** Starts from the top again when it changes. */
  id: string
  label: string
  wide?: boolean
  children: ReactNode
}

/** How long it takes to leave (see overlay.css). */
const LEAVE_MS = 320
/** How long it gets ready off the screen. */
const START_FRAMES = 4
/** By then it stands, should the browser not say so. */
const ARRIVE_MS = 700

const Arrived = createContext(true)
/** False while the drawer around it still slides in: what is heavy to draw waits for that. */
export const useArrived = () => useContext(Arrived)

/**
 * A big panel that slides over the page from the right. Not a modal: what
 * opens later (dialogs, menus, messages) lies above it as usual, and the
 * menu of the panel stays in reach.
 *
 * It is laid out and painted first, off the screen, and only then moves, as
 * one picture: that is why it does not stutter.
 */
export function Drawer({ open, onClose, bar, id, label, wide, children }: DrawerProps) {
  const [shown, setShown] = useState(open)
  const [inside, setInside] = useState(false)
  const [arrived, setArrived] = useState(false)
  if (open && !shown) setShown(true)
  // While it leaves, it shows what it held.
  const kept = useRef({ bar, children })
  if (open) kept.current = { bar, children }
  const panel = useRef<HTMLElement>(null)
  const scroll = useRef<HTMLDivElement>(null)
  const from = useRef<Element | null>(null)

  useEffect(() => {
    if (!open) {
      setInside(false)
      const t = window.setTimeout(() => {
        setShown(false)
        setArrived(false)
      }, LEAVE_MS)
      return () => window.clearTimeout(t)
    }
    from.current = document.activeElement
    // The first frames lay it out where it starts from, paint it there and
    // set up the blur: done on the way, each of these stops the move.
    let left = START_FRAMES
    const step = () => {
      if (--left) frame = requestAnimationFrame(step)
      else setInside(true)
    }
    let frame = requestAnimationFrame(step)
    // The page behind stands still, and what its scrollbar took stays taken:
    // a page too short for one keeps the place too (scrollbar-gutter).
    const html = document.documentElement
    const bar = window.innerWidth - html.getBoundingClientRect().width
    html.classList.add('is-covered')
    html.style.overflow = 'hidden'
    html.style.scrollbarGutter = 'auto'
    document.body.style.paddingRight = `${bar}px`
    return () => {
      cancelAnimationFrame(frame)
      html.classList.remove('is-covered')
      html.style.overflow = ''
      html.style.scrollbarGutter = ''
      document.body.style.paddingRight = ''
      if (from.current instanceof HTMLElement && from.current.isConnected) from.current.focus({ preventScroll: true })
    }
  }, [open])

  // Only now: until it moves it is hidden, and a hidden thing takes no focus.
  useEffect(() => {
    if (!inside) return
    panel.current?.focus({ preventScroll: true })
    const t = window.setTimeout(() => setArrived(true), ARRIVE_MS)
    return () => window.clearTimeout(t)
  }, [inside])

  useLayoutEffect(() => {
    scroll.current?.scrollTo(0, 0)
  }, [id])

  useEffect(() => {
    if (!open) return
    const esc = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented) return
      // Esc first closes what is above, clears a search or leaves a field.
      if (document.querySelector('dialog[open], [popover]:popover-open:not(.toasts, .hint)')) return
      const t = e.target as HTMLElement
      if (t.closest('input, textarea, select, .chart-box')) {
        t.blur()
        return
      }
      onClose()
    }
    window.addEventListener('keydown', esc)
    return () => window.removeEventListener('keydown', esc)
  }, [open, onClose])

  if (!open && !shown) return null
  const on = !open ? '' : inside ? ' is-in' : ' is-set'
  return createPortal(
    <>
      <div className={`drawer-scrim${on}`} onClick={onClose} aria-hidden />
      <aside
        ref={panel}
        className={`lift drawer${on}${wide ? ' is-wide' : ''}`}
        role="dialog"
        aria-label={label}
        tabIndex={-1}
        onTransitionEnd={(e) => e.target === panel.current && e.propertyName === 'transform' && inside && setArrived(true)}
      >
        <div className="drawer-bar">{kept.current.bar}</div>
        <div className="drawer-scroll" ref={scroll}>
          <Arrived.Provider value={arrived}>{kept.current.children}</Arrived.Provider>
        </div>
      </aside>
    </>,
    document.body,
  )
}
