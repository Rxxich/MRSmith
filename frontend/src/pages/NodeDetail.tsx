import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import {
  IconActivityHeartbeat,
  IconBrandDocker,
  IconCertificate,
  IconChartLine,
  IconChevronDown,
  IconChevronRight,
  IconChevronUp,
  IconClockUp,
  IconCopy,
  IconCpu,
  IconDatabase,
  IconDeviceDesktop,
  IconDots,
  IconDownload,
  IconHistory,
  IconLink,
  IconMemory,
  IconPackage,
  IconPencil,
  IconPlugConnected,
  IconServer2,
  IconShieldCheck,
  IconTrash,
  IconViewportNarrow,
  IconViewportWide,
  IconWorld,
  IconX,
} from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { type AttentionItem, attention, nodeList } from '../lib/attention'
import { dateTime, fixed, fmtBytes, fmtCompact, fmtSince, relTime } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import { JOB_NAMES, type NodeTab, jobTitle } from '../lib/jobs'
import { useKeys } from '../lib/live'
import type { CertsPage, FleetHistory, NodeHistory, NodeView } from '../lib/types'
import { Button, CopyButton, Field, Input, Loading, Notice, Segmented, Select, type TabItem, Tabs } from '../ui/core'
import { Drawer, useArrived } from '../ui/drawer'
import { Menu } from '../ui/menu'
import { Modal, useOverlay } from '../ui/overlay'
import { AgentUpdate, MODE_LABEL } from './NodeAgent'
import { AttackBanner, AttackList, useAttacks } from './NodeAttacks'
import { BreakList } from './NodeBreaks'
import { CheckPanel } from './NodeCheck'
import { Containers } from './NodeContainers'
import { CrowdSecCard } from './NodeCrowdSec'
import { JobCard, type NodeJobs, ProtectCard, RemnanodePanel, covers, useNodeJobs } from './NodeRemnanode'
import { ImagesPanel, freshImages } from './NodeImages'
import { PackagesPanel } from './NodePackages'
import { SystemPanel } from './NodeSystem'
import { stretch, toParts } from '../lib/period'
import { CalendarButton } from '../ui/period'
import { ChartsAhead, NodeCharts, RANGE_OPTIONS, RANGE_SPAN, type Range, type Spent, type Zoom, ZoomBar, cpuLine, useLive } from './NodeCharts'
import { issueTab, words } from './issues'

const TABS: { id: NodeTab; label: string; icon: ReactNode }[] = [
  { id: 'charts', label: 'Мониторинг', icon: <IconChartLine size={16} /> },
  { id: 'docker', label: 'Docker', icon: <IconBrandDocker size={16} /> },
  { id: 'protect', label: 'Защита', icon: <IconShieldCheck size={16} /> },
  { id: 'server', label: 'Сервер', icon: <IconServer2 size={16} /> },
  { id: 'updates', label: 'Обновления', icon: <IconPackage size={16} /> },
  { id: 'check', label: 'Проверка', icon: <IconActivityHeartbeat size={16} /> },
  { id: 'certs', label: 'Сертификаты', icon: <IconCertificate size={16} /> },
]
const WIDE_KEY = 'mrsmith.node.wide'

function readWide() {
  try {
    return localStorage.getItem(WIDE_KEY) === '1'
  } catch {
    return false
  }
}

