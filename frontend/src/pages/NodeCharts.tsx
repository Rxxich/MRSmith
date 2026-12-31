import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { IconChevronLeft, IconChevronRight, IconX, IconZoomOut } from '@tabler/icons-react'
import { api } from '../lib/api'
import { count, fixed, fmtBits, fmtBytes, fmtCompact, fmtPercent, fmtShare as pct, fmtSince } from '../lib/format'
import type { NodeAttack, NodeLive, NodeMetrics, NodeView } from '../lib/types'
import { Button, Notice, Segmented } from '../ui/core'
import { Modal } from '../ui/overlay'
import type { Part } from '../lib/period'
import { ChartGroup, LineChart, LiveClock, SpentChart, type Series, fmtSpan, fmtStretch } from '../ui/chart'
import { PROC_NAME } from './NodeSystem'

export type Range = 'minute' | 'hour' | 'day' | 'week' | 'month'
/** A stretch picked on a chart, ms. */
export interface Zoom {
  from: number
  to: number
  /** Days of the calendar, not a part of the period. */
  days?: boolean
}

export const RANGE_SPAN: Record<Range, number> = { minute: 60e3, hour: 3600e3, day: 86400e3, week: 7 * 86400e3, month: 30 * 86400e3 }
export const RANGE_OPTIONS: { value: Range; label: string }[] = [
  { value: 'minute', label: '1 мин' },
  { value: 'hour', label: 'Час' },
  { value: 'day', label: '24 часа' },
  { value: 'week', label: '7 дней' },
  { value: 'month', label: '30 дней' },
]
type Sheet = 'cpu' | 'mem' | 'disk' | 'net' | 'conn'

export const bitsAxis = (v: number) => fmtBits(v).replace(/ ?(бит|Кбит|Мбит|Гбит)\/с/, (_, u: string) => ({ бит: '', Кбит: 'K', Мбит: 'M', Гбит: 'G' })[u] ?? '')
const byteRate = (v: number) => `${fmtBytes(Math.round(v))}/с`
const byteAxis = (v: number) => fmtBytes(Math.round(v)).replace(/ (Б|КБ|МБ|ГБ|ТБ)$/, (_, u: string) => ({ Б: '', КБ: 'K', МБ: 'M', ГБ: 'G', ТБ: 'T' })[u] ?? '')
const perSec = (v: number) => `${fmtCompact(v)}/с`

/** What every chart of one period shares. */
interface Figures {
  samples: NodeMetrics[]
  times: number[]
  cur?: NodeMetrics
  common: { times: number[]; from: number; to: number; step: number }
  pick: (f: Figure) => (number | null)[]
  /** Averages with the highest samples behind them. */
  both: (f: Figure, top: Top) => Omit<Series, 'name'>
}
type Figure = (s: NodeMetrics) => number | null | undefined
type Top = (p: NonNullable<NodeMetrics['peak']>, s: NodeMetrics) => number | undefined
type Ctx = Figures & { node: NodeView }

/** The right edge moves on with every answer; the charts stay as drawn until then. */
function useFigures(samples: NodeMetrics[], step: number, range: Range, zoom: Zoom | null, clock?: LiveClock): Figures {
  return useMemo(() => {
    const times = samples.map((s) => new Date(s.at).getTime())
    const to = zoom ? zoom.to : clock ? clock.right() : Date.now()
    return {
      samples,
      times,
      cur: samples.length ? samples[samples.length - 1] : undefined,
      common: { times, from: zoom ? zoom.from : to - RANGE_SPAN[range], to, step },
      pick: (f: Figure) => samples.map((s) => f(s) ?? null),
      both: (f: Figure, top: Top) => ({
        values: samples.map((s) => f(s) ?? null),
        peaks: samples.map((s) => (s.peak && top(s.peak, s)) || (f(s) ?? null)),
      }),
    }
  }, [samples, step, range, zoom, clock])
}

const memory = (both: Figures['both']) =>
  both(
    (s) => (s.memTotal ? (s.memUsed / s.memTotal) * 100 : null),
    (p, s) => (s.memTotal && p.memUsed ? (p.memUsed / s.memTotal) * 100 : undefined),
  )

const LIVE_KEEP = 80e3
const timeOf = (s: NodeMetrics) => new Date(s.at).getTime()

/**
 * Samples of every second, with the ordinary ones, taken every ten, where there
 * are none. No two of them may be 12.5 s apart: the chart shows a hole then.
 */
function fillIn(live: NodeMetrics[], usual: NodeMetrics[]) {
  const at = live.map(timeOf)
  let i = 0
  const alone = usual.filter((s) => {
    const t = timeOf(s)
    while (i < at.length && at[i] < t - 2400) i++
    return i === at.length || at[i] > t + 1500
  })
  return [...live, ...alone].sort((a, b) => timeOf(a) - timeOf(b))
}

