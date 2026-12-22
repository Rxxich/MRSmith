import { useState } from 'react'
import { api, errorText } from '../lib/api'
import { relTime } from '../lib/format'
import { useAsync } from '../lib/hooks'
import type { NodeView, ReputationReport, ReputationResult } from '../lib/types'
import { Button } from '../ui/core'

const REP_STATUS = { clean: 'не найден', listed: 'найден', unknown: 'не проверить' }

/** How clean the address is: the weight of the lists that found nothing, out of those that answered. */
function repScore(results: ReputationResult[]) {
  const checked = results.filter((x) => x.status !== 'unknown')
  const total = checked.reduce((a, x) => a + (x.weight || 1), 0)
  const clean = checked.filter((x) => x.status === 'clean').reduce((a, x) => a + (x.weight || 1), 0)
  return total ? Math.round((clean / total) * 100) : null
}

/** The node's address and domain against public block lists, checked on request. */
export function Reputation({ node: n }: { node: NodeView }) {
  // The last check, if any; a new one only by the button.
  const last = useAsync(() => api.get<ReputationReport | null>(`nodes/${n.id}/reputation`), [n.id, n.domain])
  const [fresh, setFresh] = useState<{ rep: ReputationReport; domain?: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [open, setOpen] = useState(false)
  // A check made before the domain changed no longer counts.
  const r = (fresh && fresh.domain === n.domain ? fresh.rep : null) || last.data
  const check = async () => {
    setBusy(true)
    setErr('')
    try {
      setFresh({ rep: await api.get<ReputationReport>(`nodes/${n.id}/reputation?refresh=1`), domain: n.domain })
    } catch (e) {
      setErr(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const listed = r?.results.filter((x) => x.status === 'listed' && !x.info) || []
  const near = r?.results.filter((x) => x.status === 'listed' && x.info) || []
  const clean = r?.results.filter((x) => x.status === 'clean') || []
  const unknown = r?.results.filter((x) => x.status === 'unknown') || []
  const score = r ? repScore(r.results) : null
  const tone = score === null ? 'muted' : score >= 90 && !listed.length ? 'ok' : score >= 60 ? 'warn' : 'error'
  const verdict = !r
    ? 'Ещё не проверялся. Проверка занимает несколько секунд.'
    : listed.length
      ? `Найден в списках: ${listed.map((x) => x.name).join(', ')}`
      : near.length
        ? `Сам адрес чист; в списках соседи по сети: ${near.map((x) => x.name).join(', ')}`
        : clean.length
          ? `Ни в одном списке не найден (${clean.length} из ${r.results.length})`
          : 'Ни один список не ответил'
  const row = (x: ReputationResult) => (
    <div key={x.id} className="rep-row">
      <span className={`dot ${x.status === 'clean' ? 'dot-ok' : x.status === 'listed' ? (x.info ? 'dot-pending' : 'dot-error') : 'dot-off'}`} aria-hidden />
      <div className="grow">
        <b>{x.name}</b> <span className="small muted">{x.kind === 'ip' ? r?.ip : r?.domain}</span>
        <div className="small muted">
          {x.status === 'listed' && <span className="rep-listed">{x.what ? `${x.what}. ` : 'Найден. '}</span>}
          {x.status === 'unknown' ? `Не ответил: ${x.note}` : `Список: ${x.about}`}
        </div>
      </div>
      <span className={`small rep-${x.status}`}>{REP_STATUS[x.status]}</span>
      <a className="small" href={x.delist} target="_blank" rel="noreferrer noopener">
        {x.status === 'listed' ? 'как убрать' : 'сайт'}
      </a>
    </div>
  )
  return (
    <div className="rep rep-alone">
      <div className="rep-head">
        <div className="grow">
          <b>Репутация адреса</b>
          <div className={`small pt-${tone}`}>{err || verdict}</div>
          {r && score !== null && (
            <div className="rep-score" title="Доля проверенных списков, где адреса и домена нет; важные списки весят больше">
              <span className="rep-bar">
                <i className={`rep-bar-${tone}`} style={{ width: `${Math.max(3, score)}%` }} />
              </span>
              <b className={`pt-${tone}`}>{score}%</b>
              <span className="small muted">{unknown.some((x) => x.weight >= 20) ? 'чистота по ответившим' : 'чистота'}</span>
            </div>
          )}
          {r && unknown.some((x) => x.weight >= 20) && (
            <div className="small pt-warn">
              Не ответили важные списки: {unknown.filter((x) => x.weight >= 20).map((x) => x.name).join(', ')}. Обычно это из-за DNS там, где работает
              панель; проверьте адрес на их сайте.
            </div>
          )}
          {r && (
            <div className="small muted">
              {r.ip}
              {r.domain ? ` и ${r.domain}` : ''} · {unknown.length ? `не ответили: ${unknown.map((x) => x.name).join(', ')} · ` : ''}
              {relTime(r.at)}
            </div>
          )}
        </div>
        <div className="row-flex">
          {r && (
            <Button size="sm" variant="ghost" onClick={() => setOpen((v) => !v)}>
              {open ? 'Скрыть' : 'Подробно'}
            </Button>
          )}
          <Button size="sm" busy={busy} onClick={check}>
            {r ? 'Проверить заново' : 'Проверить'}
          </Button>
        </div>
      </div>
      {r && (open || listed.length > 0) && (
        <div className="rep-list">{[...listed, ...near, ...(open ? [...clean, ...unknown] : [])].map(row)}</div>
      )}
    </div>
  )
}
