import { useEffect, useState } from 'react'
import { IconCpu } from '@tabler/icons-react'
import { api } from '../lib/api'
import { useAsync } from '../lib/hooks'
import type { InstallOptions, NodeView } from '../lib/types'
import { Button, Field, Input, Loading, Notice, Select } from '../ui/core'
import { Modal } from '../ui/overlay'

/** The release that runs on the node: the agent reports "26.7.29", the tag is "v26.7.29". */
export const coreTagOf = (core?: string) => (core ? `v${core}` : '')

/** Picks a release of the core fork; its tag is typed in when GitHub gave no list. Empty: the latest. */
export function CoreField({ tags, value, current, onChange }: { tags: string[]; value: string; current?: string; onChange: (tag: string) => void }) {
  const mark = (t: string) => (t === current ? `${t} — стоит сейчас` : t)
  if (!tags.length) {
    return (
      <Field label="Версия ядра" hint="список с GitHub не получен; пусто — последний релиз">
        {(id) => <Input id={id} mono value={value} placeholder="v26.7.29" onChange={(e) => onChange(e.target.value.trim())} />}
      </Field>
    )
  }
  return (
    <Field label="Версия ядра">
      {(id) => (
        <Select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
          <option value="">Последний релиз: {mark(tags[0])}</option>
          {value && !tags.includes(value) && <option value={value}>{mark(value)}</option>}
          {tags.map((t) => (
            <option key={t} value={t}>
              {mark(t)}
            </option>
          ))}
        </Select>
      )}
    </Field>
  )
}

/** Another release of the core fork for a node that runs it. */
export function CoreUpdate({ node, open, onClose, start }: { node: NodeView; open: boolean; onClose: () => void; start: (tag: string) => Promise<boolean> }) {
  const opts = useAsync(() => (open ? api.get<InstallOptions>(`nodes/${node.id}/install`) : Promise.resolve(undefined)), [node.id, open])
  const [tag, setTag] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (open) setTag('')
  }, [open])
  const o = opts.data
  const core = node.info.remnanode?.core
  const same = !!o && !!core && (tag || o.coreTags[0]) === coreTagOf(core)
  const submit = async () => {
    setBusy(true)
    if (await start(tag)) onClose()
    setBusy(false)
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Обновить ядро Xray"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconCpu size={16} />} busy={busy} disabled={!o || same || !node.online} onClick={submit}>
            Обновить ядро
          </Button>
        </>
      }
    >
      {opts.error && <Notice tone="error">{opts.error.message}</Notice>}
      {!o ? (
        !opts.error && <Loading />
      ) : (
        <div className="stack-s">
          <p>
            Сейчас стоит <span className="mono">{core || 'неизвестная версия'}</span> из github.com/{o.repos.core}.
          </p>
          <CoreField tags={o.coreTags} value={tag} current={coreTagOf(core)} onChange={setTag} />
          {same ? (
            <Notice>Эта версия уже стоит. Выберите другую.</Notice>
          ) : (
            <p className="small muted">
              Агент скачает ядро, сверит SHA-256 и проверит им профиль, на котором нода работает сейчас. Если профиль не подойдёт, ядро останется прежним.
              Затем контейнер ноды перезапустится: клиенты переподключатся через несколько секунд. Если Xray не запустится, агент вернёт прежнее ядро.
            </p>
          )}
        </div>
      )}
    </Modal>
  )
}