/** Until the tab is in sight again. */
const inSight = () => new Promise<void>((r) => document.addEventListener('visibilitychange', () => r(), { once: true }))

/**
 * Samples of every second while the page looks at them: each request waits
 * at the panel for the next one. A hidden tab asks for nothing, and the
 * agent goes back to its usual pace in a few seconds.
 */
export function useLive(id: string, active: boolean) {
  const [samples, setSamples] = useState<NodeMetrics[]>([])
  const [state, setState] = useState<'wait' | 'on' | 'old' | 'lost'>('wait')
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const clock = useMemo(() => (active ? new LiveClock() : undefined), [id, active])
  useEffect(() => {
    if (!active || !clock) return
    let stop = false
    let live: NodeMetrics[] = []
    let usual: NodeMetrics[] = []
    let asked = ''
    let [after, had] = [0, 0].map((t) => new Date(t).toISOString())
    const pause = (ms: number) => new Promise((r) => window.setTimeout(r, ms))
    setSamples([])
    setState('wait')
    void (async () => {
      while (!stop) {
        if (document.hidden) {
          await inSight()
          continue
        }
        try {
          const r = await api.get<NodeLive>(`nodes/${id}/live${asked}`)
          if (stop) return
          setState(r.ready ? 'on' : r.old ? 'old' : 'wait')
          const more = r.usual || []
          if (r.samples.length) {
            after = r.samples[r.samples.length - 1].at
            clock.sample(new Date(after).getTime())
          }
          if (more.length) had = more[more.length - 1].at
          asked = `?after=${encodeURIComponent(after)}&usual=${encodeURIComponent(had)}`
          if (r.samples.length || more.length) {
            const old = Math.max(new Date(after).getTime(), new Date(had).getTime()) - LIVE_KEEP
            live = [...live, ...r.samples].filter((s) => timeOf(s) > old)
            usual = [...usual, ...more].filter((s) => timeOf(s) > old)
            setSamples(fillIn(live, usual))
          }
        } catch {
          if (stop) return
          setState('lost')
          await pause(3000)
        }
      }
    })()
    return () => {
      stop = true
    }
  }, [id, active, clock])
  return { samples, state, clock }
}

/** The picked stretch: earlier, later, wider, back to the whole period. */
export function ZoomBar({ zoom, step, onZoom }: { zoom: Zoom; step: number; onZoom: (z: Zoom | null) => void }) {
  const span = zoom.to - zoom.from
  const move = (by: number) => {
    const to = Math.min(Date.now(), zoom.to + by)
    onZoom({ from: to - span, to })
  }
  return (
    <div className="zoombar">
      <Button size="sm" variant="ghost" iconOnly icon={<IconChevronLeft size={16} />} title="Раньше" aria-label="Раньше" onClick={() => move(-span / 2)} />
      <span className="zoombar-text">
        <b>{fmtStretch(zoom.from, zoom.to)}</b>
        <small>
          {fmtSpan(span)}
          {step >= 60 && `, точка — ${fmtSpan(step * 1000)}`}
        </small>
      </span>
      <Button
        size="sm"
        variant="ghost"
        iconOnly
        icon={<IconChevronRight size={16} />}
        title="Позже"
        aria-label="Позже"
        disabled={zoom.to > Date.now() - 5000}
        onClick={() => move(span / 2)}
      />
      <Button
        size="sm"
        variant="ghost"
        iconOnly
        icon={<IconZoomOut size={16} />}
        title="Отдалить вдвое"
        aria-label="Отдалить вдвое"
        onClick={() => {
          const to = Math.min(Date.now(), zoom.to + span / 2)
          onZoom({ from: to - span * 2, to })
        }}
      />
      <Button size="sm" icon={<IconX size={15} />} onClick={() => onZoom(null)}>
        Весь период
      </Button>
    </div>
  )
}

/** "AMD EPYC 7543 · 2 ядра, 4 потока" from what the agent knows. */
export function cpuLine(n: NodeView): string {
  const i = n.info
  const threads = i.cpus ? count(i.cpus, ['поток', 'потока', 'потоков']) : ''
  const cores = i.cpuCores || i.cpus ? count(i.cpuCores || i.cpus || 0, ['ядро', 'ядра', 'ядер']) : ''
  return [i.cpuModel, i.cpuCores && threads && i.cpuCores !== i.cpus ? `${cores}, ${threads}` : cores].filter(Boolean).join(' · ')
}

