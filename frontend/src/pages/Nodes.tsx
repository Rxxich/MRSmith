import { type ReactNode, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconArrowDown, IconArrowUp, IconCircleCheck, IconPlus, IconServer2, IconShieldExclamation, IconTerminal2 } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { fmtBits, fmtBytes, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { NodeCode, NodeList, NodeView } from '../lib/types'
import { Button, CopyButton, Empty, Loading, Notice, Segmented } from '../ui/core'
import { Modal } from '../ui/overlay'
import { Roll } from '../ui/counter'
import { Sparkline, levelOf } from '../ui/chart'
import { useListMotion } from '../ui/motion'

export function Nodes() {
  const listRef = useListMotion<HTMLDivElement>()
  useTitle('Ноды')
  useNow()
  // view=1: the page is open, the agents report every 10 seconds.
  const list = useAsync(() => api.get<NodeList>('nodes?view=1'), [])
  useInterval(() => void list.reload(), 10_000)
  const [adding, setAdding] = useState(false)
  const nodes = list.data?.nodes || []
  const online = nodes.filter((n) => n.online).length

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Ноды</h1>
          <p>Серверы с агентом MRSmith. Агент сам подключается к панели по HTTPS, открывать порты на нодах не нужно.</p>
        </div>
        <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setAdding(true)}>
          Добавить ноду
        </Button>
      </div>
      {list.error && <Notice tone="error">{list.error.message}</Notice>}
      {list.data && list.data.agent.builds.length === 0 && (
        <Notice tone="warn">
          В этой установке панели нет сборок агента (папка MRSMITH_AGENT_DIR пуста), поэтому подключить ноду не получится. В Docker-образе они есть.
        </Notice>
      )}
      {!list.data ? (
        <Loading />
      ) : nodes.length === 0 ? (
        <section className="panel">
          <Empty
            icon={<IconServer2 size={30} />}
            title="Нод пока нет"
            action={
              <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setAdding(true)}>
                Добавить ноду
              </Button>
            }
          >
            Панель даст команду: выполните её на сервере от root, и агент подключится. Подойдёт чистый Debian 12 или 13.
          </Empty>
        </section>
      ) : (
        <>
          <div className="ledger">
            <div>
              <b>
                <Roll text={String(nodes.length)} />
              </b>
              <span>всего нод</span>
            </div>
            <div>
              <b>
                <Roll text={String(online)} />
              </b>
              <span>на связи</span>
            </div>
            <div>
              <b>
                <Roll text={String(nodes.length - online)} />
              </b>
              <span>не отвечают</span>
            </div>
          </div>
          <section className="panel">
            <div className="node-list" ref={listRef}>
              <div className="node-row node-head" aria-hidden>
                <span>Нода</span>
                <span>CPU</span>
                <span>Память</span>
                <span>Диск</span>
                <span>Сеть</span>
              </div>
              {nodes.map((n) => (
                <NodeRow key={n.id} n={n} version={list.data!.agent.version} />
              ))}
            </div>
          </section>
        </>
      )}
      <AddNode open={adding} onClose={() => setAdding(false)} known={nodes} onJoined={() => void list.reload()} />
    </div>
  )
}

function NodeRow({ n, version }: { n: NodeView; version: string }) {
  const m = n.online ? n.latest : undefined
  return (
    <Link to={`/infra/nodes/${n.id}`} className="node-row">
      <div className="node-name">
        <span className={`dot ${n.online ? 'dot-ok' : 'dot-error'}`} aria-hidden />
        <div className="truncate">
          <div className="truncate">
            <b>{n.name}</b>
            {n.info.agent && n.info.agent !== version && <span className="tag tag-muted node-old">агент {n.info.agent}</span>}
            {!!n.info.packages?.security && (
              <span className="tag tag-error node-old" title={`Обновлений безопасности: ${n.info.packages.security}. Они на странице ноды, «Мониторинг»`}>
                <IconShieldExclamation size={13} aria-hidden />
                {n.info.packages.security}
              </span>
            )}
          </div>
          <div className="small muted truncate">
            {n.attack ? <span className="rep-listed">похоже на атаку</span> : n.online ? 'на связи' : `нет связи ${relTime(n.lastSeen)}`}
            {n.ip && <span className="mono"> · {n.ip}</span>}
            {n.info.os && ` · ${n.info.os}`}
          </div>
        </div>
      </div>
      <Gauge label="CPU" pct={m?.cpu} sub={m && `${n.info.cpus} vCPU · load ${m.load[0].toFixed(2)}`} hour={n.spark?.cpu} />
      <Gauge label="Память" pct={share(m?.memUsed, m?.memTotal)} sub={m && ofTotal(m.memUsed, m.memTotal)} warn={80} hour={n.spark?.mem} />
      <Gauge label="Диск" pct={share(m?.diskUsed, m?.diskTotal)} sub={m && ofTotal(m.diskUsed, m.diskTotal)} warn={80} />
      <div className="gauge">
        <span className="gauge-label">Сеть</span>
        {m ? (
          <>
            <div className="gauge-net">
              <span title="Входящий трафик">
                <IconArrowDown size={14} aria-label="Входящий" />
                <Roll text={fmtBits(m.rxBps)} />
              </span>
              <span title="Исходящий трафик">
                <IconArrowUp size={14} aria-label="Исходящий" />
                <Roll text={fmtBits(m.txBps)} />
              </span>
            </div>
            {n.spark && <Sparkline values={n.spark.net} least={125_000} color="var(--series-2)" label="Трафик за час" />}
          </>
        ) : (
          <b className="gauge-none">—</b>
        )}
      </div>
    </Link>
  )
}

