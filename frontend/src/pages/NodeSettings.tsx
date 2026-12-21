import { type FormEvent, useEffect, useState } from 'react'
import { IconDeviceFloppy } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { dateTime } from '../lib/format'
import { useAsync, useTitle } from '../lib/hooks'
import type { NodeSettings as Settings } from '../lib/types'
import { Button, Field, Input, Loading, Notice, Textarea } from '../ui/core'
import { useOverlay } from '../ui/overlay'

export function NodeSettings() {
  useTitle('Настройки нод')
  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Настройки нод</h1>
          <p>Общие для всех нод значения: панель подставит их, когда будет ставить Remnawave-ноду на сервер.</p>
        </div>
      </div>
      <div className="grid-2">
        <RemnawavePanel />
        <section className="panel">
          <div className="panel-head">
            <h2>Где это хранится</h2>
          </div>
          <div className="panel-body stack-s">
            <p className="small muted">
              SECRET_KEY лежит в базе панели в зашифрованном виде. Ключ шифрования — файл secret.key в папке данных панели. В бэкапы не попадают
              ни ключ, ни настройки нод: после переезда на другой сервер SECRET_KEY нужно вставить заново.
            </p>
            <p className="small muted">Панель никогда не показывает SECRET_KEY целиком: только начало и конец, чтобы его можно было узнать.</p>
          </div>
        </section>
      </div>
    </div>
  )
}

function RemnawavePanel() {
  const { toast } = useOverlay()
  const st = useAsync(() => api.get<Settings>('nodes/settings'), [])
  const [key, setKey] = useState('')
  const [replacing, setReplacing] = useState(false)
  const [ips, setIps] = useState('')
  const [port, setPort] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!st.data) return
    setIps(st.data.panelIps.join(', '))
    setPort(String(st.data.nodePort))
  }, [st.data])

  const save = async (e?: FormEvent, removeKey = false) => {
    e?.preventDefault()
    setError('')
    setBusy(true)
    try {
      const body: Record<string, unknown> = { panelIps: ips, nodePort: Number(port) || 0 }
      if (removeKey) body.secretKey = ''
      else if (key.trim()) body.secretKey = key
      const saved = await api.put<Settings>('nodes/settings', body)
      st.setData(saved)
      setKey('')
      setReplacing(false)
      toast(removeKey ? 'SECRET_KEY удалён' : 'Сохранено')
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  const d = st.data
  const askKey = !d?.secretKeySet || replacing
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Remnawave</h2>
          <p>Ключ и адрес панели Remnawave для установки нод</p>
        </div>
      </div>
      {!d ? (
        <Loading />
      ) : (
        <form onSubmit={save}>
          <div className="panel-body stack">
            {error && <Notice tone="error">{error}</Notice>}
            {askKey ? (
              <Field
                label="SECRET_KEY"
                hint="В Remnawave: Ноды → добавить ноду → скопируйте SECRET_KEY. Он одинаковый для всех нод. Можно вставить всю строку SECRET_KEY=…"
              >
                {(id) => (
                  <Textarea
                    id={id}
                    className="textarea mono node-key"
                    value={key}
                    onChange={(e) => setKey(e.target.value)}
                    rows={3}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder="eyJub2RlQ2VydFBlbSI6…"
                  />
                )}
              </Field>
            ) : (
              <div className="field">
                <span className="field-label">SECRET_KEY</span>
                <div className="row-flex">
                  <span className="mono">{d.secretKeyHint}</span>
                  <span className="small muted">сохранён {dateTime(d.updatedAt)}</span>
                </div>
                <div className="row-flex">
                  <Button size="sm" onClick={() => setReplacing(true)}>
                    Заменить
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => void save(undefined, true)}>
                    Удалить
                  </Button>
                </div>
              </div>
            )}
            <Field label="IP панели Remnawave" hint="С этих адресов нода будет принимать подключения на свой порт. Несколько — через запятую.">
              {(id) => <Input id={id} mono value={ips} onChange={(e) => setIps(e.target.value)} placeholder="198.51.100.7" />}
            </Field>
            <Field label="Порт ноды" hint="NODE_PORT, по умолчанию 2222">
              {(id) => <Input id={id} mono inputMode="numeric" value={port} onChange={(e) => setPort(e.target.value.replace(/\D/g, ''))} />}
            </Field>
          </div>
          <div className="panel-foot">
            <Button type="submit" variant="primary" busy={busy} icon={<IconDeviceFloppy size={16} />}>
              Сохранить
            </Button>
            {replacing && (
              <Button variant="ghost" onClick={() => setReplacing(false)}>
                Отмена
              </Button>
            )}
          </div>
        </form>
      )}
    </section>
  )
}