/** What went through a node: bytes in all and by hours or days. */
export interface Spent {
  rx: number
  tx: number
  parts: Part[]
}

const WAVES = [
  'M0 62 C12 50 18 44 28 52 S46 74 58 60 S78 30 100 42',
  'M0 48 C14 54 22 66 34 58 S54 34 66 44 S86 60 100 50',
  'M0 70 C10 66 20 40 32 46 S50 66 64 52 S84 40 100 30',
]

/** The place of the charts until they are here: the same grid and the look of charts, so nothing jumps when they come. */
export function ChartsAhead() {
  return (
    <div className="chart-grid-2" role="status" aria-label="Загрузка…">
      {['CPU', 'Память', 'Трафик', 'Потрачено трафика', 'Диск', 'Соединения TCP', 'Нагрузка'].map((t, i) => (
        <div key={t} className="chart chart-ahead" aria-hidden>
          <div className="chart-head">
            <h3>{t}</h3>
            <b className="chart-value">
              <i className="ahead-bar" />
            </b>
          </div>
          <div className="ahead-plot">
            {[0, 1, 2, 3, 4].map((k) => (
              <i key={k} />
            ))}
            <svg viewBox="0 0 100 100" preserveAspectRatio="none">
              <path d={`${WAVES[i % 3]} V100 H0 Z`} className="ahead-area" />
              <path d={WAVES[i % 3]} className="ahead-line" vectorEffect="non-scaling-stroke" />
            </svg>
          </div>
        </div>
      ))}
    </div>
  )
}

