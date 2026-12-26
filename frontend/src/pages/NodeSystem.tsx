import { type ReactNode, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconAdjustmentsHorizontal, IconArrowBackUp, IconBrush, IconKey, IconNetworkOff, IconRefreshAlert } from '@tabler/icons-react'
import { fmtNum, relTime } from '../lib/format'
import type { IPv6Status, MemoryStatus, NodeView, OptimizePlan, SSHStatus, SystemStatus } from '../lib/types'
import { Button, Field, Input, Notice, Select, Switch, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { PlanNotes, PlanTable } from './NodeProbe'
import { JobCard, type NodeJobs } from './NodeRemnanode'

/** PermitRootLogin in words ("without-password" is how older sshd -T prints prohibit-password). */
const ROOT_LOGIN: Record<string, string> = {
  yes: 'root входит и по паролю',
  'prohibit-password': 'root только по ключу',
  'without-password': 'root только по ключу',
  'forced-commands-only': 'root только для команд',
  no: 'root не входит',
}

/** The address to try SSH on: a public one of the server, not the tunnel the agent may use. */
const publicIP = (n: NodeView) => n.info.addrs?.[0] || n.ip

/** Server tuning as in remnanode-tools: optimization, SSH, security updates. */
export function SystemPanel({ node, jobs, only }: { node: NodeView; jobs: NodeJobs; /** One block of it, where the rest is beside the point. */ only?: 'memory' | 'optimize' }) {
  const { confirm } = useOverlay()
  const sys = node.info.system
  const manage = node.info.mode === 'manage'
  const can = manage && node.online && !jobs.busy && !!sys
  const shown = jobs.shown('system')
  const [optimize, setOptimize] = useState(false)
  const [ssh, setSSH] = useState(false)
  const [cleanup, setCleanup] = useState(false)

  const rollbackOpt = async () => {
    const ok = await confirm({
      title: 'Откатить оптимизацию?',
      body: 'Параметры ядра вернутся к значениям до первого применения, файлы агента уберутся. Перезагрузка не нужна. Своп-файл, если его делал агент, удалится.',
      confirm: 'Откатить',
      danger: true,
    })
    if (ok) await jobs.start({ kind: 'optimize', optimize: { rollback: true } })
  }
  const rollbackSSH = async () => {
    const ok = await confirm({
      title: 'Убрать настройки SSH?',
      body: 'Файл агента в sshd_config.d удалится: вернутся системные лимиты, вход по паролю (если он был) и системный порт SSH — обычно 22. Порт откроется в ufw сам.',
      confirm: 'Убрать',
      danger: true,
    })
    if (ok) await jobs.start({ kind: 'ssh', ssh: { rollback: true } })
  }
  const ipv6 = async (off: boolean) => {
    const ok = await confirm({
      title: off ? 'Выключить IPv6?' : 'Включить IPv6?',
      body: off
        ? 'IPv6 выключится сразу и останется выключенным после перезагрузки, внутренний адрес ::1 продолжит работать. Сначала агент проверит IPv4 и связь с панелью. Если у домена ноды есть запись AAAA, удалите её. SSH, открытый по IPv6, оборвётся.'
        : 'Агент снимет запреты и вернёт настройки сети из копии. Адреса, прописанные вручную, появятся после перезагрузки.',
      confirm: off ? 'Выключить' : 'Включить',
      danger: off,
    })
    if (ok) await jobs.start({ kind: 'ipv6', ipv6: { off } })
  }
  const updates = async (off: boolean) => {
    const os = sys?.updates === 'os'
    const ok = await confirm({
      title: off ? 'Выключить автообновления?' : os ? 'Исключить Docker из автообновлений?' : 'Включить автообновления безопасности?',
      body: off
        ? 'Сервер перестанет сам ставить патчи безопасности; списки пакетов продолжат обновляться.'
        : 'Сервер будет сам ставить патчи безопасности (unattended-upgrades). Docker и containerd исключены, чтобы нода не перезапускалась сама; перезагрузок не будет — панель покажет, когда она нужна.',
      confirm: off ? 'Выключить' : os ? 'Применить' : 'Включить',
      danger: off,
    })
    if (ok) await jobs.start({ kind: 'updates', updates: { off } })
  }

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>{only === 'memory' ? 'Память и очистка' : only ? 'Оптимизация' : 'Система'}</h2>
          {!only && <p>Оптимизация сети, IPv6, SSH и обновления</p>}
        </div>
      </div>
      {!sys ? (
        <div className="panel-body small muted">Агент этой версии не сообщает о настройках сервера: обновите его.</div>
      ) : (
        <div className="dns-list">
          {sys.memory && only !== 'optimize' && (
            <MemoryRow mem={sys.memory} untuned={!!sys.crowdsecUntuned}>
              <Button size="sm" icon={<IconBrush size={15} />} disabled={!can} onClick={() => setCleanup(true)}>
                Очистка
              </Button>
            </MemoryRow>
          )}
          {only !== 'memory' && (
            <OptimizeRow sys={sys}>
              <Button size="sm" icon={<IconAdjustmentsHorizontal size={15} />} disabled={!can || sys.optForeign} onClick={() => setOptimize(true)}>
                {sys.optimized ? 'Применить заново' : 'Оптимизировать'}
              </Button>
              {sys.optimized && (
                <Button size="sm" variant="ghost" icon={<IconArrowBackUp size={15} />} disabled={!can} onClick={rollbackOpt}>
                  Откатить
                </Button>
              )}
            </OptimizeRow>
          )}
          {!only && (
            <>
              <IPv6Row v6={sys.ipv6} disabled={!can} onSwitch={ipv6} />
              <SSHRow ssh={sys.ssh}>
                <Button
                  size="sm"
                  icon={<IconKey size={15} />}
                  disabled={!can || !sys.ssh || sys.ssh.foreign || sys.ssh.noInclude}
                  onClick={() => setSSH(true)}
                >
                  Настроить
                </Button>
                {sys.ssh?.hardened && (
                  <Button size="sm" variant="ghost" icon={<IconArrowBackUp size={15} />} disabled={!can} onClick={rollbackSSH}>
                    Убрать
                  </Button>
                )}
              </SSHRow>
              {sys.ssh && (sys.ssh.managedPorts?.length ?? 0) > 1 && <ClosePorts ssh={sys.ssh} ip={publicIP(node)} disabled={!can} jobs={jobs} />}
              <UpdatesRow sys={sys} node={node}>
                {sys.updates !== 'agent' && (
                  <Button size="sm" icon={<IconRefreshAlert size={15} />} disabled={!can} onClick={() => updates(false)}>
                    {sys.updates === 'os' ? 'Исключить Docker' : 'Включить'}
                  </Button>
                )}
                {sys.updates && (
                  <Button size="sm" variant="ghost" disabled={!can} onClick={() => updates(true)}>
                    Выключить
                  </Button>
                )}
              </UpdatesRow>
            </>
          )}
        </div>
      )}
      {shown && (
        <div className="panel-body">
          <JobCard job={shown} onHide={() => jobs.hide(shown.id)} />
        </div>
      )}
      {/* Mounted on open, so each opening starts from the server as it is now. */}
      {sys && optimize && <OptimizeDialog open node={node} sys={sys} jobs={jobs} onClose={() => setOptimize(false)} />}
      {sys && ssh && <SSHDialog open node={node} ssh={sys.ssh} jobs={jobs} onClose={() => setSSH(false)} />}
      {sys && cleanup && <CleanupDialog node={node} jobs={jobs} onClose={() => setCleanup(false)} />}
    </section>
  )
}

