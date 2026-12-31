import { useEffect, useRef, useState } from 'react'
import { IconCircleCheck, IconDownload } from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { attention, nodeList } from '../lib/attention'
import { count, publicBase } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { AgentRow, AgentRows, AgentState, NodeList } from '../lib/types'
import { Button, CopyField, Notice } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'

const NODES: [string, string, string] = ['нода', 'ноды', 'нод']
const GOING: AgentState[] = ['queued', 'running', 'restart']

const SAYS: Record<AgentState, string> = {
  ready: 'Можно обновить',
  failed: 'Не удалось',
  queued: 'Ждёт агента',
  running: 'Обновляется',
  restart: 'Перезапускается',
  done: 'Обновлён',
  busy: 'Идёт другое задание',
  waiting: 'Ждём связи',
  offline: 'Не на связи',
  observe: 'Только командой',
  nobuild: 'Нет сборки для её процессора',
}

/** The old agents as the list of nodes knows them: what the panel says of their jobs comes later. */
function known(list?: NodeList): AgentRow[] {
  if (!list) return []
  const { version, builds } = list.agent
  const state = ({ online, waiting, info }: NodeList['nodes'][number]): AgentState =>
    waiting ? 'waiting' : !online ? 'offline' : info.mode !== 'manage' ? 'observe' : builds.includes(info.arch) ? 'ready' : 'nobuild'
  return list.nodes.filter((n) => n.info.agent && n.info.agent !== version).map((n) => ({ node: n.id, name: n.name, agent: n.info.agent, state: state(n), done: 0, total: 0 }))
}

/** How many agents the panel could replace now. */
export const oldAgents = (list?: NodeList) => known(list).filter((x) => x.state === 'ready').length

/** The agents that are not of the panel's version, all updated with one button. */
export function AgentsUpdate({ open, onClose }: { open: boolean; onClose: () => void }) {
  const me = useMe()
  const { toast } = useOverlay()
  const { data, error, poll, reload } = useAsync(async () => (open ? api.get<AgentRows>('nodes/agents') : undefined), [open])
  const [busy, setBusy] = useState(false)
  const rows = data?.nodes || known(nodeList.get())
  const version = data?.version || me?.version
  const of = (...list: AgentState[]) => rows.filter((x) => list.includes(x.state)).length
  const going = of(...GOING)
  const can = of('ready', 'failed')
  useInterval(() => poll(), going ? 1500 : 8000, open)

  // The page behind learns of a new agent without waiting for its turn.
  const was = useRef(0)
  useEffect(() => {
    if (was.current > going) {
      void nodeList.reload()
      void attention.reload()
    }
    was.current = going
  }, [going])

  const start = async () => {
    setBusy(true)
    try {
      await api.post('nodes/agents')
      await reload()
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
      title="Обновление агентов"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Закрыть
          </Button>
          {(can > 0 || going > 0) && (
            <Button variant="primary" icon={<IconDownload size={16} />} busy={busy || !can} disabled={!can} onClick={() => void start()}>
              {can ? `Обновить: ${count(can, NODES)}` : `Обновляется: ${count(going, NODES)}`}
            </Button>
          )}
        </>
      }
    >
      <div className="stack">
        {error && <Notice tone="error">{error.message}</Notice>}
        {rows.length === 0 ? (
          <p className="agents-all">
            <IconCircleCheck size={18} aria-hidden /> На всех нодах агент {version}, обновлять нечего.
          </p>
        ) : (
          <>
            <p className="small muted">
              В панели агент {version}. На каждой ноде это займёт несколько секунд, клиенты и Remnanode не затрагиваются. Окно можно закрыть: обновление
              продолжится.
            </p>
            <ul className="agents">
              {rows.map((x) => (
                <li key={x.node} className={`agents-row is-${x.state}`}>
                  <b className="truncate">{x.name}</b>
                  <span className="mono small muted">{x.agent}</span>
                  <span className="agents-state truncate">
                    {x.state === 'done' && <IconCircleCheck size={16} aria-hidden />}
                    {(x.state === 'running' && x.step) || SAYS[x.state]}
                  </span>
                  {x.state === 'failed' && x.error && <small>{x.error}</small>}
                  {GOING.includes(x.state) && (
                    <span className="progress">
                      <i style={{ width: x.state === 'restart' ? '92%' : `${x.total ? Math.max(6, ((x.done + 0.5) / x.total) * 100) : 6}%` }} />
                    </span>
                  )}
                </li>
              ))}
            </ul>
            {of('observe', 'failed', 'nobuild') > 0 && (
              <div className="stack-s">
                <span className="small muted">Где панель не может обновить агента сама, выполните на сервере:</span>
                <CopyField value={`curl -fsSL ${publicBase(me)}/agent/install.sh | sh`} />
              </div>
            )}
          </>
        )}
      </div>
    </Modal>
  )
}