/** The charts of a node: a grid where each chart opens its details. */
export function NodeCharts({
  node,
  samples,
  step,
  range,
  onRange,
  zoom,
  onZoom,
  clock,
  live,
  attacks,
  spent,
}: {
  node: NodeView
  samples: NodeMetrics[]
  step: number
  range: Range
  onRange: (r: Range) => void
  zoom: Zoom | null
  onZoom: (z: Zoom | null) => void
  clock?: LiveClock
  /** How the samples of every second are doing (range "minute"). */
  live?: 'wait' | 'on' | 'old' | 'lost'
  attacks?: NodeAttack[]
  /** Traffic by hours and days over the same time. */
  spent?: Spent
}) {
  const data = useFigures(samples, step, range, zoom, clock)
  const c: Ctx = { ...data, node }
  const pickStretch = useMemo(() => (from: number, to: number) => onZoom({ from, to }), [onZoom])
  const marks = useMemo(
    () => attacks?.map((a) => ({ from: new Date(a.start).getTime(), to: a.end ? new Date(a.end).getTime() : Date.now() + 60e3 })),
    [attacks],
  )
  const [open, setOpen] = useState<Sheet | null>(null)

  // Said in place of the charts, and in the window too: it stays open while the next period loads.
  const note =
    clock && live === 'old' ? (
      <Notice tone="warn">Посекундный режим умеет агент версии 1.1.1 и новее. Обновите агента — кнопка вверху страницы.</Notice>
    ) : samples.length > 0 ? null : clock ? (
      <p className="muted">{live === 'lost' ? 'Нет связи с панелью, пробую снова…' : 'Жду первые данные от агента…'}</p>
    ) : (
      <p className="muted">{zoom ? 'За этот отрезок данных нет.' : 'Данных за этот период пока нет: они появятся через полминуты после подключения агента.'}</p>
    )
  // Drawn again when the figures change, not when a window opens over them.
  const cpu = cpuLine(node)
  const addrs = node.info.addrs?.join(', ')
  const grid = useMemo(() => {
    const { samples, cur, pick, both, common } = data
    if (samples.length === 0) return null
    const hasIO = samples.some((s) => s.diskRead !== undefined || s.diskWrite !== undefined || !!s.cpuParts)
    // An HTTP flood on kept-alive connections shows only here: nftables sees few new connections.
    const hasHTTP = samples.some((s) => s.http)
    // What the nftables guard dropped: block lists apart from the rest.
    const hasGuard = samples.some((s) => s.guard)
    const guardSum = (s: NodeMetrics, lists: boolean) => {
      if (!s.guard) return null
      let v = 0
      for (const [k, r] of Object.entries(s.guard)) if (k.startsWith('c_bl_') === lists) v += r
      return v
    }
    const memSub = cur ? `${fmtBytes(cur.memUsed)} из ${fmtBytes(cur.memTotal)}` : undefined

    return (
      <div className="chart-grid-2">
        <LineChart
          title="CPU"
          sub={cpu || undefined}
          value={cur ? pct(cur.cpu) : undefined}
          series={[{ name: 'CPU', ...both((s) => s.cpu, (p) => p.cpu) }]}
          format={pct}
          max={100}
          onOpen={() => setOpen('cpu')}
          {...common}
        />
        <LineChart
          title="Память"
          sub={memSub}
          value={cur ? fmtPercent(cur.memUsed, cur.memTotal) : undefined}
          series={[{ name: 'Память', ...memory(both) }]}
          format={pct}
          max={100}
          onOpen={() => setOpen('mem')}
          {...common}
        />
        <LineChart
          title="Трафик"
          sub={addrs || undefined}
          value={cur ? `↓ ${fmtBits(cur.rxBps)}  ↑ ${fmtBits(cur.txBps)}` : undefined}
          series={[
            { name: 'Входящий', ...both((s) => s.rxBps, (p) => p.rxBps) },
            { name: 'Исходящий', ...both((s) => s.txBps, (p) => p.txBps) },
          ]}
          format={fmtBits}
          axisFormat={bitsAxis}
          onOpen={() => setOpen('net')}
          {...common}
        />
        {spent && (
          <SpentChart
            title="Потрачено трафика"
            value={fmtBytes(spent.rx + spent.tx)}
            sub={`входящий ${fmtBytes(spent.rx)}, исходящий ${fmtBytes(spent.tx)}`}
            names={['Входящий', 'Исходящий']}
            parts={spent.parts}
            onPick={(p) => onZoom({ from: p.from, to: p.to })}
          />
        )}
        {hasIO ? (
          <LineChart
            title="Диск"
            sub={cur ? `занято ${fmtBytes(cur.diskUsed)} из ${fmtBytes(cur.diskTotal)} (${fmtPercent(cur.diskUsed, cur.diskTotal)})` : undefined}
            value={cur ? `R ${byteRate(cur.diskRead || 0)}  W ${byteRate(cur.diskWrite || 0)}` : undefined}
            series={[
              { name: 'Чтение', ...both((s) => (s.cpuParts ? s.diskRead || 0 : s.diskRead), (p) => p.diskRead) },
              { name: 'Запись', ...both((s) => (s.cpuParts ? s.diskWrite || 0 : s.diskWrite), (p) => p.diskWrite) },
            ]}
            format={byteRate}
            axisFormat={byteAxis}
            bytes
            onOpen={() => setOpen('disk')}
            {...common}
          />
        ) : (
          <LineChart
            title="Диск"
            sub={cur ? `занято ${fmtBytes(cur.diskUsed)} из ${fmtBytes(cur.diskTotal)}` : undefined}
            value={cur ? fmtPercent(cur.diskUsed, cur.diskTotal) : undefined}
            series={[{ name: 'Диск', values: pick((s) => (s.diskTotal ? (s.diskUsed / s.diskTotal) * 100 : null)) }]}
            format={pct}
            max={100}
            onOpen={() => setOpen('disk')}
            {...common}
          />
        )}
        <LineChart
          title="Соединения TCP"
          sub={cur?.conntrackMax ? `conntrack ${fmtCompact(cur.conntrack)} из ${fmtCompact(cur.conntrackMax)}` : undefined}
          value={cur ? fmtCompact(cur.tcpEstab) : undefined}
          series={[{ name: 'Соединения', ...both((s) => s.tcpEstab, (p) => p.tcpEstab) }]}
          format={fmtCompact}
          integer
          onOpen={() => setOpen('conn')}
          {...common}
        />
        <LineChart
          title="Нагрузка"
          sub="средняя очередь процессов за 1, 5 и 15 минут"
          value={cur ? cur.load.map((l) => fixed(l, 2)).join(' · ') : undefined}
          series={[
            { name: '1 мин', values: pick((s) => s.load[0]) },
            { name: '5 мин', values: pick((s) => s.load[1]) },
            { name: '15 мин', values: pick((s) => s.load[2]) },
          ]}
          format={(v) => fixed(v, 2)}
          onOpen={() => setOpen('cpu')}
          {...common}
        />
        {hasHTTP && (
          <LineChart
            title="HTTP-запросы в секунду"
            sub="nginx ноды, отказы тоже"
            value={cur?.http ? `${fmtCompact(cur.http.req)}/с · соединений ${fmtCompact(cur.http.conns)}` : undefined}
            series={[{ name: 'Запросы nginx', ...both((s) => (s.http ? s.http.req : null), (p) => p.http) }]}
            format={(v) => `${fmtCompact(v)} запр/с`}
            axisFormat={fmtCompact}
            {...common}
          />
        )}
        {hasGuard && (
          <LineChart
            title="Отбито nftables, пакетов/с"
            value={cur?.guard ? perSec((guardSum(cur, false) || 0) + (guardSum(cur, true) || 0)) : undefined}
            series={[
              { name: 'Защита', ...both((s) => guardSum(s, false), (p) => p.guard) },
              { name: 'Блок-листы', ...both((s) => guardSum(s, true), (p) => p.lists) },
            ]}
            format={(v) => `${fmtCompact(v)} пак/с`}
            axisFormat={fmtCompact}
            {...common}
          />
        )}
      </div>
    )
  }, [data, cpu, addrs, spent, onZoom])

  return (
    <>
      <ChartGroup onZoom={pickStretch} clock={clock} covered={!!open} marks={marks}>
        {note || grid}
      </ChartGroup>
      <Modal
        open={!!open}
        onClose={() => setOpen(null)}
        side
        title={open ? SHEET_TITLE[open] : ''}
        head={
          <div className="sheet-range">
            <Segmented label="Период" value={range} onChange={onRange} options={RANGE_OPTIONS} />
            {zoom && <ZoomBar zoom={zoom} step={step} onZoom={onZoom} />}
          </div>
        }
      >
        <ChartGroup onZoom={pickStretch} clock={clock} marks={marks}>
          {note}
          {!note && open === 'cpu' && <CPUSheet c={c} />}
          {!note && open === 'mem' && <MemSheet c={c} />}
          {!note && open === 'disk' && <DiskSheet c={c} />}
          {!note && open === 'net' && <NetSheet c={c} />}
          {!note && open === 'conn' && <ConnSheet c={c} />}
        </ChartGroup>
      </Modal>
    </>
  )
}

