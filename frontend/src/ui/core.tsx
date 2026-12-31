import {
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
  forwardRef,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { IconAlertTriangle, IconCheck, IconCopy, IconInfoCircle, IconLoader2, IconSearch, IconX } from '@tabler/icons-react'
import type { Behavior, Status } from '../lib/types'

type Variant = 'primary' | 'secondary' | 'ghost' | 'danger'

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant
  size?: 'md' | 'sm'
  icon?: ReactNode
  busy?: boolean
  iconOnly?: boolean
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = 'secondary', size = 'md', icon, busy, iconOnly, className = '', children, disabled, type = 'button', ...rest },
  ref,
) {
  const cls = ['btn', `btn-${variant}`, size === 'sm' && 'btn-sm', iconOnly && 'btn-icon', className].filter(Boolean).join(' ')
  return (
    <button ref={ref} type={type} className={cls} disabled={disabled || busy} aria-busy={busy || undefined} {...rest}>
      {busy ? <IconLoader2 size={size === 'sm' ? 14 : 16} className="spin" aria-hidden /> : icon}
      {children}
    </button>
  )
})

interface FieldProps {
  label: ReactNode
  hint?: ReactNode
  error?: string
  children: (id: string) => ReactNode
  className?: string
}

export function Field({ label, hint, error, children, className }: FieldProps) {
  const id = useId()
  return (
    <div className={['field', className].filter(Boolean).join(' ')}>
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      {children(id)}
      {error ? <span className="field-error">{error}</span> : hint ? <span className="field-hint">{hint}</span> : null}
    </div>
  )
}

export const Input = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement> & { mono?: boolean }>(
  function Input({ mono, className = '', ...rest }, ref) {
    return <input ref={ref} className={['input', mono && 'mono', className].filter(Boolean).join(' ')} {...rest} />
  },
)

type SearchBoxProps = {
  value: string
  onChange: (value: string) => void
  placeholder: string
  label?: string
  className?: string
}

/** A search field: a magnifier while empty, a button that clears it once
 * something is typed. Escape clears it too. */
export function SearchBox({ value, onChange, placeholder, label = placeholder, className = '' }: SearchBoxProps) {
  const ref = useRef<HTMLInputElement>(null)
  return (
    <div className={['search-box', className].filter(Boolean).join(' ')}>
      <Input
        ref={ref}
        type="search"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape' && value) {
            e.preventDefault()
            onChange('')
          }
        }}
        placeholder={placeholder}
        aria-label={label}
      />
      {value ? (
        <button
          type="button"
          className="search-clear"
          onClick={() => {
            onChange('')
            ref.current?.focus()
          }}
          title="Очистить поиск"
          aria-label="Очистить поиск"
        >
          <IconX size={15} aria-hidden />
        </button>
      ) : (
        <IconSearch size={16} className="muted search-icon" aria-hidden />
      )}
    </div>
  )
}

export function Textarea(props: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea className="textarea" spellCheck={false} {...props} />
}

export function Select({ children, className = 'select', ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select className={className} {...rest}>
      {children}
    </select>
  )
}

interface SwitchProps {
  checked: boolean
  onChange: (v: boolean) => void
  label: ReactNode
  hint?: ReactNode
  disabled?: boolean
}

export function Switch({ checked, onChange, label, hint, disabled }: SwitchProps) {
  return (
    <label className="switch">
      <input type="checkbox" role="switch" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span className="switch-text">
        <span>{label}</span>
        {hint && <small>{hint}</small>}
      </span>
    </label>
  )
}

interface SegmentedProps<T extends string> {
  value: T
  options: { value: T; label: ReactNode; icon?: ReactNode }[]
  onChange: (v: T) => void
  label: string
  disabled?: boolean
}

/**
 * Measures the chosen button of a row and hands its place to CSS, where one
 * mark (a pill, an underline) slides to it.
 */
