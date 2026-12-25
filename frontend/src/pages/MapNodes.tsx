import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { IconCheck, IconChevronDown, IconEye, IconEyeOff, IconSearch } from '@tabler/icons-react'
import { count } from '../lib/format'

interface Props {
  nodes: { id: string; name: string }[]
  /** The one node shown, or '' for all but the hidden ones. */
  node: string
  hidden: Set<string>
  onNode: (id: string) => void
  onHidden: (ids: Set<string>) => void
  /** On the Earth: an arrow on the button, and a search once there are many. */
  glass?: boolean
}

/** From this many nodes on the list is searched rather than read. */
const MANY = 12

/**
 * Whose map it is: all nodes, one of them (its name), or all but some (the
 * eye of each). The eyes are about the whole map, so one also leaves the
 * view of a single node.
 */
export function MapNodes({ nodes, node, hidden, onNode, onHidden, glass }: Props) {
  const [open, setOpen] = useState(false)
  const root = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  const shown = nodes.filter((n) => !hidden.has(n.id)).length
  const [q, setQ] = useState('')
  const find = !!glass && nodes.length > MANY
  const listed = find && q ? nodes.filter((n) => n.name.toLowerCase().includes(q.trim().toLowerCase())) : nodes
  const some = shown < nodes.length

  useEffect(() => {
    if (!open) {
      setQ('')
      return
    }
    const away = (e: Event) => {
      if (!root.current?.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('pointerdown', away)
    document.addEventListener('focusin', away)
    return () => {
      document.removeEventListener('pointerdown', away)
      document.removeEventListener('focusin', away)
    }
  }, [open])

  const pick = (id: string) => {
    onNode(id)
    setOpen(false)
    button.current?.focus()
  }
  const toggle = (id: string) => {
    const next = new Set(hidden)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    onHidden(next)
    if (node) onNode('')
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.key === 'Escape' && open) {
      e.stopPropagation()
      setOpen(false)
      button.current?.focus()
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      if (!open) {
        setOpen(true)
        return
      }
      const rows = [...root.current!.querySelectorAll<HTMLButtonElement>('.map-nodes-name')]
      const at = rows.findIndex((r) => r.parentElement!.contains(document.activeElement))
      const to = e.key === 'ArrowDown' ? at + 1 : at < 0 ? rows.length - 1 : at - 1
      rows[(to + rows.length) % rows.length]?.focus()
    }
  }

  return (
    <div className="map-nodes" ref={root} onKeyDown={onKey}>
      <button ref={button} type="button" className="select" aria-expanded={open} aria-controls="map-nodes" aria-label="Ноды на карте" onClick={() => setOpen(!open)}>
        {node ? nodes.find((n) => n.id === node)?.name || 'Нода' : some ? `${shown} из ${count(nodes.length, ['ноды', 'нод', 'нод'])}` : 'Все ноды'}
        {glass && <IconChevronDown size={16} aria-hidden />}
      </button>
      {open && (
        <div id="map-nodes" className="map-nodes-menu" role="group" aria-label="Ноды на карте">
          {find && (
            <label className="earth-find">
              <IconSearch size={16} aria-hidden />
              <input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Название ноды" aria-label="Поиск ноды" />
            </label>
          )}
          <div className="map-nodes-row">
            <button type="button" className="map-nodes-name" aria-pressed={!node} onClick={() => pick('')}>
              <span>{some ? 'Все, кроме скрытых' : 'Все ноды'}</span>
              {!node && <IconCheck size={15} aria-hidden />}
            </button>
            {some && (
              <button type="button" className="map-nodes-all" onClick={() => onHidden(new Set())}>
                Показать все
              </button>
            )}
          </div>
          {listed.map((n) => {
            const off = hidden.has(n.id)
            return (
              <div key={n.id} className={off ? 'map-nodes-row is-off' : 'map-nodes-row'}>
                <button type="button" className="map-nodes-name" aria-pressed={node === n.id} title="Показать только её" onClick={() => pick(n.id)}>
                  <span>{n.name}</span>
                  {node === n.id && <IconCheck size={15} aria-hidden />}
                </button>
                <button
                  type="button"
                  className="map-nodes-eye"
                  aria-label={off ? `Вернуть на карту: ${n.name}` : `Скрыть с карты: ${n.name}`}
                  title={off ? 'Вернуть на карту' : 'Скрыть с карты'}
                  onClick={() => toggle(n.id)}
                >
                  {off ? <IconEyeOff size={16} /> : <IconEye size={16} />}
                </button>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
