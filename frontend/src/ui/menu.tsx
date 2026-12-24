import { type ReactNode, useId, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Button } from './core'

export interface MenuItem {
  label: ReactNode
  icon?: ReactNode
  /** Small words at the right. */
  note?: ReactNode
  onClick?: () => void
  to?: string
  /** Leaves the panel: opens in a new tab. */
  href?: string
  danger?: boolean
  disabled?: boolean
  title?: string
  /** One of several, and this is the one chosen. */
  checked?: boolean
}

interface MenuProps {
  /** The name of the button for those who do not see its icon. */
  label: string
  icon?: ReactNode
  text?: ReactNode
  size?: 'md' | 'sm'
  variant?: 'secondary' | 'ghost' | 'primary'
  items: (MenuItem | 'line' | false | undefined | null)[]
  disabled?: boolean
  /** Only as wide as its words. */
  narrow?: boolean
}

/** Puts what has just opened next to its button, where there is room. */
export function place(p: HTMLElement | null, by: HTMLElement | null) {
  const b = by?.getBoundingClientRect()
  if (!p || !b) return
  // offset*, not the rectangle: it opens slightly smaller than it is
  const w = p.offsetWidth
  const h = p.offsetHeight
  const up = b.bottom + 6 + h > innerHeight - 8 && b.top - 6 - h > 8
  const right = b.left + w > innerWidth - 8 || b.left > innerWidth / 2
  const x = right ? b.right - w : b.left
  p.style.left = `${Math.round(Math.max(8, Math.min(innerWidth - w - 8, x)))}px`
  p.style.top = `${Math.round(up ? b.top - 6 - h : Math.max(8, Math.min(b.bottom + 6, innerHeight - h - 8)))}px`
  p.style.setProperty('--from-x', right ? '100%' : '0')
  p.style.setProperty('--from-y', up ? '100%' : '0')
}

/** A button that opens a note: for words that are needed once, not on every visit. */
export function Note({ label, icon, children }: { label: string; icon?: ReactNode; children: ReactNode }) {
  const id = useId()
  const btn = useRef<HTMLButtonElement>(null)
  const pop = useRef<HTMLDivElement>(null)
  return (
    <>
      <Button ref={btn} variant="ghost" icon={icon} popoverTarget={id}>
        {label}
      </Button>
      <div id={id} ref={pop} popover="auto" role="note" className="menu-pop note-pop" onToggle={(e) => e.newState === 'open' && place(pop.current, btn.current)}>
        {children}
      </div>
    </>
  )
}

/** A button with a small menu: the browser keeps it on top and closes it by Esc or a click aside. */
export function Menu({ label, icon, text, size, variant = 'secondary', items, disabled, narrow }: MenuProps) {
  const id = useId()
  const btn = useRef<HTMLButtonElement>(null)
  const pop = useRef<HTMLDivElement>(null)
  const [open, setOpen] = useState(false)

  const close = () => pop.current?.hidePopover()
  const move = (step: number, from?: 'start' | 'end') => {
    const all = [...(pop.current?.querySelectorAll<HTMLElement>('button:not(:disabled), a') || [])]
    if (!all.length) return
    const i = all.indexOf(document.activeElement as HTMLElement)
    const n = from === 'start' ? 0 : from === 'end' ? all.length - 1 : (i + step + all.length) % all.length
    all[n].focus()
  }

  return (
    <>
      <Button
        ref={btn}
        variant={variant}
        size={size}
        icon={icon}
        iconOnly={!text}
        aria-label={text && !narrow ? undefined : label}
        title={text ? undefined : label}
        aria-haspopup="menu"
        aria-expanded={open}
        disabled={disabled}
        popoverTarget={id}
      >
        {text}
      </Button>
      <div
        id={id}
        ref={pop}
        popover="auto"
        role="menu"
        aria-label={label}
        className={narrow ? 'menu-pop is-narrow' : 'menu-pop'}
        onToggle={(e) => {
          const on = e.newState === 'open'
          setOpen(on)
          if (on) {
            place(pop.current, btn.current)
            if (btn.current?.matches(':focus-visible')) move(0, 'start')
          }
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown') move(1)
          else if (e.key === 'ArrowUp') move(-1)
          else if (e.key === 'Home') move(0, 'start')
          else if (e.key === 'End') move(0, 'end')
          else return
          e.preventDefault()
        }}
      >
        {items.map((x, i) => {
          if (!x) return null
          if (x === 'line') return <hr key={i} />
          const inner = (
            <>
              {x.icon}
              <span>{x.label}</span>
              {x.note && <small>{x.note}</small>}
            </>
          )
          const cls = x.danger ? 'is-danger' : undefined
          if (x.to)
            return (
              <Link key={i} role="menuitem" className={cls} to={x.to} title={x.title} onClick={close}>
                {inner}
              </Link>
            )
          if (x.href)
            return (
              <a key={i} role="menuitem" className={cls} href={x.href} title={x.title} target="_blank" rel="noopener noreferrer" onClick={close}>
                {inner}
              </a>
            )
          return (
            <button
              key={i}
              type="button"
              role={x.checked === undefined ? 'menuitem' : 'menuitemradio'}
              aria-checked={x.checked}
              className={cls}
              disabled={x.disabled}
              title={x.title}
              onClick={() => {
                close()
                x.onClick?.()
              }}
            >
              {inner}
            </button>
          )
        })}
      </div>
    </>
  )
}