/** The four that say most, for places where a node is not the only thing. */
export function FewCharts({ samples, step, range, attacks }: { samples: NodeMetrics[]; step: number; range: Range; attacks?: NodeAttack[] }) {
  const { cur, both, common } = useFigures(samples, step, range, null)
  const marks = useMemo(
    () => attacks?.map((a) => ({ from: new Date(a.start).getTime(), to: a.end ? new Date(a.end).getTime() : Date.now() + 60e3 })),
    [attacks],
  )
  if (samples.length === 0) return <p className="muted">За этот период данных нет.</p>
  return (
    <ChartGroup marks={marks}>
      <div className="chart-grid-2">
        <LineChart
          title="Трафик"
          value={cur ? `↓ ${fmtBits(cur.rxBps)}  ↑ ${fmtBits(cur.txBps)}` : undefined}
          series={[
            { name: 'Входящий', ...both((s) => s.rxBps, (p) => p.rxBps) },
            { name: 'Исходящий', ...both((s) => s.txBps, (p) => p.txBps) },
          ]}
          format={fmtBits}
          axisFormat={bitsAxis}
          {...common}
        />
        <LineChart title="CPU" value={cur ? pct(cur.cpu) : undefined} series={[{ name: 'CPU', ...both((s) => s.cpu, (p) => p.cpu) }]} format={pct} max={100} {...common} />
        <LineChart
          title="Соединения TCP"
          value={cur ? fmtCompact(cur.tcpEstab) : undefined}
          series={[{ name: 'Соединения', ...both((s) => s.tcpEstab, (p) => p.tcpEstab) }]}
          format={fmtCompact}
          integer
          {...common}
        />
        <LineChart
          title="Память"
          value={cur ? fmtPercent(cur.memUsed, cur.memTotal) : undefined}
          series={[{ name: 'Память', ...memory(both) }]}
          format={pct}
          max={100}
          {...common}
        />
      </div>
    </ChartGroup>
  )
}

const SHEET_TITLE: Record<Sheet, string> = { cpu: 'Процессор', mem: 'Память', disk: 'Диск', net: 'Сеть', conn: 'Соединения' }

