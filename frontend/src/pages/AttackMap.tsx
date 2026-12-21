import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { IconChevronDown, IconChevronUp, IconPlayerPause, IconPlayerPlay, IconSettings, IconX } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, fmtClock, fmtNum, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import { MAP_KINDS, kindCount, listName, scenarioText } from '../lib/security'
import type { Count, HeatCell, MapData, MapEvent, MapKind, MapNode, MapPoint, MapSettings, MapVisual, NodeList } from '../lib/types'
import { Button, CopyChip, Field, Notice, Pager, Segmented, Select, Switch } from '../ui/core'
import { useOverlay } from '../ui/overlay'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Counter } from '../ui/counter'
import { DEFAULT_VISUAL, TRACERS, WorldMap, type MapItem } from '../ui/worldmap'

type Mode = 'globe' | 'flat'

function stored<T extends string>(key: string, fallback: T): T {
  try {
    return (window.localStorage.getItem(key) as T) || fallback
  } catch {
    return fallback
  }
}

function store(key: string, v: string) {
  try {
    window.localStorage.setItem(key, v)
  } catch {
    // private mode: the choice lasts for this visit only
  }
}

const kindColor = (k: MapKind) => MAP_KINDS.find((m) => m.kind === k)!.color
const kindLabel = (k: MapKind) => MAP_KINDS.find((m) => m.kind === k)!.label

/** What a label of a point says: a scenario or a block list. */
function labelText(kind: MapKind, name: string) {
  return kind === 'list' ? listName(name) : scenarioText(name)
}

/** The nodes a point hit, busiest first. */
const pointNodes = (p: MapPoint): Count[] => (p.nodes?.length ? p.nodes : [{ name: p.node, count: p.n }])

const LIVE_CHOICES = [5, 15, 30, 60]

/** The map asks the panel this often; new events trickle out over it. */
const POLL_MS = 15_000
// Agents report every 30 s: a batch trickles out over about that long.
const SPREAD_MS = 28_000
const MIN_GAP = 150
const MAX_GAP = 3_000
// How long a place picked in the feed stays marked (as the map's rings).
const MARK_MS = 7_000
const FROM_PAGE = 20

/** What one address of a place did, counted. */
const ADDR_UNIT: Record<MapKind, [string, string, string]> = {
  crowdsec: ['алерт', 'алерта', 'алертов'],
  guard: ['бан', 'бана', 'банов'],
  list: ['раз', 'раза', 'раз'],
  client: ['подключение', 'подключения', 'подключений'],
}

const eventKey = (e: MapEvent) => `${e.kind}|${e.node}|${e.ip}|${e.at}`

function byKind(list: MapEvent[]) {
  const out: Partial<Record<MapKind, number>> = {}
  for (const e of list) out[e.kind] = (out[e.kind] || 0) + 1
  return out
}
const placeKey = (kind: string, lat: number, lon: number) => `${kind}|${lat}|${lon}`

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
const EMPTY_EVENTS: MapEvent[] = []
const EMPTY_POINTS: MapPoint[] = []

