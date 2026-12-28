import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import {
  IconCircleCheck,
  IconCircleDashed,
  IconCircleX,
  IconCpu,
  IconDownload,
  IconFileText,
  IconLoader2,
  IconPlayerSkipForward,
  IconRefresh,
  IconRocket,
  IconX,
} from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { count, dateTime, fmtBytes, fmtSince, publicBase, relTime } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import { type JobGroup, jobGroup, jobTitle } from '../lib/jobs'
import type { InstallOptions, InstallSpec, JobKind, JobStep, NodeJob, NodeView } from '../lib/types'
import { Button, CopyField, Field, Input, Loading, Notice, Segmented, Select, Switch, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { useListMotion } from '../ui/motion'
import { JobLogs } from './NodeContainers'
import { CoreField, coreTagOf, CoreUpdate } from './NodeCore'

/** How long a finished job stays on its block: a success briefly, a failure for a day. */
const SHOW_DONE = 10 * 60e3
const SHOW_FAILED = 24 * 3600e3
const HIDDEN_KEY = 'mrsmith.jobs.hidden'

function readHidden(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(HIDDEN_KEY) || '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []
  } catch {
    return []
  }
}

const STATE_TEXT: Record<string, string> = {
  running: 'работает',
  restarting: 'перезапускается',
  exited: 'остановлен',
  created: 'создан, не запущен',
  paused: 'на паузе',
  dead: 'сломан',
}

const activeJob = (j?: NodeJob) => !!j && (j.status === 'queued' || j.status === 'running')

/** The jobs of a node: the last one, whether one runs, and how to start one. */
export interface NodeJobs {
  last?: NodeJob
  /** The jobs of the node, newest first. */
  all: NodeJob[]
  busy: boolean
  /** Takes a finished job off its block; it stays in the history. */
  hide: (id: string) => void
  reload: () => Promise<void>
  /** The last job when it belongs to this block and is recent. */
  shown: (g: JobGroup) => NodeJob | undefined
  showLogs: (j: NodeJob) => void
  /** Starts a job; false when the panel refused it. */
  start: (body: Record<string, unknown>) => Promise<boolean>
}

/** One poll of the jobs for the whole node page: the agent runs one job at a time. */
export function useNodeJobs(node: NodeView, onChanged: () => void): NodeJobs & { modal: ReactNode } {
  const { toast } = useOverlay()
  const jobs = useAsync(() => api.get<{ jobs: NodeJob[] }>(`nodes/${node.id}/jobs`), [node.id])
  const last = jobs.data?.jobs[0]
  const busy = activeJob(last)
  useInterval(() => jobs.poll(), busy ? 2000 : 15_000)
  const [logs, setLogs] = useState<NodeJob | null>(null)

  // A job that ends refreshes the node and says how it went.
  const wasBusy = useRef<string | null>(null)
  useEffect(() => {
    if (busy && last) wasBusy.current = last.id
    else if (last && wasBusy.current === last.id) {
      wasBusy.current = null
      onChanged()
      if (last.kind === 'logs' && last.status === 'done') setLogs(last)
      else toast(`${jobTitle(last)}: ${last.status === 'done' ? 'готово' : 'не удалось'}`, last.status === 'done' ? 'ok' : 'error')
    }
  }, [busy, last, onChanged, toast])

  const [hidden, setHidden] = useState<string[]>(readHidden)
  const hide = (id: string) => {
    const next = [...hidden.filter((x) => x !== id), id].slice(-50)
    setHidden(next)
    try {
      localStorage.setItem(HIDDEN_KEY, JSON.stringify(next))
    } catch {
      /* private window: hidden for this visit only */
    }
  }
  const age = last ? Date.now() - new Date(last.updatedAt).getTime() : Infinity
  const recent = !!last && (busy || (!hidden.includes(last.id) && age < (last.status === 'failed' ? SHOW_FAILED : SHOW_DONE)))
  const start = async (body: Record<string, unknown>) => {
    try {
      await api.post(`nodes/${node.id}/jobs`, body)
      await jobs.reload()
      return true
    } catch (e) {
      toast(errorText(e), 'error')
      return false
    }
  }
  return {
    last,
    all: jobs.data?.jobs || [],
    busy,
    hide,
    reload: jobs.reload,
    shown: (g) => (recent && last && jobGroup(last.kind) === g ? last : undefined),
    showLogs: setLogs,
    start,
    modal: (
      <Modal open={!!logs} onClose={() => setLogs(null)} title="Логи контейнеров" wide>
        {logs && <JobLogs job={logs} />}
      </Modal>
    ),
  }
}

