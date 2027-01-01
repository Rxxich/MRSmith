import { type CSSProperties, type ReactNode, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconAdjustmentsHorizontal, IconFlame, IconMaximize, IconMenu2, IconMinimize, IconX, IconZoomReset } from '@tabler/icons-react'
import '../styles/earth.css'
import { count } from '../lib/format'
import { MAP_KINDS, kindCount } from '../lib/security'
import type { HeatCell, MapData, MapEvent, MapKind, MapNode, MapPoint, MapSettings, MapVisual } from '../lib/types'
import { Notice } from '../ui/core'
import { Roll } from '../ui/counter'
import { Earth, type EarthHandle, earthRuns } from '../ui/earth'
import type { OwnerLine } from '../ui/ipinfo'
import { useOverlay } from '../ui/overlay'
import { Menu } from '../ui/menu'
import type { MapItem } from '../ui/worldmap'
import { EarthJournal } from './EarthJournal'
import { EarthNotices, type NoticesHandle } from './EarthNotices'
import { EarthSettings, type NoteSettings } from './EarthSettings'
import { MapNodes } from './MapNodes'
import type { View } from './MapSettings'
import { SelectedCard, eventKey, eventsPoint, placeKey, store, stored } from './mapparts'
import { Num, Sign, Town } from './earthparts'

const LIVE = [5, 15, 30, 60]
const RANGES = [
  ['hour', 'За час'],
  ['day', 'За 24 часа'],
  ['week', 'За 7 дней'],
  ['month', 'За 30 дней'],
]
const EVENTS: [string, string, string] = ['событие', 'события', 'событий']
const PLACES: [string, string, string] = ['место', 'места', 'мест']
/** A node stays red this long after the last blow. */
const ALARM_MS = 20_000
/** So long after the last touch everything over the Earth goes away on the whole screen, ms. */
const CALM = 3500

interface Props {
  /** Every node of the panel, for the filter. */
  all: { id: string; name: string }[]
  node: string
  off: Set<string>
  onNode: (id: string) => void
  onOff: (ids: Set<string>) => void
  cfg: MapSettings | null
  visual: MapVisual
  save: (next: MapSettings) => void
  range: string
  onRange: (r: string) => void
  data: MapData | undefined
  error: string
  nodes: MapNode[]
  points: MapPoint[]
  events: MapEvent[]
  fresh: Set<string>
  /** How many events there were in all, minutes they are kept for. */
  total: number
  minutes: number
  outMin: number
  hidden: Set<MapKind>
  onKind: (k: MapKind) => void
  heat: HeatCell[] | null
  iss: { line1: string; line2: string } | null | undefined
  selected: MapItem | null
  onSelect: (item: MapItem | null) => void
  nodeName: (id: string) => string
  ownerInfo: Parameters<typeof OwnerLine>[0]['info']
  /** An open journal wants more events than the newest few; loading: they are on their way. */
  onJournal: (open: boolean) => void
  loading: boolean
  /** The settings are open from the start: another view was left by them. */
  settings: boolean
  onView: (v: View) => void
  onFail: () => void
}

function savedNotes(): NoteSettings {
  const hold = Number(stored('mrsmith.map.notesHold', '12'))
  return { on: stored('mrsmith.map.notes', 'on') === 'on', hold: [6, 12, 30].includes(hold) ? hold : 12 }
}

