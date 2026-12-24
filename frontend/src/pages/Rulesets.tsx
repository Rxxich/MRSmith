import { type MouseEvent, useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import {
  IconArrowLeft,
  IconArrowsSort,
  IconBell,
  IconBellOff,
  IconBrandTelegram,
  IconCheck,
  IconChecks,
  IconClock,
  IconCopy,
  IconDownload,
  IconListCheck,
  IconListDetails,
  IconLock,
  IconPlus,
  IconRefresh,
  IconTrash,
} from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { DOWNLOADS, RULES, count, counterTitle, fmtCompact, fmtInterval, fmtNum, relTime, rulesetDownloads, rulesetLink } from '../lib/format'
import { useInterval, useNow, useTitle } from '../lib/hooks'
import { rulesetList } from '../lib/lists'
import { useKeys } from '../lib/live'
import type { Ruleset, RulesetEvent } from '../lib/types'
import { Button, Empty, Loading, Notice, SearchBox, copyText } from '../ui/core'
import { IntervalPicker } from '../ui/interval'
import { Menu } from '../ui/menu'
import { useListMotion } from '../ui/motion'
import { Modal, useOverlay } from '../ui/overlay'
import { Temper } from '../ui/temper'
import { RulesetView } from './RulesetDetail'
import { RulesetsSummary } from './RulesetsSummary'

const SETS: [string, string, string] = ['набор', 'набора', 'наборов']
const SUMMARY = 'summary'

const time = (iso?: string) => (iso ? new Date(iso).getTime() : 0)
const trouble = (r: Ruleset) => (r.state.status === 'error' || r.retry?.gaveUp ? 2 : r.retry?.nextAt || r.state.error ? 1 : 0)

const ORDERS = {
  new: { label: 'Сначала новые', by: () => 0 },
  trouble: { label: 'Сначала с ошибками', by: (a: Ruleset, b: Ruleset) => trouble(b) - trouble(a) },
  fresh: { label: 'Недавно обновлённые', by: (a: Ruleset, b: Ruleset) => time(b.state.lastRunAt) - time(a.state.lastRunAt) },
  name: { label: 'По названию', by: (a: Ruleset, b: Ruleset) => a.name.localeCompare(b.name, 'ru') },
  rules: { label: 'Больше правил', by: (a: Ruleset, b: Ruleset) => b.state.count - a.state.count },
  downloads: { label: 'Чаще скачивают', by: (a: Ruleset, b: Ruleset) => rulesetDownloads(b).downloads - rulesetDownloads(a).downloads },
}
type Order = keyof typeof ORDERS
const ORDER_KEY = 'mrsmith.rulesets.order'

function savedOrder(): Order {
  try {
    const v = localStorage.getItem(ORDER_KEY) as Order | null
    return v && v in ORDERS ? v : 'new'
  } catch {
    return 'new'
  }
}

/** All sets at the left, the chosen one, or the summary of all, at the right. */
export function Rulesets() {
  const { id } = useParams()
  const nav = useNavigate()
  const [params] = useSearchParams()
  const { data: all, error } = rulesetList.use()
  const { toast, confirm } = useOverlay()
  const [q, setQ] = useState('')
  const [order, setOrder] = useState<Order>(savedOrder)
  const [picking, setPicking] = useState(false)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [bulkBusy, setBulkBusy] = useState('')
  const [intervalOpen, setIntervalOpen] = useState(false)
  const [interval, setIntervalValue] = useState(360)
  const rowsRef = useListMotion<HTMLDivElement>()
  useNow()
  useTitle(id ? all?.find((r) => r.id === id)?.name || 'Набор' : 'Наборы правил')

  const busy = !!all?.some((r) => r.running || r.queued || r.state.status === 'pending')
  useInterval(() => void rulesetList.reload(), 1500, busy)
  // A set made a moment ago is not in the list that was kept.
  const missing = !!id && !!all && !all.some((r) => r.id === id)
  useEffect(() => {
    if (missing) void rulesetList.reload()
  }, [missing, id])

  const s = q.trim().toLowerCase()
  const items = useMemo(() => {
    const found = (all || []).filter((r) => !s || r.name.toLowerCase().includes(s) || r.slug.includes(s))
    return order === 'new' ? found : [...found].sort(ORDERS[order].by)
  }, [all, s, order])
  // Only sets still in the list count: one deleted elsewhere drops out.
  const chosen = (all || []).filter((r) => picked.has(r.id))
  const allShown = items.length > 0 && items.every((r) => picked.has(r.id))

  const at = id || SUMMARY
  const open = (to: string) => nav(to === SUMMARY ? `/rulesets?at=${SUMMARY}` : `/rulesets/${to}`, { replace: !!id || params.has('at') })
  const ids = [...(s ? [] : [SUMMARY]), ...items.map((r) => r.id)]
  const step = (by: number) => {
    const i = ids.indexOf(at)
    const next = ids[i < 0 ? 0 : Math.max(0, Math.min(ids.length - 1, i + by))]
    if (!next || next === at) return
    open(next)
    requestAnimationFrame(() => document.querySelector(`[data-row="${CSS.escape(next)}"]`)?.scrollIntoView({ block: 'nearest' }))
  }
  const keys = useMemo<Record<string, (e: KeyboardEvent) => void>>(
    () => ({
      ArrowDown: (e) => (e.preventDefault(), step(1)),
      ArrowUp: (e) => (e.preventDefault(), step(-1)),
      KeyJ: () => step(1),
      KeyK: () => step(-1),
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [at, ids.join()],
  )
  useKeys(keys)
  useEffect(() => {
    window.scrollTo(0, 0)
  }, [at])

  const stopPicking = () => {
    setPicking(false)
    setPicked(new Set())
  }
  const toggle = (rid: string) =>
    setPicked((p) => {
      const n = new Set(p)
      if (n.has(rid)) n.delete(rid)
      else n.add(rid)
      return n
    })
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
    const list = chosen.map((r) => r.id)
    if (!list.length) return
    const sets = count(list.length, SETS)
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
      const r = await api.post<{ done: number; picked: number }>('rulesets/bulk', { ids: list, action, ...extra })
      const done = count(r.done, SETS)
      const skipped = r.picked - r.done
      if (action === 'refresh') {
        toast(r.done ? `В очереди на обновление: ${done}${skipped ? `, ещё ${skipped} уже обновляются` : ''}` : 'Выбранные наборы уже обновляются')
      } else if (action === 'interval') {
        toast(`Проверка ${fmtInterval(Number(extra.intervalMin))} у ${count(r.done, ['набора', 'наборов', 'наборов'])}`)
      } else if (action === 'notify') {
        toast(`${extra.notify ? 'Уведомления включены' : 'Уведомления выключены'}: ${done}`)
      } else {
        toast(`Удалено: ${done}`)
        stopPicking()
        if (id && list.includes(id)) nav('/rulesets', { replace: true })
      }
      await rulesetList.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBulkBusy('')
    }
  }

  if (!all) return error ? <Notice tone="error">{error.message}</Notice> : <Loading />
  if (!all.length && !id) {
    return (
      <>
        <div className="page-head">
          <div>
            <h1>Наборы правил</h1>
            <p>Каждый набор собирается из ссылок и файлов, очищается от дублей и публикуется по ссылке вашего домена.</p>
          </div>
        </div>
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
            Укажите ссылки на списки доменов или IP-адресов в любом формате: YAML, TXT, LIST или MRS. Панель объединит их без дублей и будет сама проверять обновления.
          </Empty>
        </section>
      </>
    )
  }

  return (
    <div className={id || params.has('at') ? 'split has-pick' : 'split'}>
      <section className="split-list" aria-label="Наборы правил">
        <div className="split-head">
          <div className="split-title">
            <h1>Наборы правил</h1>
            <Menu
              label={`Порядок: ${ORDERS[order].label.toLowerCase()}`}
              icon={<IconArrowsSort size={18} />}
              variant="ghost"
              items={(Object.keys(ORDERS) as Order[]).map((k) => ({
                label: ORDERS[k].label,
                icon: <IconCheck size={16} style={{ visibility: k === order ? 'visible' : 'hidden' }} aria-hidden />,
                onClick: () => {
                  setOrder(k)
                  try {
                    localStorage.setItem(ORDER_KEY, k)
                  } catch {
                    // the choice lives until the page is closed
                  }
                },
              }))}
            />
            <Button
              variant={picking ? 'secondary' : 'ghost'}
              iconOnly
              icon={<IconListCheck size={18} />}
              aria-pressed={picking}
              title={picking ? 'Закончить выбор' : 'Выбрать несколько'}
              aria-label={picking ? 'Закончить выбор' : 'Выбрать несколько'}
              onClick={() => (picking ? stopPicking() : setPicking(true))}
            />
            <Link to="/rulesets/new" className="btn btn-primary btn-icon" title="Новый набор" aria-label="Новый набор">
              <IconPlus size={18} />
            </Link>
          </div>
          <SearchBox value={q} onChange={setQ} placeholder="Название или ссылка" label="Найти набор" />
          {picking && (
            <div className="spread rs-pickall">
              <label className="pick-all">
                <input type="checkbox" className="pick" checked={allShown} onChange={toggleAll} disabled={!items.length} />
                {s ? 'Выбрать найденные' : 'Выбрать все'}
              </label>
              <Button size="sm" variant="ghost" onClick={stopPicking}>
                Готово
              </Button>
            </div>
          )}
        </div>
        <div className={picking ? 'split-rows is-picking' : 'split-rows'} ref={rowsRef}>
          {!s && (
            <button type="button" key={SUMMARY} data-row={SUMMARY} className="rs-item rs-all" aria-current={at === SUMMARY || undefined} onClick={() => open(SUMMARY)}>
              <span className="rs-name">
                <b className="truncate">Сводка</b>
              </span>
              <IconChecks size={18} stroke={1.7} className="muted" aria-hidden />
              <span className="rs-line truncate">{sumLine(all)}</span>
            </button>
          )}
          {items.map((rs) => (
            <Row key={rs.id} rs={rs} on={rs.id === id} replace={!!id || params.has('at')} picking={picking} picked={picked.has(rs.id)} onToggle={() => toggle(rs.id)} onPickStart={() => (setPicking(true), toggle(rs.id))} />
          ))}
          {items.length === 0 && (
            <p key="none" className="att-none">
              Ничего не нашлось по запросу «{q.trim()}».
            </p>
          )}
        </div>
        {picking && chosen.length > 0 ? (
          <div className="bulk-bar" role="region" aria-label="Действия с выбранными наборами">
            <div className="spread">
              <b>Выбрано {fmtNum(chosen.length)}</b>
              <button type="button" className="link-btn small" onClick={() => setPicked(new Set())}>
                Снять выбор
              </button>
            </div>
            <div className="bulk-actions">
              <Button size="sm" busy={bulkBusy === 'refresh'} onClick={() => void bulk('refresh')} icon={<IconRefresh size={15} />}>
                Обновить
              </Button>
              <Button size="sm" disabled={!!bulkBusy} onClick={() => setIntervalOpen(true)} icon={<IconClock size={15} />}>
                Интервал
              </Button>
              <Menu
                size="sm"
                label="Уведомления в Telegram"
                text="Telegram"
                icon={<IconBrandTelegram size={15} />}
                disabled={!!bulkBusy}
                items={[
                  { label: 'Включить уведомления', icon: <IconBell size={16} />, onClick: () => void bulk('notify', { notify: true }) },
                  { label: 'Выключить уведомления', icon: <IconBellOff size={16} />, onClick: () => void bulk('notify', { notify: false }) },
                ]}
              />
              <Button size="sm" variant="danger" iconOnly busy={bulkBusy === 'delete'} onClick={() => void bulk('delete')} icon={<IconTrash size={15} />} title="Удалить выбранные" aria-label="Удалить выбранные" />
            </div>
          </div>
        ) : null}
      </section>
      <section className="split-view">
        <Button className="split-back" variant="ghost" size="sm" icon={<IconArrowLeft size={16} />} onClick={() => nav('/rulesets', { replace: true })}>
          К списку
        </Button>
        <div key={at} className="split-in split-inner">
          {error && <Notice tone="error">{error.message}</Notice>}
          {id ? <RulesetView id={id} /> : <RulesetsSummary list={all} />}
        </div>
      </section>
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

function sumLine(list: Ruleset[]) {
  const bad = list.filter((r) => trouble(r)).length
  const rules = list.reduce((n, r) => n + r.state.count, 0)
  return `${count(list.length, SETS)}, ${count(rules, RULES)}${bad ? `, с ошибкой ${bad}` : ''}`
}

interface RowProps {
  rs: Ruleset
  on: boolean
  replace: boolean
  picking: boolean
  picked: boolean
  onToggle: () => void
  onPickStart: () => void
}

function Row({ rs, on, replace, picking, picked, onToggle, onPickStart }: RowProps) {
  const me = useMe()
  const { toast } = useOverlay()
  const [busy, setBusy] = useState(false)
  const total = rulesetDownloads(rs)

  const refresh = async () => {
    setBusy(true)
    try {
      const res = await api.post<{ ruleset: Ruleset; event: RulesetEvent }>(`rulesets/${rs.id}/refresh`)
      rulesetList.set((all) => all.map((x) => (x.id === rs.id ? res.ruleset : x)))
      const ev = res.event
      toast(
        ev.kind === 'error' ? `${rs.name}: ${ev.message}` : ev.kind === 'changed' ? `${rs.name}: +${fmtNum(ev.added)} −${fmtNum(ev.removed)}` : `${rs.name}: без изменений`,
        ev.kind === 'error' ? 'error' : 'ok',
      )
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  // While sets are being picked the whole row picks; with Ctrl or Shift a
  // click keeps the browser's own meaning, except Shift, which starts picking.
  const click = (e: MouseEvent) => {
    if (e.ctrlKey || e.metaKey || e.altKey || e.button !== 0) return
    if (picking) {
      e.preventDefault()
      onToggle()
    } else if (e.shiftKey) {
      e.preventDefault()
      onPickStart()
    }
  }

  return (
    <div data-row={rs.id} className={['rs-item', picked && 'is-picked', busy && 'is-busy'].filter(Boolean).join(' ')} aria-current={on || undefined}>
      <input type="checkbox" className="pick" checked={picked} onChange={onToggle} aria-label={`Выбрать ${rs.name}`} tabIndex={picking ? 0 : -1} aria-hidden={!picking} />
      <Link className="rs-name" to={`/rulesets/${rs.id}`} replace={replace} onClick={click} draggable={false}>
        <b className="truncate">{rs.name}</b>
        {rs.private && <IconLock size={13} aria-label="по токену" />}
      </Link>
      <b className="rs-num">{rs.state.count ? fmtNum(rs.state.count) : '—'}</b>
      <span className="rs-line truncate">
        <RowLine rs={rs} />
      </span>
      {total.downloads > 0 && (
        <span className="rs-num rs-down" title={counterTitle(total)} aria-label={count(total.downloads, DOWNLOADS)}>
          <IconDownload size={12} aria-hidden /> {fmtCompact(total.downloads)}
        </span>
      )}
      {!picking && (
        <span className="rs-quick">
          <Menu
            size="sm"
            variant="ghost"
            label={`Скопировать ссылку на ${rs.name}`}
            icon={<IconCopy size={15} />}
            items={rs.formats.map((f) => ({
              label: `${rs.slug}.${f}`,
              icon: <IconCopy size={16} />,
              onClick: () => void copyText(rulesetLink(me, rs, f)).then(() => toast('Ссылка скопирована')),
            }))}
          />
          <Button size="sm" variant="ghost" iconOnly busy={busy} onClick={refresh} title="Обновить сейчас" aria-label={`Обновить ${rs.name} сейчас`} icon={<IconRefresh size={15} />} />
        </span>
      )}
      {(rs.intervalMin > 0 || rs.running || rs.state.status !== 'ok') && <Temper rs={rs} />}
    </div>
  )
}

/** What a person wants to know about a set first: what is wrong, or how fresh it is. */
function RowLine({ rs }: { rs: Ruleset }) {
  if (rs.running || rs.state.status === 'pending') return <span className="text-info">собирается…</span>
  if (rs.queued) return <>в очереди на обновление</>
  if (rs.retry?.nextAt) return <span className="text-warn">не обновился, повтор {relTime(rs.retry.nextAt)}</span>
  if (rs.retry?.gaveUp) return <span className="text-bad">не обновляется, следующая попытка {relTime(rs.state.nextRunAt)}</span>
  if (rs.state.status === 'error') return <span className="text-bad">{rs.state.error || 'ошибка сборки'}</span>
  if (!rs.state.lastRunAt) return <>ещё не собирался</>
  const behavior = rs.state.behavior || rs.behavior
  return (
    <>
      <em className={`rs-word rs-word-${behavior}`}>{behavior}</em>
      {rs.intervalMin ? `обновлён ${relShort(rs.state.lastRunAt)}` : `вручную, ${relShort(rs.state.lastRunAt)}`}
      {rs.state.error ? <span className="text-warn">, с предупреждениями</span> : rs.sources.length ? `, ${count(rs.sources.length, ['источник', 'источника', 'источников'])}` : ', только свои правила'}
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
