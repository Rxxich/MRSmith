import type { Ruleset } from '../lib/types'
import { fmtInterval, relTime } from '../lib/format'

/** The share of the update interval that has passed: 0 just built, 1 due. */
function passed(rs: Ruleset): number | null {
  if (!rs.intervalMin || !rs.state.lastRunAt) return null
  const elapsed = Date.now() - new Date(rs.state.lastRunAt).getTime()
  return Math.min(1, Math.max(0, elapsed / (rs.intervalMin * 60_000)))
}

/** The way from the last build of a set to the next one. */
export function Temper({ rs, legend }: { rs: Ruleset; legend?: boolean }) {
  const f = passed(rs)
  const building = rs.running || rs.state.status === 'pending'
  const failed = rs.state.status === 'error'
  const cls = building ? 'temper is-hot' : failed ? 'temper is-error' : rs.retry?.nextAt ? 'temper is-warn' : 'temper'
  const label = building
    ? 'Собирается…'
    : failed
      ? 'Последняя сборка с ошибкой'
      : f === null
        ? `Обновлён ${relTime(rs.state.lastRunAt)}, обновление вручную`
        : `Обновлён ${relTime(rs.state.lastRunAt)}, следующее обновление ${relTime(rs.state.nextRunAt)}`

  const bar = (
    <div className={cls} role="img" aria-label={label} title={label}>
      {!building && f !== null && <i style={{ transform: `scaleX(${Math.max(f, 0.02)})` }} />}
    </div>
  )
  if (!legend) return bar
  return (
    <div>
      {bar}
      <div className="temper-legend">
        <span>{building ? 'Собирается…' : `Обновлён ${relTime(rs.state.lastRunAt)}`}</span>
        <span>{rs.intervalMin ? `${fmtInterval(rs.intervalMin)}, следующее ${relTime(rs.state.nextRunAt)}` : 'Обновление вручную'}</span>
      </div>
    </div>
  )
}
