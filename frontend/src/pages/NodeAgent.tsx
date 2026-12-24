import { useState } from 'react'
import { IconDownload } from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { publicBase } from '../lib/format'
import type { NodeView } from '../lib/types'
import { Button, CopyField, Notice } from '../ui/core'
import { Modal } from '../ui/overlay'
import type { NodeJobs } from './NodeRemnanode'

export const MODE_LABEL = { manage: 'управление', observe: 'только наблюдение' }

/** Updating the agent: a job when the panel may, the command otherwise. */
export function AgentUpdate({ open, onClose, node: n, jobs }: { open: boolean; onClose: () => void; node: NodeView; jobs: NodeJobs }) {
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
        <dl className="facts">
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