function useMark(on: string, value: string, count: number) {
  const box = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const place = () => {
      const b = el.querySelector<HTMLElement>(on)
      // Not laid out yet (a dialog still closed, a hidden tab): no mark,
      // the button shows its own background until it can be measured.
      if (!b || !b.offsetWidth) {
        el.style.removeProperty('--thumb-w')
        el.style.removeProperty('--thumb-n')
        return
      }
      // All read before anything is written: each question after a change lays the page out anew.
      const { offsetLeft: x, offsetTop: y, offsetWidth: w, offsetHeight: h } = b
      // The first time it is measured the mark appears in place; it only
      // slides from one choice to another.
      if (!el.style.getPropertyValue('--thumb-w')) {
        el.style.setProperty('--thumb-t', '0s')
        requestAnimationFrame(() => requestAnimationFrame(() => el.style.removeProperty('--thumb-t')))
      }
      el.style.setProperty('--thumb-x', `${x}px`)
      el.style.setProperty('--thumb-y', `${y}px`)
      el.style.setProperty('--thumb-w', `${w}px`)
      el.style.setProperty('--thumb-n', `${w}`)
      el.style.setProperty('--thumb-h', `${h}px`)
    }
    place()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(place)
    ro.observe(el)
    el.querySelectorAll('button').forEach((x) => ro.observe(x))
    return () => ro.disconnect()
  }, [on, value, count])
  return box
}

export function Segmented<T extends string>({ value, options, onChange, label, disabled }: SegmentedProps<T>) {
  const box = useMark('button[aria-pressed="true"]', value, options.length)
  return (
    <div className="segmented" role="group" aria-label={label} ref={box}>
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={o.value === value} disabled={disabled} onClick={() => onChange(o.value)}>
          {o.icon}
          {o.label}
        </button>
      ))}
    </div>
  )
}

export interface TabItem<T extends string> {
  value: T
  label: ReactNode
  icon?: ReactNode
  /** Shown after the name: a count, a mark. */
  extra?: ReactNode
  title?: string
}

/** Tabs with one underline that slides between them. Arrows move, as the pattern asks. */
export function Tabs<T extends string>({ value, items, onChange, label, className }: { value: T; items: TabItem<T>[]; onChange: (v: T) => void; label?: string; className?: string }) {
  const box = useMark('button[aria-selected="true"]', value, items.length)
  // On a narrow screen the chosen tab must not stay past the edge.
  useLayoutEffect(() => {
    const el = box.current
    const b = el?.querySelector<HTMLElement>('button[aria-selected="true"]')
    if (!el || !b) return
    const show = () => {
      if (el.scrollWidth > el.clientWidth) el.scrollTo({ left: b.offsetLeft - (el.clientWidth - b.offsetWidth) / 2, behavior: 'smooth' })
    }
    show()
    // The counts come later and push it aside; once a finger moves the tabs, they stay where it left them.
    const ro = new ResizeObserver(show)
    el.querySelectorAll('button').forEach((x) => ro.observe(x))
    const stop = () => ro.disconnect()
    for (const n of ['pointerdown', 'wheel'] as const) el.addEventListener(n, stop, { passive: true })
    return () => {
      stop()
      for (const n of ['pointerdown', 'wheel'] as const) el.removeEventListener(n, stop)
    }
  }, [box, value])
  return (
    <div
      className={className ? `tabs ${className}` : 'tabs'}
      role="tablist"
      aria-label={label}
      ref={box}
      onKeyDown={(e) => {
        const step = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0
        if (!step) return
        e.preventDefault()
        const i = (items.findIndex((x) => x.value === value) + step + items.length) % items.length
        onChange(items[i].value)
        ;(e.currentTarget.children[i] as HTMLElement | undefined)?.focus()
      }}
    >
      {items.map((x) => (
        <button key={x.value} type="button" role="tab" aria-selected={x.value === value} tabIndex={x.value === value ? 0 : -1} title={x.title} onClick={() => onChange(x.value)}>
          {x.icon}
          {x.label}
          {x.extra}
        </button>
      ))}
    </div>
  )
}

const BEHAVIOR_TEXT: Record<Behavior, string> = { auto: 'авто', domain: 'domain', ipcidr: 'ipcidr', classical: 'classical' }

export function BehaviorTag({ behavior }: { behavior?: Behavior }) {
  const b = behavior || 'auto'
  return <span className={`tag tag-${b}`}>{BEHAVIOR_TEXT[b]}</span>
}

