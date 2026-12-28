import { useState } from 'react'
import { IconCircleCheck, IconDownload, IconRefresh } from '@tabler/icons-react'
import { count, dateTime, relTime } from '../lib/format'
import type { ContainerImage, NodeView } from '../lib/types'
import { Button, Notice } from '../ui/core'
import { Modal } from '../ui/overlay'
import { JobCard, type NodeJobs } from './NodeRemnanode'

const NEW: [string, string, string] = ['новый образ', 'новых образа', 'новых образов']
const CONTAINERS: [string, string, string] = ['контейнер', 'контейнера', 'контейнеров']
const HOURS: [string, string, string] = ['час', 'часа', 'часов']
const ROLE: Record<string, string> = { node: 'Remnanode', nginx: 'nginx ноды', panel: 'эта панель' }

const day = (iso: string) => new Date(iso).toLocaleDateString('ru', { day: 'numeric', month: 'long', year: 'numeric' })
/** The one image of the node with the core inside: a new one may bring another core. */
const ownCore = (i: ContainerImage) => i.role === 'node' && /remnanode-smux/.test(i.image)

/** How many containers can get a new image from here. */
export const freshImages = (node: NodeView) => (node.info.docker?.items || []).filter((i) => i.new && !i.fixed).length

/** The images of the running containers: is there a newer one, and its update. */
export function ImagesPanel({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const st = node.info.docker
  const [ask, setAsk] = useState<ContainerImage[]>()
  const shown = jobs.shown('images')
  if (!st) return null
  const can = node.info.mode === 'manage' && node.online && !jobs.busy
  const fresh = st.items.filter((i) => i.new)
  const ready = fresh.filter((i) => !i.fixed)
  const rows = [...fresh, ...st.items.filter((i) => !i.new)]

  return (
    <section className="panel pkg-panel" id="images">
      <div className="panel-head">
        <div>
          <h2>Образы Docker</h2>
          <p>
            {fresh.length ? count(fresh.length, NEW) : st.at ? 'Новых образов нет' : 'Реестры ещё не спрашивали'}
            {st.at && (
              <span title={dateTime(st.at)}>
                {' '}
                · проверено {relTime(st.at)}
                {!!st.every && `, агент проверяет сам раз в ${count(st.every, HOURS)}`}
              </span>
            )}
          </p>
        </div>
        <div className="row-flex">
          <Button icon={<IconRefresh size={16} />} disabled={!can} onClick={() => void jobs.start({ kind: 'images' })}>
            Проверить
          </Button>
          {ready.length > 1 && (
            <Button variant="primary" icon={<IconDownload size={16} />} disabled={!can} onClick={() => setAsk(ready)}>
              Обновить все: {ready.length}
            </Button>
          )}
        </div>
      </div>
      {shown && (
        <div className="panel-body pkg-job">
          <JobCard job={shown} onHide={() => jobs.hide(shown.id)} />
        </div>
      )}
      {st.error && (
        <div className="panel-body">
          <Notice tone="error">Docker не ответил: {st.error}</Notice>
        </div>
      )}
      {rows.length === 0 ? (
        !st.error && <div className="panel-body small muted">{st.at ? 'Запущенных контейнеров нет.' : 'Агент проверит образы в ближайшие минуты, или нажмите «Проверить».'}</div>
      ) : (
        <ul className="img-list">
          {rows.map((i) => (
            <li key={i.name} className="img-row">
              <span className="pkg-name">
                <span className="img-top">
                  <b>{i.name}</b>
                  {i.role && <span className="tag">{ROLE[i.role] || i.role}</span>}
                </span>
                <small className="mono">{i.image}</small>
              </span>
              <span className="img-facts small muted">
                {i.version && <span>версия {i.version}</span>}
                {i.built && <span>собран {day(i.built)}</span>}
              </span>
              <span className="img-state">
                {i.new ? (
                  <>
                    <span className="tag tag-warn">Есть новый</span>
                    {!i.fixed && (
                      <Button size="sm" icon={<IconDownload size={15} />} disabled={!can} onClick={() => setAsk([i])} aria-label={`Обновить ${i.name}`}>
                        Обновить
                      </Button>
                    )}
                  </>
                ) : (
                  !i.note &&
                  st.at && (
                    <span className="img-ok">
                      <IconCircleCheck size={16} aria-hidden /> Последний
                    </span>
                  )
                )}
                {i.note && <small className="muted">{i.note}</small>}
              </span>
            </li>
          ))}
        </ul>
      )}
      {ask && <UpdateImages node={node} items={ask} jobs={jobs} onClose={() => setAsk(undefined)} />}
    </section>
  )
}

function UpdateImages({ node, items, jobs, onClose }: { node: NodeView; items: ContainerImage[]; jobs: NodeJobs; onClose: () => void }) {
  const [busy, setBusy] = useState(false)
  const has = (role: string) => items.some((i) => i.role === role)
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'images', images: { names: items.map((i) => i.name) } })
    setBusy(false)
    if (ok) onClose()
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={items.length === 1 ? `Новый образ: ${items[0].name}` : `Новые образы: ${node.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconDownload size={16} />} busy={busy} onClick={submit}>
            Обновить {items.length === 1 ? '' : count(items.length, CONTAINERS)}
          </Button>
        </>
      }
    >
      <div className="stack">
        {items.length > 1 && <p>{items.map((i) => i.name).join(', ')}</p>}
        <p>
          Агент скачает образ с тем же тегом и пересоздаст контейнер по его compose-файлу. Он перезапустится, данные в томах останутся. Если новый образ не заработает, агент вернёт прежний.
        </p>
        {(has('node') || has('nginx')) && <Notice tone="warn">Клиенты этой ноды отключатся примерно на 10 секунд. Лучше делать это, когда их мало.</Notice>}
        {items.some(ownCore) && <Notice tone="warn">В этом образе своё ядро Xray: вместе с образом может смениться и оно.</Notice>}
        {has('panel') && <Notice tone="warn">Это сама панель: она пропадёт на несколько секунд, страница подключится снова сама. После этого обновите агентов на нодах.</Notice>}
        {items.some((i) => !i.role) && (
          <p className="small muted">Возврат прежнего образа не возвращает данные: если в контейнере база, сначала сделайте её копию.</p>
        )}
      </div>
    </Modal>
  )
}