type Tone = 'ok' | 'warn' | 'error' | 'muted'

function Row({ title, tone, state, more, actions }: { title: string; tone: Tone; state: string; more?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="sys-row">
      <div className="sys-main">
        <b>{title}</b>
        <span className={`small pt-${tone}`}>{state}</span>
        {more && <div className="small muted">{more}</div>}
      </div>
      {actions && <div className="sys-actions">{actions}</div>}
    </div>
  )
}

function OptimizeRow({ sys, children }: { sys: SystemStatus; children: ReactNode }) {
  const t = 'Оптимизация сети и ядра'
  const now = [sys.congestion, sys.qdisc].filter(Boolean).join(' + ')
  if (sys.optForeign) return <Row title={t} tone="warn" state="стоит оптимизация другого скрипта: откатите её там же, чтобы управляла панель" />
  if (!sys.optimized)
    return (
      <Row
        title={t}
        tone="muted"
        state={`не применена${now ? ` · сейчас ${now}` : ''}`}
        more={sys.container ? `Контейнер ${sys.virt}: ядро общее с хостом, часть параметров не применится.` : undefined}
        actions={children}
      />
    )
  const full = sys.sysctlOk === sys.sysctlTotal
  const kept = sys.kept
  return (
    <Row
      title={t}
      tone={full ? 'ok' : 'warn'}
      state={`применена · sysctl ${sys.sysctlOk} из ${sys.sysctlTotal} · ${now}${sys.rps ? ' · RPS' : ''}`}
      more={
        <>
          {!full && sys.sysctlBad && (
            <>
              Не применилось или перебито другим файлом в /etc/sysctl.d
              {sys.container ? ' (в контейнере это нормально: ключи принадлежат ядру хоста)' : ''}:
              <span className="mono sys-bad">{sys.sysctlBad.join('\n')}</span>
            </>
          )}
          {kept && !kept.fixed && `Проверено после перезагрузки ${relTime(kept.at)}: ничего не сбросилось`}
          {kept?.fixed && (
            <>
              После перезагрузки сбросилось, агент вернул {relTime(kept.at)}:
              <span className="mono sys-bad">{kept.fixed.join('\n')}</span>
            </>
          )}
        </>
      }
      actions={children}
    />
  )
}

