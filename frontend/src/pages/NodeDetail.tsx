import { type ReactNode, useCallback, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import {
  IconCertificate,
  IconChartLine,
  IconClockUp,
  IconCpu,
  IconDatabase,
  IconDeviceDesktop,
  IconDownload,
  IconHistory,
  IconLink,
  IconMemory,
  IconPencil,
  IconPlugConnected,
  IconServer2,
  IconShieldCheck,
  IconStack2,
  IconTrash,
  IconWorld,
} from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { dateTime, fmtBytes, fmtCompact, fmtSince, publicBase, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { CertsPage, NodeHistory, NodeView, ReputationReport, ReputationResult } from '../lib/types'
import { Button, CopyField, Field, Input, Loading, Notice, Segmented, Select } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { Containers } from './NodeContainers'
import { CrowdSecCard } from './NodeCrowdSec'
import { JobCard, type JobGroup, type NodeJobs, ProtectCard, RemnanodePanel, covers, jobGroup, jobTitle, useNodeJobs } from './NodeRemnanode'
import { SystemPanel } from './NodeSystem'
import { NodeCharts, RANGE_OPTIONS, type Range, type Zoom, ZoomBar, cpuLine, useLive } from './NodeCharts'

const MODE_LABEL = { manage: 'управление', observe: 'только наблюдение' }

type Tab = 'charts' | 'remnanode' | 'protect' | 'server' | 'certs'
const TABS: { id: Tab; label: string; icon: ReactNode }[] = [
  { id: 'charts', label: 'Мониторинг', icon: <IconChartLine size={16} /> },
  { id: 'remnanode', label: 'Remnanode', icon: <IconStack2 size={16} /> },
  { id: 'protect', label: 'Защита', icon: <IconShieldCheck size={16} /> },
  { id: 'server', label: 'Сервер', icon: <IconServer2 size={16} /> },
  { id: 'certs', label: 'Сертификаты', icon: <IconCertificate size={16} /> },
]
/** The tab that shows a job of each block. */
const JOB_TAB: Record<JobGroup, Tab | undefined> = { remnanode: 'remnanode', protect: 'protect', system: 'server', agent: undefined }

export function NodeDetail() {
  const { id = '' } = useParams()
  const node = useAsync(() => api.get<NodeView>(`nodes/${id}`), [id])
  useTitle(node.data?.name || 'Нода')
  if (node.error) {
    return (
      <div className="stack">
        <div className="crumbs">
          <Link to="/infra/nodes">Ноды</Link>
        </div>
        <Notice tone="error">{node.error.message}</Notice>
      </div>
    )
  }
  if (!node.data) return <Loading />
  return <NodePage node={node.data} reload={node.reload} setNode={node.setData} />
}

function NodePage({ node: n, reload, setNode }: { node: NodeView; reload: () => Promise<void>; setNode: (v: NodeView) => void }) {
  const nav = useNavigate()
  const me = useMe()
  const { toast, confirm } = useOverlay()
  useNow()
  const [params, setParams] = useSearchParams()
  const asked = params.get('tab')
  const tab: Tab = TABS.some((t) => t.id === asked) ? (asked as Tab) : 'charts'
  const setTab = (t: Tab) => setParams(t === 'charts' ? {} : { tab: t }, { replace: true })
  const [range, setRangeOnly] = useState<Range>('hour')
  const [zoom, setZoom] = useState<Zoom | null>(null)
  const setRange = (r: Range) => {
    setZoom(null)
    setRangeOnly(r)
  }
  const live = useLive(n.id, tab === 'charts' && range === 'minute' && n.online)
  // The minute lives on its own; its charts still open from the last hour.
  const query = zoom ? `?from=${Math.round(zoom.from)}&to=${Math.round(zoom.to)}` : range === 'hour' || range === 'minute' ? '' : `?range=${range}`
  const hist = useAsync(() => api.get<NodeHistory>(`nodes/${n.id}/metrics${query}`), [n.id, query])
  const near = range === 'hour' || range === 'minute'
  useInterval(() => void reload(), near ? 10_000 : 60_000)
  useInterval(() => void hist.reload(), near ? 10_000 : 60_000, tab === 'charts' && range !== 'minute' && (!zoom || zoom.to > Date.now() - 60_000))
  const changed = useCallback(() => void reload(), [reload])
  const jobs = useNodeJobs(n, changed)
  const [renaming, setRenaming] = useState(false)
  const [history, setHistory] = useState(false)
  const [agentDialog, setAgentDialog] = useState(false)

  const outdated = !!n.info.agent && !!me?.version && n.info.agent !== me.version
  const agentJob = jobs.shown('agent')
  const running = jobs.busy ? jobs.last : undefined
  const runningTab = running ? JOB_TAB[jobGroup(running.kind)] : undefined

  const remove = async () => {
    const ok = await confirm({
      title: `Удалить ноду «${n.name}»?`,
      body: (
        <div className="stack-s">
          <span>Панель забудет ноду и перестанет принимать её агента. Сам сервер не трогается.</span>
          <span>
            Чтобы убрать агента с сервера, выполните там:
            <br />
            <span className="mono">
              systemctl disable --now mrsmith-agent; rm -rf /usr/local/bin/mrsmith-agent /etc/mrsmith-agent /etc/systemd/system/mrsmith-agent.service
            </span>
          </span>
        </div>
      ),
      confirm: 'Удалить',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del(`nodes/${n.id}`)
      toast(`Нода «${n.name}» удалена`)
      nav('/infra/nodes')
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  return (
    <div className="stack node-page">
      <div className="node-hero">
        <div className="crumbs">
          <Link to="/infra/nodes">Ноды</Link>
        </div>
        <div className="node-hero-top">
          <h1 className="node-title">
            <span className={`dot ${n.online ? 'dot-ok' : 'dot-error'}`} aria-hidden />
            {n.name}
          </h1>
          <div className="row-flex">
            <Button icon={<IconHistory size={16} />} onClick={() => setHistory(true)}>
              История заданий
            </Button>
            <Button icon={<IconPencil size={16} />} onClick={() => setRenaming(true)}>
              Переименовать
            </Button>
            <Button variant="ghost" iconOnly icon={<IconTrash size={16} />} title="Удалить ноду" aria-label="Удалить ноду" onClick={remove} />
          </div>
        </div>
        <InfoBar node={n} outdated={outdated} onAgent={() => setAgentDialog(true)} />
      </div>

      {outdated && !agentJob && (
        <Notice tone="warn">
          <div className="node-agent-old">
            <span>
              Агент версии <b>{n.info.agent}</b>, панель — <b>{me?.version}</b>. Обновление занимает несколько секунд и не трогает Remnanode и клиентов.
            </span>
            <Button size="sm" variant="primary" icon={<IconDownload size={15} />} onClick={() => setAgentDialog(true)}>
              Обновить агента
            </Button>
          </div>
        </Notice>
      )}
      {agentJob && <JobCard job={agentJob} onHide={() => jobs.hide(agentJob.id)} />}

      <div className="node-tabs">
        <div className="tabs" role="tablist">
          {TABS.map((t) => (
            <button key={t.id} type="button" role="tab" aria-selected={tab === t.id} onClick={() => setTab(t.id)}>
              {t.icon}
              {t.label}
              {runningTab === t.id && running && <span className="tab-busy" title={`Идёт: ${jobTitle(running)}`} />}
            </button>
          ))}
        </div>
        {tab === 'charts' && (
          <div className="node-period">
            {zoom && <ZoomBar zoom={zoom} step={hist.data?.step ?? 10} onZoom={setZoom} />}
            <Segmented label="Период" value={range} onChange={setRange} options={RANGE_OPTIONS} />
          </div>
        )}
      </div>

      {running && runningTab && runningTab !== tab && (
        <button type="button" className="node-running" onClick={() => setTab(runningTab)}>
          <span className="tab-busy" aria-hidden />
          Идёт «{jobTitle(running)}» — показать
        </button>
      )}

      <div className="tab-pane" key={tab}>
        {tab === 'charts' &&
          (range === 'minute' && !n.online ? (
            <Notice>Нода не на связи: смотреть по секундам нечего. Прошлое — в «Час» и дальше.</Notice>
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
            />
          ) : hist.error ? (
            <Notice tone="error">{hist.error.message}</Notice>
          ) : hist.data ? (
            <NodeCharts node={n} samples={hist.data.samples} step={hist.data.step} range={range} onRange={setRange} zoom={zoom} onZoom={setZoom} />
          ) : (
            <Loading />
          ))}
        {tab === 'remnanode' && (
          <div className="stack">
            <RemnanodePanel node={n} jobs={jobs} />
            <Containers node={n} jobs={jobs} />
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
        {tab === 'certs' && (
          <div className="stack">
            <NodeDomain node={n} onDone={setNode} />
            <NodeCerts node={n} />
          </div>
        )}
      </div>

      {jobs.modal}
      <JobHistory open={history} onClose={() => setHistory(false)} jobs={jobs} />
      <AgentUpdate open={agentDialog} onClose={() => setAgentDialog(false)} node={n} jobs={jobs} />
      <Rename node={renaming ? n : null} onClose={() => setRenaming(false)} onDone={setNode} />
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
  if (n.domain) items.push({ icon: <IconLink size={15} />, text: <span className="mono">{n.domain}</span>, title: `домен ноды → ${n.domainIp}` })
  if (n.info.os) items.push({ icon: <IconDeviceDesktop size={15} />, text: n.info.os, title: `ядро ${n.info.kernel || '—'}, ${n.info.arch}` })
  if (n.info.bootTime) items.push({ icon: <IconClockUp size={15} />, text: fmtSince(n.info.bootTime), title: 'без перезагрузки' })
  const cpu = cpuLine(n)
  if (cpu) items.push({ icon: <IconCpu size={15} />, text: cpu, title: 'процессор' })
  if (n.info.memTotal) items.push({ icon: <IconMemory size={15} />, text: fmtBytes(n.info.memTotal), title: 'память' })
  if (n.info.diskTotal) items.push({ icon: <IconDatabase size={15} />, text: fmtBytes(n.info.diskTotal), title: 'диск /' })
  return (
    <div className="node-info">
      <span className={n.online ? 'node-info-on' : 'node-info-off'}>{n.online ? 'На связи' : `Нет связи ${relTime(n.lastSeen)}`}</span>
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

/** Updating the agent: a job when the panel may, the command otherwise. */
function AgentUpdate({ open, onClose, node: n, jobs }: { open: boolean; onClose: () => void; node: NodeView; jobs: NodeJobs }) {
  const me = useMe()
  const [busy, setBusy] = useState(false)
  const manage = n.info.mode === 'manage'
  const cmd = `curl -fsSL ${publicBase(me)}/agent/install.sh | sh`
  const same = !!me?.version && n.info.agent === me.version
  const start = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'agent' })
    setBusy(false)
    if (ok) onClose()
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Агент MRSmith"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Закрыть
          </Button>
          {manage && (
            <Button
              variant={same ? undefined : 'primary'}
              icon={<IconDownload size={16} />}
              busy={busy}
              disabled={!n.online || jobs.busy}
              onClick={start}
            >
              {same ? 'Поставить заново' : 'Обновить агента'}
            </Button>
          )}
        </>
      }
    >
      <div className="stack">
        <dl className="facts facts-left">
          <dt>На ноде</dt>
          <dd className="mono">{n.info.agent || '—'}</dd>
          <dt>В панели</dt>
          <dd className="mono">{me?.version || '—'}</dd>
          <dt>Права</dt>
          <dd>{MODE_LABEL[n.info.mode] || n.info.mode}</dd>
        </dl>
        {manage ? (
          <p className="small muted">
            Агент скачает сборку из панели, сверит SHA-256, проверит, что она запускается, заменит себя и перезапустится. Связь пропадёт секунд на
            десять; Remnanode, nginx и клиенты не затрагиваются.
            {same && ' Версии совпадают: кнопка просто поставит сборку панели заново.'}
          </p>
        ) : (
          <p className="small muted">Агент поставлен в режиме «только наблюдать»: панель не меняет программы на ноде, обновите его командой.</p>
        )}
        {manage && !n.online && <Notice>Нода не на связи: обновить можно, когда агент подключится.</Notice>}
        <div className="stack-s">
          <span className="small muted">{manage ? 'Если агент старый и не знает этого задания, выполните на сервере:' : 'Выполните на сервере:'}</span>
          <CopyField value={cmd} />
          <span className="small muted">Код подключения не нужен: нода останется той же, права не изменятся.</span>
        </div>
      </div>
    </Modal>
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
            <dd className="mono">{m ? m.load.map((l) => l.toFixed(2)).join(' · ') : '—'}</dd>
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

function Rename({ node, onClose, onDone }: { node: NodeView | null; onClose: () => void; onDone: (v: NodeView) => void }) {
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
      onDone(await api.patch<NodeView>(`nodes/${node.id}`, { name }))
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
function NodeDomain({ node: n, onDone }: { node: NodeView; onDone: (v: NodeView) => void }) {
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
      onDone(await api.put<NodeView>(`nodes/${n.id}/domain`, { domain, account }))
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
      onDone(await api.put<NodeView>(`nodes/${n.id}/domain`, { domain: '' }))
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
        <Reputation node={n} />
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

const REP_STATUS = { clean: 'не найден', listed: 'найден', unknown: 'не проверить' }

/** How clean the address is: the weight of the lists that found nothing, out of those that answered. */
function repScore(results: ReputationResult[]) {
  const checked = results.filter((x) => x.status !== 'unknown')
  const total = checked.reduce((a, x) => a + (x.weight || 1), 0)
  const clean = checked.filter((x) => x.status === 'clean').reduce((a, x) => a + (x.weight || 1), 0)
  return total ? Math.round((clean / total) * 100) : null
}

/** The node's address and domain against public block lists, checked on request. */
function Reputation({ node: n }: { node: NodeView }) {
  // The last check, if any; a new one only by the button.
  const last = useAsync(() => api.get<ReputationReport | null>(`nodes/${n.id}/reputation`), [n.id, n.domain])
  const [fresh, setFresh] = useState<{ rep: ReputationReport; domain?: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [open, setOpen] = useState(false)
  // A check made before the domain changed no longer counts.
  const r = (fresh && fresh.domain === n.domain ? fresh.rep : null) || last.data
  const check = async () => {
    setBusy(true)
    setErr('')
    try {
      setFresh({ rep: await api.get<ReputationReport>(`nodes/${n.id}/reputation?refresh=1`), domain: n.domain })
    } catch (e) {
      setErr(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const listed = r?.results.filter((x) => x.status === 'listed' && !x.info) || []
  const near = r?.results.filter((x) => x.status === 'listed' && x.info) || []
  const clean = r?.results.filter((x) => x.status === 'clean') || []
  const unknown = r?.results.filter((x) => x.status === 'unknown') || []
  const score = r ? repScore(r.results) : null
  const tone = score === null ? 'muted' : score >= 90 && !listed.length ? 'ok' : score >= 60 ? 'warn' : 'error'
  const verdict = !r
    ? 'Ещё не проверялся. Проверка занимает несколько секунд.'
    : listed.length
      ? `Найден в списках: ${listed.map((x) => x.name).join(', ')}`
      : near.length
        ? `Сам адрес чист; в списках соседи по сети: ${near.map((x) => x.name).join(', ')}`
        : clean.length
          ? `Ни в одном списке не найден (${clean.length} из ${r.results.length})`
          : 'Ни один список не ответил'
  const row = (x: ReputationResult) => (
    <div key={x.id} className="rep-row">
      <span className={`dot ${x.status === 'clean' ? 'dot-ok' : x.status === 'listed' ? (x.info ? 'dot-pending' : 'dot-error') : 'dot-off'}`} aria-hidden />
      <div className="grow">
        <b>{x.name}</b> <span className="small muted">{x.kind === 'ip' ? r?.ip : r?.domain}</span>
        <div className="small muted">
          {x.status === 'listed' && <span className="rep-listed">{x.what ? `${x.what}. ` : 'Найден. '}</span>}
          {x.status === 'unknown' ? `Не ответил: ${x.note}` : `Список: ${x.about}`}
        </div>
      </div>
      <span className={`small rep-${x.status}`}>{REP_STATUS[x.status]}</span>
      <a className="small" href={x.delist} target="_blank" rel="noreferrer noopener">
        {x.status === 'listed' ? 'как убрать' : 'сайт'}
      </a>
    </div>
  )
  return (
    <div className="rep">
      <div className="rep-head">
        <div className="grow">
          <b>Репутация адреса</b>
          <div className={`small pt-${tone}`}>{err || verdict}</div>
          {r && score !== null && (
            <div className="rep-score" title="Доля проверенных списков, где адреса и домена нет; важные списки весят больше">
              <span className="rep-bar">
                <i className={`rep-bar-${tone}`} style={{ width: `${Math.max(3, score)}%` }} />
              </span>
              <b className={`pt-${tone}`}>{score}%</b>
              <span className="small muted">{unknown.some((x) => x.weight >= 20) ? 'чистота по ответившим' : 'чистота'}</span>
            </div>
          )}
          {r && unknown.some((x) => x.weight >= 20) && (
            <div className="small pt-warn">
              Не ответили важные списки: {unknown.filter((x) => x.weight >= 20).map((x) => x.name).join(', ')}. Обычно это из-за DNS там, где работает
              панель; проверьте адрес на их сайте.
            </div>
          )}
          {r && (
            <div className="small muted">
              {r.ip}
              {r.domain ? ` и ${r.domain}` : ''} · {unknown.length ? `не ответили: ${unknown.map((x) => x.name).join(', ')} · ` : ''}
              {relTime(r.at)}
            </div>
          )}
        </div>
        <div className="row-flex">
          {r && (
            <Button size="sm" variant="ghost" onClick={() => setOpen((v) => !v)}>
              {open ? 'Скрыть' : 'Подробно'}
            </Button>
          )}
          <Button size="sm" busy={busy} onClick={check}>
            {r ? 'Проверить заново' : 'Проверить'}
          </Button>
        </div>
      </div>
      {r && (open || listed.length > 0) && (
        <div className="rep-list">{[...listed, ...near, ...(open ? [...clean, ...unknown] : [])].map(row)}</div>
      )}
    </div>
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
