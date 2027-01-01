import { lazy, Suspense, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { IconChevronDown, IconChevronUp, IconInfoCircle, IconMenu2, IconPlayerPause, IconPlayerPlay } from '@tabler/icons-react'
import { api } from '../lib/api'
import { nameOf } from '../lib/attention'
import { count, fmtClock, fmtNum } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import { MAP_KINDS, kindCount, layerColors } from '../lib/security'
import type { HeatCell, MapData, MapEvent, MapKind, MapPoint, MapSettings, MapVisual, NodeList } from '../lib/types'
import { Button, CopyChip, Notice, Segmented } from '../ui/core'
import { EarthGhostPage } from '../ui/earthghost'
import { Pager, usePages } from '../ui/pager'
import { useOverlay } from '../ui/overlay'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Note } from '../ui/menu'
import { Counter } from '../ui/counter'
import { DEFAULT_VISUAL, WorldMap, type MapItem } from '../ui/worldmap'
import { MapNodes } from './MapNodes'
import { MapSettingsPanel, type View, useMapSettings } from './MapSettings'
import { LayerColors, SelectedCard, Swatch, eventKey, kindLabel, labelText, placeKey, pointNodes, store, stored } from './mapparts'

// The Earth brings its own engine: whoever keeps another view does not load it.
const EarthMap = lazy(() => import('./EarthMap'))

type Mode = 'globe' | 'flat'

/** The map asks the panel this often; new events trickle out over it. */
const POLL_MS = 15_000
// Agents report every 30 s: a batch trickles out over about that long.
const SPREAD_MS = 28_000
const MIN_GAP = 150
const MAX_GAP = 3_000
// How long a place picked in the feed stays marked (as the map's rings).
const MARK_MS = 7_000

/** What one address of a place did, counted. */
const ADDR_UNIT: Record<MapKind, [string, string, string]> = {
  crowdsec: ['алерт', 'алерта', 'алертов'],
  guard: ['бан', 'бана', 'банов'],
  list: ['раз', 'раза', 'раз'],
  client: ['подключение', 'подключения', 'подключений'],
  out: ['соединение', 'соединения', 'соединений'],
}

function byKind(list: MapEvent[]) {
  const out: Partial<Record<MapKind, number>> = {}
  for (const e of list) out[e.kind] = (out[e.kind] || 0) + 1
  return out
}
/**
 * Real events come in batches (agents report every 30 s, the page asks every
 * 15 s). New ones are let out one by one until the next batch, oldest first,
 * so the feed and the map keep moving instead of jumping. Nothing is made up:
 * every event shown is a real one, only a few seconds late. A new place on
 * the map waits for its first event.
 */