function IPv6Row({ v6, disabled, onSwitch }: { v6?: IPv6Status; disabled: boolean; onSwitch: (off: boolean) => void }) {
  if (!v6) return <Row title="IPv6" tone="muted" state="нет данных: обновите агента" />
  const live = v6.live?.join(', ')
  if (v6.foreign)
    return (
      <Row
        title="IPv6"
        tone={v6.state === 'off' ? 'ok' : 'warn'}
        state={v6.state === 'partial' ? `выключал другой скрипт, но он снова работает на ${live}` : 'выключен другим скриптом'}
        more="Включить обратно можно там же, где выключали."
      />
    )
  const wrong = [
    v6.broken && 'В /etc/network/interfaces остался inet6: после перезагрузки упадёт networking.service.',
    v6.noLoopback && 'Нет внутреннего адреса ::1: службы, которым он нужен, не запустятся.',
    v6.state === 'off' && !v6.ours && 'Выключал не агент: после перезагрузки IPv6 может включиться снова.',
    v6.state === 'kernel' && 'Включить можно только на сервере: убрать параметр из /etc/default/grub, выполнить update-grub и перезагрузить.',
  ].filter(Boolean)
  const state = {
    on: `включён${v6.addrs?.length ? ` · ${v6.addrs.join(', ')}` : ' · внешнего адреса нет'}`,
    off: v6.ours ? 'выключен, после перезагрузки не включится' : 'выключен',
    partial: v6.ours ? `снова включился на ${live}: агент выключит его за 5 минут` : `выключен не до конца: работает на ${live}`,
    kernel: 'выключен в ядре (ipv6.disable=1)',
  }[v6.state]
  const fix = v6.state !== 'on' && (v6.broken || (!v6.ours && v6.state !== 'kernel'))
  return (
    <Row
      title="IPv6"
      tone={v6.state === 'on' ? 'muted' : wrong.length || v6.state === 'partial' ? 'warn' : 'ok'}
      state={state}
      more={wrong.length ? wrong.map((w) => <div key={String(w)}>{w}</div>) : undefined}
      actions={
        <>
          {(v6.state === 'on' || fix) && (
            <Button size="sm" icon={<IconNetworkOff size={15} />} disabled={disabled} onClick={() => onSwitch(true)}>
              {fix ? 'Исправить' : 'Выключить'}
            </Button>
          )}
          {v6.state !== 'on' && v6.state !== 'kernel' && (
            <Button size="sm" variant="ghost" disabled={disabled} onClick={() => onSwitch(false)}>
              Включить
            </Button>
          )}
        </>
      }
    />
  )
}