/** A row of figures at the top of a sheet. */
function Figures({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="sheet-figures">
      {items.map(([k, v]) => (
        <div key={k}>
          <dt>{k}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  )
}

/** Horizontal bars: one per item, share of a whole. */
function Bars({
  items,
  format,
}: {
  items: { name: string; note?: string; value: number; of: number }[]
  format: (v: number, of: number) => string
}) {
  return (
    <div className="sheet-bars">
      {items.map((it) => (
        <div key={it.name} className="sheet-bar">
          <span className="sheet-bar-name">
            {it.name}
            {it.note && <small>{it.note}</small>}
          </span>
          <span className="sheet-bar-track">
            <i style={{ transform: `translateX(${Math.min(100, it.of ? (it.value / it.of) * 100 : 0) - 100}%)` }} />
          </span>
          <b>{format(it.value, it.of)}</b>
        </div>
      ))}
    </div>
  )
}

function Old({ what }: { what: string }) {
  return <p className="small muted">{what}: агент этой версии не присылает — обновите его.</p>
}

const PARTS: { key: keyof NonNullable<NodeMetrics['cpuParts']>; name: string; hint: string }[] = [
  { key: 'user', name: 'user', hint: 'программы: Xray, nginx, CrowdSec' },
  { key: 'system', name: 'system', hint: 'ядро ОС' },
  { key: 'irq', name: 'irq', hint: 'прерывания: разбор сетевых пакетов' },
  { key: 'iowait', name: 'iowait', hint: 'ожидание диска' },
  { key: 'steal', name: 'steal', hint: 'гипервизор отдал это время соседям' },
  { key: 'nice', name: 'nice', hint: 'фоновые программы' },
]

function CPUSheet({ c }: { c: Ctx }) {
  const { node, cur, pick, common, samples } = c
  const i = node.info
  const hasParts = samples.some((s) => s.cpuParts)
  const parts = PARTS.filter((p) => p.key === 'user' || p.key === 'system' || samples.some((s) => (s.cpuParts?.[p.key] || 0) >= 0.05))
  const cores = cur?.cores || []
  const coreSeries = (n: number): Series[] => [{ name: `CPU ${n}`, values: pick((s) => s.cores?.[n]) }]
  return (
    <div className="stack">
      <Figures
        items={[
          ['Модель', i.cpuModel || '—'],
          ['Ядер / потоков', `${i.cpuCores || '—'} / ${i.cpus || '—'}`],
          ['Архитектура', i.arch || '—'],
          ['Сейчас', cur ? pct(cur.cpu) : '—'],
          ['Нагрузка 1 · 5 · 15 мин', cur ? cur.load.map((l) => fixed(l, 2)).join(' · ') : '—'],
          ['Без перезагрузки', i.bootTime ? fmtSince(i.bootTime) : '—'],
        ]}
      />
      {cur?.cpuParts && (
        <section>
          <h3 className="sheet-h">Куда уходит время</h3>
          <Bars
            items={parts.map((p) => ({ name: p.name, note: p.hint, value: cur.cpuParts?.[p.key] || 0, of: 100 }))}
            format={(v) => pct(v)}
          />
          {(cur.cpuParts.steal || 0) >= 5 && (
            <p className="small pt-warn">steal {pct(cur.cpuParts.steal || 0)}: хостер перепродал ядра, часть времени достаётся соседям.</p>
          )}
        </section>
      )}
      {hasParts ? (
        <LineChart
          title="Время процессора"
          sub="доли по видам работы, процент всех ядер"
          hints={parts.map((p) => p.hint)}
          series={parts.map((p) => ({ name: p.name, values: pick((s) => (s.cpuParts ? s.cpuParts[p.key] || 0 : null)) }))}
          stacked
          format={pct}
          height={210}
          {...common}
        />
      ) : (
        <Old what="Разбивку времени процессора" />
      )}
      <LineChart
        title="Нагрузка"
        sub="сколько процессов в среднем ждали ядро; больше числа ядер — очередь"
        series={[
          { name: '1 мин', values: pick((s) => s.load[0]) },
          { name: '5 мин', values: pick((s) => s.load[1]) },
          { name: '15 мин', values: pick((s) => s.load[2]) },
        ]}
        format={(v) => fixed(v, 2)}
        {...common}
      />
      {cores.length > 0 ? (
        <section>
          <h3 className="sheet-h">По ядрам (потокам)</h3>
          <Bars items={cores.map((v, n) => ({ name: `CPU ${n}`, value: v, of: 100 }))} format={(v) => pct(v)} />
          {cores.length > 1 && cores.length <= 16 && (
            <div className="chart-grid-2 mt-s">
              {cores.map((_, n) => (
                <LineChart key={n} title={`CPU ${n}`} series={coreSeries(n)} format={pct} max={100} height={110} {...common} />
              ))}
            </div>
          )}
        </section>
      ) : (
        <Old what="Загрузку по ядрам" />
      )}
    </div>
  )
}

function MemSheet({ c }: { c: Ctx }) {
  const { node, cur, pick, common, samples } = c
  const mem = node.info.system?.memory
  const total = cur?.memTotal || node.info.memTotal
  const hasCache = samples.some((s) => s.memCache !== undefined)
  const free = cur ? Math.max(0, cur.memTotal - cur.memUsed - (cur.memCache || 0)) : 0
  const hasSwap = samples.some((s) => s.swapTotal)
  return (
    <div className="stack">
      <Figures
        items={[
          ['Всего', fmtBytes(total)],
          ['Занято программами', cur ? `${fmtBytes(cur.memUsed)} (${fmtPercent(cur.memUsed, cur.memTotal)})` : '—'],
          ['Кэш и буферы', cur?.memCache !== undefined ? fmtBytes(cur.memCache) : '—'],
          ['Свободно совсем', cur && hasCache ? fmtBytes(free) : '—'],
          ['Swap', cur?.swapTotal ? `${fmtBytes(cur.swapUsed)} из ${fmtBytes(cur.swapTotal)}` : 'нет'],
        ]}
      />
      <p className="small muted">Кэш — это файлы, которые ядро держит в памяти про запас. Программам он отдаётся сразу, поэтому в «занято» не входит.</p>
      <LineChart
        title="Использование"
        sub={hasCache ? 'программы и кэш файлов' : undefined}
        series={
          hasCache
            ? [
                { name: 'Программы', values: pick((s) => s.memUsed) },
                { name: 'Кэш и буферы', values: pick((s) => s.memCache ?? null) },
              ]
            : [{ name: 'Программы', values: pick((s) => s.memUsed) }]
        }
        stacked={hasCache}
        format={(v) => fmtBytes(Math.round(v))}
        axisFormat={byteAxis}
        bytes
        max={total || undefined}
        height={210}
        {...common}
      />
      {mem?.top && mem.top.length > 0 && (
        <section>
          <h3 className="sheet-h">Больше всего памяти</h3>
          <Bars
            items={mem.top.map((p) => ({ name: `${PROC_NAME[p.name] || p.name}${p.n > 1 ? ` ×${p.n}` : ''}`, value: p.rss, of: mem.total }))}
            format={(v) => fmtBytes(v)}
          />
          <p className="small muted mt-xs">Снимок при последней связи с агентом.</p>
        </section>
      )}
      {hasSwap && (
        <LineChart
          title="Swap"
          sub={cur?.swapTotal ? `из ${fmtBytes(cur.swapTotal)}` : undefined}
          series={[{ name: 'Swap', values: pick((s) => (s.swapTotal ? s.swapUsed : null)) }]}
          format={(v) => fmtBytes(Math.round(v))}
          axisFormat={byteAxis}
          bytes
          {...common}
        />
      )}
    </div>
  )
}

function DiskSheet({ c }: { c: Ctx }) {
  const { cur, pick, both, common, samples } = c
  const hasIO = samples.some((s) => s.diskRead !== undefined || s.diskWrite !== undefined || !!s.cpuParts)
  return (
    <div className="stack">
      <Figures
        items={[
          ['Размер', cur ? fmtBytes(cur.diskTotal) : '—'],
          ['Занято', cur ? `${fmtBytes(cur.diskUsed)} (${fmtPercent(cur.diskUsed, cur.diskTotal)})` : '—'],
          ['Свободно', cur ? fmtBytes(Math.max(0, cur.diskTotal - cur.diskUsed)) : '—'],
          ['Чтение сейчас', cur && hasIO ? byteRate(cur.diskRead || 0) : '—'],
          ['Запись сейчас', cur && hasIO ? byteRate(cur.diskWrite || 0) : '—'],
        ]}
      />
      <LineChart
        title="Занято на /"
        series={[{ name: 'Занято', values: pick((s) => (s.diskTotal ? (s.diskUsed / s.diskTotal) * 100 : null)) }]}
        format={pct}
        max={100}
        {...common}
      />
      {hasIO ? (
        <LineChart
          title="Чтение и запись"
          sub="все физические диски"
          series={[
            { name: 'Чтение', ...both((s) => (s.cpuParts ? s.diskRead || 0 : s.diskRead), (p) => p.diskRead) },
            { name: 'Запись', ...both((s) => (s.cpuParts ? s.diskWrite || 0 : s.diskWrite), (p) => p.diskWrite) },
          ]}
          format={byteRate}
          axisFormat={byteAxis}
          bytes
          height={200}
          {...common}
        />
      ) : (
        <Old what="Чтение и запись диска" />
      )}
    </div>
  )
}

function NetSheet({ c }: { c: Ctx }) {
  const { node, cur, pick, both, common, samples } = c
  const names = useMemo(() => {
    const set = new Set<string>()
    for (const s of samples) for (const k of Object.keys(s.ifaces || {})) set.add(k)
    return [...set].sort()
  }, [samples])
  return (
    <div className="stack">
      <Figures
        items={[
          ['Входящий сейчас', cur ? fmtBits(cur.rxBps) : '—'],
          ['Исходящий сейчас', cur ? fmtBits(cur.txBps) : '—'],
          ['Пакеты сейчас', cur ? `↓ ${fmtCompact(cur.rxPps)}  ↑ ${fmtCompact(cur.txPps)} в с` : '—'],
          ['Публичные адреса', node.info.addrs?.length ? node.info.addrs.join(', ') : '—'],
          node.direct ? ['Агент подключён', 'напрямую, внутри сервера'] : ['Агент подключается с', node.ip || '—'],
        ]}
      />
      <LineChart
        title="Трафик"
        sub="все физические интерфейсы"
        series={[
          { name: 'Входящий', ...both((s) => s.rxBps, (p) => p.rxBps) },
          { name: 'Исходящий', ...both((s) => s.txBps, (p) => p.txBps) },
        ]}
        format={fmtBits}
        axisFormat={bitsAxis}
        height={200}
        {...common}
      />
      <LineChart
        title="Пакеты в секунду"
        series={[
          { name: 'Входящие', values: pick((s) => s.rxPps) },
          { name: 'Исходящие', values: pick((s) => s.txPps) },
        ]}
        format={(v) => `${fmtCompact(v)} пак/с`}
        axisFormat={fmtCompact}
        {...common}
      />
      {names.length > 1 &&
        names.map((n) => (
          <LineChart
            key={n}
            title={`Интерфейс ${n}`}
            value={cur?.ifaces?.[n] ? `↓ ${fmtBits(cur.ifaces[n].rx)}  ↑ ${fmtBits(cur.ifaces[n].tx)}` : undefined}
            series={[
              { name: 'Входящий', values: pick((s) => s.ifaces?.[n]?.rx) },
              { name: 'Исходящий', values: pick((s) => s.ifaces?.[n]?.tx) },
            ]}
            format={fmtBits}
            axisFormat={bitsAxis}
            height={120}
            {...common}
          />
        ))}
      {names.length === 1 && <p className="small muted">Интерфейс один: {names[0]}.</p>}
      {names.length === 0 && <Old what="Трафик по интерфейсам" />}
    </div>
  )
}

function ConnSheet({ c }: { c: Ctx }) {
  const { cur, pick, both, common, samples } = c
  const hasCT = samples.some((s) => s.conntrackMax)
  // Agents before 1.1.2 did not send these, and a zero is left out.
  const first = samples.findIndex((s) => s.newConns !== undefined || s.udpIn !== undefined)
  const known = (f: (s: NodeMetrics) => number | undefined) => samples.map((s, i) => (first >= 0 && i >= first ? f(s) || 0 : null))
  return (
    <div className="stack">
      <Figures
        items={[
          ['Установлено TCP', cur ? fmtCompact(cur.tcpEstab) : '—'],
          ['Conntrack', cur?.conntrackMax ? `${fmtCompact(cur.conntrack)} из ${fmtCompact(cur.conntrackMax)}` : 'нет данных'],
          ['SYN cookies', cur ? perSec(cur.synCookies) : '—'],
          ['Отброшено при входе', cur ? perSec(cur.listenDrops) : '—'],
        ]}
      />
      <LineChart
        title="Соединения TCP"
        sub="установленные сейчас"
        series={[{ name: 'Соединения', ...both((s) => s.tcpEstab, (p) => p.tcpEstab) }]}
        format={fmtCompact}
        integer
        {...common}
      />
      {hasCT && (
        <LineChart
          title="Таблица conntrack"
          sub={`предел ${fmtCompact(cur?.conntrackMax || 0)}: при заполнении ядро сбрасывает новые соединения`}
          series={[{ name: 'Записей', ...both((s) => (s.conntrackMax ? s.conntrack : null), (p) => p.conntrack) }]}
          format={fmtCompact}
          integer
          {...common}
        />
      )}
      {first >= 0 && (
        <LineChart
          title="Новые подключения TCP"
          sub="принято сервером, в секунду"
          series={[{ name: 'Новые', values: known((s) => s.newConns) }]}
          format={perSec}
          axisFormat={fmtCompact}
          {...common}
        />
      )}
      {first >= 0 && (
        <LineChart
          title="Пакеты UDP"
          sub="получено, в секунду; на закрытые порты обычно почти ничего"
          series={[
            { name: 'Всего', values: known((s) => s.udpIn) },
            { name: 'На закрытые порты', values: known((s) => s.udpClosed) },
          ]}
          format={perSec}
          axisFormat={fmtCompact}
          {...common}
        />
      )}
      <LineChart
        title="Признаки SYN-флуда"
        sub="SYN cookies и отброшенные попытки входа, в секунду"
        series={[
          { name: 'SYN cookies', values: pick((s) => s.synCookies) },
          { name: 'Отброшено', values: pick((s) => s.listenDrops) },
        ]}
        format={perSec}
        axisFormat={fmtCompact}
        {...common}
      />
    </div>
  )
}