/** The Remnanode block of the node page: state, actions, the job at hand. */
export function RemnanodePanel({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const me = useMe()
  const { confirm } = useOverlay()
  const { busy } = jobs
  const shown = jobs.shown('remnanode')
  const [wizard, setWizard] = useState(false)
  const [coreOpen, setCoreOpen] = useState(false)
  const [starting, setStarting] = useState<JobKind | null>(null)

  const rn = node.info.remnanode
  const manage = node.info.mode === 'manage'
  const manageCmd = `curl -fsSL ${publicBase(me)}/agent/install.sh | sh -s -- --manage`

  // What «Обновить» does to the core: it depends on where the core comes from.
  const withImage = rn?.setup?.image === 'legiz'
  const coreNote = rn?.customCore
    ? ' Кастомное ядро Xray не изменится: для него есть кнопка «Обновить ядро».'
    : withImage && rn?.setup?.version === 'latest'
      ? ' Вместе с образом legiz обновится и ядро Xray: новое может не принять профиль.'
      : ''

  const run = async (kind: JobKind) => {
    if (kind === 'restart' || kind === 'update') {
      const ok = await confirm({
        title: kind === 'restart' ? 'Перезапустить ноду?' : 'Обновить ноду?',
        body:
          kind === 'restart'
            ? 'Контейнеры nginx и Remnanode перезапустятся: клиенты переподключатся через несколько секунд.'
            : `Агент обновит конфиг nginx (лимит запросов с адреса, счётчики для графика), скачает свежие образы nginx и Remnanode и перезапустит обновлённые контейнеры. Нода с закреплённой версией не обновляется.${coreNote}`,
        confirm: kind === 'restart' ? 'Перезапустить' : 'Обновить',
      })
      if (!ok) return
    }
    setStarting(kind)
    await jobs.start({ kind })
    setStarting(null)
  }

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Remnanode</h2>
          {!rn?.installed && <p>Нода Remnawave для клиентов. Серверу без неё ничего не нужно</p>}
        </div>
        <div className="row-flex">
          {rn?.installed && (
            <>
              <Button
                size="sm"
                icon={<IconRefresh size={15} />}
                disabled={!manage || !node.online || busy}
                busy={starting === 'restart'}
                onClick={() => run('restart')}
              >
                Перезапустить
              </Button>
              <Button
                size="sm"
                icon={<IconDownload size={15} />}
                disabled={!manage || !node.online || busy}
                busy={starting === 'update'}
                onClick={() => run('update')}
              >
                Обновить
              </Button>
              {rn.customCore && (
                <Button size="sm" icon={<IconCpu size={15} />} disabled={!manage || !node.online || busy} onClick={() => setCoreOpen(true)}>
                  Обновить ядро
                </Button>
              )}
            </>
          )}
          <Button
            size="sm"
            variant={rn?.installed ? 'ghost' : 'secondary'}
            icon={<IconRocket size={15} />}
            disabled={!manage || !node.online || busy}
            onClick={() => setWizard(true)}
          >
            {rn?.installed ? 'Переустановить' : 'Установить Remnanode'}
          </Button>
        </div>
      </div>
      <div className="panel-body stack-s">
        {!manage && (
          <Notice tone="warn">
            Агент на этой ноде поставлен в режиме «только наблюдать»: панель не может ставить и менять на ней программы. Чтобы разрешить, выполните на
            сервере:
            <div className="mt-xs">
              <CopyField value={manageCmd} />
            </div>
          </Notice>
        )}
        {manage && !node.online && <Notice>Нода не на связи: задания уйдут, когда агент подключится.</Notice>}
        {rn?.installed ? (
          <dl className="facts">
            <dt>Контейнер</dt>
            <dd>
              <span className={`dot ${!node.online ? 'dot-off' : rn.state === 'running' ? 'dot-ok' : 'dot-error'}`} aria-hidden />{' '}
              {STATE_TEXT[rn.state || ''] || rn.state || '—'}
              {!node.online && <span className="muted"> · так было при последней связи {relTime(node.lastSeen)}</span>}
              {node.online && rn.state === 'running' && rn.startedAt && <span className="muted"> · {fmtSince(rn.startedAt)}</span>}
              {(rn.restarts ?? 0) > 0 && <span className="muted"> · перезапусков: {rn.restarts}</span>}
            </dd>
            <dt>nginx</dt>
            <dd>{STATE_TEXT[rn.proxy || ''] || rn.proxy || 'не найден'}</dd>
            <dt>Образ</dt>
            <dd className="mono">{rn.image || '—'}</dd>
            <dt>Ядро Xray</dt>
            <dd>
              <span className="mono">{rn.core || '—'}</span>
              {rn.customCore && <span className="muted"> · кастомное</span>}
              {withImage && <span className="muted"> · из образа legiz</span>}
            </dd>
            {rn.domain && (
              <>
                <dt>Домен</dt>
                <dd className="mono">{rn.domain}</dd>
              </>
            )}
            {!!node.info.xray?.logBytes && (
              <>
                <dt>Логи Xray</dt>
                <dd>
                  {fmtBytes(node.info.xray.logBytes)} на диске
                  {node.info.xray.rotate ? (
                    <span className="muted" title={node.info.xray.rotate}>
                      {' · '}
                      {node.info.xray.logDays ? `старые сжаты, хранятся до ${count(node.info.xray.logDays, ['дня', 'дней', 'дней'])}` : 'старые убирает logrotate'}
                    </span>
                  ) : (
                    <span className="pt-warn"> · logrotate не настроен, логи растут без предела</span>
                  )}
                </dd>
              </>
            )}
            <dt>Каталог</dt>
            <dd className="mono">
              /opt/{rn.base}
              {rn.stealth && <span className="muted"> · скрытный режим</span>}
            </dd>
            <dt>Кто ставил</dt>
            <dd>{rn.byAgent ? 'агент MRSmith' : 'вручную или другим скриптом'}</dd>
            {rn.docker && (
              <>
                <dt>Docker</dt>
                <dd className="mono">{rn.docker}</dd>
              </>
            )}
          </dl>
        ) : (
          <p className="muted small">
            {rn?.note ||
              'Здесь она не установлена. Если понадобится, агент поставит Docker, nginx с сертификатом из панели и заглушкой, ноду и выбранные дополнения.'}
          </p>
        )}
        {shown && <JobCard job={shown} onLogs={() => jobs.showLogs(shown)} onHide={() => jobs.hide(shown.id)} />}
      </div>
      <InstallWizard node={node} open={wizard} onClose={() => setWizard(false)} onStarted={() => void jobs.reload()} />
      <CoreUpdate node={node} open={coreOpen} onClose={() => setCoreOpen(false)} start={(tag) => jobs.start({ kind: 'core', core: { tag } })} />
    </section>
  )
}