/** One server, sliding over the list of them: everything about it and everything to do with it. */
export function NodeDrawer({
  id,
  node,
  ready,
  order,
  issues,
  onClose,
  onGo,
}: {
  id?: string
  node?: NodeView
  /** The list is here: a node that is not in it does not exist. */
  ready: boolean
  /** The servers as the list shows them, to go through. */
  order: NodeView[]
  issues?: AttentionItem[]
  onClose: () => void
  onGo: (id: string) => void
}) {
  const { toast } = useOverlay()
  // Read here, not inside: the drawer keeps what it held while it leaves, and
  // with it the tab. The address has lost it by then.
  const [params, setParams] = useSearchParams()
  const asked = params.get('tab') === 'remnanode' ? 'docker' : params.get('tab') // links made before 1.2.0
  const tab: NodeTab = TABS.some((t) => t.id === asked) ? (asked as NodeTab) : 'charts'
  const setTab = (t: NodeTab) => setParams(t === 'charts' ? {} : { tab: t }, { replace: true })
  const [wide, setWide] = useState(readWide)
  const [renaming, setRenaming] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [history, setHistory] = useState(false)
  const at = order.findIndex((n) => n.id === id)
  const prev = at > 0 ? order[at - 1] : undefined
  const next = at >= 0 ? order[at + 1] : undefined
  const keys = useMemo<Record<string, () => void>>(() => ({ KeyK: () => prev && onGo(prev.id), KeyJ: () => next && onGo(next.id) }), [prev, next, onGo])
  useKeys(keys, !!id)
  const toggleWide = () => {
    try {
      localStorage.setItem(WIDE_KEY, wide ? '' : '1')
    } catch {
      /* private window: for this visit only */
    }
    setWide(!wide)
  }

  return (
    <Drawer
      open={!!id}
      onClose={onClose}
      id={id || ''}
      label={node?.name || 'Нода'}
      wide={wide}
      bar={
        <>
          <Button size="sm" variant="ghost" iconOnly icon={<IconX size={18} />} title="Закрыть (Esc)" aria-label="Закрыть" onClick={onClose} />
          <Button
            size="sm"
            variant="ghost"
            iconOnly
            icon={<IconChevronUp size={18} />}
            title={prev ? `${prev.name} (K)` : 'Это первая'}
            aria-label="Предыдущая нода"
            disabled={!prev}
            onClick={() => prev && onGo(prev.id)}
          />
          <Button
            size="sm"
            variant="ghost"
            iconOnly
            icon={<IconChevronDown size={18} />}
            title={next ? `${next.name} (J)` : 'Это последняя'}
            aria-label="Следующая нода"
            disabled={!next}
            onClick={() => next && onGo(next.id)}
          />
          {order.length > 1 && node && (
            <Select className="select drawer-pick" value={node.id} onChange={(e) => onGo(e.target.value)} aria-label="Нода">
              {order.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
            </Select>
          )}
          <span className="grow" />
          <Button
            className="drawer-wide"
            size="sm"
            variant="ghost"
            iconOnly
            icon={wide ? <IconViewportNarrow size={18} /> : <IconViewportWide size={18} />}
            title={wide ? 'Сузить' : 'На всю ширину'}
            aria-label={wide ? 'Сузить' : 'На всю ширину'}
            onClick={toggleWide}
          />
          {node && (
            <Menu
              size="sm"
              variant="ghost"
              label="Ещё"
              icon={<IconDots size={18} />}
              items={[
                { label: 'История заданий', icon: <IconHistory size={17} />, onClick: () => setHistory(true) },
                { label: 'Переименовать', icon: <IconPencil size={17} />, onClick: () => setRenaming(true) },
                !!node.ip && {
                  label: 'Скопировать IP',
                  icon: <IconCopy size={17} />,
                  note: node.info.addrs?.[0] || node.ip,
                  onClick: () =>
                    void navigator.clipboard
                      .writeText(node.info.addrs?.[0] || node.ip || '')
                      .then(() => toast('IP скопирован'))
                      .catch(() => toast('Браузер не дал скопировать', 'error')),
                },
                'line',
                { label: 'Удалить ноду', icon: <IconTrash size={17} />, danger: true, onClick: () => setDeleting(true) },
              ]}
            />
          )}
        </>
      }
    >
      {node ? (
        <NodePage
          key={node.id}
          node={node}
          tab={tab}
          setTab={setTab}
          issues={issues}
          history={history}
          onHistory={setHistory}
          dialogs={
            <>
              <Rename node={renaming ? node : null} onClose={() => setRenaming(false)} onDone={() => void nodeList.reload()} />
              <DeleteNode node={node} open={deleting} onClose={() => setDeleting(false)} onDone={onClose} />
            </>
          }
        />
      ) : ready ? (
        <Notice tone="error">Такой ноды нет: возможно, её удалили.</Notice>
      ) : (
        <Loading />
      )}
    </Drawer>
  )
}

function NodePage({
  node: n,
  tab,
  setTab,
  issues,
  history,
  onHistory,
  dialogs,
}: {
  node: NodeView
  tab: NodeTab
  setTab: (t: NodeTab) => void
  issues?: AttentionItem[]
  history: boolean
  onHistory: (v: boolean) => void
  dialogs: ReactNode
}) {
  const me = useMe()
  const navigate = useNavigate()
  const arrived = useArrived()
  // What slides in with the drawer does not fade in on the way: one movement at a time.
  const came = useRef(arrived ? undefined : tab)
  if (came.current !== tab) came.current = undefined
  const [range, setRangeOnly] = useState<Range>('hour')
  const [zoom, setZoom] = useState<Zoom | null>(null)
  const setRange = (r: Range) => {
    setZoom(null)
    setRangeOnly(r)
  }
  const live = useLive(n.id, tab === 'charts' && range === 'minute' && n.online)
  // The minute lives on its own; its charts still open from the last hour.
  const query = zoom ? `?from=${Math.round(zoom.from)}&to=${Math.round(zoom.to)}` : range === 'hour' || range === 'minute' ? '' : `?range=${range}`
  const held = useRef<{ of: string; hist: NodeHistory } | null>(null)
  const hist = useAsync(async () => {
    const of = n.id + query
    const have = held.current?.of === of && !query ? held.current.hist.samples : []
    // The last hour comes whole once, then only what was added to it.
    const last = have.length ? have[have.length - 1].at : ''
    let h = await api.get<NodeHistory>(`nodes/${n.id}/metrics${query}${last ? `?after=${encodeURIComponent(last)}` : ''}`)
    if (h.after) {
      const all = [...have, ...h.samples]
      const hourAgo = new Date(all[all.length - 1].at).getTime() - RANGE_SPAN.hour
      h = { ...h, samples: all.filter((s) => new Date(s.at).getTime() > hourAgo) }
    }
    held.current = { of, hist: h }
    return h
  }, [n.id, query])
  const near = range === 'hour' || range === 'minute'
  const spentKey = zoom ? `${zoom.from}-${zoom.to}` : range
  const spent = useAsync(async (): Promise<(Spent & { since?: string }) | undefined> => {
    if (range === 'minute' && !zoom) return undefined
    const at = zoom || stretch(range === 'minute' ? 'hour' : range)
    const f = await api.get<FleetHistory>(`nodes/fleet?node=${n.id}&from=${Math.round(at.from)}&to=${Math.round(at.to)}`)
    const sum = f.nodes[n.id]
    return { rx: sum?.rx || 0, tx: sum?.tx || 0, since: f.since, parts: toParts(f.points, f.step, at, (p) => [p.rxSum, p.txSum]) }
  }, [n.id, spentKey])
  const fresh = tab === 'charts' && range !== 'minute' && (!zoom || zoom.to > Date.now() - 60_000)
  useInterval(() => hist.poll(), near ? 10_000 : 60_000, fresh)
  useInterval(() => spent.poll(), 60_000, fresh)
  // Back from the minute or from another tab: the charts are as old as the stay there.
  useEffect(() => {
    if (!fresh) return
    hist.poll()
    spent.poll()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fresh])
  const attacks = useAttacks(n, tab === 'charts')
  const showCharts = (from: number, to: number) => {
    if (range === 'minute') setRangeOnly('hour')
    setZoom({ from, to })
    document.querySelector('.drawer-scroll')?.scrollTo({ top: 0, behavior: 'smooth' })
  }
  const changed = useCallback(() => {
    void nodeList.reload()
    void attention.reload()
  }, [])
  const jobs = useNodeJobs(n, changed)
  const [agentDialog, setAgentDialog] = useState(false)

  const outdated = !!n.info.agent && !!me?.version && n.info.agent !== me.version
  const agentJob = jobs.shown('agent')
  const running = jobs.busy ? jobs.last : undefined
  const runningTab = running && running.kind !== 'agent' ? JOB_NAMES[running.kind]?.tab : undefined
  const pk = n.info.packages
  const updates = (pk?.total || 0) + freshImages(n)
  const hasRemnanode = !!n.info.remnanode?.installed || !!jobs.shown('remnanode')
  // The attack has a banner, the lost link its words by the name.
  const todo = (issues || []).filter((x) => x.kind !== 'attack' && x.kind !== 'offline' && !(x.kind === 'agent' && agentJob))

  // Another tab starts from its beginning; the tabs themselves stay where they are.
  const [seenTab, setSeenTab] = useState(tab)
  useEffect(() => {
    if (seenTab === tab) return
    setSeenTab(tab)
    const bar = document.querySelector<HTMLElement>('.drawer .node-tabs')
    const box = bar?.closest('.drawer-scroll')
    if (bar && box && box.scrollTop > bar.offsetTop) box.scrollTo(0, bar.offsetTop)
  }, [tab, seenTab])

  const items = TABS.map<TabItem<NodeTab>>((t) => ({
    value: t.id,
    label: t.label,
    icon: t.icon,
    extra:
      runningTab === t.id && running ? (
        <span className="tab-busy" title={`Идёт: ${jobTitle(running)}`} />
      ) : t.id === 'updates' && updates ? (
        <span className={pk?.security ? 'tab-count is-bad' : 'tab-count'}>{updates}</span>
      ) : undefined,
  }))

  return (
    <div className="node-page">
      <div className="node-hero">
        <h1>{n.name}</h1>
        <InfoBar node={n} outdated={outdated} onAgent={() => setAgentDialog(true)} />
      </div>
      <AttackBanner node={n} />
      {agentJob && <JobCard job={agentJob} onHide={() => jobs.hide(agentJob.id)} />}
      {todo.length > 0 && (
        <div className="node-issues">
          {todo.map((x) => {
            const w = words(x)
            const title = w.title.replace(`${n.name}: `, '')
            return (
              <button
                key={x.id}
                type="button"
                className={`node-issue issue-${x.level}`}
                title={w.line}
                onClick={() =>
                  x.kind === 'agent' ? setAgentDialog(true) : x.kind === 'clientban' ? navigate(`/infra/security?tab=bans&clients=1&node=${n.id}`) : setTab(issueTab(x.kind))
                }
              >
                {w.icon}
                <span className="truncate">{title[0].toUpperCase() + title.slice(1)}</span>
                <IconChevronRight size={15} aria-hidden />
              </button>
            )
          })}
        </div>
      )}

      <div className="node-tabs">
        <Tabs value={tab} items={items} onChange={setTab} label="Разделы ноды" />
      </div>

      {running && runningTab && runningTab !== tab && (
        <button type="button" className="node-running" onClick={() => setTab(runningTab)}>
          <span className="tab-busy" aria-hidden />
          Идёт «{jobTitle(running)}» — показать
        </button>
      )}

      <div className={came.current ? 'tab-pane is-still' : 'tab-pane'} key={tab}>
        {tab === 'charts' && (
          <>
            <div className="node-period">
              <div className="period">
                <Segmented<Range | ''> label="Период" value={zoom?.days ? '' : range} onChange={(r) => r && setRange(r)} options={RANGE_OPTIONS} />
                <CalendarButton
                  since={spent.data?.since ? new Date(spent.data.since).getTime() : undefined}
                  onPick={(d) => {
                    if (range === 'minute') setRangeOnly('hour')
                    setZoom({ from: d.from, to: Math.min(d.to, Date.now()), days: true })
                  }}
                />
              </div>
              {zoom ? (
                <ZoomBar zoom={zoom} step={hist.data?.step ?? 10} onZoom={setZoom} />
              ) : (
                <span className="muted small node-period-hint">Потяните по графику, чтобы приблизить отрезок</span>
              )}
            </div>
            {/* The charts stay the same element in every branch: what is open in them stays open. */}
            {hist.error && hist.data && range !== 'minute' && <Notice tone="error">{hist.error.message}</Notice>}
            {range === 'minute' && !n.online ? (
              <Notice>Нода не на связи: смотреть по секундам нечего. Прошлое — в «Час» и дальше.</Notice>
            ) : !arrived ? (
              <ChartsAhead />
            ) : range === 'minute' ? (
              <NodeCharts
                node={n}
                samples={live.samples}
                step={5}
                range={range}
                onRange={setRange}
                zoom={null}
                onZoom={setZoom}
                clock={live.clock}
                live={live.state}
                attacks={attacks}
              />
            ) : hist.data ? (
              <NodeCharts node={n} samples={hist.data.samples} step={hist.data.step} range={range} onRange={setRange} zoom={zoom} onZoom={setZoom} attacks={attacks} spent={spent.data} />
            ) : hist.error ? (
              <Notice tone="error">{hist.error.message}</Notice>
            ) : (
              <ChartsAhead />
            )}
            {attacks.length > 0 && (
              <div className="atk-list">
                <AttackList attacks={attacks} onShow={showCharts} />
              </div>
            )}
            {n.info.breaks && (
              <div className="atk-list">
                <BreakList node={n} onShow={showCharts} />
              </div>
            )}
          </>
        )}
        {tab === 'docker' && (
          <div className="stack">
            {/* Remnanode leads where it runs; elsewhere it is one more thing to install. */}
            {hasRemnanode && <RemnanodePanel node={n} jobs={jobs} />}
            <Containers node={n} jobs={jobs} />
            {!hasRemnanode && <RemnanodePanel node={n} jobs={jobs} />}
          </div>
        )}
        {tab === 'protect' && (
          <div className="stack">
            <ProtectCard node={n} onChanged={changed} />
            <CrowdSecCard node={n} jobs={jobs} />
          </div>
        )}
        {tab === 'server' && (
          <div className="stack">
            <SystemPanel node={n} jobs={jobs} />
            <ServerFacts node={n} outdated={outdated} onAgent={() => setAgentDialog(true)} />
          </div>
        )}
        {tab === 'updates' && (
          <div className="stack">
            {n.info.docker ? (
              <ImagesPanel node={n} jobs={jobs} />
            ) : (
              !n.info.nodeImages && n.info.remnanode && <Notice>Чтобы видеть новые образы Docker, обновите агент этой ноды.</Notice>
            )}
            {pk ? (
              <PackagesPanel node={n} jobs={jobs} />
            ) : (
              <Notice>Агент этой ноды не присылает обновления пакетов{outdated ? ': обновите его' : ''}.</Notice>
            )}
          </div>
        )}
        {tab === 'check' && (
          <div className="stack">
            <CheckPanel node={n} jobs={jobs} />
          </div>
        )}
        {tab === 'certs' && (
          <div className="stack">
            <NodeDomain node={n} onDone={changed} />
            <NodeCerts node={n} />
          </div>
        )}
      </div>

      {jobs.modal}
      <JobHistory open={history} onClose={() => onHistory(false)} jobs={jobs} />
      <AgentUpdate open={agentDialog} onClose={() => setAgentDialog(false)} node={n} jobs={jobs} />
      {dialogs}
    </div>
  )
}

/** The node at a glance, under its name. */
function InfoBar({ node: n, outdated, onAgent }: { node: NodeView; outdated: boolean; onAgent: () => void }) {
  const items: { icon: ReactNode; text: ReactNode; title: string }[] = []
  const addr = n.info.addrs?.[0] || n.ip
  items.push({
    icon: <IconWorld size={15} />,
    text: <span className="mono">{addr || '—'}</span>,
    title: n.ip && addr && n.ip !== addr ? `адрес; агент подключается с ${n.ip}` : 'адрес',
  })
  if (n.info.local)
    items.push({
      icon: <IconServer2 size={15} />,
      text: 'сервер панели',
      title: n.direct ? `панель стоит здесь же, агент подключён к ней напрямую: ${n.info.local}` : 'панель стоит здесь же, но напрямую не отвечает: агент подключён через её адрес',
    })
  if (n.domain) items.push({ icon: <IconLink size={15} />, text: <span className="mono">{n.domain}</span>, title: `домен ноды → ${n.domainIp}` })
  if (n.info.os) items.push({ icon: <IconDeviceDesktop size={15} />, text: n.info.os, title: `ядро ${n.info.kernel || '—'}, ${n.info.arch}` })
  if (n.info.bootTime) items.push({ icon: <IconClockUp size={15} />, text: fmtSince(n.info.bootTime), title: 'без перезагрузки' })
  const cpu = cpuLine(n)
  if (cpu) items.push({ icon: <IconCpu size={15} />, text: cpu, title: 'процессор' })
  if (n.info.memTotal) items.push({ icon: <IconMemory size={15} />, text: fmtBytes(n.info.memTotal), title: 'память' })
  if (n.info.diskTotal) items.push({ icon: <IconDatabase size={15} />, text: fmtBytes(n.info.diskTotal), title: 'диск /' })
  return (
    <div className="node-info">
      <span className={n.online ? 'node-live node-live-on' : 'node-live'} title={n.online ? 'агент на связи' : n.waiting ? 'панель только что запустилась' : 'агент не выходит на связь'}>
        {/* made anew with each report: its ring goes out once */}
        <i key={n.lastSeen} aria-hidden />
        {n.online ? 'на связи' : n.waiting ? 'ждём ответа' : `нет связи ${relTime(n.lastSeen)}`}
      </span>
      {items.map((it) => (
        <span key={it.title} title={it.title}>
          {it.icon}
          {it.text}
        </span>
      ))}
      <button
        type="button"
        className={outdated ? 'node-info-agent node-info-agent-old' : 'node-info-agent'}
        onClick={onAgent}
        title="Агент MRSmith: версия и обновление"
      >
        <IconPlugConnected size={15} />
        агент {n.info.agent || '—'}
        {outdated ? <span className="node-info-badge">обновить</span> : <IconDownload size={14} />}
      </button>
    </div>
  )
}

/** All jobs of the node, newest first; each opens to its steps. */
function JobHistory({ open, onClose, jobs }: { open: boolean; onClose: () => void; jobs: NodeJobs }) {
  return (
    <Modal open={open} onClose={onClose} title="История заданий" wide>
      {jobs.all.length === 0 ? (
        <p className="muted">Заданий ещё не было.</p>
      ) : (
        <div className="job-history">
          {jobs.all.map((j) => (
            <details key={j.id} className="job-history-row">
              <summary>
                <span className={`dot ${j.status === 'done' ? 'dot-ok' : j.status === 'failed' ? 'dot-error' : 'dot-pending'}`} aria-hidden />
                <b>{jobTitle(j)}</b>
                <span className="small muted">
                  {j.status === 'queued' ? 'ждёт агента' : j.status === 'running' ? 'идёт' : j.status === 'done' ? 'готово' : 'ошибка'}
                </span>
                <span className="small muted job-history-time">{dateTime(j.createdAt)}</span>
              </summary>
              <JobCard job={j} onLogs={() => jobs.showLogs(j)} />
            </details>
          ))}
          <p className="small muted">Панель хранит последние 30 заданий ноды.</p>
        </div>
      )}
    </Modal>
  )
}

/** What the agent reports about the server and itself. */
function ServerFacts({ node: n, outdated, onAgent }: { node: NodeView; outdated: boolean; onAgent: () => void }) {
  const m = n.online ? n.latest : undefined
  return (
    <div className="grid-2">
      <section className="panel">
        <div className="panel-head">
          <h2>Сервер</h2>
        </div>
        <div className="panel-body">
          <dl className="facts">
            <dt>Имя хоста</dt>
            <dd className="mono">{n.info.hostname || '—'}</dd>
            <dt>Система</dt>
            <dd>{n.info.os || '—'}</dd>
            <dt>Ядро</dt>
            <dd className="mono">{n.info.kernel || '—'}</dd>
            <dt>Архитектура</dt>
            <dd className="mono">{n.info.arch || '—'}</dd>
            <dt>Процессор</dt>
            <dd>{cpuLine(n) || '—'}</dd>
            <dt>Загрузка</dt>
            <dd className="mono">{m ? m.load.map((l) => fixed(l, 2)).join(' · ') : '—'}</dd>
            <dt>Swap</dt>
            <dd>{m && m.swapTotal ? `${fmtBytes(m.swapUsed)} из ${fmtBytes(m.swapTotal)}` : 'нет'}</dd>
          </dl>
        </div>
      </section>
      <section className="panel">
        <div className="panel-head">
          <h2>Агент</h2>
          <Button size="sm" variant={outdated ? 'primary' : undefined} icon={<IconDownload size={15} />} onClick={onAgent}>
            {outdated ? 'Обновить агента' : 'Обновление'}
          </Button>
        </div>
        <div className="panel-body">
          <dl className="facts">
            <dt>Версия</dt>
            <dd className="mono">{n.info.agent || '—'}</dd>
            <dt>Права</dt>
            <dd>{MODE_LABEL[n.info.mode] || n.info.mode}</dd>
            <dt>Подключена</dt>
            <dd>{dateTime(n.createdAt)}</dd>
            <dt>Последняя связь</dt>
            <dd>{n.lastSeen ? `${dateTime(n.lastSeen)} (${relTime(n.lastSeen)})` : '—'}</dd>
            <dt>Соединений TCP</dt>
            <dd>{m ? fmtCompact(m.tcpEstab) : '—'}</dd>
            <dt>Conntrack</dt>
            <dd>{m && m.conntrackMax ? `${fmtCompact(m.conntrack)} из ${fmtCompact(m.conntrackMax)}` : 'нет данных'}</dd>
          </dl>
        </div>
      </section>
    </div>
  )
}

const AGENT_OFF = 'systemctl disable --now mrsmith-agent; nft delete table inet mrsmith_torrent 2>/dev/null; rm -rf /usr/local/bin/mrsmith-agent /etc/mrsmith-agent /etc/systemd/system/mrsmith-agent.service'

/** Two ways to delete: the data stays for some days, or goes at once. */
function DeleteNode({ node: n, open, onClose, onDone }: { node: NodeView; open: boolean; onClose: () => void; onDone: () => void }) {
  const { toast } = useOverlay()
  const [keep, setKeep] = useState(true)
  const [busy, setBusy] = useState(false)
  const remove = async () => {
    setBusy(true)
    try {
      await api.del(`nodes/${n.id}${keep ? '?keep=1' : ''}`)
      toast(keep ? `Нода «${n.name}» удалена, данные хранятся 3 дня` : `Нода «${n.name}» и её данные удалены`)
      onClose()
      onDone()
      void nodeList.reload()
      void attention.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`Удалить ноду «${n.name}»?`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="danger" icon={<IconTrash size={16} />} busy={busy} onClick={remove}>
            {keep ? 'Удалить, данные оставить' : 'Удалить полностью'}
          </Button>
        </>
      }
    >
      <div className="stack">
        <div className="choices" role="radiogroup" aria-label="Что сделать с данными ноды">
          <label className="choice">
            <input type="radio" name="node-delete" checked={keep} onChange={() => setKeep(true)} />
            <span>
              <b>Сохранить данные на 3 дня</b>
              <small>
                Ноду можно вернуть кнопкой. Если переустановите систему и подключите сервер снова, он займёт прежнее место с графиками, логами и
                сертификатами.
              </small>
            </span>
          </label>
          <label className="choice">
            <input type="radio" name="node-delete" checked={!keep} onChange={() => setKeep(false)} />
            <span>
              <b>Удалить полностью</b>
              <small>Графики, логи Xray, история атак и банов, назначенные сертификаты стираются сразу. Вернуть их нельзя.</small>
            </span>
          </label>
        </div>
        <div className="stack-s">
          <p className="small muted">Панель перестанет принимать агента, сам сервер не меняется. Чтобы убрать агента с сервера, выполните там:</p>
          <div className="copy node-command">
            <code>{AGENT_OFF}</code>
            <CopyButton text={AGENT_OFF} label="Скопировать команду" />
          </div>
        </div>
      </div>
    </Modal>
  )
}

function Rename({ node, onClose, onDone }: { node: NodeView | null; onClose: () => void; onDone: () => void }) {
  const { toast } = useOverlay()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [shown, setShown] = useState<string | null>(null)
  if (node && shown !== node.id) {
    setShown(node.id)
    setName(node.name)
  }
  if (!node && shown !== null) setShown(null)
  const save = async () => {
    if (!node) return
    setBusy(true)
    try {
      await api.patch<NodeView>(`nodes/${node.id}`, { name })
      onDone()
      toast('Сохранено')
      onClose()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={!!node}
      onClose={onClose}
      title="Название ноды"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} disabled={!name.trim()} onClick={save}>
            Сохранить
          </Button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
      >
        <Field label="Название" hint="Например, страна и провайдер: «DE Hetzner»">
          {(fid) => <Input id={fid} value={name} onChange={(e) => setName(e.target.value)} maxLength={60} autoFocus />}
        </Field>
      </form>
    </Modal>
  )
}

/** A name for the node: the panel makes the A record through a DNS access. */
function NodeDomain({ node: n, onDone }: { node: NodeView; onDone: () => void }) {
  const { toast, confirm } = useOverlay()
  const page = useAsync(() => api.get<CertsPage>('certs'), [n.id])
  const [open, setOpen] = useState(false)
  const [domain, setDomain] = useState('')
  const [account, setAccount] = useState('')
  const [busy, setBusy] = useState(false)
  const accounts = (page.data?.accounts || []).filter((a) => a.provider === 'cloudflare')
  const certFor = (host: string) => (page.data?.certs || []).find((c) => c.issued && covers(c.domains, host))
  const cert = n.domain ? certFor(n.domain) : undefined
  const ip = n.domainIp || n.info.addrs?.[0]
  const start = () => {
    setDomain(n.domain || '')
    setAccount(accounts[0]?.id || '')
    setOpen(true)
  }
  const save = async () => {
    setBusy(true)
    try {
      await api.put<NodeView>(`nodes/${n.id}/domain`, { domain, account })
      onDone()
      toast(`${domain} → ${ip}`)
      setOpen(false)
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  const remove = async () => {
    const ok = await confirm({
      title: `Убрать ${n.domain}?`,
      body: `A-запись ${n.domain} → ${n.domainIp} удалится в Cloudflare. Запись, которую вы потом направили на другой адрес, не тронется.`,
      confirm: 'Убрать',
      danger: true,
    })
    if (!ok) return
    try {
      await api.put<NodeView>(`nodes/${n.id}/domain`, { domain: '' })
      onDone()
      toast('Запись удалена')
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  const draftCert = domain ? certFor(domain.trim().toLowerCase()) : undefined
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Домен</h2>
          <p>Панель сама создаёт A-запись в Cloudflare</p>
        </div>
        <div className="row-flex">
          <Button size="sm" icon={<IconLink size={15} />} onClick={start} disabled={!page.data}>
            {n.domain ? 'Изменить' : 'Назначить домен'}
          </Button>
          {n.domain && (
            <Button size="sm" variant="ghost" onClick={remove}>
              Убрать
            </Button>
          )}
        </div>
      </div>
      <div className="panel-body">
        {n.domain ? (
          <dl className="facts">
            <dt>Имя</dt>
            <dd className="mono">{n.domain}</dd>
            <dt>Указывает на</dt>
            <dd className="mono">{n.domainIp}</dd>
            <dt>Сертификат</dt>
            <dd>
              {cert ? (
                <Link to={`/infra/certs/${cert.id}`}>
                  {cert.name} ({cert.domains.join(', ')})
                </Link>
              ) : (
                <span className="pt-warn">нет сертификата на это имя: выпустите его в «Сертификатах»</span>
              )}
            </dd>
          </dl>
        ) : (
          <p className="small muted">
            Имя вроде <span className="mono">node.example.com</span> будет указывать на {ip ? <span className="mono">{ip}</span> : 'адрес ноды'}. Заходить в
            Cloudflare не нужно: хватит DNS-доступа из «Сертификатов».
          </p>
        )}
      </div>
      <Modal
        open={open}
        onClose={() => setOpen(false)}
        title="Домен ноды"
        footer={
          <>
            <Button variant="ghost" onClick={() => setOpen(false)}>
              Отмена
            </Button>
            <Button variant="primary" busy={busy} disabled={!domain.trim() || !account} onClick={save}>
              Сохранить
            </Button>
          </>
        }
      >
        {accounts.length === 0 ? (
          <Notice>
            Нет DNS-доступа Cloudflare: добавьте его в <Link to="/infra/certs">«Сертификатах»</Link>. Токену нужны Zone → DNS → Edit и Zone → Zone → Read.
          </Notice>
        ) : (
          <form
            className="stack"
            onSubmit={(e) => {
              e.preventDefault()
              void save()
            }}
          >
            <Field
              label="Имя"
              hint={
                domain.trim()
                  ? draftCert
                    ? `подойдёт сертификат ${draftCert.name} (${draftCert.domains.join(', ')})`
                    : 'сертификата на это имя пока нет'
                  : 'например node.example.com'
              }
            >
              {(id) => <Input id={id} mono value={domain} onChange={(e) => setDomain(e.target.value.trim())} placeholder="node.example.com" autoFocus />}
            </Field>
            <Field label="DNS-доступ">
              {(id) => (
                <Select id={id} value={account} onChange={(e) => setAccount(e.target.value)}>
                  {accounts.map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name} ({a.providerName})
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <p className="small muted">
              A-запись на <span className="mono">{ip || '—'}</span>, без прокси Cloudflare (серое облако): Xray через прокси не работает. Есть запись —
              панель её поправит, CNAME не тронет.
            </p>
          </form>
        )}
      </Modal>
    </section>
  )
}

const DEPLOY_TEXT = { ok: 'на месте', waiting: 'ждёт агента', error: 'ошибка', none: 'ждёт выпуска' }

/** Certificates assigned to the node and the places its agent offers. */
function NodeCerts({ node }: { node: NodeView }) {
  const page = useAsync(() => api.get<CertsPage>('certs'), [node.id])
  const mine = (page.data?.certs || []).flatMap((c) => c.deploy.filter((d) => d.node === node.id).map((d) => ({ c, d })))
  const targets = node.info.targets || []
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Сертификаты</h2>
          <p>Назначаются на странице сертификата</p>
        </div>
        <Link to="/infra/certs" className="small">
          Все сертификаты
        </Link>
      </div>
      {mine.length > 0 && (
        <div className="dns-list">
          {mine.map(({ c, d }) => (
            <div key={c.id + d.target} className="dns-row">
              <span className={`dot ${d.state === 'ok' ? 'dot-ok' : d.state === 'error' ? 'dot-error' : 'dot-pending'}`} aria-hidden />
              <div className="grow">
                <Link to={`/infra/certs/${c.id}`}>
                  <b>{c.name}</b>
                </Link>{' '}
                <span className="small muted">{targets.find((t) => t.name === d.target)?.title || d.target}</span>
                <div className={`small ${d.state === 'error' ? 'text-error' : 'muted'}`}>{d.state === 'error' ? d.error : DEPLOY_TEXT[d.state]}</div>
              </div>
            </div>
          ))}
        </div>
      )}
      <div className="panel-body">
        {targets.length === 0 ? (
          <p className="small muted">Агент этой версии не сообщает, куда может класть сертификаты: обновите его.</p>
        ) : (
          <dl className="facts">
            {targets.map((t) => (
              <div key={t.name} className="contents">
                <dt>{t.title}</dt>
                <dd className={t.ready ? undefined : 'muted'}>
                  <span className="mono">{t.path}</span>
                  {t.note && <div className="small muted">{t.note}</div>}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </div>
    </section>
  )
}
