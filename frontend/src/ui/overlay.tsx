import { type ReactNode, createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { IconAlertTriangle, IconCircleCheck, IconX } from '@tabler/icons-react'
import { Button } from './core'

// ---- Modal -----------------------------------------------------------------

interface ModalProps {
  open: boolean
  onClose: () => void
  title: ReactNode
  children: ReactNode
  footer?: ReactNode
  wide?: boolean
  /** A panel at the right edge, full height: details next to the page. */
  side?: boolean
  /** Controls at the head, next to the title. */
  head?: ReactNode
}

/** How long a closing dialog still shows what it held (see overlay.css). */
export const LEAVE_MS = 240

/**
 * Keeps a dialog in the middle of the window on whole pixels. Centered by
 * margins it lands between two of them, and all its text is a little blurred.
 */
function useMiddle(ref: React.RefObject<HTMLDialogElement | null>, open: boolean, on: boolean) {
  useLayoutEffect(() => {
    const d = ref.current
    if (!d || !open || !on) return
    const place = () => {
      // offset*: the size without the scale it opens with
      const x = Math.round((document.documentElement.clientWidth - d.offsetWidth) / 2)
      const y = Math.round((window.innerHeight - d.offsetHeight) / 2)
      d.style.setProperty('--at-x', `${Math.max(0, x)}px`)
      d.style.setProperty('--at-y', `${Math.max(0, y)}px`)
    }
    place()
    const ro = new ResizeObserver(place)
    ro.observe(d)
    window.addEventListener('resize', place)
    return () => {
      ro.disconnect()
      window.removeEventListener('resize', place)
    }
  }, [ref, open, on])
}

/** Native <dialog>: focus trapping, Esc and inert background come for free. */
export function Modal({ open, onClose, title, children, footer, wide, side, head }: ModalProps) {
  const ref = useRef<HTMLDialogElement>(null)
  // While it leaves, the dialog keeps the content it had: the page has often
  // forgotten it already.
  const [shown, setShown] = useState(open)
  const kept = useRef({ title, children, footer, head })
  if (open) kept.current = { title, children, footer, head }
  if (open && !shown) setShown(true)
  // Before the first picture, so it opens where it stays.
  useLayoutEffect(() => {
    const d = ref.current
    if (open && d && !d.open) d.showModal()
  }, [open])
  useMiddle(ref, open, !side)
  useEffect(() => {
    if (open) return
    if (ref.current?.open) ref.current.close()
    const t = window.setTimeout(() => setShown(false), LEAVE_MS)
    return () => window.clearTimeout(t)
  }, [open])
  const c = kept.current
  // A press that began inside (text being selected) must not close it.
  const down = useRef(false)
  return (
    <dialog
      ref={ref}
      className={`lift modal${side ? ' sheet' : wide ? ' wide' : ''}`}
      onCancel={(e) => {
        // <input type=file> inside sends its own cancel up here.
        if (e.target !== ref.current) return
        e.preventDefault()
        onClose()
      }}
      onPointerDown={(e) => {
        down.current = e.target === ref.current
      }}
      onClick={(e) => {
        if (e.target === ref.current && down.current) onClose()
      }}
    >
      {(open || shown) && (
        <>
          <div className="modal-head">
            <h2>{c.title}</h2>
            {c.head && <div className="modal-head-tools">{c.head}</div>}
            <Button variant="ghost" size="sm" iconOnly onClick={onClose} aria-label="Закрыть" icon={<IconX size={17} />} />
          </div>
          <div className="modal-body">{c.children}</div>
          {c.footer && <div className="modal-foot">{c.footer}</div>}
        </>
      )}
    </dialog>
  )
}

// ---- Toasts ----------------------------------------------------------------

interface Toast {
  id: number
  text: ReactNode
  tone: 'ok' | 'error'
  out?: boolean
}

interface Overlay {
  toast: (text: ReactNode, tone?: 'ok' | 'error') => void
  confirm: (opts: ConfirmOptions) => Promise<boolean>
}

interface ConfirmOptions {
  title: string
  body?: ReactNode
  confirm: string
  danger?: boolean
}

const OverlayContext = createContext<Overlay | null>(null)

export function OverlayProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([])
  const [ask, setAsk] = useState<ConfirmOptions | null>(null)
  const seq = useRef(0)
  const layer = useRef<HTMLDivElement>(null)

  const drop = useCallback((id: number) => {
    setToasts((all) => all.map((x) => (x.id === id ? { ...x, out: true } : x)))
    window.setTimeout(() => setToasts((all) => all.filter((x) => x.id !== id)), 160)
  }, [])

  const toast = useCallback(
    (text: ReactNode, tone: 'ok' | 'error' = 'ok') => {
      const id = ++seq.current
      setToasts((t) => [...t.slice(-3), { id, text, tone }])
      window.setTimeout(() => drop(id), tone === 'error' ? 7000 : 3500)
    },
    [drop],
  )

  // Shown again for each message: the last one opened lies on top, so a
  // dialog that came up later does not cover it.
  const last = toasts[toasts.length - 1]?.id
  useEffect(() => {
    const el = layer.current
    if (!el || typeof el.showPopover !== 'function') return
    if (el.matches(':popover-open')) el.hidePopover()
    if (last !== undefined) el.showPopover()
  }, [last])

  // A question asked over another one answers the first with a no.
  const waiting = useRef<((v: boolean) => void) | null>(null)
  const confirm = useCallback(
    (opts: ConfirmOptions) =>
      new Promise<boolean>((resolve) => {
        waiting.current?.(false)
        waiting.current = resolve
        setAsk(opts)
      }),
    [],
  )

  const answer = (v: boolean) => {
    waiting.current?.(v)
    waiting.current = null
    setAsk(null)
  }

  return (
    <OverlayContext.Provider value={{ toast, confirm }}>
      {children}
      <Modal
        open={!!ask}
        onClose={() => answer(false)}
        title={ask?.title}
        footer={
          <>
            <Button variant="ghost" onClick={() => answer(false)}>
              Отмена
            </Button>
            <Button variant={ask?.danger ? 'danger' : 'primary'} onClick={() => answer(true)} autoFocus>
              {ask?.confirm}
            </Button>
          </>
        }
      >
        {ask?.body && <div className="dim">{ask.body}</div>}
      </Modal>
      <div className="toasts" aria-live="polite" popover="manual" ref={layer}>
        {toasts.map((t) => (
          <div key={t.id} className={t.out ? 'toast is-out' : 'toast'} role={t.tone === 'error' ? 'alert' : 'status'}>
            {t.tone === 'error' ? (
              <IconAlertTriangle size={18} color="var(--bad)" aria-hidden />
            ) : (
              <IconCircleCheck size={18} color="var(--ok)" aria-hidden />
            )}
            <div className="grow">{t.text}</div>
            <button type="button" className="btn btn-ghost btn-sm btn-icon" aria-label="Скрыть" onClick={() => drop(t.id)}>
              <IconX size={15} />
            </button>
          </div>
        ))}
      </div>
    </OverlayContext.Provider>
  )
}

export function useOverlay(): Overlay {
  const ctx = useContext(OverlayContext)
  if (!ctx) throw new Error('OverlayProvider missing')
  return ctx
}
