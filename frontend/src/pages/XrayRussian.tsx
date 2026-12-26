import { useEffect, useId, useState } from 'react'
import { IconEyeOff, IconFlag, IconListSearch, IconSettings } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, fmtNum, relTime } from '../lib/format'
import { setRussian } from '../lib/russian'
import type { NodeView, RuReport, RuWatch, RuWhy } from '../lib/types'
import { Button, Field, Loading, Notice, Switch, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'

const SITES: [string, string, string] = ['сайт', 'сайта', 'сайтов']
const IPS: [string, string, string] = ['IP-адрес', 'IP-адреса', 'IP-адресов']
const CONNS: [string, string, string] = ['подключение', 'подключения', 'подключений']
const USERS: [string, string, string] = ['клиент', 'клиента', 'клиентов']
const DOMAINS: [string, string, string] = ['домен', 'домена', 'доменов']

// So many nodes are named, the rest are counted.
const SHOWN = 5

const WHY: Record<RuWhy, [string, string]> = {
  zone: ['Россия', 'Доменная зона из вашего списка'],
  list: ['Россия', 'Домен из вашего списка'],
  as: ['Россия', 'Российская сеть: большая часть её адресов находится в России'],
  geo: ['Россия', 'Адрес находится в России, хотя сеть не российская'],
}

/** The red mark of a Russian destination; blocked: nothing got through. */
export function RuMark({ why, blocked }: { why?: RuWhy; blocked?: boolean }) {
  if (!why) return null
  return (
    <span className={blocked ? 'ru-mark ru-blocked' : 'ru-mark'} title={WHY[why][1]}>
      {blocked ? 'Россия, заблокировано' : WHY[why][0]}
    </span>
  )
}

/** The filter button and its settings. */
export function RuFilter({ on, onChange, watch, nodes }: { on: boolean; onChange: (v: boolean) => void; watch?: RuWatch; nodes: NodeView[] }) {
  const [open, setOpen] = useState(false)
  return (
    <span className="ru-filter">
      <button type="button" className="btn btn-secondary ru-toggle" aria-pressed={on} onClick={() => onChange(!on)} title="Показать только российские сайты и сети">
        <IconFlag size={16} aria-hidden />
        Россия
      </button>
      <Button variant="ghost" iconOnly icon={<IconSettings size={16} />} aria-label="Настройки фильтра «Россия»" title="Настройки фильтра «Россия»" onClick={() => setOpen(true)} />
      <RuSettings open={open} onClose={() => setOpen(false)} w={watch} nodes={nodes} />
    </span>
  )
}

/** Why connections are missing while the filter is on. */
export function RuFree({ watch, nodes, node }: { watch?: RuWatch; nodes: NodeView[]; node: string }) {
  const free = nodes.filter((n) => watch?.free?.includes(n.id) && (!node || n.id === node))
  if (free.length === 0) return null
  return (
    <p className="small muted">
      {node
        ? `На ноде «${free[0].name}» фильтр «Россия» не срабатывает: она исключена в его настройках.`
        : `Без ${free.length === 1 ? 'ноды' : 'нод'}: ${free.map((n) => n.name).join(', ')}. ${free.length === 1 ? 'Она исключена' : 'Они исключены'} в настройках фильтра.`}
    </p>
  )
}

export function RuAlert({ watch, nodeName, onShow }: { watch?: RuWatch; nodeName: (id: string) => string; onShow: (r: RuReport) => void }) {
  const { toast } = useOverlay()
  const [busy, setBusy] = useState(false)
  const r = watch?.report
  if (!r || r.conns === 0) return null
  const what = [r.sites > 0 && count(r.sites, SITES), r.ips > 0 && count(r.ips, IPS)].filter(Boolean).join(' и ')
  const hide = async () => {
    setBusy(true)
    try {
      await setRussian({ seen: true })
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  const rest = r.sites + r.ips - r.top.length
  return (
    <Notice tone="error">
      <div className="ru-alert">
        <div>
          <b>Клиенты ходили на российские адреса: {what}</b>
          <p>
            За сутки {count(r.conns, CONNS)}, {count(r.users, USERS)}, последнее {relTime(r.last)}. {r.nodes.length > 1 ? 'Ноды' : 'Нода'}: {r.nodes.slice(0, SHOWN).map(nodeName).join(', ')}
            {r.nodes.length > SHOWN && ` и ещё ${r.nodes.length - SHOWN}`}.
          </p>
          <p className="ru-top">
            {r.top.map((t) => (
              <span key={t.name} title={WHY[t.why][1]}>
                {t.title || t.name} <small>{fmtNum(t.conns)}</small>
              </span>
            ))}
            {rest > 0 && <small>и ещё {fmtNum(rest)}</small>}
          </p>
        </div>
        <div className="row-flex">
          <Button size="sm" icon={<IconListSearch size={15} />} onClick={() => onShow(r)}>
            Показать
          </Button>
          <Button size="sm" variant="ghost" busy={busy} icon={<IconEyeOff size={15} />} onClick={hide} title="Вернётся, когда появятся другие адреса, или через сутки, если подключения продолжатся">
            Скрыть до новых
          </Button>
        </div>
      </div>
    </Notice>
  )
}

function RuSettings({ open, onClose, w, nodes }: { open: boolean; onClose: () => void; w?: RuWatch; nodes: NodeView[] }) {
  const { toast } = useOverlay()
  const nodesLabel = useId()
  const [on, setOn] = useState(true)
  const [text, setText] = useState<string>()
  const [skip, setSkip] = useState('')
  const [free, setFree] = useState<string[]>([])
  const [own, setOwn] = useState(false)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!open) return
    setText(undefined)
    setOn(w?.on ?? true)
    api
      .get<{ text: string; own: boolean; skip: string; free: string[] }>('xray/russian/list')
      .then((v) => {
        setText(v.text)
        setSkip(v.skip)
        setFree(v.free)
        setOwn(v.own)
      })
      .catch((e) => toast(errorText(e), 'error'))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  const save = async (list: string) => {
    setBusy(true)
    try {
      const v = await setRussian({ on, list, skip, free })
      const skipped = v.skipped || []
      toast(`Сохранено, ${count(v.domains, DOMAINS)}${skipped.length > 0 ? `. Пропущено: ${skipped.join(', ')}` : ''}`)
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
      title="Фильтр «Россия»"
      footer={
        <>
          {own && (
            <Button variant="ghost" busy={busy} onClick={() => save('')}>
              Вернуть исходный список
            </Button>
          )}
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} disabled={text === undefined} onClick={() => save(text || '')}>
            Сохранить
          </Button>
        </>
      }
    >
      {text === undefined ? (
        <Loading />
      ) : (
        <div className="stack">
          <Switch
            checked={on}
            onChange={setOn}
            label="Предупреждать в панели"
            hint="Когда клиент подключился к такому адресу и Xray его не заблокировал"
          />
          <Field label="Домены" hint="По одному в строке, вместе с поддоменами. Можно вставить кусок конфига Xray: domain:ru. Строки geosite: пропускаются">
            {(id) => <Textarea id={id} className="textarea mono" rows={12} value={text} spellCheck={false} onChange={(e) => setText(e.target.value)} />}
          </Field>
          <Field label="Не считать российскими сети (AS)" hint="По одной в строке, после # можно подписать: AS13238 # Яндекс. Подключения к их IP-адресам не подсвечиваются и не попадают в предупреждения. На домены из списка выше это не влияет">
            {(id) => <Textarea id={id} className="textarea mono" rows={4} value={skip} placeholder="AS13238 # Яндекс" spellCheck={false} onChange={(e) => setSkip(e.target.value)} />}
          </Field>
          {nodes.length > 0 && (
            <div className="field" role="group" aria-labelledby={nodesLabel}>
              <span className="field-label" id={nodesLabel}>
                Исключить ноды
              </span>
              <div className="ru-nodes">
                {nodes.map((n) => (
                  <label key={n.id}>
                    <input type="checkbox" className="pick" checked={free.includes(n.id)} onChange={(e) => setFree(e.target.checked ? [...free, n.id] : free.filter((id) => id !== n.id))} />
                    <span className="truncate" title={n.name}>
                      {n.name}
                    </span>
                  </label>
                ))}
              </div>
              <span className="field-hint">На отмеченных нодах фильтр не срабатывает совсем, ни по доменам, ни по IP: подключения через них не подсвечиваются и не попадают в предупреждения</span>
            </div>
          )}
          {w && !w.owners ? (
            <Notice tone="warn">Подключения сразу по IP не распознаются: для этого включите сведения об IP-адресах в настройках.</Notice>
          ) : (
            <p className="small muted">Подключения сразу по IP распознаются сами: по российским сетям (AS) и по стране адреса.</p>
          )}
        </div>
      )}
    </Modal>
  )
}
