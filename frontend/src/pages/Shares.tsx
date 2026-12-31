import { useRef } from 'react'
import { api } from '../lib/api'
import { nameOf, nodeList } from '../lib/attention'
import { count, fmtBytes, plural } from '../lib/format'
import { useKept } from '../lib/hooks'
import { shared } from '../lib/live'
import { PRESETS, type Preset, overText, stretch } from '../lib/period'
import { listName } from '../lib/security'
import type { FleetNode, NodeList } from '../lib/types'
import { Segmented } from '../ui/core'
import { Donut, DonutAhead } from '../ui/donut'
import { askFleet } from './FleetCharts'

interface Count {
  name: string
  count: number
}
interface Split {
  clients: Count[]
  lists: Count[]
  /** How long the panel remembers these two. */
  keepDays: number
}
type View = Split & { range: Preset; servers: Record<string, FleetNode>; nodes: NodeList }

const ask = (range: Preset) =>
  shared(async (): Promise<View> => {
    const [split, fleet] = await Promise.all([api.get<Split>(`shares?range=${range}`), askFleet(stretch(range)), nodeList.reload()])
    const nodes = nodeList.get()
    if (!nodes) throw new Error('Список нод не загрузился')
    return { ...split, range, servers: fleet.nodes, nodes }
  }, 300_000)
const stores: Record<Preset, ReturnType<typeof ask>> = { hour: ask('hour'), day: ask('day'), week: ask('week'), month: ask('month') }
const DAYS: Record<Preset, number> = { hour: 0, day: 1, week: 7, month: 30 }

/** How a period splits: clients and traffic by servers, addresses by block lists. */
export function Shares() {
  const [range, setRange] = useKept<Preset>('shares.range', ['hour', 'day', 'week', 'month'], 'day')
  const { data, error } = stores[range].use()
  // Another period: the former one stays until the figures are here.
  const last = useRef(data)
  if (data) last.current = data
  const view = data || last.current
  // A card that was here stays, empty or not: the others keep their places.
  const seen = useRef(new Set<string>())
  if (!view && error) return null
  const title = overText(range)
  // Only the names are needed: what was asked for with the figures will do.
  const cards = view ? cardsOf(view, nodeList.get() || view.nodes, seen.current) : undefined
  return (
    <section>
      <div className="shares-head">
        <h2 className="news-title">{title[0].toUpperCase() + title.slice(1)}</h2>
        <Segmented label="Период диаграмм" value={range} onChange={setRange} options={PRESETS} />
      </div>
      {cards && !cards.length ? (
        <p className="small muted">За это время данных нет.</p>
      ) : (
        <div className={data || !view ? 'donuts' : 'donuts is-waiting'}>{cards || [1, 2, 3].map((i) => <DonutAhead key={i} />)}</div>
      )}
    </section>
  )
}

function cardsOf(view: View, nodes: NodeList, seen: Set<string>) {
  const { range } = view
  // The pages behind the cards know no more than a week.
  const near = range === 'month' ? 'week' : range
  const known = nodes.nodes.filter((n) => view.servers[n.id])
  const note = (usual: string) => (DAYS[range] > view.keepDays ? `только за ${count(view.keepDays, ['день', 'дня', 'дней'])}, дольше не хранится` : usual)
  const node = (id: string) => ({ id, name: nameOf(nodes, id), to: nodes.nodes.some((n) => n.id === id) ? `/infra/nodes/${id}` : undefined })
  const rings = [
    {
      title: 'Клиенты',
      sub: note('по основной ноде клиента'),
      to: `/infra/xray?tab=users&range=${near}`,
      unit: (n: number) => plural(n, ['клиент', 'клиента', 'клиентов']),
      slices: view.clients.map((x) => ({ ...node(x.name), value: x.count })),
    },
    {
      title: 'Трафик',
      sub: 'по нодам, в обе стороны',
      to: '/infra/nodes',
      unit: () => 'всего',
      format: fmtBytes,
      slices: known.map((n) => ({ ...node(n.id), value: view.servers[n.id].rx + view.servers[n.id].tx })),
    },
    {
      title: 'Блок-листы',
      sub: note('адреса по спискам'),
      to: `/infra/security?tab=lists&range=${near}`,
      unit: (n: number) => plural(n, ['адрес', 'адреса', 'адресов']),
      slices: view.lists.map((x) => ({ id: x.name, name: listName(x.name), value: x.count, to: `/infra/security?tab=lists&range=${near}&list=${x.name}` })),
    },
  ]
  for (const c of rings) if (c.slices.some((s) => s.value > 0)) seen.add(c.title)
  return rings.filter((c) => seen.has(c.title)).map((c) => <Donut key={c.title} {...c} />)
}
