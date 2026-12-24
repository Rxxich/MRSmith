import { type KeyboardEvent, useId, useRef, useState } from 'react'
import { IconCalendarMonth, IconChevronLeft, IconChevronRight } from '@tabler/icons-react'
import { type Days, daysText, midnight, monthName, monthStart } from '../lib/period'
import { count } from '../lib/format'
import { Button } from './core'
import { place } from './menu'

const WEEK = ['Пн', 'Вт', 'Ср', 'Чт', 'Пт', 'Сб', 'Вс']
const longDay = new Intl.DateTimeFormat('ru', { day: 'numeric', month: 'long', year: 'numeric' })

interface Props {
  /** The dates chosen now, if it is dates. */
  value?: Days | null
  /** The first moment there is anything to show for. */
  since?: number
  onPick: (d: Days) => void
}

/** A button with a calendar: the first day, the last day, or a whole month at once. */
export function CalendarButton({ value, since, onPick }: Props) {
  const id = useId()
  const btn = useRef<HTMLButtonElement>(null)
  const pop = useRef<HTMLDivElement>(null)
  const grid = useRef<HTMLDivElement>(null)
  const today = midnight(Date.now())
  const least = since ? midnight(since) : 0
  const [month, setMonth] = useState(() => monthStart(today))
  // The first day has been clicked; the second click ends the stretch.
  const [first, setFirst] = useState<number | null>(null)
  const [over, setOver] = useState<number | null>(null)
  const [open, setOpen] = useState(false)

  const lead = (new Date(month).getDay() + 6) % 7
  const len = Math.round((monthStart(month, 1) - month) / 86400e3)
  const days = Array.from({ length: len }, (_, i) => midnight(month, i))
  const can = (d: number) => d >= least && d <= today
  const last = value ? midnight(value.to, -1) : null
  const [a, b] = first === null ? [value ? value.from : null, last] : [Math.min(first, over ?? first), Math.max(first, over ?? first)]

  const pick = (from: number, to: number) => {
    onPick({ from, to: midnight(to, 1) })
    pop.current?.hidePopover()
  }
  const click = (d: number) => {
    if (first === null) {
      setFirst(d)
      setOver(d)
    } else pick(Math.min(first, d), Math.max(first, d))
  }
  const onKey = (e: KeyboardEvent) => {
    const step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[e.key]
    const at = Number((document.activeElement as HTMLElement | null)?.dataset.day)
    if (!step || !at) return
    e.preventDefault()
    const to = midnight(at, step)
    if (!can(to)) return
    setMonth(monthStart(to))
    if (first !== null) setOver(to)
    requestAnimationFrame(() => grid.current?.querySelector<HTMLElement>(`[data-day="${to}"]`)?.focus())
  }

  const wholeMonth = { from: month, to: monthStart(month, 1) }
  const year = new Date(month).getFullYear()
  const wholeYear = { from: new Date(year, 0, 1).getTime(), to: new Date(year + 1, 0, 1).getTime() }
  const focusable = days.find((d) => d === a && can(d)) ?? days.find((d) => d === today) ?? days.find(can)

  return (
    <>
      <Button
        ref={btn}
        className={value ? 'cal-btn is-on' : 'cal-btn'}
        icon={<IconCalendarMonth size={17} />}
        iconOnly={!value}
        title="Выбрать даты"
        aria-label={value ? `Даты: ${daysText(value)}` : 'Выбрать даты'}
        aria-haspopup="dialog"
        aria-expanded={open}
        popoverTarget={id}
      >
        {value && daysText(value)}
      </Button>
      <div
        id={id}
        ref={pop}
        popover="auto"
        role="dialog"
        aria-label="Даты"
        className="menu-pop cal-pop"
        onBeforeToggle={(e) => {
          if (e.newState !== 'open') return
          setFirst(null)
          setOver(null)
          setMonth(monthStart(value ? midnight(value.to, -1) : today))
        }}
        onToggle={(e) => {
          const on = e.newState === 'open'
          setOpen(on)
          if (on) place(pop.current, btn.current)
        }}
        onKeyDown={onKey}
      >
        <div className="cal-head">
          <Button size="sm" variant="ghost" iconOnly icon={<IconChevronLeft size={17} />} aria-label="Прошлый месяц" disabled={month <= least} onClick={() => setMonth(monthStart(month, -1))} />
          <b aria-live="polite">
            {monthName(month)} {year}
          </b>
          <Button size="sm" variant="ghost" iconOnly icon={<IconChevronRight size={17} />} aria-label="Следующий месяц" disabled={monthStart(month, 1) > today} onClick={() => setMonth(monthStart(month, 1))} />
        </div>
        <div className="cal-grid" ref={grid} onPointerLeave={() => first !== null && setOver(first)}>
          {WEEK.map((w) => (
            <span key={w} className="cal-week" aria-hidden>
              {w}
            </span>
          ))}
          {days.map((d, i) => {
            const cls = [
              a !== null && b !== null && d >= a && d <= b && 'is-in',
              d === a && 'is-from',
              d === b && 'is-to',
              d === today && 'is-today',
            ]
            return (
              <button
                key={d}
                type="button"
                data-day={d}
                className={`cal-day ${cls.filter(Boolean).join(' ')}`}
                style={i === 0 ? { gridColumnStart: lead + 1 } : undefined}
                disabled={!can(d)}
                tabIndex={d === focusable ? 0 : -1}
                aria-label={longDay.format(d)}
                aria-pressed={a !== null && b !== null && d >= a && d <= b}
                onClick={() => click(d)}
                onPointerEnter={() => first !== null && setOver(d)}
              >
                <span>{i + 1}</span>
              </button>
            )
          })}
        </div>
        <p className="cal-note" aria-live="polite">
          {first === null
            ? 'Нажмите первый день, потом последний'
            : a === b
              ? 'Теперь последний день. Тот же — только он один'
              : `${daysText({ from: a!, to: midnight(b!, 1) })}: ${count(Math.round((b! - a!) / 86400e3) + 1, ['день', 'дня', 'дней'])}`}
        </p>
        <div className="cal-quick">
          <Button size="sm" disabled={wholeMonth.to <= least} onClick={() => pick(wholeMonth.from, midnight(wholeMonth.to, -1))}>
            Весь месяц
          </Button>
          <Button size="sm" onClick={() => pick(wholeYear.from, midnight(wholeYear.to, -1))}>
            {year} год
          </Button>
          {since && (
            <Button size="sm" onClick={() => pick(least, today)}>
              Всё время
            </Button>
          )}
        </div>
      </div>
    </>
  )
}