const share = (part?: number, whole?: number) => (part === undefined || !whole ? undefined : (part / whole) * 100)
const ofTotal = (part: number, whole: number) => `${fmtBytes(part)} из ${fmtBytes(whole)}`
const LEVEL_WORD = { ok: '', warn: ', многовато', bad: ', на пределе' }

/** A share of a whole: the figure, a bar that changes colour as it fills, the last hour. */
function Gauge({ label, pct, sub, warn = 70, hour }: { label: string; pct?: number; sub?: ReactNode; warn?: number; hour?: number[] }) {
  if (pct === undefined) {
    return (
      <div className="gauge">
        <span className="gauge-label">{label}</span>
        <b className="gauge-none">—</b>
      </div>
    )
  }
  const level = levelOf(pct, warn)
  const text = `${pct < 10 ? pct.toFixed(1) : Math.round(pct)}%`
  return (
    <div className={`gauge gauge-${level}`} title={`${label}: ${text}${LEVEL_WORD[level]}`}>
      <span className="gauge-label">{label}</span>
      <div className="gauge-top">
        <b>
          <Roll text={text} />
        </b>
        <small>{sub}</small>
      </div>
      <div className="gauge-track">
        <i style={{ width: `${Math.min(100, Math.max(1, pct))}%` }} />
      </div>
      {hour && <Sparkline values={hour} max={100} color="var(--gauge)" label={`${label} за час`} />}
    </div>
  )
}

/** Makes a one-time code, shows the command and waits for the node. */
function AddNode({ open, onClose, known, onJoined }: { open: boolean; onClose: () => void; known: NodeView[]; onJoined: () => void }) {
  const [code, setCode] = useState<NodeCode | null>(null)
  const [error, setError] = useState('')
  const [mode, setMode] = useState<'manage' | 'observe'>('manage')
  const [joined, setJoined] = useState<NodeView | null>(null)
  const before = useRef<Set<string>>(new Set())

  useEffect(() => {
    if (!open) return
    setCode(null)
    setError('')
    setJoined(null)
    before.current = new Set(known.map((n) => n.id))
    api
      .post<NodeCode>('nodes/codes')
      .then(setCode)
      .catch((e) => setError(errorText(e)))
    // known is read once, when the dialog opens
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  useInterval(
    async () => {
      try {
        const l = await api.get<NodeList>('nodes')
        const fresh = l.nodes.find((n) => !before.current.has(n.id))
        if (fresh) {
          setJoined(fresh)
          onJoined()
        }
      } catch {
        /* keep waiting */
      }
    },
    3000,
    open && !!code && !joined,
  )

  const command = code ? code.command + (mode === 'observe' ? ' --observe' : '') : ''
  const sudo = code ? command.replace('| sh -s --', '| sudo sh -s --') : ''

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Добавить ноду"
      wide
      footer={
        <Button variant={joined ? 'primary' : 'ghost'} onClick={onClose}>
          {joined ? 'Готово' : 'Закрыть'}
        </Button>
      }
    >
      <div className="stack-s">
        {error && <Notice tone="error">{error}</Notice>}
        {!code && !error && <Loading>Создаю код…</Loading>}
        {code && (
          <>
            <Segmented
              label="Что панель может делать на ноде"
              value={mode}
              onChange={setMode}
              options={[
                { value: 'manage', label: 'Управлять' },
                { value: 'observe', label: 'Только наблюдать' },
              ]}
            />
            <p className="small muted">
              {mode === 'manage'
                ? 'Агент присылает состояние сервера, а позже панель сможет ставить на него Remnawave-ноду, сертификаты и защиту. Произвольные команды панель не выполняет.'
                : 'Агент только присылает состояние сервера. Расширить права из панели нельзя: для этого агента подключают заново.'}
            </p>
            <span className="field-label">Выполните на сервере от root</span>
            <div className="copy node-command">
              <code>{command}</code>
              <CopyButton text={command} label="Скопировать команду" />
            </div>
            <p className="small muted">
              Если вы зашли не под root: <span className="mono">{sudo.split(' | ')[1]}</span> вместо последней части. Код одноразовый и действует час.
              Агенту нужен Linux с systemd (Debian 12 или 13), он ставится в <span className="mono">/usr/local/bin/mrsmith-agent</span>.
            </p>
            {joined ? (
              <div className="node-joined" role="status">
                <IconCircleCheck size={18} color="var(--patina)" aria-hidden />
                <span>
                  Нода <Link to={`/infra/nodes/${joined.id}`}>{joined.name}</Link> подключилась. Переименовать её можно на её странице.
                </span>
              </div>
            ) : (
              <div className="node-wait small muted">
                <IconTerminal2 size={16} aria-hidden /> Жду, когда агент подключится…
              </div>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}
