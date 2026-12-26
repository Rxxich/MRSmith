import { type PointerEvent as Pointer, type ReactNode, type Ref, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconSearch } from '@tabler/icons-react'
import { fmtNum } from '../lib/format'
import { kindCount } from '../lib/security'
import type { MapEvent, MapPoint } from '../lib/types'
import { eventKey, kindLabel, labelText, placeKey, pointNodes } from './mapparts'
import { Num, Sign, Town } from './earthparts'

type Tab = 'events' | 'places'

const clock = new Intl.DateTimeFormat('ru', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
/** While somebody reads the rows under the pointer they do not run away. */
const READING_MS = 5_000

const pointKey = (p: MapPoint) => placeKey(p.kind, p.lat, p.lon)
const what = (p: MapPoint) => (p.labels?.[0] && p.kind !== 'client' ? labelText(p.kind, p.labels[0].name) : kindLabel(p.kind))

interface ListProps<T> {
  items: T[]
  /** Changes when the list is another one: it starts from the top. */
  about: string
  keyOf: (item: T) => string
  row: (item: T) => { on: boolean; fresh?: boolean; cells: ReactNode }
  onPick: (item: T) => void
  end?: ReactNode
}

/** A long list of which only the rows on the screen exist: ten thousand cost as much as twenty. */
function Rows<T>({ items, about, keyOf, row, onPick, end }: ListProps<T>) {
  const box = useRef<HTMLDivElement>(null)
  const [at, setAt] = useState({ top: 0, height: 0, row: 36 })
  const read = useRef(-READING_MS)
  const shown = useRef({ items, about })
  const first = useRef('')
  if (shown.current.about !== about || performance.now() - read.current > READING_MS) shown.current = { items, about }
  const list = shown.current.items

  useLayoutEffect(() => {
    const el = box.current!
    let due = 0
    const measure = () => {
      due = 0
      const h = parseFloat(getComputedStyle(el).getPropertyValue('--row')) || 36
      setAt((a) => (a.top === el.scrollTop && a.height === el.clientHeight && a.row === h ? a : { top: el.scrollTop, height: el.clientHeight, row: h }))
    }
    const later = () => {
      due ||= requestAnimationFrame(measure)
    }
    measure()
    el.addEventListener('scroll', later, { passive: true })
    const ro = new ResizeObserver(later)
    ro.observe(el)
    return () => {
      cancelAnimationFrame(due)
      el.removeEventListener('scroll', later)
      ro.disconnect()
    }
  }, [])
  useLayoutEffect(() => {
    box.current!.scrollTop = 0
    first.current = ''
  }, [about])
  // New rows on top: whoever has gone down the list stays where they are.
  useLayoutEffect(() => {
    const el = box.current!
    const was = first.current
    first.current = list.length ? keyOf(list[0]) : ''
    if (!was || was === first.current || el.scrollTop <= at.row) return
    const added = list.findIndex((x) => keyOf(x) === was)
    if (added > 0) el.scrollTop += added * at.row
  }, [list])

  const from = Math.max(0, Math.floor(at.top / at.row) - 3)
  const to = Math.min(list.length, from + Math.ceil(at.height / at.row) + 7)
  return (
    <div className="earth-rows" ref={box} role="tabpanel" onPointerMove={() => (read.current = performance.now())} onPointerLeave={() => (read.current = -READING_MS)}>
      <div style={{ height: (list.length + (end ? 1 : 0)) * at.row }}>
        {list.slice(from, to).map((x, i) => {
          const r = row(x)
          return (
            <button
              key={keyOf(x)}
              type="button"
              className={`earth-row${r.on ? ' is-on' : ''}${r.fresh ? ' is-fresh' : ''}`}
              style={{ transform: `translateY(${(from + i) * at.row}px)` }}
              onClick={() => onPick(x)}
            >
              {r.cells}
            </button>
          )
        })}
        {end && (
          <div className="earth-row is-end" style={{ transform: `translateY(${list.length * at.row}px)` }}>
            {end}
          </div>
        )}
      </div>
    </div>
  )
}

interface Props {
  ref?: Ref<HTMLElement>
  open: boolean
  onClose: () => void
  events: MapEvent[]
  /** How many there were in all: the panel lists the newest of them. */
  total: number
  /** The older ones are on their way. */
  loading: boolean
  fresh: Set<string>
  minutes: number
  points: MapPoint[]
  nodeName: (id: string) => string
  /** The key of the place picked. */
  picked: string
  onEvent: (e: MapEvent) => void
  onPoint: (p: MapPoint) => void
}

/** The journal: a light sheet of its own width. The strip on top folds it, by a click or by pulling it down. */
export function EarthJournal({ ref, open, onClose, events, total, loading, fresh, minutes, points, nodeName, picked, onEvent, onPoint }: Props) {
  const [tab, setTab] = useState<Tab>('events')
  const [q, setQ] = useState('')
  const sheet = useRef<HTMLElement | null>(null)
  const drag = useRef<{ y: number; by: number; t: number } | null>(null)
  const skip = useRef(false)
  const need = q.trim().toLowerCase()

  useEffect(() => {
    if (open) sheet.current?.querySelector<HTMLElement>('[aria-selected="true"]')?.focus({ preventScroll: true })
  }, [open])

  const found = useMemo(() => {
    if (!open || tab !== 'events') return []
    if (!need) return events
    return events.filter((e) => [labelText(e.kind, e.label), e.place, nodeName(e.node), e.ip].join(' ').toLowerCase().includes(need))
  }, [open, tab, events, need])
  const places = useMemo(() => {
    if (!open || tab !== 'places') return []
    const list = need
      ? points.filter((p) => [p.place, what(p), kindLabel(p.kind), p.top, ...(p.addrs || []).map((a) => a.name), ...pointNodes(p).map((x) => nodeName(x.name))].join(' ').toLowerCase().includes(need))
      : [...points]
    return list.sort((a, b) => b.n - a.n)
  }, [open, tab, points, need])

  const down = (e: Pointer) => {
    skip.current = false // a finger's pull ends without a click
    drag.current = { y: e.clientY, by: 0, t: performance.now() }
    e.currentTarget.setPointerCapture(e.pointerId)
    sheet.current?.classList.add('is-dragged')
  }
  const move = (e: Pointer) => {
    const d = drag.current
    if (!d || !sheet.current) return
    d.by = Math.max(0, e.clientY - d.y)
    sheet.current.style.transform = `translate(-50%, ${d.by}px)`
  }
  const up = () => {
    const d = drag.current
    if (!d || !sheet.current) return
    drag.current = null
    sheet.current.classList.remove('is-dragged')
    sheet.current.style.transform = ''
    if (d.by > 70 || (d.by > 20 && d.by / (performance.now() - d.t) > 0.5)) {
      skip.current = true
      onClose()
    }
  }

  const empty = tab === 'events' ? !found.length : !places.length
  return (
    <section
      className={open ? 'earth-journal glass is-open' : 'earth-journal glass'}
      id="earth-journal"
      aria-label="Журнал"
      inert={!open}
      ref={(el) => {
        sheet.current = el
        if (typeof ref === 'function') ref(el)
        else if (ref) ref.current = el
      }}
    >
      <button
        type="button"
        className="earth-grip"
        aria-label="Свернуть журнал"
        title="Свернуть журнал"
        onPointerDown={down}
        onPointerMove={move}
        onPointerUp={up}
        onPointerCancel={up}
        onClick={() => {
          // the end of a pull is a click too
          if (skip.current) skip.current = false
          else onClose()
        }}
      >
        <i />
      </button>
      <div className="earth-journal-head">
        <div className="earth-tabs" role="tablist" aria-label="Журнал">
          <button type="button" role="tab" aria-selected={tab === 'events'} onClick={() => setTab('events')}>
            События{' '}
            <span>
              <Num value={total} seen={open} />
            </span>
          </button>
          <button type="button" role="tab" aria-selected={tab === 'places'} onClick={() => setTab('places')}>
            Места{' '}
            <span>
              <Num value={points.length} seen={open} />
            </span>
          </button>
        </div>
        <label className="earth-find">
          <IconSearch size={16} aria-hidden />
          <input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Адрес, место или нода" aria-label="Поиск в журнале" />
        </label>
      </div>
      <div className={`earth-table is-${tab}`}>
        {!empty && (
          <div className="earth-row is-head" aria-hidden>
            {(tab === 'events' ? ['Время', 'Что', 'Откуда', 'Нода', 'Адрес'] : ['Место', 'Что', 'Нода', 'Сколько', 'Главный адрес']).map((x) => (
              <span key={x}>{x}</span>
            ))}
          </div>
        )}
        {open && !empty && tab === 'events' && (
          <Rows
            key="events"
            items={found}
            about={need}
            keyOf={eventKey}
            onPick={onEvent}
            row={(e) => ({
              on: picked === placeKey(e.kind, e.lat, e.lon),
              fresh: fresh.has(eventKey(e)),
              cells: (
                <>
                  <span className="tnum muted">{clock.format(new Date(e.at))}</span>
                  <span>
                    <Sign kind={e.kind} size={15} />
                    <span className="truncate">{labelText(e.kind, e.label)}</span>
                  </span>
                  <span>
                    <Town place={e.place} />
                  </span>
                  <span>
                    <span className="truncate">{nodeName(e.node)}</span>
                  </span>
                  <span className="mono truncate">{e.ip}</span>
                </>
              ),
            })}
            end={
              loading ? (
                'Загружаю более ранние…'
              ) : !need && found.length < total * 0.97 ? (
                <Link to="/infra/security">Здесь {fmtNum(found.length)} последних. Остальные в «Алерты и баны»</Link>
              ) : undefined
            }
          />
        )}
        {open && !empty && tab === 'places' && (
          <Rows
            key="places"
            items={places}
            about={need}
            keyOf={pointKey}
            onPick={onPoint}
            row={(p) => {
              const on = pointNodes(p)
              return {
                on: picked === pointKey(p),
                cells: (
                  <>
                    <span>
                      <Town place={p.place} />
                    </span>
                    <span>
                      <Sign kind={p.kind} size={15} />
                      <span className="truncate">{what(p)}</span>
                    </span>
                    <span>
                      <span className="truncate">{nodeName(on[0].name)}</span>
                      {on.length > 1 && <span className="muted">+{on.length - 1}</span>}
                    </span>
                    <span className="tnum">{kindCount(p.kind, p.n)}</span>
                    <span>
                      <span className="mono truncate">{p.top}</span>
                      {p.ips > 1 && <span className="muted tnum">+{fmtNum(p.ips - 1)}</span>}
                    </span>
                  </>
                ),
              }
            }}
          />
        )}
        {empty && (
          <p className="earth-none">
            {need
              ? 'Ничего не нашлось. Попробуйте часть адреса или название города.'
              : tab === 'events'
                ? `Тихо: за последние ${minutes} мин новых атак и попаданий по блок-листам не было.`
                : 'На карте сейчас пусто: активных источников нет или их слои выключены.'}
          </p>
        )}
      </div>
    </section>
  )
}
