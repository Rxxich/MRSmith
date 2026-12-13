import { useId, useState } from 'react'
import { count } from '../lib/format'
import { Select } from './core'

/** How often something is checked: by hand, or every N minutes, hours,
 *  days or weeks, picked with a slider. The value is in minutes. */
export type IntervalUnit = 'off' | 'min' | 'hour' | 'day' | 'week'

const UNITS: Record<Exclude<IntervalUnit, 'off'>, { label: string; minutes: number; from: number; to: number; step: number; start: number }> = {
  min: { label: 'По минутам', minutes: 1, from: 5, to: 55, step: 5, start: 30 },
  hour: { label: 'По часам', minutes: 60, from: 1, to: 24, step: 1, start: 6 },
  day: { label: 'По дням', minutes: 1440, from: 1, to: 7, step: 1, start: 1 },
  week: { label: 'По неделям', minutes: 10080, from: 1, to: 4, step: 1, start: 1 },
}

const FORMS: Record<Exclude<IntervalUnit, 'off'>, [string, string, string]> = {
  min: ['минуту', 'минуты', 'минут'],
  hour: ['час', 'часа', 'часов'],
  day: ['день', 'дня', 'дней'],
  week: ['неделю', 'недели', 'недель'],
}

/** The slider's label, in the unit picked: 24 hours stay "24 часа". */
function sliderText(n: number, u: Exclude<IntervalUnit, 'off'>) {
  if (n === 1) return u === 'min' ? 'каждую минуту' : u === 'hour' ? 'каждый час' : u === 'day' ? 'каждый день' : 'каждую неделю'
  return `раз в ${count(n, FORMS[u])}`
}

/** Whether minutes can be shown in this unit: the top of one slider is the
 *  bottom of the next (24 hours, 1 day), so both fit. */
function fits(min: number, u: IntervalUnit): boolean {
  if (u === 'off') return min === 0
  const d = UNITS[u]
  const n = min / d.minutes
  return min > 0 && Number.isInteger(n) && n >= d.from && n <= d.to && n % d.step === 0
}

/** Splits minutes into the unit and count the picker shows. */
export function splitInterval(min: number, units: IntervalUnit[]): { unit: IntervalUnit; n: number } {
  if (!min) return { unit: 'off', n: 0 }
  for (const u of ['week', 'day', 'hour', 'min'] as const) {
    const d = UNITS[u]
    if (!units.includes(u) || min % d.minutes !== 0) continue
    const n = min / d.minutes
    if (n >= d.from && n <= d.to && n % d.step === 0) return { unit: u, n }
  }
  // An odd value from before the slider: round to the nearest hour.
  const u = units.includes('hour') ? 'hour' : (units.find((x) => x !== 'off') as Exclude<IntervalUnit, 'off'>)
  const d = UNITS[u as Exclude<IntervalUnit, 'off'>]
  return { unit: u, n: Math.min(d.to, Math.max(d.from, Math.round(min / d.minutes))) }
}

type Props = {
  value: number
  onChange: (minutes: number) => void
  units?: IntervalUnit[]
  label?: string
  hint?: string
}

export function IntervalPicker({ value, onChange, units = ['off', 'min', 'hour', 'day', 'week'], label = 'Проверять обновления', hint }: Props) {
  const id = useId()
  // The unit picked by hand stays as long as the value fits it: dragging
  // hours to 24 must not turn into "1 day", nor 7 days into "1 week".
  const [picked, setPicked] = useState<IntervalUnit>(() => splitInterval(value, units).unit)
  const unit = fits(value, picked) ? picked : splitInterval(value, units).unit
  const n = unit === 'off' ? 0 : value / UNITS[unit].minutes
  const d = unit === 'off' ? null : UNITS[unit]
  return (
    <div className="field interval">
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      <Select
        id={id}
        value={unit}
        onChange={(e) => {
          const u = e.target.value as IntervalUnit
          setPicked(u)
          onChange(u === 'off' ? 0 : UNITS[u].start * UNITS[u].minutes)
        }}
      >
        {units.map((u) => (
          <option key={u} value={u}>
            {u === 'off' ? 'Только вручную' : UNITS[u].label}
          </option>
        ))}
      </Select>
      {d && (
        <div className="interval-slider">
          <input
            type="range"
            min={d.from}
            max={d.to}
            step={d.step}
            value={n}
            onChange={(e) => {
              setPicked(unit)
              onChange(Number(e.target.value) * d.minutes)
            }}
            aria-label={`${d.label}: ${sliderText(n, unit as Exclude<IntervalUnit, 'off'>)}`}
          />
          <output>{sliderText(n, unit as Exclude<IntervalUnit, 'off'>)}</output>
        </div>
      )}
      {hint && <span className="field-hint">{hint}</span>}
    </div>
  )
}
