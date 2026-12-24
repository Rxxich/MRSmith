import { Link } from 'react-router-dom'
import { IconAlertTriangle, IconPlus } from '@tabler/icons-react'
import { api } from '../lib/api'
import { DOWNLOADS, RULES, count, fmtBytes, fmtNum, plural, relTime, rulesetDownloads } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { Overview, Ruleset } from '../lib/types'
import { Loading, Notice } from '../ui/core'
import { Roll } from '../ui/counter'
import { EventList } from './parts'

/** All sets at a glance: figures, what is broken, what changed lately. */
export function RulesetsSummary({ list }: { list: Ruleset[] }) {
  const ov = useAsync(() => api.get<Overview>('overview'), [])
  useInterval(() => void ov.reload(), 20_000)
  const o = ov.data
  const failing = list.filter((r) => r.state.status === 'error' || r.state.error || r.retry?.nextAt || r.retry?.gaveUp)
  const downloads = list.reduce((n, r) => n + rulesetDownloads(r).downloads, 0)
  const next = list
    .map((r) => r.state.nextRunAt)
    .filter((x): x is string => !!x)
    .sort()[0]

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Сводка</h1>
          <p>Каждый набор собирается из ссылок и файлов, очищается от дублей и публикуется по ссылке вашего домена.</p>
        </div>
        <Link to="/rulesets/new" className="btn btn-primary">
          <IconPlus size={17} /> Новый набор
        </Link>
      </div>
      {ov.error && <Notice tone="error">{ov.error.message}</Notice>}
      {!o ? (
        !ov.error && <Loading />
      ) : (
        <>
          <div className="now-grid">
            <Cell value={fmtNum(o.rulesets.rules)} label={`${plural(o.rulesets.rules, RULES)} во всех наборах`} />
            <Cell value={fmtNum(o.rulesets.auto)} label={`из ${count(o.rulesets.total, ['набора', 'наборов', 'наборов'])} обновляются сами${next ? `, ближайший ${relTime(next)}` : ''}`} />
            <Cell value={fmtNum(o.rulesets.sources)} label={plural(o.rulesets.sources, ['источник', 'источника', 'источников'])} />
            <Cell value={fmtNum(downloads)} label={`${plural(downloads, DOWNLOADS)} по ссылкам`} to="/downloads" />
            <Cell value={fmtNum(o.storage.objects)} label={`${plural(o.storage.objects, ['файл', 'файла', 'файлов'])} в ${count(o.storage.buckets, ['бакете', 'бакетах', 'бакетах'])}`} to="/storage" />
            <Cell value={fmtBytes(o.storage.bytes)} label="занято хранилищем" to="/storage" />
          </div>
          {failing.length > 0 && (
            <section>
              <h2 className="news-title">Не всё собралось</h2>
              <div className="rs-failing">
                {failing.map((r) => (
                  <Link key={r.id} to={`/rulesets/${r.id}`} className={r.state.status === 'error' || r.retry?.gaveUp ? 'is-bad' : undefined}>
                    <IconAlertTriangle size={16} aria-hidden />
                    <b>{r.name}</b>
                    <span className="truncate">{r.state.error || r.retry?.error || 'обновление не прошло'}</span>
                  </Link>
                ))}
              </div>
            </section>
          )}
          <section>
            <h2 className="news-title">Журнал изменений</h2>
            <EventList events={o.events} showName />
          </section>
        </>
      )}
    </div>
  )
}

function Cell({ value, label, to }: { value: string; label: string; to?: string }) {
  const inner = (
    <>
      <b>
        <Roll text={value} />
      </b>
      <span>{label}</span>
    </>
  )
  return to ? (
    <Link to={to} className="now-cell">
      {inner}
    </Link>
  ) : (
    <div className="now-cell">{inner}</div>
  )
}