/** The map around the Earth: it takes the whole page, the rest floats over it. */
export default function EarthMap(p: Props) {
  const { cfg, visual, data, nodes, points, events, fresh, hidden, selected, node, off } = p
  const earth = useRef<EarthHandle>(null)
  const notices = useRef<NoticesHandle>(null)
  const stage = useRef<HTMLDivElement>(null)
  const bar = useRef<HTMLDivElement>(null)
  const journal = useRef<HTMLElement>(null)
  const menu = useRef<HTMLElement>(null)
  const burger = useRef<HTMLButtonElement>(null)
  const pull = useRef<HTMLButtonElement>(null)
  const [runs] = useState(earthRuns)
  const [settings, setSettings] = useState(p.settings)
  const [open, setOpen] = useState(false)
  const [wide, setWide] = useState(false)
  const [still, setStill] = useState(false)
  const [zoomed, setZoomed] = useState(false)
  const [inset, setInset] = useState({ top: 70, bottom: 0 })
  const [notes, setNotes] = useState(savedNotes)
  const [mates, setMates] = useState<MapNode[]>([])
  const [read, setRead] = useState(() => stored<string>('mrsmith.map.read', ''))

  useEffect(() => {
    if (!runs) p.onFail()
  }, [runs])
  useEffect(() => {
    store('mrsmith.map.notes', notes.on ? 'on' : 'off')
    store('mrsmith.map.notesHold', String(notes.hold))
  }, [notes])
  useEffect(() => {
    document.documentElement.classList.toggle('earth-wide', wide)
    return () => document.documentElement.classList.remove('earth-wide')
  }, [wide])

  // ---- only the Earth: it takes the whole screen, and what lies over it goes away while nobody touches anything

  const { toast } = useOverlay()
  const asked = useRef(0)
  const look = () => {
    setWide(true)
    document.documentElement.requestFullscreen?.({ navigationUI: 'hide' }).catch(() => {})
    // A phone by Apple and a browser built into another program do not give the screen, and some of them do not even answer: there the map takes the whole page
    asked.current = window.setTimeout(() => {
      if (!document.fullscreenElement && !matchMedia('(display-mode: fullscreen)').matches) toast('Этот браузер не отдаёт весь экран. В Chrome, Edge или Firefox карта откроется полностью.')
    }, 1200)
  }
  const leave = () => {
    window.clearTimeout(asked.current)
    setWide(false)
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {})
  }
  useEffect(() => {
    if (!wide) return
    const changed = () => document.fullscreenElement || setWide(false)
    document.addEventListener('fullscreenchange', changed)
    return () => {
      window.clearTimeout(asked.current)
      document.removeEventListener('fullscreenchange', changed)
      if (document.fullscreenElement) document.exitFullscreen().catch(() => {})
    }
  }, [wide])
  const busy = settings || open || !!selected
  useEffect(() => {
    if (!wide || busy) return
    let timer = 0
    const wake = () => {
      setStill(false)
      window.clearTimeout(timer)
      timer = window.setTimeout(() => {
        // a menu is open, or somebody goes through the buttons with the keyboard
        if (document.querySelector(':popover-open, dialog[open], .earth :is(button, a, input):focus-visible')) wake()
        else setStill(true)
      }, CALM)
    }
    const signs = ['pointermove', 'pointerdown', 'keydown', 'wheel'] as const
    for (const s of signs) window.addEventListener(s, wake, { passive: true, capture: true })
    wake()
    return () => {
      window.clearTimeout(timer)
      for (const s of signs) window.removeEventListener(s, wake, { capture: true })
      setStill(false)
    }
  }, [wide, busy])

  // ---- what covers the Earth: the filters above, the journal below

  useLayoutEffect(() => {
    if (!runs) return
    const measure = () => {
      const s = stage.current!
      const top = bar.current!.offsetTop + bar.current!.offsetHeight + 4
      const bottom = open ? s.clientHeight - journal.current!.offsetTop : 0
      setInset((was) => (was.top === top && was.bottom === bottom ? was : { top, bottom }))
    }
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(stage.current!)
    ro.observe(bar.current!)
    return () => ro.disconnect()
  }, [open, runs])
  const settled = useRef(false)
  useEffect(() => {
    if (settled.current && !earth.current?.near()) earth.current?.whole()
    settled.current = true
  }, [inset.bottom])

  // ---- new events: they fly, and the weighty ones come as cards

  const flown = useRef(new Set<string>())
  useEffect(() => {
    const now = new Set<string>()
    for (const e of events.slice(0, fresh.size)) {
      const k = eventKey(e)
      if (!fresh.has(k)) continue
      now.add(k)
      if (flown.current.has(k)) continue
      earth.current?.event(e)
      notices.current?.offer(e)
    }
    flown.current = now
  }, [fresh, events])
  // Whoever has just come sees the last few of what there was.
  const greeted = useRef(false)
  const timers = useRef<number[]>([])
  useEffect(() => {
    if (greeted.current || !data || !events.length) return
    greeted.current = true
    timers.current = events.slice(0, 6).map((e, i) =>
      window.setTimeout(() => {
        earth.current?.event(e)
        notices.current?.offer(e)
      }, 1200 + i * 700),
    )
  }, [data, events])
  useEffect(() => () => timers.current.forEach((t) => window.clearTimeout(t)), [])

  const [alarmed, setAlarmed] = useState<Set<string>>(() => new Set())
  const calm = useRef(new Map<string, number>())
  const alarm = (id: string) => {
    window.clearTimeout(calm.current.get(id))
    calm.current.set(
      id,
      window.setTimeout(() => setAlarmed((a) => new Set([...a].filter((x) => x !== id))), ALARM_MS),
    )
    setAlarmed((a) => (a.has(id) ? a : new Set([...a, id])))
  }
  useEffect(() => () => calm.current.forEach((t) => window.clearTimeout(t)), [])

  const allows = useCallback((e: MapEvent) => !hidden.has(e.kind) && (node ? e.node === node : !off.has(e.node)), [hidden, node, off])

  // ---- what is picked

  const pick = (item: MapItem | null, near?: MapNode[]) => {
    p.onSelect(item)
    setMates(near || [])
    if (item) setSettings(false)
    if (item?.type === 'node') earth.current?.visit(item.node.lon, item.node.lat)
  }
  const pickedKey = selected?.type === 'point' ? placeKey(selected.point.kind, selected.point.lat, selected.point.lon) : ''
  const pickPoint = (x: MapPoint) => {
    if (pickedKey === placeKey(x.kind, x.lat, x.lon)) return pick(null)
    pick({ type: 'point', point: x })
    earth.current?.visit(x.lon, x.lat)
  }
  const byPlace = useMemo(() => new Map(points.map((x) => [placeKey(x.kind, x.lat, x.lon), x])), [points])
  // The map holds the busiest places only: the place of a rarer event is made of the events themselves.
  const pickEvent = (e: MapEvent) => pickPoint(byPlace.get(placeKey(e.kind, e.lat, e.lon)) || eventsPoint(e, events))
  const shown = useMemo(() => (selected?.type === 'point' && !byPlace.has(pickedKey) ? [...points, selected.point] : points), [points, byPlace, selected, pickedKey])
  const chooseNode = (id: string) => {
    p.onNode(id)
    const n = nodes.find((x) => x.id === id && x.placed)
    if (n) earth.current?.turn(n.lon, n.lat)
    if (id && selected?.type === 'node' && selected.node.id !== id) pick(null)
  }
  const toggleKind = (k: MapKind) => {
    if (selected?.type === 'point' && selected.point.kind === k && !hidden.has(k)) pick(null)
    p.onKind(k)
  }

  const openJournal = () => {
    setSettings(false)
    setOpen(true)
  }
  useEffect(() => {
    p.onJournal(open)
    return () => p.onJournal(false)
  }, [open])
  const closeJournal = () => {
    setOpen(false)
    pull.current?.focus({ preventScroll: true })
  }

  // ---- Esc takes away what lies on top; a click aside closes the settings

  const keys = useRef(() => {})
  keys.current = () => {
    if (settings) {
      setSettings(false)
      burger.current?.focus()
    } else if (selected) pick(null)
    else if (open) closeJournal()
    else if (wide) leave()
    else if (zoomed) earth.current?.whole()
  }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !e.defaultPrevented && !document.querySelector(':popover-open, dialog[open]')) keys.current()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
  useEffect(() => {
    if (!settings) return
    const away = (e: Event) => {
      const t = e.target as Node
      if (!menu.current?.contains(t) && !burger.current?.contains(t)) setSettings(false)
    }
    document.addEventListener('pointerdown', away, true)
    return () => document.removeEventListener('pointerdown', away, true)
  }, [settings])

  if (!runs) return null

  const live = cfg?.liveOnly ? cfg.liveMinutes : 0
  const heatText = visual.heatDays === 1 ? 'за день' : `за ${count(visual.heatDays, ['день', 'дня', 'дней'])}`
  const span = live ? `Последние ${live} мин` : RANGES.find((r) => r[0] === p.range)?.[1] || 'За 24 часа'
  const unplaced = nodes.filter((n) => !n.placed)
  // What the owner has read once does not lie over the Earth forever.
  const says: { id: string; tone: 'info' | 'warn' | 'error'; text: ReactNode }[] = []
  if (p.error) says.push({ id: '', tone: 'error', text: p.error })
  if (data?.geo === 'off')
    says.push({
      id: 'off',
      tone: 'warn',
      text: (
        <>
          База городов выключена, поэтому видны только алерты, для которых CrowdSec сам знает место. Включите «Сведения об IP» в <Link to="/settings?tab=ip">настройках</Link>.
        </>
      ),
    })
  if (data?.geo === 'country')
    says.push({
      id: 'country',
      tone: 'info',
      text: (
        <>
          Точки стоят в центрах стран. Чтобы видеть города, включите их в «Сведениях об IP» в <Link to="/settings?tab=ip">настройках</Link>.
        </>
      ),
    })
  if (unplaced.length && data?.geo !== 'off')
    says.push({
      id: `unplaced ${unplaced.map((n) => n.id).sort().join(' ')}`,
      tone: 'warn',
      text: `Нет на карте: ${unplaced.map((n) => n.name).join(', ')}. У ${unplaced.length > 1 ? 'этих нод' : 'этой ноды'} агент не нашёл публичного адреса.`,
    })
  const unread = says.filter((s) => !s.id || !read.split('|').includes(s.id))
  const hush = (id: string) => {
    const next = [...read.split('|').filter((x) => x && says.some((s) => s.id === x)), id].join('|')
    setRead(next)
    store('mrsmith.map.read', next)
  }

  const tip = (item: MapItem) =>
    item.type === 'point' ? (
      <>
        <b>
          <Town place={item.point.place} />
        </b>
        <span>
          <Sign kind={item.point.kind} size={15} /> {kindCount(item.point.kind, item.point.n)}
        </span>
      </>
    ) : null

  return (
    <div ref={stage} className={`earth${open ? ' is-open' : ''}${settings ? ' is-set' : ''}${visual.economy ? ' is-plain' : ''}${still ? ' is-still' : ''}`} style={{ '--under': `${inset.top + 6}px` } as CSSProperties}>
      <h1 className="sr-only">Карта</h1>
      <Earth
        ref={earth}
        nodes={nodes}
        alarmed={alarmed}
        points={shown}
        asOf={data?.to}
        liveFor={data?.recentFor || 900}
        outFor={data?.outFor || 300}
        fade={live > 0}
        heat={p.heat}
        visual={visual}
        iss={p.iss}
        picked={selected}
        top={inset.top}
        bottom={inset.bottom}
        onPick={pick}
        onZoomed={setZoomed}
        onFail={p.onFail}
        renderTip={tip}
      />

      <div className="earth-top" ref={bar}>
        <MapNodes glass nodes={p.all} node={node} hidden={off} onNode={chooseNode} onHidden={p.onOff} />
        {cfg && (
          <div className="earth-span">
            <Menu
              label={`Период: ${span}`}
              text={span}
              items={[
                ...LIVE.map((m) => ({ label: `Последние ${m} мин`, checked: live === m, onClick: () => p.save({ ...cfg, liveOnly: true, liveMinutes: m }) })),
                'line' as const,
                ...RANGES.map(([r, label]) => ({
                  label,
                  checked: !live && p.range === r,
                  onClick: () => {
                    if (cfg.liveOnly) p.save({ ...cfg, liveOnly: false })
                    p.onRange(r)
                  },
                })),
              ]}
            />
          </div>
        )}
        <div className="earth-layers glass" role="group" aria-label="Слои карты">
          {MAP_KINDS.map((k) => (
            <button key={k.kind} type="button" aria-pressed={!hidden.has(k.kind)} onClick={() => toggleKind(k.kind)} title={k.hint}>
              <Sign kind={k.kind} />
              <span>{k.label}</span>
              <b>
                <Num value={data?.totals[k.kind] || 0} />
              </b>
            </button>
          ))}
          {cfg && (
            <button type="button" aria-pressed={visual.heat} onClick={() => p.save({ ...cfg, visual: { ...visual, heat: !visual.heat } })} title="Откуда приходили атаки">
              <IconFlame size={16} className="earth-flame" aria-hidden />
              <span>Тепло</span>
              {visual.heat && (
                <b>
                  <Roll text={`${visual.heatDays} д`} />
                </b>
              )}
            </button>
          )}
        </div>
      </div>

      <div className="earth-right">
        {zoomed && (
          <button
            type="button"
            className="earth-button is-home glass"
            title="Показать всю Землю"
            aria-label="Показать всю Землю"
            onClick={() => {
              pick(null)
              earth.current?.whole()
            }}
          >
            <IconZoomReset size={19} />
          </button>
        )}
        <button
          type="button"
          className="earth-button glass"
          title={wide ? 'Выйти из полного экрана (Esc)' : 'На весь экран'}
          aria-label={wide ? 'Выйти из полного экрана' : 'Карта на весь экран'}
          onClick={wide ? leave : look}
        >
          {wide ? <IconMinimize size={19} /> : <IconMaximize size={19} />}
        </button>
        <button
          ref={burger}
          type="button"
          className="earth-button glass"
          title="Настройки карты"
          aria-label="Настройки карты"
          aria-expanded={settings}
          aria-controls="earth-menu"
          disabled={!cfg}
          onClick={() => setSettings(!settings)}
        >
          <IconMenu2 size={20} className="is-wide-only" />
          <IconAdjustmentsHorizontal size={20} className="is-narrow-only" />
        </button>
      </div>

      {unread.length > 0 && (
        <div className="earth-says">
          {unread.map((s) => (
            <div key={s.id} className="glass">
              <Notice tone={s.tone}>{s.text}</Notice>
              {s.id && (
                <button type="button" onClick={() => hush(s.id)} aria-label="Больше не показывать" title="Больше не показывать">
                  <IconX size={16} />
                </button>
              )}
            </div>
          ))}
        </div>
      )}

      <EarthNotices ref={notices} earth={earth} on={notes.on} hold={notes.hold} allows={allows} nodeName={p.nodeName} onPick={pickEvent} onMany={alarm}>
        <button type="button" className="earth-now glass" onClick={openJournal} title="Открыть журнал">
          {data && (
            <>
              {p.total ? (
                <b>
                  <Num value={p.total} forms={EVENTS} />
                </b>
              ) : (
                'Тихо'
              )}{' '}
              за {p.minutes} мин
            </>
          )}
        </button>
        {selected && (
          <div className="earth-card glass">
            <SelectedCard
              item={selected}
              points={points}
              nodeName={p.nodeName}
              ownerInfo={p.ownerInfo}
              heatDays={heatText}
              onClose={() => pick(null)}
              onNode={chooseNode}
              sign={Sign}
            />
            {selected.type === 'node' && mates.length > 0 && (
              <div className="earth-mates">
                <p className="small muted">Рядом ещё {count(mates.length, ['нода', 'ноды', 'нод'])}</p>
                <div>
                  {mates.map((n) => (
                    <button key={n.id} type="button" onClick={() => pick({ type: 'node', node: n }, [selected.node, ...mates.filter((x) => x.id !== n.id)])}>
                      {n.name}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </EarthNotices>

      {settings && cfg && <EarthSettings ref={menu} cfg={cfg} visual={visual} save={p.save} notes={notes} onNotes={setNotes} onView={p.onView} outMin={p.outMin} />}

      <EarthJournal
        ref={journal}
        open={open}
        onClose={closeJournal}
        events={events}
        total={p.total}
        loading={p.loading}
        fresh={fresh}
        minutes={p.minutes}
        points={points}
        nodeName={p.nodeName}
        picked={pickedKey}
        onEvent={pickEvent}
        onPoint={pickPoint}
      />
      <button ref={pull} type="button" className="earth-pull glass" aria-expanded={open} aria-controls="earth-journal" onClick={openJournal}>
        <i aria-hidden />
        <b>Журнал</b>
        <span>
          <Num value={p.total} forms={EVENTS} seen={!open} />, <Num value={points.length} forms={PLACES} seen={!open} />
        </span>
      </button>
    </div>
  )
}