function SSHRow({ ssh, children }: { ssh?: SSHStatus; children: ReactNode }) {
  if (!ssh) return <Row title="SSH" tone="muted" state="нет данных" />
  if (ssh.foreign) return <Row title="SSH" tone="warn" state="укреплён другим скриптом: снимите его настройки там же, чтобы управляла панель" />
  if (ssh.noInclude)
    return <Row title="SSH" tone="error" state="sshd_config не подключает sshd_config.d: настроить без правки основного файла нельзя" />
  if (ssh.note) return <Row title="SSH" tone="error" state={ssh.note} />
  const ports = ssh.ports?.join(', ') || '22'
  const state = `${ssh.ports && ssh.ports.length > 1 ? 'порты' : 'порт'} ${ports} · ${ssh.passwordAuth ? 'вход по паролю разрешён' : 'только по ключу'} · ${ROOT_LOGIN[ssh.rootLogin || ''] || `root: ${ssh.rootLogin || '—'}`}`
  return (
    <Row
      title="SSH"
      tone={ssh.hardened ? 'ok' : 'muted'}
      state={`${ssh.hardened ? 'укреплён' : 'системные настройки'} · ${state}`}
      more={
        <>
          {ssh.keyUsers?.length ? `Ключи есть у: ${ssh.keyUsers.join(', ')}` : 'SSH-ключей нет ни у root, ни у пользователей'}
          {ssh.portsFrom && ` · порт задан в ${ssh.portsFrom}`}
        </>
      }
      actions={children}
    />
  )
}

/** Process names as the kernel keeps them (15 letters) in words. */
export const PROC_NAME: Record<string, string> = {
  crowdsec: 'CrowdSec',
  'crowdsec-firewa': 'bouncer CrowdSec',
  'rw-node': 'Remnanode',
  xray: 'Xray',
  dockerd: 'Docker',
  containerd: 'containerd',
  'containerd-shim': 'обвязка контейнеров',
  'mrsmith-agent': 'агент MRSmith',
  'systemd-journal': 'журнал systemd',
  'unattended-upgr': 'автообновления',
  'sshd-session': 'сеансы SSH',
  'systemd-resolve': 'DNS systemd',
}

const mbOf = (b: number) => `${fmtNum(Math.round(b / 1048576))} МБ`

function MemoryRow({ mem, untuned, children }: { mem: MemoryStatus; untuned: boolean; children: ReactNode }) {
  const used = mem.total - mem.available
  const cs = mem.top?.find((p) => p.name === 'crowdsec')
  return (
    <Row
      title="Память"
      tone={used / mem.total > 0.9 ? 'warn' : 'muted'}
      state={`занято ${mbOf(used)} из ${mbOf(mem.total)} · ещё ${mbOf(mem.cache)} — кэш файлов, ядро отдаёт его программам само`}
      more={
        <>
          {mem.top && mem.top.length > 0 && (
            <span className="sys-procs">
              {mem.top.slice(0, 6).map((p) => (
                <span key={p.name}>
                  {PROC_NAME[p.name] || p.name} <b>{mbOf(p.rss)}</b>
                  {p.n > 1 && <span className="muted"> ×{p.n}</span>}
                </span>
              ))}
            </span>
          )}
          {untuned && cs && (
            <span className="pt-warn line">
              CrowdSec без настройки для маленькой ноды: RE2 держит около 200 МБ, а на одном ядре флуд в логах разбирается минутами. «Оптимизировать»
              исправит это без потери защиты.
            </span>
          )}
        </>
      }
      actions={children}
    />
  )
}