function StepIcon({ status }: { status: JobStep['status'] }) {
  switch (status) {
    case 'ok':
      return <IconCircleCheck size={17} className="step-ok" aria-label="готово" />
    case 'fail':
      return <IconCircleX size={17} className="step-fail" aria-label="ошибка" />
    case 'run':
      return <IconLoader2 size={17} className="spin step-run" aria-label="идёт" />
    case 'skip':
      return <IconPlayerSkipForward size={17} className="muted" aria-label="пропущено" />
    default:
      return <IconCircleDashed size={17} className="muted" aria-label="ждёт" />
  }
}

export function JobCard({ job, onLogs, onHide }: { job: NodeJob; onLogs?: () => void; onHide?: () => void }) {
  const me = useMe()
  const stepsRef = useListMotion<HTMLOListElement>()
  const st = job.state
  const status =
    job.status === 'queued'
      ? 'ждёт агента'
      : job.status === 'running'
        ? 'идёт'
        : job.status === 'done'
          ? `готово ${relTime(st?.finished || job.updatedAt)}`
          : `ошибка ${relTime(st?.finished || job.updatedAt)}`
  return (
    <div className={`job-card job-${job.status}`}>
      <div className="job-head">
        <b>{jobTitle(job)}</b>
        <span className="small muted">
          {status} · начато {dateTime(job.createdAt)}
        </span>
        {onHide && !activeJob(job) && (
          <button type="button" className="btn btn-ghost btn-sm btn-icon job-hide" title="Скрыть: останется в истории заданий" aria-label="Скрыть" onClick={onHide}>
            <IconX size={14} />
          </button>
        )}
      </div>
      {st?.steps?.length ? (
        <ol className="job-steps" ref={stepsRef}>
          {st.steps.map((s) => (
            <li key={s.name} className={`job-step job-step-${s.status}`}>
              <StepIcon status={s.status} />
              <span className="job-step-title">{s.title}</span>
              {s.note && <span className="job-step-note">{s.note}</span>}
            </li>
          ))}
        </ol>
      ) : null}
      {st?.error && (
        <Notice tone="error">{st.error}</Notice>
      )}
      {job.kind === 'logs' && job.status === 'done' && onLogs && (
        <Button size="sm" variant="ghost" icon={<IconFileText size={15} />} onClick={onLogs}>
          Показать логи
        </Button>
      )}
      {job.kind === 'cleanup' && job.status === 'done' && st?.output && <p className="small">{st.output}</p>}
      {job.kind === 'agent' && job.status === 'failed' && /неизвестное задание/.test(st?.error || '') && (
        <div className="stack-s">
          <span className="small">Этот агент ещё не умеет обновляться сам. Один раз обновите его на сервере командой — дальше хватит кнопки:</span>
          <CopyField value={`curl -fsSL ${publicBase(me)}/agent/install.sh | sh`} />
        </div>
      )}
      {job.kind === 'install' && job.status === 'done' && (
        <p className="small muted">
          Нода установлена. Добавьте её в Remnawave: адрес — домен ноды, порт — порт ноды. Сертификат будет продлеваться и раскладываться на неё сам.
        </p>
      )}
    </div>
  )
}

