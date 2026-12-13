import { type MouseEvent, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconBell, IconBellOff, IconClock, IconListDetails, IconLock, IconPlus, IconRefresh, IconTrash, IconX } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { useMe } from '../app/auth'
import { DOWNLOADS, count, counterTitle, fmtNum, relTime, rulesetDownloads, rulesetLink, fmtInterval } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { Ruleset, RulesetEvent } from '../lib/types'
import { BehaviorTag, Button, CopyChip, Empty, Loading, Notice, SearchBox } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { IntervalPicker } from '../ui/interval'
import { Temper } from '../ui/temper'

export function Rulesets() {
  useTitle('Наборы правил')
  useNow()
  const me = useMe()
  const { toast, confirm } = useOverlay()
  const list = useAsync(() => api.get<Ruleset[]>('rulesets'), [])
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState<string | null>(null)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [bulkBusy, setBulkBusy] = useState('')
  const [intervalOpen, setIntervalOpen] = useState(false)
  const [interval, setIntervalValue] = useState(360)
  const anyRunning = !!list.data?.some((r) => r.running || r.queued || r.state.status === 'pending')
  useInterval(() => void list.reload(), anyRunning ? 1500 : 20_000)

  const refresh = async (rs: Ruleset) => {
    setBusy(rs.id)
    try {
      const res = await api.post<{ ruleset: Ruleset; event: RulesetEvent }>(`rulesets/${rs.id}/refresh`)
      list.setData((all) => all?.map((x) => (x.id === rs.id ? res.ruleset : x)))
      const ev = res.event
      toast(
        ev.kind === 'error'
          ? `${rs.name}: ${ev.message}`
          : ev.kind === 'changed'
            ? `${rs.name}: +${fmtNum(ev.added)} −${fmtNum(ev.removed)}`
            : `${rs.name}: без изменений`,
        ev.kind === 'error' ? 'error' : 'ok',
      )
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(null)
    }
  }

  const items = (list.data || []).filter((r) => {
    const s = q.trim().toLowerCase()
    return !s || r.name.toLowerCase().includes(s) || r.slug.includes(s)
  })
  // Only sets still in the list count: one deleted elsewhere drops out.
  const chosen = (list.data || []).filter((r) => picked.has(r.id))
  const allShown = items.length > 0 && items.every((r) => picked.has(r.id))
  const toggle = (id: string) =>
    setPicked((p) => {
      const n = new Set(p)
      if (n.has(id)) n.delete(id)
      else n.add(id)
      return n
    })
  // Once a set is picked, a click anywhere on a row picks or drops it;
  // buttons, checkboxes and Ctrl/Shift-clicks on the name keep their jobs.
  const selecting = chosen.length > 0
  const modified = (e: MouseEvent) => e.ctrlKey || e.metaKey || e.shiftKey || e.altKey || e.button !== 0
  const rowClick = (e: MouseEvent, id: string) => {
    const t = e.target as HTMLElement
    if (t.closest('button, input, label') || modified(e)) return
    if (t.closest('a') && !e.defaultPrevented) return
    toggle(id)
  }
  const toggleAll = () =>
    setPicked((p) => {
      const n = new Set(p)
      for (const r of items) {
        if (allShown) n.delete(r.id)
        else n.add(r.id)
      }
      return n
    })

  const bulk = async (action: 'refresh' | 'interval' | 'notify' | 'delete', extra: Record<string, unknown> = {}) => {
    const ids = chosen.map((r) => r.id)
    if (!ids.length) return
    const sets = count(ids.length, ['набор', 'набора', 'наборов'])
    if (action === 'delete') {
      const ok = await confirm({
        title: `Удалить ${sets}?`,
        body: (
          <>
            Ссылки на их файлы перестанут работать у всех клиентов. Источники в хранилище останутся.
            <span className="bulk-names">{chosen.map((r) => r.name).join(', ')}</span>
          </>
        ),
        confirm: `Удалить ${sets}`,
        danger: true,
      })
      if (!ok) return
    }
    setBulkBusy(action)
    try {
      const r = await api.post<{ done: number; picked: number }>('rulesets/bulk', { ids, action, ...extra })
      const done = count(r.done, ['набор', 'набора', 'наборов'])
      const skipped = r.picked - r.done
      if (action === 'refresh') {
        toast(
          r.done
            ? `В очереди на обновление: ${done}${skipped ? `, ещё ${skipped} уже обновляются` : ''}`
            : 'Выбранные наборы уже обновляются',
        )
      } else if (action === 'interval') {
        toast(`Проверка ${fmtInterval(Number(extra.intervalMin))} у ${count(r.done, ['набора', 'наборов', 'наборов'])}`)
      } else if (action === 'notify') {
        toast(`${extra.notify ? 'Уведомления включены' : 'Уведомления выключены'}: ${done}`)
      } else {
        toast(`Удалено: ${done}`)
        setPicked(new Set())
      }
      await list.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBulkBusy('')
    }
  }

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Наборы правил</h1>
          <p>Каждый набор собирается из ссылок и файлов, очищается от дублей и публикуется по ссылке вашего домена.</p>
        </div>
        <Link to="/rulesets/new" className="btn btn-primary">
          <IconPlus size={17} /> Новый набор
        </Link>
      </div>

      {list.error && <Notice tone="error">{list.error.message}</Notice>}
      {!list.data ? (
        <Loading />
      ) : list.data.length === 0 ? (
        <section className="panel">
          <Empty
            icon={<IconListDetails size={30} />}
            title="Создайте первый набор"
            action={
              <Link to="/rulesets/new" className="btn btn-primary">
                <IconPlus size={17} /> Новый набор
              </Link>
            }
          >
            Укажите ссылки на списки доменов или IP-адресов в любом формате — YAML, TXT, LIST или MRS. Панель будет
            сама проверять обновления.
          </Empty>
        </section>
      ) : (
        <section className="panel">
          <div className="panel-head rs-tools">
            <label className="pick-all">
              <input type="checkbox" className="pick" checked={allShown} onChange={toggleAll} disabled={!items.length} />
              {q.trim() ? 'Выбрать найденные' : 'Выбрать все'}
            </label>
            {selecting && (
              <button type="button" className="link-btn small" onClick={() => setPicked(new Set())}>
                Снять выбор
              </button>
            )}
            {list.data.length > 6 && <SearchBox value={q} onChange={setQ} placeholder="Найти по названию или ссылке" label="Поиск" />}
          </div>
          {chosen.length > 0 && (
            <div className="bulk-bar" role="region" aria-label="Действия с выбранными наборами">
              <span className="bulk-count">Выбрано {fmtNum(chosen.length)}</span>
              <div className="bulk-actions">
                <Button size="sm" busy={bulkBusy === 'refresh'} onClick={() => void bulk('refresh')} icon={<IconRefresh size={15} />}>
                  Обновить
                </Button>
                <Button size="sm" variant="ghost" disabled={!!bulkBusy} onClick={() => setIntervalOpen(true)} icon={<IconClock size={15} />}>
                  Интервал
                </Button>
                <Button size="sm" variant="ghost" busy={bulkBusy === 'notify'} onClick={() => void bulk('notify', { notify: true })} icon={<IconBell size={15} />}>
                  Включить Telegram
                </Button>
                <Button size="sm" variant="ghost" disabled={!!bulkBusy} onClick={() => void bulk('notify', { notify: false })} icon={<IconBellOff size={15} />}>
                  Выключить Telegram
                </Button>
                <Button size="sm" variant="danger" busy={bulkBusy === 'delete'} onClick={() => void bulk('delete')} icon={<IconTrash size={15} />}>
                  Удалить
                </Button>
              </div>
              <Button size="sm" variant="ghost" iconOnly onClick={() => setPicked(new Set())} title="Снять выделение" aria-label="Снять выделение" icon={<IconX size={15} />} />
            </div>
          )}
          <div className="rs-list">
            <div className="rs-row rs-head" aria-hidden>
              <span className="rs-head-name">Набор</span>
              <span>Behavior</span>
              <span className="rs-count">Правил</span>
              <span>Свежесть</span>
              <span />
            </div>
            {items.map((rs) => (
              <div
                key={rs.id}
                className={['rs-row', picked.has(rs.id) && 'is-picked', selecting && 'is-selecting'].filter(Boolean).join(' ')}
                onClick={selecting ? (e) => rowClick(e, rs.id) : undefined}
              >
                <div className="rs-pickcell">
                  <input type="checkbox" className="pick" checked={picked.has(rs.id)} onChange={() => toggle(rs.id)} aria-label={`Выбрать ${rs.name}`} />
                  <div className="rs-title">
                    <Link
                      to={`/rulesets/${rs.id}`}
                      className="truncate plain-link"
                      onClick={(e) => {
                        if (selecting && !modified(e)) e.preventDefault()
                      }}
                    >
                      <div className="rs-name truncate">
                        {rs.name} {rs.private && <IconLock size={13} className="muted" aria-label="приватный" />}
                      </div>
                    </Link>
                    <div className="small rs-slug mono rs-links">
                      <span>/r/{rs.slug}.</span>
                      {rs.formats.map((f) => (
                        <CopyChip key={f} text={rulesetLink(me, rs, f)} label={f} title={`Скопировать ссылку на ${rs.slug}.${f}`} />
                      ))}
                    </div>
                  </div>
                </div>
                <div>
                  <BehaviorTag behavior={rs.state.behavior || rs.behavior} />
                </div>
                <div className="rs-count">
                  {rs.state.count ? fmtNum(rs.state.count) : '—'}
                  <div className="small muted">{count(rs.sources.length, ['источник', 'источника', 'источников'])}</div>
                  <RowDownloads rs={rs} />
                </div>
                <div className="rs-fresh">
                  <Temper rs={rs} />
                  <span className="muted">
                    {rs.running || rs.state.status === 'pending' ? (
                      'собирается…'
                    ) : rs.queued ? (
                      'в очереди на обновление'
                    ) : rs.retry?.nextAt ? (
                      <span className="text-warn">не обновился, повтор {relTime(rs.retry.nextAt)}</span>
                    ) : rs.retry?.gaveUp ? (
                      <span className="text-error">не обновляется, следующая попытка {relTime(rs.state.nextRunAt)}</span>
                    ) : rs.state.status === 'error' ? (
                      <span className="text-error">{rs.state.error || 'ошибка сборки'}</span>
                    ) : (
                      <FreshText rs={rs} />
                    )}
                  </span>
                </div>
                <div className="rs-actions">
                  <Button
                    size="sm"
                    variant="ghost"
                    iconOnly
                    busy={busy === rs.id}
                    onClick={() => refresh(rs)}
                    title="Обновить сейчас"
                    aria-label={`Обновить ${rs.name} сейчас`}
                    icon={<IconRefresh size={15} />}
                  />
                </div>
              </div>
            ))}
            {items.length === 0 && <div className="panel-body muted">Ничего не нашлось по запросу «{q}».</div>}
          </div>
        </section>
      )}
      <Modal
        open={intervalOpen}
        onClose={() => setIntervalOpen(false)}
        title={`Интервал для ${count(chosen.length, ['набора', 'наборов', 'наборов'])}`}
        footer={
          <>
            <Button variant="ghost" onClick={() => setIntervalOpen(false)}>
              Отмена
            </Button>
            <Button
              variant="primary"
              busy={bulkBusy === 'interval'}
              onClick={async () => {
                await bulk('interval', { intervalMin: interval })
                setIntervalOpen(false)
              }}
            >
              Применить
            </Button>
          </>
        }
      >
        <IntervalPicker label="Проверять источники" value={interval} onChange={setIntervalValue} />
      </Modal>
    </div>
  )
}

function RowDownloads({ rs }: { rs: Ruleset }) {
  const total = rulesetDownloads(rs)
  if (!total.downloads && !total.checks) return null
  return (
    <div className="small muted" title={counterTitle(total)}>
      {count(total.downloads, DOWNLOADS)}
    </div>
  )
}

function FreshText({ rs }: { rs: Ruleset }) {
  if (!rs.state.lastRunAt) return <>ещё не собирался</>
  const warn = rs.state.error ? <span className="text-warn">, с предупреждениями</span> : null
  return (
    <>
      {rs.intervalMin ? <>обновлён {relShort(rs.state.lastRunAt)}</> : <>вручную, {relShort(rs.state.lastRunAt)}</>}
      {warn}
    </>
  )
}

function relShort(iso: string) {
  const min = Math.round((Date.now() - new Date(iso).getTime()) / 60000)
  if (min < 1) return 'только что'
  if (min < 60) return `${min} мин назад`
  const h = Math.round(min / 60)
  if (h < 48) return `${h} ч назад`
  return `${Math.round(h / 24)} дн назад`
}