function CleanupDialog({ node, jobs, onClose }: { node: NodeView; jobs: NodeJobs; onClose: () => void }) {
  const [packages, setPackages] = useState(true)
  const [docker, setDocker] = useState(true)
  const [caches, setCaches] = useState(false)
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'cleanup', cleanup: { packages, docker, caches } })
    setBusy(false)
    if (ok) onClose()
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={`Очистка ${node.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconBrush size={16} />} busy={busy} onClick={submit}>
            Очистить
          </Button>
        </>
      }
    >
      <div className="stack">
        <dl className="facts">
          <dt>Пакеты</dt>
          <dd>скачанные установщики apt (apt-get clean)</dd>
          <dt>Журнал</dt>
          <dd>записи systemd старше недели</dd>
          <dt>Логи</dt>
          <dd>архивы старше недели; логи ноды не трогаются — у них свой срок</dd>
          <dt>Временные</dt>
          <dd>по правилам системы: /tmp старше 10 дней, /var/tmp старше 30 дней</dd>
        </dl>
        <Switch
          checked={packages}
          onChange={setPackages}
          label="Ненужные пакеты и старые ядра"
          hint="apt autoremove --purge: то, что ставилось как зависимость и больше не нужно; работающее ядро не удаляется"
        />
        <Switch
          checked={docker}
          onChange={setDocker}
          label="Неиспользуемые образы Docker"
          hint="образы, которые не нужны ни одному контейнеру, и кэш сборки"
        />
        <Switch
          checked={caches}
          onChange={setCaches}
          label="Сбросить кэш файлов в памяти"
          hint="занятая память в панели считается без кэша, поэтому цифра почти не изменится: ядро и так отдаёт кэш программам. Полезно, чтобы увидеть, сколько свободно на самом деле"
        />
      </div>
    </Modal>
  )
}

function UpdatesRow({ sys, node, children }: { sys: SystemStatus; node: NodeView; children: ReactNode }) {
  const pk = node.info.packages
  const state =
    sys.updates === 'agent'
      ? 'включены: Docker не обновляется сам, без перезагрузок'
      : sys.updates === 'os'
        ? 'включены в системе (так собран образ); Docker может обновиться сам'
        : 'выключены'
  return (
    <Row
      title="Автообновления безопасности"
      tone={sys.updates ? 'ok' : 'muted'}
      state={state}
      more={
        sys.rebootRequired || pk?.total ? (
          <>
            {sys.rebootRequired && <div className="pt-warn">Нужна перезагрузка: обновилось ядро или системные библиотеки.</div>}
            {!!pk?.total && (
              <div>
                Ждут установки: {pk.total}
                {!!pk.security && <span className="pt-error">, для безопасности {pk.security}</span>}. <Link to={`/infra/nodes/${node.id}?tab=updates`}>Список во вкладке «Обновления»</Link>
              </div>
            )}
          </>
        ) : undefined
      }
      actions={children}
    />
  )
}

/** Step 2 of a port move: keep one port once the owner logged in on it. */
function ClosePorts({ ssh, ip, disabled, jobs }: { ssh: SSHStatus; ip?: string; disabled: boolean; jobs: NodeJobs }) {
  const { confirm } = useOverlay()
  const ports = ssh.managedPorts || []
  const [keep, setKeep] = useState(String([...ports].reverse().find((p) => p !== 22) ?? ports[ports.length - 1]))
  const close = async () => {
    const gone = ports.filter((p) => String(p) !== keep)
    const ok = await confirm({
      title: `Оставить только порт ${keep}?`,
      body: `Порт ${gone.join(', ')} закроется в sshd и ufw. Убедитесь, что вход по порту ${keep} работает в новом окне — иначе доступ останется только через консоль хостера.`,
      confirm: `Закрыть ${gone.join(', ')}`,
      danger: true,
    })
    if (ok) await jobs.start({ kind: 'ssh', ssh: { keyOnly: !ssh.passwordAuth, ports: [Number(keep)] } })
  }
  return (
    <div className="sys-row sys-note">
      <Notice tone="warn">
        SSH слушает несколько портов: {ports.join(', ')}. Проверьте вход по новому в отдельном окне
        {ip ? (
          <>
            {' '}
            (
            <span className="mono">
              ssh -p {keep} root@{ip}
            </span>
            )
          </>
        ) : null}
        , потом оставьте один.
        <div className="row-flex mt-xs">
          <Select className="select sys-keep" value={keep} onChange={(e) => setKeep(e.target.value)} aria-label="Какой порт оставить">
            {ports.map((p) => (
              <option key={p} value={p}>
                оставить {p}
              </option>
            ))}
          </Select>
          <Button size="sm" disabled={disabled} onClick={close}>
            Закрыть остальные
          </Button>
        </div>
      </Notice>
    </div>
  )
}

function planFacts(p: OptimizePlan) {
  return [
    ['Защита ядра', 'syncookies, rp_filter=2, без redirect и source-route'],
    ['Лимиты', 'nofile 1 048 576 (systemd и limits.conf)'],
    ['Журнал', `systemd-journald не больше ${p.journalMb} МБ`],
    ['Сбой ядра', 'автоперезагрузка через 10 с'],
    ...(p.rps ? [['RPS', 'раскидать входящие пакеты по всем ядрам']] : []),
  ]
}

function OptimizeDialog({
  open,
  node,
  sys,
  jobs,
  onClose,
}: {
  open: boolean
  node: NodeView
  sys: SystemStatus
  jobs: NodeJobs
  onClose: () => void
}) {
  const p = sys.plan
  const [swap, setSwap] = useState(true)
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'optimize', optimize: { swap: !!p?.swapMb && swap } })
    setBusy(false)
    if (ok) onClose()
  }
  const tier = ['', 'до 1 ГБ', '1–2,5 ГБ', '2,5–8 ГБ', 'больше 8 ГБ'][p?.tier || 0]
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`Оптимизация ${node.name}`}
      wide
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} disabled={!p} onClick={submit}>
            Применить
          </Button>
        </>
      }
    >
      {p && (
        <div className="stack">
          <p className="small muted">
            RAM {fmtNum(p.memMb)} МБ — уровень {p.tier} ({tier}), ядер {node.info.cpus}, виртуализация {sys.virt || '—'}. Значения до первого
            применения сохраняются: откат вернёт их без перезагрузки.
          </p>
          {!sys.probe && sys.now && (
            <Notice>Значения подобраны только по памяти. Сделайте сначала проверку сервера на вкладке «Проверка» — подбор учтёт канал, задержку клиентов и счётчики ядра.</Notice>
          )}
          <PlanTable plan={p} now={sys.now} />
          <PlanNotes plan={p} />
          {sys.container && (
            <Notice tone="warn">Контейнер ({sys.virt}): ядро общее с хостом, часть параметров не применится — панель покажет какие.</Notice>
          )}
          <dl className="facts">
            {planFacts(p).map(([k, v]) => (
              <div key={k} className="contents">
                <dt>{k}</dt>
                <dd>{v}</dd>
              </div>
            ))}
          </dl>
          {!!p.swapMb && (
            <Switch
              checked={swap}
              onChange={setSwap}
              label={`Создать своп-файл ${p.swapMb / 1024} ГБ`}
              hint={`Свопа нет, а RAM всего ${fmtNum(p.memMb)} МБ: при всплеске нагрузки ядро начнёт убивать процессы`}
            />
          )}
        </div>
      )}
    </Modal>
  )
}

function SSHDialog({ open, node, ssh, jobs, onClose }: { open: boolean; node: NodeView; ssh?: SSHStatus; jobs: NodeJobs; onClose: () => void }) {
  const keys = ssh?.keyUsers || []
  const cur = ssh?.ports?.length ? ssh.ports : [22]
  const [keyOnly, setKeyOnly] = useState(!ssh?.passwordAuth && keys.length > 0)
  const [key, setKey] = useState('')
  const [user, setUser] = useState(ssh?.rootLogin === 'no' ? '' : 'root')
  const [port, setPort] = useState('')
  const [busy, setBusy] = useState(false)
  const newKey = key.trim()
  // A private key must not even reach the panel.
  const keyError = !newKey
    ? undefined
    : newKey.includes('PRIVATE KEY')
      ? 'Это приватный ключ, его нельзя никому передавать. Нужен публичный, из файла .pub'
      : /[\r\n]/.test(newKey)
        ? 'Один ключ, одной строкой'
        : !/^(ssh-(ed25519|rsa)|ecdsa-sha2-\S+|sk-\S+) AAAA\S+/.test(newKey)
          ? 'Публичный ключ начинается с ssh-ed25519, ssh-rsa или ecdsa-sha2'
          : undefined
  const userError = newKey && !/^[a-z_][a-z0-9_.-]{0,31}$/.test(user.trim()) ? 'имя пользователя на сервере' : undefined
  const hasKey = keys.length > 0 || (!!newKey && !keyError)
  const newPort = port.trim() ? Number(port) : 0
  const portError =
    port.trim() && (!Number.isInteger(newPort) || newPort < 1 || newPort > 65535)
      ? 'от 1 до 65535'
      : newPort === 80 || newPort === 443
        ? 'занят nginx ноды'
        : cur.includes(newPort)
          ? 'SSH уже слушает этот порт'
          : undefined
  const submit = async () => {
    setBusy(true)
    // A new port comes next to the current ones; the drop-in keeps its own otherwise.
    const ports = newPort ? [...cur, newPort] : ssh?.managedPorts || []
    const ok = await jobs.start({ kind: 'ssh', ssh: { keyOnly: keyOnly && hasKey, ports, ...(newKey && { addKey: newKey, keyUser: user.trim() }) } })
    setBusy(false)
    if (ok) {
      setKey('')
      setPort('')
      onClose()
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`SSH на ${node.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} disabled={!!portError || !!keyError || !!userError} onClick={submit}>
            Применить
          </Button>
        </>
      }
    >
      <div className="stack">
        <dl className="facts">
          <dt>LoginGraceTime</dt>
          <dd>30 с на вход (по умолчанию 120)</dd>
          <dt>MaxStartups</dt>
          <dd>10:30:60 — вход нельзя забить пустыми подключениями</dd>
          <dt>MaxAuthTries</dt>
          <dd>4 попытки за подключение</dd>
          <dt>Прочее</dt>
          <dd>без пустых паролей и X11, keepalive 5 мин</dd>
        </dl>
        <p className="small muted">
          Настройки ложатся отдельным файлом в sshd_config.d и проверяются sshd -t; что в системе строже, не ослабляется. Текущие сеансы не рвутся.
        </p>
        {ssh?.canAddKey && (
          <>
            <Field
              label="Добавить свой ключ SSH"
              error={keyError}
              hint="необязательно. Публичный ключ, строка из файла .pub в папке .ssh на вашем компьютере. Если ключа нет, создайте: ssh-keygen -t ed25519"
            >
              {(id) => (
                <Textarea
                  id={id}
                  rows={3}
                  className="textarea ssh-key"
                  autoComplete="off"
                  placeholder="ssh-ed25519 AAAA… me@pc"
                  value={key}
                  onChange={(e) => setKey(e.target.value)}
                />
              )}
            </Field>
            {newKey && !keyError && (
              <Field label="Для пользователя" error={userError} hint="под кем вы входите на сервер">
                {(id) => <Input id={id} mono autoComplete="off" value={user} onChange={(e) => setUser(e.target.value)} />}
              </Field>
            )}
          </>
        )}
        <Switch
          checked={keyOnly && hasKey}
          disabled={!hasKey}
          onChange={setKeyOnly}
          label="Вход только по ключу"
          hint={
            keys.length
              ? `пароль выключится, root — только по ключу. Ключи есть у: ${keys.join(', ')}`
              : hasKey
                ? 'пароль выключится, root — только по ключу'
                : ssh?.canAddKey
                  ? 'на сервере нет SSH-ключей: сначала добавьте свой выше'
                  : 'на сервере нет SSH-ключей. Добавить ключ из панели умеет агент 1.1.3: обновите агента'
          }
        />
        {keyOnly && hasKey && ssh?.passwordAuth && (
          <Notice tone="warn">
            Проверьте вход по ключу в новом окне, пока текущее не закрыто. Если не пускает, нажмите «Убрать» в строке SSH: вход по паролю вернётся.
          </Notice>
        )}
        <Field
          label="Добавить порт SSH"
          error={portError}
          hint={
            ssh?.portsFrom
              ? `порт задан в ${ssh.portsFrom}: уберите там строку Port, чтобы менять его из панели`
              : `необязательно. Сейчас ${cur.join(', ')} — останется, пока вы не проверите вход по новому. ufw, защита и CrowdSec переедут сами; фаервол хостера откройте сами`
          }
        >
          {(id) => (
            <Input
              id={id}
              mono
              inputMode="numeric"
              placeholder="например 2233"
              value={port}
              disabled={!!ssh?.portsFrom}
              onChange={(e) => setPort(e.target.value)}
            />
          )}
        </Field>
      </div>
    </Modal>
  )
}