/** "*.example.com" covers one label, as in the panel. */
export function covers(names: string[], host: string) {
  host = host.toLowerCase().replace(/\.$/, '')
  return names.some((n) => {
    n = n.toLowerCase()
    if (n === host) return true
    if (n.startsWith('*.')) {
      const i = host.indexOf('.')
      return i > 0 && host.slice(i + 1) === n.slice(2)
    }
    return false
  })
}

type Form = Required<Omit<InstallSpec, 'panelIps'>> & { panelIpsText: string; customVersion: string }

/** The name for a certificate: the node's own domain when it covers it, else a plain name of it. */
function domainFor(names: string[], nodeDomain?: string) {
  if (nodeDomain && covers(names, nodeDomain)) return nodeDomain
  return names.find((d) => !d.startsWith('*.')) || ''
}

/** The form starts with the settings of the node the agent installed, else with the usual ones. */
function initialForm(o: InstallOptions, node: NodeView): Form {
  const rn = node.info.remnanode
  const was = rn?.setup
  const domain = (was && rn.domain) || node.domain
  // The node's domain picks the certificate; without one, the first.
  const cert = (domain && o.certs.find((c) => covers(c.domains, domain))) || o.certs[0]
  const image = o.images.find((i) => i.id === (was?.image || '')) || o.images[0]
  const listed = !was || image.versions.includes(was.version)
  return {
    domain: cert ? domainFor(cert.domains, domain) : domain || '',
    certId: cert?.id || '',
    image: image.id,
    version: !was ? 'latest' : listed ? was.version : 'other',
    customVersion: was && !listed ? was.version : '',
    nodePort: was?.nodePort || o.settings.nodePort,
    stealth: !!was && !!rn?.stealth,
    baseName: (was && rn?.stealth && rn.base) || o.stealthNames[Math.floor(Math.random() * o.stealthNames.length)],
    stub: was?.stub || 'static',
    template: was?.template && o.templates.includes(was.template) ? was.template : 'random',
    uniquify: was?.template ? !!was.uniquify : true,
    service: was?.service || 'random',
    appPort: was?.appPort || o.defaults.appPort,
    xhttpPath: was?.xhttpPath || o.defaults.xhttpPath,
    grpcPath: was?.grpcPath || o.defaults.grpcPath,
    core: !!was?.core,
    // The same release: a new one may refuse the profile.
    coreTag: was?.core && rn?.customCore ? coreTagOf(rn.core) : '',
    logs: was ? !!was.logs : true,
    logDays: was?.logDays || (was?.logs && node.info.xray?.logDays) || o.defaults.logDays,
    firewall: !!was?.firewall,
    panelIpsText: o.settings.panelIps.join(', '),
    replace: false,
  }
}

