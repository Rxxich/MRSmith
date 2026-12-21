import { type ReactNode, useMemo, useState } from 'react'
import { fmtBits, fmtBytes, fmtCompact, fmtPercent, fmtSince } from '../lib/format'
import type { NodeMetrics, NodeView } from '../lib/types'
import { Segmented } from '../ui/core'
import { Modal } from '../ui/overlay'
import { LineChart, type Series } from '../ui/chart'
import { PROC_NAME } from './NodeSystem'

export type Range = 'hour' | 'day' | 'week' | 'month'

export const RANGE_SPAN: Record<Range, number> = { hour: 3600e3, day: 86400e3, week: 7 * 86400e3, month: 30 * 86400e3 }
export const RANGE_OPTIONS: { value: Range; label: string }[] = [
  { value: 'hour', label: 'Час' },
  { value: 'day', label: 'Сутки' },
  { value: 'week', label: 'Неделя' },
  { value: 'month', label: 'Месяц' },
]
type Sheet = 'cpu' | 'mem' | 'disk' | 'net' | 'conn'

const pct = (v: number) => `${v < 10 && v > 0 ? v.toFixed(1) : Math.round(v)}%`
const bitsAxis = (v: number) => fmtBits(v).replace(/ ?(бит|Кбит|Мбит|Гбит)\/с/, (_, u: string) => ({ бит: '', Кбит: 'K', Мбит: 'M', Гбит: 'G' })[u] ?? '')
const byteRate = (v: number) => `${fmtBytes(Math.round(v))}/с`
const byteAxis = (v: number) => fmtBytes(Math.round(v)).replace(/ (Б|КБ|МБ|ГБ|ТБ)$/, (_, u: string) => ({ Б: '', КБ: 'K', МБ: 'M', ГБ: 'G', ТБ: 'T' })[u] ?? '')
const perSec = (v: number) => `${fmtCompact(v)}/с`

/** What every chart of one period shares. */
interface Ctx {
  node: NodeView
  samples: NodeMetrics[]
  times: number[]
  cur?: NodeMetrics
  common: { times: number[]; from: number; to: number; step: number }
  pick: (f: (s: NodeMetrics) => number | null | undefined) => (number | null)[]
}

function useCtx(node: NodeView, samples: NodeMetrics[], step: number, range: Range): Ctx {
  const times = useMemo(() => samples.map((s) => new Date(s.at).getTime()), [samples])
  const now = Date.now()
  return {
    node,
    samples,
    times,
    cur: samples.length ? samples[samples.length - 1] : undefined,
    common: { times, from: now - RANGE_SPAN[range], to: now, step },
    pick: (f) => samples.map((s) => f(s) ?? null),
  }
}

/** "AMD EPYC 7543 · 2 ядра, 4 потока" from what the agent knows. */
export function cpuLine(n: NodeView): string {
  const i = n.info
  const threads = i.cpus ? `${i.cpus} ${i.cpus === 1 ? 'поток' : i.cpus < 5 ? 'потока' : 'потоков'}` : ''
  const cores = i.cpuCores ? `${i.cpuCores} ${i.cpuCores === 1 ? 'ядро' : i.cpuCores < 5 ? 'ядра' : 'ядер'}` : ''
  const count = cores && threads && i.cpuCores !== i.cpus ? `${cores}, ${threads}` : cores || (i.cpus ? `${i.cpus} ${i.cpus === 1 ? 'ядро' : i.cpus < 5 ? 'ядра' : 'ядер'}` : '')
  return [i.cpuModel, count].filter(Boolean).join(' · ')
}