function Swatch({ kind }: { kind: MapKind }) {
  return <i className={`wm-swatch wm-swatch-${kind}`} style={{ background: kindColor(kind) }} aria-hidden />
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
  const { toast } = useOverlay()
  const saved = useAsync(() => api.get<MapSettings>('security/map/settings'), [])
  const [cfg, setCfg] = useState<MapSettings | null>(null)
  useEffect(() => {
    if (saved.data && !cfg) setCfg(saved.data)
  }, [saved.data, cfg])
  const [showCfg, setShowCfg] = useState(false)
  const saveCfg = async (next: MapSettings) => {
    const prev = cfg
    setCfg(next)
    try {
      setCfg(await api.put<MapSettings>('security/map/settings', next))
    } catch (e) {
      setCfg(prev)
      toast(errorText(e), 'error')
    }
  }
  const live = cfg?.liveOnly ? cfg.liveMinutes : 0
  const visual: MapVisual = cfg?.visual || DEFAULT_VISUAL
  const setVisual = (patch: Partial<MapVisual>) => cfg && void saveCfg({ ...cfg, visual: { ...visual, ...patch } })
  const qs = cfg
    ? new URLSearchParams({
        ...(live ? { live: String(live) } : { range }),
        ...(node ? { node } : {}),
      }).toString()
    : ''
  const data = useAsync(() => (qs ? api.get<MapData>(`security/map?${qs}`) : new Promise<MapData>(() => {})), [qs])
  // A tab in the background does not ask: the map is caught up when it is
  // looked at again.
  useInterval(() => void (qs && !document.hidden && data.reload()), POLL_MS)
  const allNodes = useAsync(() => api.get<NodeList>('nodes'), [])
  // The heat changes slowly: it comes on its own every two minutes.
  const heatQS = cfg && visual.heat ? new URLSearchParams({ days: String(visual.heatDays), ...(node ? { node } : {}) }).toString() : ''
  const heat = useAsync(
    () => (heatQS ? api.get<{ heat: HeatCell[] }>(`security/map/heat?${heatQS}`) : Promise.resolve({ heat: [] as HeatCell[] })),
    [heatQS],
  )
  useInterval(() => void (heatQS && !document.hidden && heat.reload()), 120_000)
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
  const showISS = visual.iss && !visual.economy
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
  const trickled = useTrickle(d?.recent || EMPTY_EVENTS, d?.points || EMPTY_POINTS, qs)
  const points = useMemo(() => trickled.points.filter((p) => !hidden.has(p.kind)), [trickled.points, hidden])
  const events = useMemo(() => trickled.events.filter((e) => !hidden.has(e.kind)), [trickled.events, hidden])
  const fresh = trickled.fresh
  const nodes = useMemo(() => d?.nodes || [], [d])
  const nodeName = (id: string) => nodes.find((n) => n.id === id)?.name || allNodes.data?.nodes.find((n) => n.id === id)?.name || 'нода удалена'
  const nodesText = (p: MapPoint) => {
    const list = pointNodes(p)
    return list.length > 1 ? `${nodeName(list[0].name)} и ещё ${count(list.length - 1, ['нода', 'ноды', 'нод'])}` : nodeName(list[0].name)
  }
  const recentMin = Math.round((d?.recentFor || 900) / 60)
  const toggle = (k: MapKind) =>
    setHidden((h) => {
      const next = new Set(h)
      if (next.has(k)) next.delete(k)
      else next.add(k)
      return next
    })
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
  const [fromPage, setFromPage] = useState(0)
  const pages = Math.max(1, Math.ceil(sorted.length / FROM_PAGE))
  const pageNo = Math.min(fromPage, pages - 1)
  const top = sorted.slice(pageNo * FROM_PAGE, (pageNo + 1) * FROM_PAGE)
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
    top.flatMap((p) => (open.has(placeKey(p.kind, p.lat, p.lon)) ? (p.addrs || []).map((a) => a.name) : [p.top])).concat(selTop ? [selTop] : []),
  )
  const heatDaysText = count(visual.heatDays, ['день', 'дня', 'дней'])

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

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Карта</h1>
          <p>
            Откуда идут атаки на ноды, кто стучится из блок-листов и где ваши клиенты. Дуги с бегущими огнями — то, что происходит сейчас, новые
            события пролетают вспышкой.{' '}
            {live ? `Точка гаснет и уходит, если с этого места ${live} мин не было событий.` : 'Точки — всё за выбранный период.'} Чем больше точка,
            тем чаще; одно место на все ноды. Тепловая карта — откуда приходили за {heatDaysText}. Места приблизительные: по базе адресов. Тяните
            глобус мышью, колесо — масштаб.
          </p>
        </div>
      </div>

      <div className="xray-filters">
        <Select value={node} onChange={(e) => set('node', e.target.value)} aria-label="Нода">
          <option value="">Все ноды</option>
          {(allNodes.data?.nodes || []).map((n) => (
            <option key={n.id} value={n.id}>
              {n.name}
            </option>
          ))}
        </Select>
        {cfg && !cfg.liveOnly && (
          <Segmented
            label="Период"
            value={range}
            onChange={(v) => set('range', v === 'day' ? '' : v)}
            options={[
              { value: 'hour', label: 'Час' },
              { value: 'day', label: 'Сутки' },
              { value: 'week', label: 'Неделя' },
              { value: 'month', label: '30 дней' },
            ]}
          />
        )}
        {cfg?.liveOnly && <span className="wm-live-chip">последние {cfg.liveMinutes} мин</span>}
        <Segmented
          label="Вид"
          value={mode}
          onChange={(v) => setMode(v as Mode)}
          options={[
            { value: 'globe', label: 'Глобус' },
            { value: 'flat', label: 'Плоская' },
          ]}
        />
        {mode === 'globe' && (
          <Button
            size="sm"
            variant="ghost"
            icon={visual.spin ? <IconPlayerPause size={15} /> : <IconPlayerPlay size={15} />}
            onClick={() => setVisual({ spin: !visual.spin })}
            aria-pressed={visual.spin}
            title={visual.spin ? 'Остановить вращение' : 'Вращать'}
          >
            {visual.spin ? 'Вращается' : 'Стоит'}
          </Button>
        )}
        <Button
          size="sm"
          variant={showCfg ? 'primary' : 'ghost'}
          icon={<IconSettings size={15} />}
          onClick={() => setShowCfg((v) => !v)}
          aria-expanded={showCfg}
          aria-controls="map-settings"
        >
          Настройки карты
        </Button>
      </div>

      {showCfg && cfg && (
        <section className="panel wm-settings" id="map-settings" aria-label="Настройки карты">
          <div className="panel-body stack-s">
            <Switch
              checked={cfg.liveOnly}
              onChange={(v) => void saveCfg({ ...cfg, liveOnly: v })}
              label="Только активные источники"
              hint={
                cfg.liveOnly
                  ? `точка гаснет и уходит с карты, если с этого места ${cfg.liveMinutes} мин не было атак, попаданий по блок-листам или подключений`
                  : 'карта показывает всё за период из переключателя «Час / Сутки / Неделя»; дуги с огнями — только для активных за 15 минут'
              }
            />
            {cfg.liveOnly && (
              <div className="row-flex">
                <span className="small muted">Держать точку после последнего события</span>
                <Segmented
                  label="Держать точку"
                  value={String(cfg.liveMinutes)}
                  onChange={(v) => void saveCfg({ ...cfg, liveMinutes: Number(v) })}
                  options={LIVE_CHOICES.map((m) => ({ value: String(m), label: `${m} мин` }))}
                />
              </div>
            )}
            <div className="wm-settings-grid">
              <Switch
                checked={visual.heat}
                onChange={(v) => setVisual({ heat: v })}
                label="Тепловая карта"
                hint="светятся места, откуда приходили атаки и адреса из блок-листов, которые реально стучались"
              />
              <Switch
                checked={visual.nightLights}
                onChange={(v) => setVisual({ nightLights: v })}
                label="Ночь и огни городов"
                hint="по настоящему положению Солнца"
              />
              <Switch
                checked={visual.atmosphere}
                onChange={(v) => setVisual({ atmosphere: v })}
                label="Атмосфера и сияние"
                hint="тонкое свечение атмосферы со стороны Солнца и полярное сияние на ночной стороне"
              />
              <Switch
                checked={visual.arcs}
                onChange={(v) => setVisual({ arcs: v })}
                label="Огни на дугах"
                hint="бегущие огни по дугам активных источников"
              />
              <Switch checked={visual.spin} onChange={(v) => setVisual({ spin: v })} label="Вращение глобуса" />
              <Switch
                checked={visual.iss}
                onChange={(v) => setVisual({ iss: v })}
                label="МКС"
                hint="на настоящей орбите; её элементы панель берёт с CelesTrak раз в 6 часов"
              />
              <Switch
                checked={!!visual.events}
                onChange={(v) => setVisual({ events: v })}
                label="Редкие события"
                hint="изредка: пуск ракеты с настоящего космодрома, метеор, гроза в тропиках, комета"
              />
              <Switch
                checked={visual.economy}
                onChange={(v) => setVisual({ economy: v })}
                label="Режим экономии"
                hint="без украшений, 20 кадров в секунду, а без движения — раз в секунду"
              />
            </div>
            <div className="wm-settings-grid">
              {visual.heat && (
                <Field label="Тепловая карта за">
                  {() => (
                    <Segmented
                      label="Тепловая карта за"
                      value={String(visual.heatDays)}
                      onChange={(v) => setVisual({ heatDays: Number(v) as MapVisual['heatDays'] })}
                      options={[
                        { value: '1', label: 'сутки' },
                        { value: '7', label: '7 дней' },
                        { value: '30', label: '30 дней' },
                      ]}
                    />
                  )}
                </Field>
              )}
              <Field label="Огни на дугах" className="wm-wide">
                {() => (
                  <Segmented
                    label="Огни на дугах"
                    value={visual.tracer || 'comet'}
                    onChange={(v) => setVisual({ tracer: v as MapVisual['tracer'] })}
                    options={TRACERS.map((t) => ({ value: t.value, label: t.label }))}
                  />
                )}
              </Field>
              <Field label="Скорость вращения">
                {() => (
                  <Segmented
                    label="Скорость вращения"
                    value={String(visual.spinSpeed)}
                    onChange={(v) => setVisual({ spinSpeed: Number(v) as MapVisual['spinSpeed'] })}
                    options={[
                      { value: '1', label: 'медленно' },
                      { value: '2', label: 'обычно' },
                      { value: '3', label: 'быстро' },
                    ]}
                  />
                )}
              </Field>
              <Field label="Яркость эффектов">
                {() => (
                  <Segmented
                    label="Яркость эффектов"
                    value={String(visual.glow)}
                    onChange={(v) => setVisual({ glow: Number(v) })}
                    options={[
                      { value: '60', label: 'тише' },
                      { value: '100', label: 'обычно' },
                      { value: '140', label: 'ярче' },
                    ]}
                  />
                )}
              </Field>
              <Field label="Вспышек одновременно">
                {() => (
                  <Segmented
                    label="Вспышек одновременно"
                    value={String(visual.maxBursts)}
                    onChange={(v) => setVisual({ maxBursts: Number(v) })}
                    options={[
                      { value: '10', label: '10' },
                      { value: '40', label: '40' },
                      { value: '80', label: '80' },
                    ]}
                  />
                )}
              </Field>
            </div>
          </div>
        </section>
      )}

      <div className="wm-legend" role="group" aria-label="Слои карты">
        {MAP_KINDS.map((k) => (
          <button key={k.kind} type="button" className="wm-layer" aria-pressed={!hidden.has(k.kind)} onClick={() => toggle(k.kind)}>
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

      {data.error && <Notice tone="error">{data.error.message}</Notice>}
      {d?.geo === 'off' && (
        <Notice tone="warn">
          Адреса ставит на карту база DB-IP, а она выключена. Включите «Сведения об IP» в <Link to="/settings">настройках</Link> — без неё видны
          только алерты, для которых CrowdSec сам знает место.
        </Notice>
      )}
      {d?.geo === 'country' && (
        <Notice>
          Сейчас точки стоят в центрах стран. Чтобы видеть города, включите города в «Сведениях об IP» в <Link to="/settings">настройках</Link>.
        </Notice>
      )}
      {unplacedNodes.length > 0 && d?.geo !== 'off' && (
        <Notice tone="warn">
          Не удалось поставить на карту: {unplacedNodes.map((n) => n.name).join(', ')}. Нода видна панели с частного адреса, а публичного на её
          интерфейсах агент не нашёл — дуги к ней не рисуются.
        </Notice>
      )}

      <div className="wm-layout">
        <section className="panel wm-stage">
          <WorldMap
            nodes={nodes}
            points={points}
            events={events}
            fresh={fresh}
            mode={mode}
            liveFor={d?.recentFor || 900}
            fade={live > 0}
            heat={heat.data?.heat || EMPTY_HEAT}
            visual={visual}
            iss={issOrbit.data}
            focus={focus}
            mark={mark}
            selected={selected}
            onSelect={setSelected}
            renderTip={tip}
          />
        </section>
        <aside className="panel wm-side">
          {selected ? (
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
              total={Math.max(
                events.length,
                MAP_KINDS.filter((k) => !hidden.has(k.kind)).reduce(
                  (a, k) => a + (d?.recentKinds?.[k.kind] ?? 0) - (trickled.pending[k.kind] || 0),
                  0,
                ),
              )}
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
            <h2>Откуда</h2>
            <span className="small muted">
              {count(sorted.length, ['место', 'места', 'мест'])}
              {d.unplaced > 0 ? ` · ${count(d.unplaced, ['адрес', 'адреса', 'адресов'])} без места на карте` : ''}
              {live ? ` · за ${live} мин` : ''}
            </span>
          </div>
          {top.length === 0 ? (
            <div className="panel-body small muted">
              {live ? `За последние ${live} мин активных источников нет.` : 'За этот период на карте ничего нет.'} Данные приходят от агентов: алерты
              и баны CrowdSec, попадания по блок-листам nftables и подключения из логов Xray.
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
                  setSelected({ type: 'point', point: p })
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
                        {!p.exact && p.place && <span className="muted"> · центр страны</span>}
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
          <Pager page={pageNo} size={FROM_PAGE} total={sorted.length} onPage={setFromPage} />
        </section>
      )}
    </div>
  )
}

/** A feed row that, when new, opens its slot, fades in from just above and flashes once. */
function FeedRow({ enter, children }: { enter: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(!enter)
  const [flash, setFlash] = useState(enter)
  useEffect(() => {
    if (open) return
    // Two frames: the closed slot is painted before it opens.
    let b = 0
    const a = requestAnimationFrame(() => {
      b = requestAnimationFrame(() => setOpen(true))
    })
    return () => {
      cancelAnimationFrame(a)
      cancelAnimationFrame(b)
    }
  }, [open])
  useEffect(() => {
    if (!flash) return
    const t = window.setTimeout(() => setFlash(false), 1500)
    return () => window.clearTimeout(t)
  }, [flash])
  return (
    <div className="wm-feed-row" data-state={open ? 'open' : 'closed'} data-new={flash || undefined}>
      <div className="wm-feed-clip">{children}</div>
    </div>
  )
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
          {events.map((e) => {
            const k = eventKey(e)
            return (
              <FeedRow key={k} enter={fresh.has(k)}>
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
              </FeedRow>
            )
          })}
        </div>
      )}
    </>
  )
}

function SelectedCard({
  item,
  points,
  nodeName,
  ownerInfo,
  heatDays,
  onClose,
  onNode,
}: {
  item: MapItem
  points: MapPoint[]
  nodeName: (id: string) => string
  ownerInfo: Parameters<typeof OwnerLine>[0]['info']
  heatDays: string
  onClose: () => void
  onNode: (id: string) => void
}) {
  const close = <Button variant="ghost" size="sm" iconOnly icon={<IconX size={16} />} onClick={onClose} aria-label="Закрыть" />
  if (item.type === 'heat') {
    const h = item.cell
    return (
      <div className="wm-card">
        <div className="wm-card-head">
          <span className="wm-tip-kind">
            <i className="wm-swatch wm-swatch-heat" aria-hidden /> Тепловая карта · {heatDays}
          </span>
          {close}
        </div>
        <h2>{h.place || 'место неизвестно'}</h2>
        <p className="small muted">Место приблизительное: по базе адресов{h.exact ? '' : ', город неизвестен — центр страны'}.</p>
        <dl className="wm-facts">
          <div>
            <dt>Адресов</dt>
            <dd>{fmtNum(h.ips)}</dd>
          </div>
          <div>
            <dt>Событий</dt>
            <dd>{fmtNum(h.events)}</dd>
          </div>
          <div>
            <dt>Нод</dt>
            <dd>{fmtNum(h.nodes)}</dd>
          </div>
          {MAP_KINDS.filter((k) => h.kinds[k.kind]).map((k) => (
            <div key={k.kind}>
              <dt>
                <Swatch kind={k.kind} /> {k.label}
              </dt>
              <dd>{fmtNum(h.kinds[k.kind] || 0)}</dd>
            </div>
          ))}
        </dl>
        <div className="wm-top">
          <span className="small muted">Главный адрес</span>
          <span className="mono">{h.top}</span>
          <OwnerLine info={ownerInfo} />
        </div>
        <Link to={`/infra/security?q=${encodeURIComponent(h.top)}`} className="small">
          Алерты и баны этого адреса →
        </Link>
      </div>
    )
  }
  if (item.type === 'iss') {
    return (
      <div className="wm-card">
        <div className="wm-card-head">
          <h2>МКС</h2>
          {close}
        </div>
        <p className="small muted">
          {`Международная космическая станция. Высота ${Math.round(item.iss.alt)} км, скорость около 27 600 км/ч, виток за 93 минуты. Положение считается по элементам орбиты с CelesTrak.`}
        </p>
      </div>
    )
  }
  if (item.type === 'node') {
    const n: MapNode = item.node
    const mine = points.flatMap((p) =>
      pointNodes(p)
        .filter((x) => x.name === n.id)
        .map((x) => ({ kind: p.kind, n: x.count })),
    )
    return (
      <div className="wm-card">
        <div className="wm-card-head">
          <h2>{n.name}</h2>
          <Button variant="ghost" size="sm" iconOnly icon={<IconX size={16} />} onClick={onClose} aria-label="Закрыть" />
        </div>
        <p className="small muted">
          {n.place || 'место неизвестно'} · {n.online ? 'на связи' : 'нет связи'}
        </p>
        <dl className="wm-facts">
          {MAP_KINDS.map((k) => {
            const sum = mine.filter((p) => p.kind === k.kind).reduce((a, p) => a + p.n, 0)
            return (
              <div key={k.kind}>
                <dt>
                  <Swatch kind={k.kind} /> {k.label}
                </dt>
                <dd>{fmtNum(sum)}</dd>
              </div>
            )
          })}
        </dl>
        <div className="row-flex small">
          <Link to={`/infra/nodes/${n.id}`}>Страница ноды</Link>
          <button type="button" className="link-btn" onClick={() => onNode(n.id)}>
            Только эта нода
          </button>
        </div>
      </div>
    )
  }
  const p = item.point
  const link =
    p.kind === 'crowdsec' || p.kind === 'guard'
      ? `/infra/security?q=${encodeURIComponent(p.top)}`
      : p.kind === 'list'
        ? `/infra/security?tab=lists${p.labels?.[0] ? `&list=${p.labels[0].name}` : ''}`
        : `/infra/xray?kind=ip&q=${encodeURIComponent(p.top)}`
  return (
    <div className="wm-card">
      <div className="wm-card-head">
        <span className="wm-tip-kind">
          <Swatch kind={p.kind} /> {kindLabel(p.kind)}
        </span>
        <Button variant="ghost" size="sm" iconOnly icon={<IconX size={16} />} onClick={onClose} aria-label="Закрыть" />
      </div>
      <h2>{p.place || 'место неизвестно'}</h2>
      {!p.exact && p.place && <p className="small muted">Точка стоит в центре страны: город по адресу неизвестен.</p>}
      <dl className="wm-facts">
        <div>
          <dt>{p.kind === 'client' ? 'Подключений' : p.kind === 'list' ? 'Попаданий' : 'Атак'}</dt>
          <dd>{fmtNum(p.n)}</dd>
        </div>
        <div>
          <dt>Адресов</dt>
          <dd>{fmtNum(p.ips)}</dd>
        </div>
        {p.kind === 'client' && (
          <div>
            <dt>Клиентов</dt>
            <dd>{fmtNum(p.users || 0)}</dd>
          </div>
        )}
        {pointNodes(p).map((x, i) => (
          <div key={x.name}>
            <dt>{i === 0 ? (pointNodes(p).length > 1 ? 'Ноды' : 'Нода') : ''}</dt>
            <dd>
              {nodeName(x.name)}
              {pointNodes(p).length > 1 && <span className="muted"> · {fmtNum(x.count)}</span>}
            </dd>
          </div>
        ))}
        <div>
          <dt>Последнее</dt>
          <dd>{relTime(p.last)}</dd>
        </div>
      </dl>
      <div className="wm-top">
        <span className="small muted">Главный адрес</span>
        <span className="mono">{p.top}</span>
        <OwnerLine info={ownerInfo} />
      </div>
      {p.labels && p.labels.length > 0 && p.kind !== 'client' && (
        <div className="wm-labels">
          {p.labels.map((l) => (
            <span key={l.name} className="sec-tag">
              {labelText(p.kind, l.name)} · {l.count}
            </span>
          ))}
        </div>
      )}
      <Link to={link} className="small">
        {p.kind === 'crowdsec' || p.kind === 'guard'
          ? 'Алерты и баны этого адреса'
          : p.kind === 'list'
            ? 'Попадания по этому списку'
            : 'Этот адрес в логах Xray'}{' '}
        →
      </Link>
    </div>
  )
}
