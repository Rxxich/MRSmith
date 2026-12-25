import { createContext, useContext, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { IconX } from '@tabler/icons-react'
import { fmtNum, relTime } from '../lib/format'
import { COLOR_PRESETS, MAP_KINDS, listName, scenarioText } from '../lib/security'
import type { Count, MapEvent, MapKind, MapNode, MapPoint } from '../lib/types'
import { Button } from '../ui/core'
import { Counter } from '../ui/counter'
import { OwnerLine } from '../ui/ipinfo'
import type { MapItem } from '../ui/worldmap'

export function stored<T extends string>(key: string, fallback: T): T {
  try {
    return (window.localStorage.getItem(key) as T) || fallback
  } catch {
    return fallback
  }
}

export function store(key: string, v: string) {
  try {
    window.localStorage.setItem(key, v)
  } catch {
    // private mode: the choice lasts for this visit only
  }
}

export const LayerColors = createContext<Record<MapKind, string>>(COLOR_PRESETS[0].colors)
export const kindLabel = (k: MapKind) => MAP_KINDS.find((m) => m.kind === k)!.label

const PORT_NAME: Record<string, string> = { '443': 'HTTPS', '80': 'HTTP', '53': 'DNS', '853': 'DNS через TLS', '22': 'SSH' }

/** What a label of a point says: a scenario, a block list or a port. */
export function labelText(kind: MapKind, name: string) {
  if (kind === 'out') return PORT_NAME[name] || `порт ${name}`
  return kind === 'list' ? listName(name) : scenarioText(name)
}

/** The nodes a point hit, busiest first. */
export const pointNodes = (p: MapPoint): Count[] => (p.nodes?.length ? p.nodes : [{ name: p.node, count: p.n }])

export const eventKey = (e: MapEvent) => `${e.kind}|${e.node}|${e.ip}|${e.at}`

export const placeKey = (kind: string, lat: number, lon: number) => `${kind}|${lat}|${lon}`

export function Swatch({ kind }: { kind: MapKind }) {
  const color = useContext(LayerColors)[kind]
  return <i className={`wm-swatch wm-swatch-${kind}`} style={kind === 'client' ? { borderColor: color } : { background: color }} aria-hidden />
}

/** A place as its events tell it, for one the server did not list. */
export function eventsPoint(e: MapEvent, events: MapEvent[]): MapPoint {
  const key = placeKey(e.kind, e.lat, e.lon)
  const all = events.filter((x) => placeKey(x.kind, x.lat, x.lon) === key)
  if (!all.length) all.push(e)
  const by = (of: (x: MapEvent) => string) => {
    const n = new Map<string, number>()
    for (const x of all) n.set(of(x), (n.get(of(x)) || 0) + 1)
    return [...n].map(([name, count]) => ({ name, count })).sort((a, b) => b.count - a.count)
  }
  const nodes = by((x) => x.node)
  const addrs = by((x) => x.ip)
  return {
    kind: e.kind,
    node: nodes[0].name,
    nodes,
    lat: e.lat,
    lon: e.lon,
    place: e.place,
    exact: e.place.includes(', '),
    n: all.length,
    ips: addrs.length,
    top: addrs[0].name,
    labels: by((x) => x.label).filter((x) => x.name),
    last: all[0].at,
  }
}

export function SelectedCard({
  item,
  points,
  nodeName,
  ownerInfo,
  heatDays,
  onClose,
  onNode,
  sign: Sign = Swatch,
}: {
  item: MapItem
  points: MapPoint[]
  nodeName: (id: string) => string
  ownerInfo: Parameters<typeof OwnerLine>[0]['info']
  heatDays: string
  onClose: () => void
  onNode: (id: string) => void
  /** How a layer is marked: by a coloured shape, unless the page has signs of its own. */
  sign?: (p: { kind: MapKind }) => ReactNode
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
            <dd>
              <Counter value={h.ips} />
            </dd>
          </div>
          <div>
            <dt>Событий</dt>
            <dd>
              <Counter value={h.events} />
            </dd>
          </div>
          <div>
            <dt>Нод</dt>
            <dd>
              <Counter value={h.nodes} />
            </dd>
          </div>
          {MAP_KINDS.filter((k) => h.kinds[k.kind]).map((k) => (
            <div key={k.kind}>
              <dt>
                <Sign kind={k.kind} /> {k.label}
              </dt>
              <dd>
                <Counter value={h.kinds[k.kind] || 0} />
              </dd>
            </div>
          ))}
        </dl>
        <div className="wm-top">
          <span className="small muted">Главный адрес</span>
          <span className="mono">{h.top}</span>
          <OwnerLine info={ownerInfo} />
        </div>
        <Link to={`/infra/security?q=${encodeURIComponent(h.top)}`} className="small">
          Алерты и баны этого адреса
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
                  <Sign kind={k.kind} /> {k.label}
                </dt>
                <dd>
                  <Counter value={sum} />
                </dd>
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
        : p.kind === 'out'
          ? `/infra/xray?list=ip&q=${encodeURIComponent(p.top)}`
          : `/infra/xray?kind=ip&q=${encodeURIComponent(p.top)}`
  return (
    <div className="wm-card">
      <div className="wm-card-head">
        <span className="wm-tip-kind">
          <Sign kind={p.kind} /> {kindLabel(p.kind)}
        </span>
        <Button variant="ghost" size="sm" iconOnly icon={<IconX size={16} />} onClick={onClose} aria-label="Закрыть" />
      </div>
      <h2>{p.place || 'место неизвестно'}</h2>
      {!p.exact && p.place && <p className="small muted">Точка стоит в центре страны: город по адресу неизвестен.</p>}
      <dl className="wm-facts">
        <div>
          <dt>{p.kind === 'client' ? 'Подключений' : p.kind === 'out' ? 'Соединений' : p.kind === 'list' ? 'Попаданий' : 'Атак'}</dt>
          <dd>
            <Counter value={p.n} />
          </dd>
        </div>
        <div>
          <dt>Адресов</dt>
          <dd>
            <Counter value={p.ips} />
          </dd>
        </div>
        {p.kind === 'client' && (
          <div>
            <dt>Клиентов</dt>
            <dd>
              <Counter value={p.users || 0} />
            </dd>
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
              {labelText(p.kind, l.name)} <b>{l.count}</b>
            </span>
          ))}
        </div>
      )}
      <Link to={link} className="small">
        {p.kind === 'crowdsec' || p.kind === 'guard'
          ? 'Алерты и баны этого адреса'
          : p.kind === 'list'
            ? 'Попадания по этому списку'
            : 'Этот адрес в логах Xray'}
      </Link>
    </div>
  )
}