/** The charts of a node: a grid where each chart opens its details. */
export function NodeCharts({
  node,
  samples,
  step,
  range,
  onRange,
}: {
  node: NodeView
  samples: NodeMetrics[]
  step: number
  range: Range
  onRange: (r: Range) => void
}) {
  const c = useCtx(node, samples, step, range)
  const [open, setOpen] = useState<Sheet | null>(null)
  const { cur, pick, common } = c

  if (samples.length === 0) {
    return <p className="muted">Данных за этот период пока нет: агент присылает их каждые 30 секунд.</p>
  }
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
    <>
      <div className="chart-grid-2">
        <LineChart
          title="CPU"
          sub={cpuLine(node) || undefined}
          value={cur ? pct(cur.cpu) : undefined}
          series={[{ name: 'CPU', values: pick((s) => s.cpu) }]}
          format={pct}
          max={100}
          onOpen={() => setOpen('cpu')}
          {...common}
        />
        <LineChart
          title="Память"
          sub={memSub}
          value={cur ? fmtPercent(cur.memUsed, cur.memTotal) : undefined}
          series={[{ name: 'Память', values: pick((s) => (s.memTotal ? (s.memUsed / s.memTotal) * 100 : null)) }]}
          format={pct}
          max={100}
          onOpen={() => setOpen('mem')}
          {...common}
        />
        <LineChart
          title="Трафик"
          sub={node.info.addrs?.length ? node.info.addrs.join(', ') : undefined}
          value={cur ? `↓ ${fmtBits(cur.rxBps)}  ↑ ${fmtBits(cur.txBps)}` : undefined}
          series={[
            { name: 'Входящий', values: pick((s) => s.rxBps) },
            { name: 'Исходящий', values: pick((s) => s.txBps) },
          ]}
          format={fmtBits}
          axisFormat={bitsAxis}
          onOpen={() => setOpen('net')}
          {...common}
        />
        {hasIO ? (
          <LineChart
            title="Диск"
            sub={cur ? `занято ${fmtBytes(cur.diskUsed)} из ${fmtBytes(cur.diskTotal)} (${fmtPercent(cur.diskUsed, cur.diskTotal)})` : undefined}
            value={cur ? `R ${byteRate(cur.diskRead || 0)}  W ${byteRate(cur.diskWrite || 0)}` : undefined}
            series={[
              { name: 'Чтение', values: pick((s) => (s.cpuParts ? s.diskRead || 0 : s.diskRead)) },
              { name: 'Запись', values: pick((s) => (s.cpuParts ? s.diskWrite || 0 : s.diskWrite)) },
            ]}
            format={byteRate}
            axisFormat={byteAxis}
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
          series={[{ name: 'Соединения', values: pick((s) => s.tcpEstab) }]}
          format={fmtCompact}
          integer
          onOpen={() => setOpen('conn')}
          {...common}
        />
        <LineChart
          title="Нагрузка"
          sub="средняя очередь процессов за 1, 5 и 15 минут"
          value={cur ? cur.load.map((l) => l.toFixed(2)).join(' · ') : undefined}
          series={[
            { name: '1 мин', values: pick((s) => s.load[0]) },
            { name: '5 мин', values: pick((s) => s.load[1]) },
            { name: '15 мин', values: pick((s) => s.load[2]) },
          ]}
          format={(v) => v.toFixed(2)}
          onOpen={() => setOpen('cpu')}
          {...common}
        />
        {hasHTTP && (
          <LineChart
            title="HTTP-запросы в секунду"
            sub="nginx ноды, отказы тоже"
            value={cur?.http ? `${fmtCompact(cur.http.req)}/с · соединений ${fmtCompact(cur.http.conns)}` : undefined}
            series={[{ name: 'Запросы nginx', values: pick((s) => (s.http ? s.http.req : null)) }]}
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
              { name: 'Защита', values: pick((s) => guardSum(s, false)) },
              { name: 'Блок-листы', values: pick((s) => guardSum(s, true)) },
            ]}
            format={(v) => `${fmtCompact(v)} пак/с`}
            axisFormat={fmtCompact}
            {...common}
          />
        )}
      </div>
      <Modal
        open={!!open}
        onClose={() => setOpen(null)}
        side
        title={open ? SHEET_TITLE[open] : ''}
        head={
          <Segmented
            label="Период"
            value={range}
            onChange={onRange}
            options={RANGE_OPTIONS}
          />
        }
      >
        {open === 'cpu' && <CPUSheet c={c} />}
        {open === 'mem' && <MemSheet c={c} />}
        {open === 'disk' && <DiskSheet c={c} />}
        {open === 'net' && <NetSheet c={c} />}
        {open === 'conn' && <ConnSheet c={c} />}
      </Modal>
    </>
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
function Bars({ items, format }: { items: { name: string; value: number; of: number }[]; format: (v: number, of: number) => string }) {
  return (
    <div className="sheet-bars">
      {items.map((it) => (
        <div key={it.name} className="sheet-bar">
          <span className="sheet-bar-name">{it.name}</span>
          <span className="sheet-bar-track">
            <i style={{ width: `${Math.min(100, it.of ? (it.value / it.of) * 100 : 0)}%` }} />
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
  { key: 'user', name: 'Программы', hint: 'user' },
  { key: 'system', name: 'Ядро ОС', hint: 'system' },
  { key: 'irq', name: 'Прерывания', hint: 'irq и softirq: обработка сетевых пакетов' },
  { key: 'iowait', name: 'Ожидание диска', hint: 'iowait' },
  { key: 'steal', name: 'Отнято хостером', hint: 'steal: время, которое гипервизор отдал другим машинам' },
  { key: 'nice', name: 'Фоновые', hint: 'nice' },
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
          ['Нагрузка 1 · 5 · 15 мин', cur ? cur.load.map((l) => l.toFixed(2)).join(' · ') : '—'],
          ['Без перезагрузки', i.bootTime ? fmtSince(i.bootTime) : '—'],
        ]}
      />
      {cur?.cpuParts && (
        <section>
          <h3 className="sheet-h">Куда уходит время</h3>
          <Bars
            items={parts.map((p) => ({ name: p.name, value: cur.cpuParts?.[p.key] || 0, of: 100 }))}
            format={(v) => pct(v)}
          />
          {(cur.cpuParts.steal || 0) >= 5 && (
            <p className="small pt-warn">Хостер отнимает {pct(cur.cpuParts.steal || 0)} процессора: сервер делит ядра с соседями.</p>
          )}
        </section>
      )}
      {hasParts ? (
        <LineChart
          title="Время процессора"
          sub="доли по видам работы, процент всех ядер"
          series={parts.map((p) => ({ name: p.name, values: pick((s) => (s.cpuParts ? s.cpuParts[p.key] || 0 : null)) }))}
          stacked
          format={pct}
          height={190}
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
        format={(v) => v.toFixed(2)}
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
        max={total || undefined}
        height={190}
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
          {...common}
        />
      )}
    </div>
  )
}

function DiskSheet({ c }: { c: Ctx }) {
  const { cur, pick, common, samples } = c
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
            { name: 'Чтение', values: pick((s) => (s.cpuParts ? s.diskRead || 0 : s.diskRead)) },
            { name: 'Запись', values: pick((s) => (s.cpuParts ? s.diskWrite || 0 : s.diskWrite)) },
          ]}
          format={byteRate}
          axisFormat={byteAxis}
          height={180}
          {...common}
        />
      ) : (
        <Old what="Чтение и запись диска" />
      )}
    </div>
  )
}

function NetSheet({ c }: { c: Ctx }) {
  const { node, cur, pick, common, samples } = c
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
          ['Агент подключается с', node.ip || '—'],
        ]}
      />
      <LineChart
        title="Трафик"
        sub="все физические интерфейсы"
        series={[
          { name: 'Входящий', values: pick((s) => s.rxBps) },
          { name: 'Исходящий', values: pick((s) => s.txBps) },
        ]}
        format={fmtBits}
        axisFormat={bitsAxis}
        height={180}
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
  const { cur, pick, common, samples } = c
  const hasCT = samples.some((s) => s.conntrackMax)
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
        series={[{ name: 'Соединения', values: pick((s) => s.tcpEstab) }]}
        format={fmtCompact}
        integer
        {...common}
      />
      {hasCT && (
        <LineChart
          title="Таблица conntrack"
          sub={`предел ${fmtCompact(cur?.conntrackMax || 0)}: при заполнении ядро сбрасывает новые соединения`}
          series={[{ name: 'Записей', values: pick((s) => (s.conntrackMax ? s.conntrack : null)) }]}
          format={fmtCompact}
          integer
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