/** The install wizard: the questions of remnanode-tools, on one page. */
function InstallWizard({ node, open, onClose, onStarted }: { node: NodeView; open: boolean; onClose: () => void; onStarted: () => void }) {
  const { toast, confirm } = useOverlay()
  const opts = useAsync(() => (open ? api.get<InstallOptions>(`nodes/${node.id}/install`) : Promise.resolve(undefined)), [node.id, open])
  const [f, setF] = useState<Form | null>(null)
  const [busy, setBusy] = useState(false)
  const o = opts.data
  useEffect(() => {
    if (o && open) setF(initialForm(o, node))
    // the form is filled once per opening
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [o, open])
  const set = <K extends keyof Form>(k: K, v: Form[K]) => setF((cur) => (cur ? { ...cur, [k]: v } : cur))
  const cert = o?.certs.find((c) => c.id === f?.certId)
  const certFits = !!cert && !!f && covers(cert.domains, f.domain)
  const base = f?.stealth ? f.baseName : 'remnanode'
  const rn = node.info.remnanode
  // A node the agent did not make is replaced only when the owner says so.
  const foreign = !!rn?.installed && !rn.byAgent
  const version = f?.version === 'other' ? f.customVersion : f?.version
  const image = o?.images.find((i) => i.id === f?.image)
  const legiz = f?.image === 'legiz'
  const names = useMemo(
    () =>
      f && {
        node: base,
        proxy: `${base}-proxy`,
        image: f.stealth ? `${base}:stable` : `${image?.image}:${version || 'latest'}`,
        dir: `/opt/${base}`,
      },
    [f, base, version, image],
  )

  const submit = async () => {
    if (!f || !o) return
    if (f.firewall && !f.panelIpsText.trim()) {
      const ok = await confirm({
        title: 'Открыть порт ноды всем?',
        body: `IP панели не указан: порт ${f.nodePort} будет доступен для всего интернета.`,
        confirm: 'Открыть всем',
        danger: true,
      })
      if (!ok) return
    }
    setBusy(true)
    try {
      const install = {
        domain: f.domain,
        certId: f.certId,
        image: f.image,
        version,
        nodePort: Number(f.nodePort),
        stealth: f.stealth,
        baseName: f.stealth ? f.baseName : '',
        stub: f.stub,
        template: f.template,
        uniquify: f.uniquify,
        service: f.service,
        appPort: Number(f.appPort),
        xhttpPath: f.xhttpPath,
        grpcPath: f.grpcPath,
        core: f.core && !legiz,
        coreTag: f.coreTag,
        logs: f.logs,
        logDays: Number(f.logDays),
        firewall: f.firewall,
        panelIpsText: f.panelIpsText,
        replace: foreign && f.replace,
      }
      await api.post(`nodes/${node.id}/jobs`, { kind: 'install', install })
      toast('Установка началась: агент заберёт задание за пару секунд')
      onStarted()
      onClose()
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
      title={`Установка Remnanode на ${node.name}`}
      wide
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button
            variant="primary"
            icon={<IconRocket size={16} />}
            busy={busy}
            disabled={!f || !o?.settings.secretKeySet || !certFits || !node.online || (foreign && !(f.replace && rn?.canReplace))}
            onClick={submit}
          >
            Установить
          </Button>
        </>
      }
    >
      {opts.error && <Notice tone="error">{opts.error.message}</Notice>}
      {!o || !f ? (
        <Loading />
      ) : (
        <div className="wiz">
          {!o.settings.secretKeySet && (
            <Notice tone="warn">
              Нет SECRET_KEY: сохраните его в <Link to="/settings?tab=nodes">«Настройках»</Link> (Remnawave → Ноды → Добавить ноду).
            </Notice>
          )}
          {rn?.installed && !foreign && (
            <Notice tone="warn">
              На ноде уже есть Remnanode{rn.base && rn.base !== base ? ` (${rn.base})` : ''}:{' '}
              {rn.base && rn.base !== base ? 'новая встанет вместо неё' : 'конфиги перезапишутся, контейнеры перезапустятся'}, клиенты переподключатся.
              {rn.setup && ' Поля ниже заполнены её нынешними настройками.'}
              {rn.setup?.stub === 'static' && !rn.setup.template && ' Какой у неё шаблон сайта, неизвестно: выберите его, иначе он сменится на случайный.'}
            </Notice>
          )}
          {foreign &&
            (rn.canReplace ? (
              <div className="wiz-replace">
                <Notice tone="warn">
                  На ноде уже стоит Remnanode, её ставил не агент{rn.image ? <> (<span className="mono">{rn.image}</span>)</> : ''}.
                </Notice>
                <Switch
                  checked={f.replace}
                  onChange={(v) => set('replace', v)}
                  label="Заменить её"
                  hint="Прежняя остановится, клиенты отключатся на пару минут. Её папка останется в /opt копией с пометкой .old. Если установка не удастся, агент вернёт прежнюю ноду"
                />
              </div>
            ) : (
              <Notice tone="warn">
                На ноде уже стоит Remnanode, её ставил не агент. Заменить её умеет агент 1.1.3: сначала обновите агента.
              </Notice>
            ))}

          <fieldset className="wiz-section">
            <legend>Домен и сертификат</legend>
            {o.certs.length === 0 ? (
              <Notice>
                Нет выпущенных сертификатов. Выпустите сертификат на домен ноды в <Link to="/infra/certs">«Сертификатах»</Link> — дальше панель будет
                сама продлевать его и раскладывать на ноду.
              </Notice>
            ) : (
              <div className="wiz-grid">
                <Field
                  label="Домен ноды"
                  hint={
                    node.domain && f.domain === node.domain
                      ? `из блока «Домен»: A-запись на ${node.domainIp}`
                      : node.domain
                        ? `домен ноды — ${node.domain}; другое имя должно само указывать на сервер`
                        : 'назначьте домен на вкладке «Сертификаты» — панель сама сделает A-запись'
                  }
                  error={
                    !f.domain && cert?.domains.every((d) => d.startsWith('*.'))
                      ? `сертификат на ${cert.domains.join(', ')}: впишите поддомен или назначьте домен ноды`
                      : f.domain && cert && !certFits
                        ? `сертификат «${cert.name}» не на этот домен`
                        : undefined
                  }
                >
                  {(id) => (
                    <Input id={id} mono value={f.domain} onChange={(e) => set('domain', e.target.value.trim())} placeholder="de.example.com" />
                  )}
                </Field>
                <Field
                  label="Сертификат"
                  hint={cert ? `${cert.domains.join(', ')} · до ${dateTime(cert.notAfter)}${cert.staging ? ' · тестовый' : ''}` : undefined}
                >
                  {(id) => (
                    <Select
                      id={id}
                      value={f.certId}
                      onChange={(e) => {
                        const next = o.certs.find((c) => c.id === e.target.value)
                        set('certId', e.target.value)
                        // A certificate for another name brings its name along.
                        if (next && !(f.domain && covers(next.domains, f.domain))) set('domain', domainFor(next.domains, node.domain))
                      }}
                    >
                      {o.certs.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name}
                          {` (${c.domains.join(', ')})`}
                          {f.domain && !covers(c.domains, f.domain) ? ' — не на этот домен' : ''}
                        </option>
                      ))}
                    </Select>
                  )}
                </Field>
              </div>
            )}
          </fieldset>

          <fieldset className="wiz-section">
            <legend>Нода</legend>
            <Field
              label="Образ"
              hint={
                legiz
                  ? `github.com/${o.repos.legiz}: обычная нода, в которую уже встроено ядро ${o.repos.core.split('/')[0]} с поддержкой smux`
                  : node.info.nodeImages?.includes('legiz')
                    ? undefined
                    : 'legiz умеет ставить агент 1.2.7: обновите агента'
              }
            >
              {(id) => (
                <Select id={id} value={f.image} onChange={(e) => setF({ ...f, image: e.target.value, version: 'latest', customVersion: '' })}>
                  {o.images.map((i) => (
                    <option key={i.id} value={i.id} disabled={!!i.id && !node.info.nodeImages?.includes(i.id)}>
                      {i.id ? `${i.id} (${i.image})` : `${i.image} — официальный`}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <div className="wiz-grid">
              <Field
                label="Версия образа"
                hint={
                  version !== 'latest'
                    ? `закреплённая версия не обновляется сама${legiz ? '; в теге версия ноды и версия ядра' : ''}`
                    : legiz
                      ? 'кнопка «Обновить» обновит ноду вместе с ядром; новое ядро может не принять профиль'
                      : 'стабильная, рекомендуется; обновляется кнопкой «Обновить»'
                }
              >
                {(id) => (
                  <Select id={id} value={f.version} onChange={(e) => set('version', e.target.value)}>
                    {image?.versions.map((v) => (
                      <option key={v} value={v}>
                        {v}
                      </option>
                    ))}
                    <option value="other">Другая версия…</option>
                  </Select>
                )}
              </Field>
              {f.version === 'other' ? (
                <Field label="Тег образа" hint={legiz ? 'например v3.4.6-26.12.23-1733' : 'например 3.5.0 или dev'}>
                  {(id) => <Input id={id} mono value={f.customVersion} onChange={(e) => set('customVersion', e.target.value.trim())} />}
                </Field>
              ) : (
                <Field label="Порт ноды" hint="API ноды для панели Remnawave">
                  {(id) => (
                    <Input
                      id={id}
                      mono
                      type="number"
                      min={1}
                      max={65535}
                      value={f.nodePort}
                      onChange={(e) => set('nodePort', Number(e.target.value))}
                    />
                  )}
                </Field>
              )}
              {f.version === 'other' && (
                <Field label="Порт ноды" hint="API ноды для панели Remnawave">
                  {(id) => (
                    <Input
                      id={id}
                      mono
                      type="number"
                      min={1}
                      max={65535}
                      value={f.nodePort}
                      onChange={(e) => set('nodePort', Number(e.target.value))}
                    />
                  )}
                </Field>
              )}
            </div>
          </fieldset>

          <fieldset className="wiz-section">
            <legend>Скрытный режим</legend>
            <Switch
              checked={f.stealth}
              onChange={(v) => set('stealth', v)}
              label="Маскировка от хостера"
              hint="Нейтральные имена контейнеров и каталогов, образ переклеивается на локальный тег. Это обфускация, а не невидимость: docker inspect, порты и трафик всё равно видны."
            />
            {f.stealth && (
              <Field label="Базовое имя" hint="строчные латинские буквы, цифры и дефис">
                {(id) => <Input id={id} mono value={f.baseName} onChange={(e) => set('baseName', e.target.value.trim().toLowerCase())} />}
              </Field>
            )}
            {names && (
              <p className="small muted">
                Контейнеры <span className="mono">{names.node}</span> и <span className="mono">{names.proxy}</span>, образ{' '}
                <span className="mono">{names.image}</span>, каталог <span className="mono">{names.dir}</span>.
              </p>
            )}
          </fieldset>

          <fieldset className="wiz-section">
            <legend>Заглушка сайта</legend>
            <p className="small muted">Это увидит случайный посетитель, открывший домен в браузере.</p>
            <Segmented
              label="Тип заглушки"
              value={f.stub}
              onChange={(v) => set('stub', v)}
              options={[
                { value: 'static', label: 'Шаблон сайта' },
                { value: 'service', label: 'Docker-сервис' },
                { value: 'none', label: 'Без заглушки' },
              ]}
            />
            {f.stub === 'static' && (
              <Field label="Шаблон" hint={o.templatesError || `из github.com/${o.repos.templates}`}>
                {(id) => (
                  <Select id={id} value={f.template} onChange={(e) => set('template', e.target.value)}>
                    <option value="random">Случайный</option>
                    {o.templates.map((t) => (
                      <option key={t} value={t}>
                        {t}
                      </option>
                    ))}
                  </Select>
                )}
              </Field>
            )}
            {f.stub === 'static' && (
              <Switch
                checked={f.uniquify}
                onChange={(v) => set('uniquify', v)}
                label="Уникализировать шаблон"
                hint="Свои имена классов, id и CSS-переменных, случайные метки в файлах: копия не совпадёт с исходником по отпечаткам. Вид страницы не меняется."
              />
            )}
            {f.stub === 'service' && (
              <div className="wiz-grid">
                <Field label="Сервис" hint="стоит за nginx, наружу не открыт">
                  {(id) => (
                    <Select id={id} value={f.service} onChange={(e) => set('service', e.target.value)}>
                      <option value="random">Случайный</option>
                      {o.services.map((s) => (
                        <option key={s.name} value={s.name}>
                          {s.name} — {s.note}
                        </option>
                      ))}
                    </Select>
                  )}
                </Field>
                <Field label="Локальный порт сервиса" hint="только на 127.0.0.1">
                  {(id) => (
                    <Input
                      id={id}
                      mono
                      type="number"
                      min={1}
                      max={65535}
                      value={f.appPort}
                      onChange={(e) => set('appPort', Number(e.target.value))}
                    />
                  )}
                </Field>
              </div>
            )}
            {f.stub === 'none' && <p className="small muted">На главной странице домена nginx будет отвечать 401.</p>}
          </fieldset>

          <fieldset className="wiz-section">
            <legend>Транспорт</legend>
            <div className="wiz-grid">
              <Field label="XHTTP location path">
                {(id) => <Input id={id} mono value={f.xhttpPath} onChange={(e) => set('xhttpPath', e.target.value.trim())} />}
              </Field>
              <Field label="gRPC service name / path">
                {(id) => <Input id={id} mono value={f.grpcPath} onChange={(e) => set('grpcPath', e.target.value.trim())} />}
              </Field>
            </div>
          </fieldset>

          <fieldset className="wiz-section">
            <legend>Дополнительно</legend>
            <Switch
              checked={f.core && !legiz}
              disabled={legiz}
              onChange={(v) => set('core', v)}
              label={`Кастомное ядро Xray (${o.repos.core.split('/')[0]})`}
              hint={
                legiz
                  ? 'Уже встроено в образ legiz.'
                  : `Бинарник из github.com/${o.repos.core} с проверкой SHA-256, подменяется томом в контейнере ноды.`
              }
            />
            {f.core && !legiz && <CoreField tags={o.coreTags} value={f.coreTag} current={coreTagOf(rn?.core)} onChange={(t) => set('coreTag', t)} />}
            <Switch
              checked={f.logs}
              onChange={(v) => set('logs', v)}
              label="Логи Xray и logrotate"
              hint="access и error логи на сервере с ротацией. Нужны для «Логов Xray», карты и мониторинга."
            />
            {f.logs && (
              <Field label="Хранить логи, дней">
                {(id) => (
                  <Input id={id} mono type="number" min={1} max={3650} value={f.logDays} onChange={(e) => set('logDays', Number(e.target.value))} />
                )}
              </Field>
            )}
            <Switch
              checked={f.firewall}
              onChange={(v) => set('firewall', v)}
              label="Firewall (ufw)"
              hint={`Открыты SSH (порты найдёт агент), 80, 443, а порт ${f.nodePort} — только для IP панели Remnawave. Остальные входящие порты закроются.`}
            />
            {f.firewall && (
              <Field label="IP панели Remnawave" hint="через запятую, можно сети 1.2.3.0/24; взяты из «Настроек нод»">
                {(id) => <Textarea id={id} rows={2} value={f.panelIpsText} onChange={(e) => set('panelIpsText', e.target.value)} />}
              </Field>
            )}
          </fieldset>
        </div>
      )}
    </Modal>
  )
}

/** The protection of a node: on or off, and how it stands. */
export function ProtectCard({ node, onChanged }: { node: NodeView; onChanged: () => void }) {
  const { toast } = useOverlay()
  const [busy, setBusy] = useState(false)
  const g = node.info.guard
  const manage = node.info.mode === 'manage'
  const toggle = async (on: boolean) => {
    setBusy(true)
    try {
      await api.put(`nodes/${node.id}/protect`, { on })
      onChanged()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  let text = node.protect ? 'ждёт агента' : 'выключена'
  if (g?.foreign) text = 'стоит защита другого скрипта: панель её не трогает'
  else if (node.protect && g?.error) text = g.error
  else if (node.protect && g?.pending) text = 'применяется, ждёт подтверждения связи…'
  else if (node.protect && g?.applied) text = 'действует'
  else if (!node.protect && g?.managed) text = 'снимается…'
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Защита nftables</h2>
          <p>{text}</p>
        </div>
        <div className="row-flex">
          <Switch checked={!!node.protect} disabled={!manage || busy || !!g?.foreign} onChange={toggle} label={node.protect ? 'Включена' : 'Выключена'} />
          <Link to="/infra/protect" className="small">
            Профиль и блок-листы
          </Link>
        </div>
      </div>
    </section>
  )
}