function useTrickle(all: MapEvent[], points: MapPoint[], view: string) {
  const known = useRef<Set<string> | null>(null)
  const queue = useRef<MapEvent[]>([])
  // what the feed shows, in the order it came out: the newest on top, even
  // when a node reported it late (its time is older than the rows under it)
  const [shown, setShown] = useState<string[]>([])
  const [fresh, setFresh] = useState<Set<string>>(() => new Set())
  const [waitingPlaces, setWaitingPlaces] = useState<Set<string>>(() => new Set())
  // events that came but are not shown yet, by kind
  const [pending, setPending] = useState<Partial<Record<MapKind, number>>>({})
  const prevPlaces = useRef<Set<string> | null>(null)
  const timer = useRef(0)

  // Another node or period: its present is shown at once again.
  const viewRef = useRef(view)
  if (viewRef.current !== view) {
    viewRef.current = view
    known.current = null
    prevPlaces.current = null
    queue.current = []
  }

  useEffect(() => {
    const keys = new Set(all.map(eventKey))
    if (known.current === null) {
      // the first answer is the present: shown at once, without flourish
      known.current = keys
      setShown(all.map(eventKey))
      setWaitingPlaces(new Set())
      return
    }
    const seen = known.current
    const added = all.filter((e) => !seen.has(eventKey(e))).sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
    for (const k of keys) seen.add(k)
    queue.current = queue.current.filter((e) => keys.has(eventKey(e))).concat(added)
    setPending(byKind(queue.current))
    // events that left the window leave the feed
    setShown((cur) => cur.filter((k) => keys.has(k)))
  }, [all])

  useEffect(() => {
    const placeKeys = new Set(points.map((p) => placeKey(p.kind, p.lat, p.lon)))
    if (prevPlaces.current !== null) {
      const before = prevPlaces.current
      const fresh = [...placeKeys].filter((k) => !before.has(k))
      if (fresh.length) setWaitingPlaces((w) => new Set([...w, ...fresh]))
    }
    prevPlaces.current = placeKeys
  }, [points])

  useEffect(() => {
    const step = () => {
      if (!queue.current.length) {
        // nothing left to wait for: places without an event show up too
        setWaitingPlaces((w) => (w.size ? new Set() : w))
        timer.current = window.setTimeout(step, 400)
        return
      }
      // A batch is spread over the time until the agents send the next one:
      // 30 new addresses come out about a second apart. A huge batch goes
      // out a few at a time, so nothing waits much longer than that.
      const left = queue.current.length
      const gap = SPREAD_MS / left
      const take = gap < MIN_GAP ? Math.ceil(MIN_GAP / gap) : 1
      const batch = queue.current.splice(0, take)
      const keys = batch.map(eventKey)
      const places = new Set(batch.map((e) => placeKey(e.kind, e.lat, e.lon)))
      setPending(byKind(queue.current))
      setShown((cur) => [...[...keys].reverse(), ...cur.filter((k) => !keys.includes(k))])
      setFresh((cur) => new Set([...cur, ...keys]))
      window.setTimeout(
        () =>
          setFresh((cur) => {
            const next = new Set(cur)
            for (const k of keys) next.delete(k)
            return next
          }),
        2400,
      )
      setWaitingPlaces((w) => {
        if (![...places].some((pk) => w.has(pk))) return w
        const next = new Set(w)
        for (const pk of places) next.delete(pk)
        return next
      })
      const wait = queue.current.length ? Math.min(MAX_GAP, Math.max(MIN_GAP, gap)) : 400
      timer.current = window.setTimeout(step, wait * (0.75 + Math.random() * 0.5))
    }
    timer.current = window.setTimeout(step, 400)
    return () => window.clearTimeout(timer.current)
  }, [])

  const events = useMemo(() => {
    const byKey = new Map(all.map((e) => [eventKey(e), e]))
    return shown.map((k) => byKey.get(k)).filter((e): e is MapEvent => !!e)
  }, [all, shown])
  const placed = useMemo(
    () => (waitingPlaces.size ? points.filter((p) => !waitingPlaces.has(placeKey(p.kind, p.lat, p.lon))) : points),
    [points, waitingPlaces],
  )
  return { events, points: placed, fresh, pending }
}

const EMPTY_HEAT: HeatCell[] = []
const EMPTY_NODES: NodeList['nodes'] = []
const EMPTY_EVENTS: MapEvent[] = []
const EMPTY_POINTS: MapPoint[] = []
/** How many events the journal of the Earth holds. */
const JOURNAL = 2000

/**
 * The events of the map. The panel gives the newest 200 each time it is asked,
 * and that stays so. An open journal asks for the older ones once and then
 * adds what comes, so it does not cost the panel a long list every 15 seconds.
 */
function useJournal(d: MapData | undefined, qs: string, open: boolean) {
  const older = useAsync(
    () => (open && qs ? api.get<MapData>(`security/map?${qs}&recent=${JOURNAL}`).then((x) => ({ qs, list: x.recent })) : Promise.resolve(null)),
    [open, qs],
  )
  const base = open && older.data?.qs === qs ? older.data : null
  const had = useRef<{ base: typeof base; list: MapEvent[] }>({ base: null, list: [] })
  const { list, gap } = useMemo(() => {
    const now = d?.recent || EMPTY_EVENTS
    if (!base || !d) return { list: now, gap: false }
    const before = had.current.base === base ? had.current.list : base.list
    const since = Date.parse(d.to) - d.recentFor * 1000
    const keys = new Set(now.map(eventKey))
    const kept = before.filter((e) => !keys.has(eventKey(e)))
    const list = [...now, ...kept.filter((e) => Date.parse(e.at) >= since)].sort((a, b) => Date.parse(b.at) - Date.parse(a.at)).slice(0, JOURNAL)
    had.current = { base, list }
    // more came than one answer holds: what fell between is asked for
    return { list, gap: now.length > 0 && before.length > 0 && kept.length === before.length }
  }, [d, base])
  useEffect(() => {
    if (gap) older.poll()
  }, [d, gap])
  return { list, deep: !!base, loading: open && !base && !older.error }
}