export function StatusDot({ status }: { status: Status | 'running' }) {
  const cls = status === 'running' ? 'dot-pending' : status === 'ok' ? 'dot-ok' : status === 'error' ? 'dot-error' : 'dot-pending'
  return <span className={`dot ${cls}`} aria-hidden />
}

export function Notice({ tone = 'info', children }: { tone?: 'info' | 'warn' | 'error'; children: ReactNode }) {
  const Icon = tone === 'info' ? IconInfoCircle : IconAlertTriangle
  return (
    <div className={`notice notice-${tone}`} role={tone === 'error' ? 'alert' : undefined}>
      <Icon size={17} aria-hidden />
      <div className="grow">{children}</div>
    </div>
  )
}

export function Loading({ children = 'Загрузка…' }: { children?: ReactNode }) {
  return (
    <div className="loading" role="status">
      <IconLoader2 size={18} aria-hidden />
      {children}
    </div>
  )
}

export function Empty({ icon, title, children, action }: { icon: ReactNode; title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      {icon}
      <h3>{title}</h3>
      {children && <p>{children}</p>}
      {action}
    </div>
  )
}

export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text)
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    document.body.appendChild(ta)
    ta.select()
    document.execCommand('copy')
    ta.remove()
  }
}

/** A small labelled button that copies text, e.g. one link of a rule set. */
export function CopyChip({ text, label, title }: { text: string; label: string; title: string }) {
  const [done, setDone] = useState(false)
  return (
    <button
      type="button"
      className={done ? 'copy-chip done' : 'copy-chip'}
      title={done ? 'Ссылка скопирована' : title}
      aria-label={done ? 'Ссылка скопирована' : title}
      onClick={async () => {
        await copyText(text)
        setDone(true)
        window.setTimeout(() => setDone(false), 1400)
      }}
    >
      {label}
      {done ? <IconCheck size={12} aria-hidden /> : <IconCopy size={12} aria-hidden />}
    </button>
  )
}

/** Copies text and briefly confirms with a check mark. */
export function CopyButton({ text, label = 'Скопировать', size = 'sm' }: { text: string; label?: string; size?: 'sm' | 'md' }) {
  const [done, setDone] = useState(false)
  const copy = async () => {
    await copyText(text)
    setDone(true)
    window.setTimeout(() => setDone(false), 1400)
  }
  return (
    <Button
      variant="ghost"
      size={size}
      iconOnly
      onClick={copy}
      aria-label={done ? 'Скопировано' : label}
      title={done ? 'Скопировано' : label}
      icon={done ? <IconCheck size={15} color="var(--ok)" /> : <IconCopy size={15} />}
    />
  )
}

export function CopyField({ value }: { value: string }) {
  return (
    <div className="copy">
      <code title={value}>{value}</code>
      <CopyButton text={value} label="Скопировать ссылку" />
    </div>
  )
}

/** Renders a rule with its syntax prefix dimmed so the host stands out. */
export function RuleText({ rule }: { rule: string }) {
  const comma = rule.indexOf(',')
  if (comma > 0 && /^[A-Z0-9-]+$/.test(rule.slice(0, comma))) {
    return (
      <>
        <span className="rule-type">{rule.slice(0, comma + 1)}</span>
        {rule.slice(comma + 1)}
      </>
    )
  }
  const m = /^(\+\.|\.|\*\.)/.exec(rule)
  if (m) {
    return (
      <>
        <span className="rule-prefix">{m[1]}</span>
        {rule.slice(m[1].length)}
      </>
    )
  }
  return <>{rule}</>
}

/** Slides in from below while the page holds changes that are not saved. */
export function SaveBar({ show, busy, onSave, onReset, children = 'Есть несохранённые изменения' }: { show: boolean; busy: boolean; onSave: () => void; onReset: () => void; children?: ReactNode }) {
  return (
    <div className={show ? 'save-bar is-in' : 'save-bar'} role="region" aria-label="Сохранение" inert={!show}>
      <span>{children}</span>
      <Button variant="ghost" size="sm" disabled={busy} onClick={onReset}>
        Отменить
      </Button>
      <Button variant="primary" size="sm" busy={busy} onClick={onSave}>
        Сохранить
      </Button>
    </div>
  )
}