export default function AttackMap() {
  useTitle('Карта')
  useNow()
  const [params, setParams] = useSearchParams()
  const range = params.get('range') || 'day'
  const node = params.get('node') || ''
  const set = (k: string, v: string) => {
    const next = new URLSearchParams(params)
    if (v) next.set(k, v)
    else next.delete(k)
    setParams(next, { replace: true })
  }
  // Nodes taken off the map with their eye; a node asked for by itself shows.
  const [off, setOff] = useState<Set<string>>(() => new Set(stored('mrsmith.map.nodesOff', '').split(',').filter(Boolean)))
  useEffect(() => store('mrsmith.map.nodesOff', [...off].join(',')), [off])
  const whose: Record<string, string> = node ? { node } : off.size ? { without: [...off].sort().join(',') } : {}
  const { toast } = useOverlay()
  const saved = useAsync(() => api.get<MapSettings>('security/map/settings'), [])
  const { cfg, save: saveCfg, load } = useMapSettings((text) => toast(text, 'error'))
  useEffect(() => {
    if (saved.data) load(saved.data)
  }, [saved.data])
  const [showCfg, setShowCfg] = useState(false)
  const stage = useRef<HTMLDivElement>(null)
  const openCfg = () => {
    setShowCfg((v) => !v)
    // On a narrow screen the settings go under the map: bring both into view.
    if (!showCfg && window.matchMedia('(max-width: 1100px)').matches) {
      requestAnimationFrame(() => stage.current?.scrollIntoView({ block: 'start', behavior: 'smooth' }))
    }
  }
  const live = cfg?.liveOnly ? cfg.liveMinutes : 0
  const visual: MapVisual = cfg?.visual || DEFAULT_VISUAL
  const setVisual = (patch: Partial<MapVisual>) => cfg && saveCfg({ ...cfg, visual: { ...visual, ...patch } })
  const [earth, setEarth] = useState(() => stored('mrsmith.map.earth', 'on') === 'on')
  const [failed, setFailed] = useState(false)
  const [reading, setReading] = useState(false)
  const onEarth = earth && !failed
  useEffect(() => store('mrsmith.map.earth', earth ? 'on' : 'off'), [earth])
  const qs = cfg
    ? new URLSearchParams({
        ...(live ? { live: String(live) } : { range }),
        ...whose,
      }).toString()
    : ''
  const data = useAsync(() => (qs ? api.get<MapData>(`security/map?${qs}`) : new Promise<MapData>(() => {})), [qs])
  // A tab in the background does not ask: the map is caught up when it is
  // looked at again. A whole day or week changes little, and with many nodes
  // it is megabytes.
  useInterval(() => { if (qs) data.poll() }, live ? POLL_MS : 60_000)
  const allNodes = useAsync(() => api.get<NodeList>('nodes'), [])
  // The heat changes slowly: it comes on its own every two minutes.
  const heatQS = cfg && visual.heat ? new URLSearchParams({ days: String(visual.heatDays), ...whose }).toString() : ''
  const heat = useAsync(
    () => (heatQS ? api.get<{ heat: HeatCell[] }>(`security/map/heat?${heatQS}`) : Promise.resolve({ heat: [] as HeatCell[] })),
    [heatQS],
  )
  useInterval(() => { if (heatQS) heat.poll() }, 120_000)
  const reloadRef = useRef(() => {})
  reloadRef.current = () => {
    if (qs) data.reload()
  }
  useEffect(() => {
    const onShow = () => {
      if (!document.hidden) reloadRef.current()
    }
    document.addEventListener('visibilitychange', onShow)
    return () => document.removeEventListener('visibilitychange', onShow)
  }, [])
  // The ISS orbit: the panel fetches it from CelesTrak at most every 6 hours.
  const showISS = (visual.iss || onEarth) && !visual.economy
  const issOrbit = useAsync(
    () => (showISS ? api.get<{ line1: string; line2: string }>('security/map/iss').catch(() => null) : Promise.resolve(null)),
    [showISS],
  )

  const [mode, setMode] = useState<Mode>(() => stored('mrsmith.map.mode', 'globe'))
  const [hidden, setHidden] = useState<Set<MapKind>>(() => new Set(stored('mrsmith.map.hidden', '').split(',').filter(Boolean) as MapKind[]))
  const [selected, setSelected] = useState<MapItem | null>(null)
  const [focus, setFocus] = useState<{ lon: number; lat: number; key: number }>()
  useEffect(() => store('mrsmith.map.mode', mode), [mode])
  useEffect(() => store('mrsmith.map.hidden', [...hidden].join(',')), [hidden])

  const d = data.data
  const journal = useJournal(d, qs, onEarth && reading)
  const trickled = useTrickle(journal.list, d?.points || EMPTY_POINTS, journal.deep ? `${qs} deep` : qs)
  const points = useMemo(() => trickled.points.filter((p) => !hidden.has(p.kind)), [trickled.points, hidden])
  const events = useMemo(() => trickled.events.filter((e) => !hidden.has(e.kind)), [trickled.events, hidden])
  const fresh = trickled.fresh
  const nodes = useMemo(() => d?.nodes || [], [d])
  const nodeName = (id: string) => nodes.find((n) => n.id === id)?.name || nameOf(allNodes.data, id)
  const nodesText = (p: MapPoint) => {
    const list = pointNodes(p)
    return list.length > 1 ? `${nodeName(list[0].name)} и ещё ${count(list.length - 1, ['нода', 'ноды', 'нод'])}` : nodeName(list[0].name)
  }
  const recentMin = Math.round((d?.recentFor || 900) / 60)
  const outMin = Math.round((d?.outFor || 300) / 60)
  const toggle = (k: MapKind) =>
    setHidden((h) => {
      const next = new Set(h)
      if (next.has(k)) next.delete(k)
      else next.add(k)
      return next
    })
  const select = (item: MapItem | null) => {
    setSelected(item)
    if (item) setShowCfg(false)
  }
  const hideNodes = (ids: Set<string>) => {
    setOff(ids)
    if (selected?.type === 'node' && ids.has(selected.node.id)) setSelected(null)
  }
  const flyTo = (lon: number, lat: number) => setFocus({ lon, lat, key: Date.now() })
  const [mark, setMark] = useState<{ lon: number; lat: number; kind: MapKind; label: string; node?: string; key: number }>()
  const [picked, setPicked] = useState('')
  const unpick = () => {
    setPicked('')
    setMark(undefined)
  }
  // The same row again, or Esc, takes the mark off; it also goes by itself
  // when the rings on the map fade out.
  const pickEvent = (e: MapEvent) => {
    if (picked === eventKey(e)) {
      unpick()
      return
    }
    flyTo(e.lon, e.lat)
    setMark({ lon: e.lon, lat: e.lat, kind: e.kind, label: e.ip, node: e.node, key: Date.now() })
    setPicked(eventKey(e))
  }
  useEffect(() => {
    if (!picked) return
    const t = window.setTimeout(unpick, MARK_MS)
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === 'Escape') unpick()
    }
    window.addEventListener('keydown', onKey)
    return () => {
      window.clearTimeout(t)
      window.removeEventListener('keydown', onKey)
    }
  }, [picked, mark?.key])
  // A selected point, node or heat place follows the new data (its counts
  // and its ring on the map), and stays even if it has left the data.
  useEffect(() => {
    setSelected((sel) => {
      if (!sel || !d) return sel
      if (sel.type === 'point') {
        const k = placeKey(sel.point.kind, sel.point.lat, sel.point.lon)
        const p = d.points.find((x) => placeKey(x.kind, x.lat, x.lon) === k)
        return p && p !== sel.point ? { type: 'point', point: p } : sel
      }
      if (sel.type === 'node') {
        const n = d.nodes.find((x) => x.id === sel.node.id)
        return n && n !== sel.node ? { type: 'node', node: n } : sel
      }
      return sel
    })
  }, [d])
  useEffect(() => {
    setSelected((sel) => {
      if (sel?.type !== 'heat' || !heat.data) return sel
      const c = heat.data.heat.find((x) => x.lat === sel.cell.lat && x.lon === sel.cell.lon)
      return c && c !== sel.cell ? { type: 'heat', cell: c } : sel
    })
  }, [heat.data])
  const unplacedNodes = nodes.filter((n) => !n.placed)
  const sorted = useMemo(() => [...points].sort((a, b) => b.n - a.n), [points])
  const from = usePages('places', '')
  const top = sorted.slice(from.offset, from.offset + from.size)
  const [open, setOpen] = useState<Set<string>>(() => new Set())
  const toggleOpen = (k: string) =>
    setOpen((o) => {
      const next = new Set(o)
      if (next.has(k)) next.delete(k)
      else next.add(k)
      return next
    })
  const selTop = selected?.type === 'point' ? selected.point.top : selected?.type === 'heat' ? selected.cell.top : ''
  const info = useIPInfo(
    (onEarth ? [] : top)
      .flatMap((p) => (open.has(placeKey(p.kind, p.lat, p.lon)) ? (p.addrs || []).map((a) => a.name) : [p.top]))
      .concat(selTop ? [selTop] : []),
  )
  const heatDaysText = count(visual.heatDays, ['день', 'дня', 'дней'])
  // all events of the window but those still to come out, of the layers shown
  const total = Math.max(
    events.length,
    MAP_KINDS.filter((k) => !hidden.has(k.kind)).reduce((a, k) => a + (d?.recentKinds?.[k.kind] ?? 0) - (trickled.pending[k.kind] || 0), 0),
  )
  // The view is chosen in the settings: they stay open, so the choice stays under the hand.
  const setView = (v: View) => {
    setFailed(false)
    setEarth(v === 'earth')
    if (v !== 'earth') setMode(v)
    setSelected(null)
    setShowCfg(!window.matchMedia('(max-width: 1100px)').matches)
  }

  const tip = (item: MapItem) => {
    switch (item.type) {
      case 'node':
        return (
          <>
            <b>{item.node.name}</b>
            <span className="muted">{item.node.place || 'место неизвестно'}</span>
            <span className={item.node.online ? '' : 'muted'}>{item.node.online ? 'на связи' : 'нет связи'}</span>
          </>
        )
      case 'heat':
        return (
          <>
            <span className="wm-tip-kind">
              <i className="wm-swatch wm-swatch-heat" aria-hidden /> Тепловая карта · {heatDaysText}
            </span>
            <b>{item.cell.place || 'место неизвестно'}</b>
            <span>
              {count(item.cell.ips, ['адрес', 'адреса', 'адресов'])} · {count(item.cell.events, ['событие', 'события', 'событий'])}
            </span>
            <span className="muted">{count(item.cell.nodes, ['нода', 'ноды', 'нод'])} · место приблизительное</span>
          </>
        )
      case 'iss':
        return (
          <>
            <b>МКС</b>
            <span>высота {Math.round(item.iss.alt)} км · около 27 600 км/ч</span>
            <span className="muted">виток вокруг Земли за 93 минуты</span>
          </>
        )
      default:
        return (
          <>
            <span className="wm-tip-kind">
              <Swatch kind={item.point.kind} /> {kindLabel(item.point.kind)}
            </span>
            <b>{item.point.place || 'место неизвестно'}</b>
            <span>
              {kindCount(item.point.kind, item.point.n)} · {count(item.point.ips, ['адрес', 'адреса', 'адресов'])}
            </span>
            {item.point.labels?.[0] && <span className="muted">{labelText(item.point.kind, item.point.labels[0].name)}</span>}
            <span className="muted">→ {nodesText(item.point)}</span>
          </>
        )
    }
  }

  if (onEarth)
    return (
      <LayerColors.Provider value={layerColors(visual)}>
        <Suspense fallback={<EarthGhostPage />}>
          <EarthMap
            all={allNodes.data?.nodes || EMPTY_NODES}
            node={node}
            off={off}
            onNode={(id) => set('node', id)}
            onOff={hideNodes}
            cfg={cfg}
            visual={visual}
            save={saveCfg}
            range={range}
            onRange={(r) => set('range', r === 'day' ? '' : r)}
            data={d}
            error={data.error?.message || ''}
            nodes={nodes}
            points={points}
            events={events}
            fresh={fresh}
            total={total}
            minutes={recentMin}
            outMin={outMin}
            hidden={hidden}
            onKind={toggle}
            heat={visual.heat ? heat.data?.heat || EMPTY_HEAT : null}
            iss={issOrbit.data}
            selected={selected}
            onSelect={setSelected}
            nodeName={nodeName}
            ownerInfo={selTop ? info.get(selTop) : undefined}
            onJournal={setReading}
            loading={journal.loading}
            settings={showCfg}
            onView={setView}
            onFail={() => setFailed(true)}
          />
        </Suspense>
      </LayerColors.Provider>
    )

  const page = (
    <div className="stack">
      <div className="wm-head">
        <h1>Карта</h1>
        <MapNodes nodes={allNodes.data?.nodes || EMPTY_NODES} node={node} hidden={off} onNode={(id) => set('node', id)} onHidden={hideNodes} />
        {cfg && !cfg.liveOnly && (
          <Segmented
            label="Период"
            value={range}
            onChange={(v) => set('range', v === 'day' ? '' : v)}
            options={[
              { value: 'hour', label: 'Час' },
              { value: 'day', label: '24 часа' },
              { value: 'week', label: '7 дней' },
              { value: 'month', label: '30 дней' },
            ]}
          />
        )}
        {cfg?.liveOnly && <span className="wm-live-chip">последние {cfg.liveMinutes} мин</span>}
        {mode === 'globe' && (
          <Button
            variant="ghost"
            iconOnly
            icon={visual.spin ? <IconPlayerPause size={17} /> : <IconPlayerPlay size={17} />}
            onClick={() => setVisual({ spin: !visual.spin })}
            aria-label={visual.spin ? 'Остановить вращение' : 'Вращать'}
            title={visual.spin ? 'Остановить вращение' : 'Вращать'}
          />
        )}
        <span className="wm-head-end">
          <Note label="Как читать" icon={<IconInfoCircle size={17} />}>
            <p>Откуда идут атаки на ноды, кто стучится из блок-листов, где ваши клиенты и куда подключаются сами ноды. Одно место на все ноды: чем больше точка, тем чаще.</p>
            <dl>
              <dt>Дуги с бегущими огнями</dt>
              <dd>То, что происходит сейчас. Новые события пролетают вспышкой.</dd>
              <dt>Точки</dt>
              <dd>
                {live ? `Точка гаснет и уходит, если с этого места ${live} мин не было событий.` : 'Всё за выбранный период.'}
                {(!live || live > outMin) && ` Исходящие соединения — за последние ${outMin} мин.`}
              </dd>
              <dt>Тепловая карта</dt>
              <dd>Откуда приходили за {heatDaysText}.</dd>
              <dt>Места</dt>
              <dd>Приблизительные: по базе адресов.</dd>
              <dt>Мышь</dt>
              <dd>Тяните глобус, колесо меняет масштаб.</dd>
            </dl>
          </Note>
          <Button
            variant={showCfg ? 'primary' : 'secondary'}
            iconOnly
            icon={<IconMenu2 size={19} />}
            onClick={openCfg}
            aria-label="Настройки карты"
            title="Настройки карты"
            aria-expanded={showCfg}
            aria-controls="map-settings"
          />
        </span>
      </div>

      <div className="wm-legend" role="group" aria-label="Слои карты">
        {MAP_KINDS.map((k) => (
          <button key={k.kind} type="button" className="wm-layer" aria-pressed={!hidden.has(k.kind)} onClick={() => toggle(k.kind)} title={k.hint}>
            <Swatch kind={k.kind} />
            <span>{k.label}</span>
            <b>{fmtNum(d?.totals[k.kind] || 0)}</b>
          </button>
        ))}
        {visual.heat && (
          <button type="button" className="wm-layer" aria-pressed onClick={() => setVisual({ heat: false })} title="Выключить тепловую карту">
            <i className="wm-swatch wm-swatch-heat" aria-hidden />
            <span>Тепловая карта, {heatDaysText}</span>
            <b>{fmtNum(heat.data?.heat.length || 0)}</b>
          </button>
        )}
        <span className="wm-layer wm-layer-static">
          <i className="wm-swatch wm-swatch-node" aria-hidden />
          <span>Ноды</span>
          <b>{nodes.filter((n) => n.placed).length}</b>
        </span>
      </div>

      {failed && (
        <Notice>
          Вид «Земля» здесь не запустился, поэтому показан глобус. Для Земли нужны видеокарта с WebGL 2 и свежий браузер: Chrome 85, Firefox 93, Safari 16.4, Edge 121 или новее.
        </Notice>
      )}
      {data.error && <Notice tone="error">{data.error.message}</Notice>}
      {d?.geo === 'off' && (
        <Notice tone="warn">
          Адреса ставит на карту база городов, а она выключена. Включите «Сведения об IP» в <Link to="/settings?tab=ip">настройках</Link> — без неё видны
          только алерты, для которых CrowdSec сам знает место.
        </Notice>
      )}
      {d?.geo === 'country' && (
        <Notice>
          Сейчас точки стоят в центрах стран. Чтобы видеть города, включите города в «Сведениях об IP» в <Link to="/settings?tab=ip">настройках</Link>.
        </Notice>
      )}
      {unplacedNodes.length > 0 && d?.geo !== 'off' && (
        <Notice tone="warn">
          Не удалось поставить на карту: {unplacedNodes.map((n) => n.name).join(', ')}. Нода видна панели с частного адреса, а публичного на её
          интерфейсах агент не нашёл — дуги к ней не рисуются.
        </Notice>
      )}

      <div className={showCfg ? 'wm-layout is-cfg' : 'wm-layout'} ref={stage}>
        <section className="panel wm-stage">
          <WorldMap
            nodes={nodes}
            points={points}
            events={events}
            fresh={fresh}
            mode={mode}
            liveFor={d?.recentFor || 900}
            outFor={d?.outFor || 300}
            fade={live > 0}
            heat={heat.data?.heat || EMPTY_HEAT}
            visual={visual}
            iss={issOrbit.data}
            focus={focus}
            mark={mark}
            selected={selected}
            onSelect={select}
            renderTip={tip}
          />
        </section>
        <aside className="panel wm-side">
          {showCfg && cfg ? (
            <MapSettingsPanel cfg={cfg} visual={visual} view={mode} onView={setView} save={saveCfg} onClose={() => setShowCfg(false)} swatch={(k) => <Swatch kind={k} />} />
          ) : selected ? (
            <SelectedCard
              item={selected}
              points={points}
              nodeName={nodeName}
              ownerInfo={selTop ? info.get(selTop) : undefined}
              heatDays={heatDaysText}
              onClose={() => setSelected(null)}
              onNode={(id) => set('node', id)}
            />
          ) : (
            <LiveFeed
              events={events}
              total={total}
              fresh={fresh}
              minutes={recentMin}
              nodeName={nodeName}
              picked={picked}
              onPick={pickEvent}
            />
          )}
        </aside>
      </div>

      {d && (
        <section className="panel">
          <div className="panel-head">
            <h2>Места</h2>
            <span className="small muted">
              {count(sorted.length, ['место', 'места', 'мест'])}
              {live ? ` за ${live} мин` : ''}
              {d.unplaced > 0 ? `, ещё ${count(d.unplaced, ['адрес', 'адреса', 'адресов'])} без места на карте` : ''}
            </span>
          </div>
          {top.length === 0 ? (
            <div className="panel-body small muted">
              {live ? `За последние ${live} мин активных источников нет.` : 'За этот период на карте ничего нет.'}{' '}
              {!node && off.size > 0 && 'Часть нод скрыта в списке над картой. '}Данные приходят от агентов: алерты
              и баны CrowdSec, попадания по блок-листам nftables, подключения из логов Xray и соединения самих нод.
            </div>
          ) : (
            <div className="xray-table" role="table">
              <div className="xray-tr xray-th wm-tr" role="row">
                <span role="columnheader">Место</span>
                <span role="columnheader">Что</span>
                <span role="columnheader">Нода</span>
                <span role="columnheader">Сколько</span>
                <span role="columnheader">Главный адрес</span>
              </div>
              {top.map((p) => {
                const pk = placeKey(p.kind, p.lat, p.lon)
                const isOpen = open.has(pk)
                const pick = () => {
                  select({ type: 'point', point: p })
                  flyTo(p.lon, p.lat)
                }
                return (
                  <div key={pk} className={`wm-from ${isOpen ? 'is-open' : ''}`}>
                    <div
                      className="xray-tr wm-tr wm-row"
                      role="row"
                      tabIndex={0}
                      onClick={pick}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault()
                          pick()
                        }
                      }}
                    >
                      <span role="cell" className="truncate">
                        {p.place || '—'}
                        {!p.exact && p.place && <span className="muted"> (центр страны)</span>}
                      </span>
                      <span role="cell" className="small truncate">
                        <Swatch kind={p.kind} /> {p.labels?.[0] ? labelText(p.kind, p.labels[0].name) : kindLabel(p.kind)}
                      </span>
                      <span role="cell" className="small truncate">
                        {nodesText(p)}
                      </span>
                      <span role="cell" className="small tnum">
                        {kindCount(p.kind, p.n)}
                      </span>
                      <span role="cell" className="sec-addr">
                        <span className="truncate line">
                          <span className="mono small">{p.top}</span>
                          {p.ips > 1 && (
                            <button
                              type="button"
                              className="link-btn wm-more"
                              aria-expanded={isOpen}
                              onClick={(e) => {
                                e.stopPropagation()
                                toggleOpen(pk)
                              }}
                              title={isOpen ? 'Свернуть адреса' : 'Все адреса из этого места'}
                            >
                              и ещё {count(p.ips - 1, ['адрес', 'адреса', 'адресов'])}
                              {isOpen ? <IconChevronUp size={13} aria-hidden /> : <IconChevronDown size={13} aria-hidden />}
                            </button>
                          )}
                        </span>
                        {!isOpen && <OwnerLine info={info.get(p.top)} />}
                      </span>
                    </div>
                    {isOpen && (
                      <div className="wm-addrs">
                        {(p.addrs || []).map((a) => (
                          <div key={a.name} className="wm-addr">
                            <CopyChip text={a.name} label={a.name} title="Скопировать адрес" />
                            {a.count > 1 && <span className="small muted tnum">{count(a.count, ADDR_UNIT[p.kind])}</span>}
                            <OwnerLine info={info.get(a.name)} />
                          </div>
                        ))}
                        {p.ips > (p.addrs?.length || 0) && (
                          <span className="small muted">
                            и ещё {count(p.ips - (p.addrs?.length || 0), ['адрес', 'адреса', 'адресов'])} — реже остальных
                          </span>
                        )}
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          )}
          <Pager at={from} total={sorted.length} />
        </section>
      )}
    </div>
  )
  return <LayerColors.Provider value={layerColors(visual)}>{page}</LayerColors.Provider>
}

/**
 * Slides the feed down when rows come in on top: the list jumps up by what
 * was added and glides back. The browser lays the page out once per batch,
 * the glide itself is the video card's.
 */
function useSlide(first: string) {
  const list = useRef<HTMLDivElement>(null)
  const prev = useRef({ first: '', el: null as Element | null })
  useLayoutEffect(() => {
    const el = list.current
    const was = prev.current
    prev.current = { first, el: el?.firstElementChild || null }
    if (!el || !was.el || was.first === first || was.el.parentElement !== el) return
    // Scrolled down, the browser itself keeps the rows in place.
    if ((el.parentElement?.scrollTop || 0) > 4 || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const added = (was.el as HTMLElement).offsetTop - (el.firstElementChild as HTMLElement).offsetTop
    if (added <= 0) return
    const now = new DOMMatrix(getComputedStyle(el).transform).m42
    for (const a of el.getAnimations()) a.cancel()
    el.animate([{ transform: `translateY(${now - Math.min(added, 400)}px)` }, { transform: 'none' }], {
      duration: 250,
      easing: 'cubic-bezier(0.22, 1, 0.36, 1)',
    })
  }, [first])
  return list
}

function LiveFeed({
  events,
  total,
  fresh,
  minutes,
  nodeName,
  picked,
  onPick,
}: {
  events: MapEvent[]
  total: number
  fresh: Set<string>
  minutes: number
  nodeName: (id: string) => string
  picked: string
  onPick: (e: MapEvent) => void
}) {
  const list = useSlide(events.length ? eventKey(events[0]) : '')
  return (
    <>
      <div className="panel-head">
        <h2 className="wm-now">
          Сейчас <Counter value={total} />
        </h2>
        <span className="small muted">за {minutes} мин</span>
      </div>
      {events.length === 0 ? (
        <div className="panel-body small muted">Тихо: за последние {minutes} мин новых атак и попаданий по блок-листам не было.</div>
      ) : (
        <div className="wm-feed">
          <div className="wm-feed-list" ref={list}>
            {events.map((e) => {
              const k = eventKey(e)
              return (
                <div key={k} className="wm-feed-row" data-new={fresh.has(k) || undefined}>
                  <button
                    type="button"
                    className={`wm-event ${picked === k ? 'is-picked' : ''}`}
                    aria-current={picked === k || undefined}
                    title={picked === k ? 'Снять отметку (Esc)' : 'Показать на карте'}
                    onClick={() => onPick(e)}
                  >
                    <Swatch kind={e.kind} />
                    <span className="wm-event-main">
                      <span className="mono small">{e.ip}</span>
                      <span className="small muted truncate">
                        {labelText(e.kind, e.label)} → {nodeName(e.node)}
                      </span>
                    </span>
                    <span className="small muted tnum">{fmtClock(e.at)}</span>
                  </button>
                </div>
              )
            })}
          </div>
        </div>
      )}
    </>
  )
}
