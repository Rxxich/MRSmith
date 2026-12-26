import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import {
  IconBox,
  IconCertificate,
  IconFileSearch,
  IconListDetails,
  IconPlus,
  IconSearch,
  IconServer2,
  IconShieldLock,
  IconStethoscope,
  IconVersions,
} from '@tabler/icons-react'
import { nodeList } from '../lib/attention'
import { looksLikeAddress, looksLikeIP, norm, otherLayout, score } from '../lib/find'
import { bucketList, certList, mirrorList, rulesetList } from '../lib/lists'
import { fmtNum } from '../lib/format'
import { LEAVE_MS } from '../ui/overlay'
import { HOME, RULES, SERVERS, SETTINGS } from './sections'

interface Hit {
  key: string
  group: string
  icon: ReactNode
  label: string
  note?: string
  tone?: 'up' | 'down'
  /** What it is found by, besides the label. */
  words?: string
  to: string
}

const NODE_TABS: [string, string, string][] = [
  ['charts', 'Мониторинг', 'графики нагрузка процессор память сеть'],
  ['docker', 'Docker', 'remnanode перезапустить обновить контейнеры логи'],
  ['protect', 'Защита', 'флуд crowdsec nftables'],
  ['server', 'Сервер', 'оптимизация ssh ipv6 автообновления очистка'],
  ['updates', 'Обновления', 'пакеты apt безопасность перезагрузка'],
  ['check', 'Проверка', 'скорость сайты регион доступность'],
  ['certs', 'Сертификаты', 'домен dns ssl'],
]

const ICON = { size: 18, stroke: 1.7, 'aria-hidden': true } as const

/** Sections, servers, sets, certificates and actions behind one field: Ctrl K. */
export function Finder({ open, onClose, onSame }: { open: boolean; onClose: () => void; onSame: () => void }) {
  const box = useRef<HTMLDialogElement>(null)
  // While it leaves it shows what it held; the next time it starts anew.
  const [shown, setShown] = useState(open)
  if (open && !shown) setShown(true)
  useEffect(() => {
    const d = box.current
    if (!d) return
    if (open && !d.open) d.showModal()
    if (open) return
    if (d.open) d.close()
    const t = window.setTimeout(() => setShown(false), LEAVE_MS)
    return () => window.clearTimeout(t)
  }, [open])
  return (
    <dialog
      ref={box}
      className="finder"
      aria-label="Поиск по панели"
      onCancel={(e) => {
        e.preventDefault()
        onClose()
      }}
      onClick={(e) => e.target === box.current && onClose()}
    >
      {(open || shown) && <Find onClose={onClose} onSame={onSame} />}
    </dialog>
  )
}

function Find({ onClose, onSame }: { onClose: () => void; onSame: () => void }) {
  const [text, setText] = useState('')
  const [at, setAt] = useState(0)
  const go = useNavigate()
  const { pathname } = useLocation()
  const list = useRef<HTMLDivElement>(null)
  const nodes = nodeList.use().data?.nodes
  const sets = rulesetList.use().data
  const certs = certList.use().data?.certs
  const buckets = bucketList.use().data
  const mirrors = mirrorList.use().data

  const everything = useMemo<Hit[]>(() => {
    const out: Hit[] = []
    out.push({ key: '+node', group: 'Действия', icon: <IconPlus {...ICON} />, label: 'Добавить ноду', words: 'создать сервер подключить агент установить', to: '/infra/nodes?add=1' })
    out.push({ key: '+set', group: 'Действия', icon: <IconPlus {...ICON} />, label: 'Новый набор правил', words: 'создать добавить', to: '/rulesets/new' })
    for (const n of nodes || []) {
      out.push({ key: 'n' + n.id, group: 'Ноды', icon: <IconServer2 {...ICON} />, label: n.name, note: n.online ? 'работает' : n.waiting ? 'ждём ответа' : 'не работает', tone: n.online ? 'up' : n.waiting ? undefined : 'down', words: `${n.ip || ''} ${n.info.hostname || ''} ${n.domain || ''} нода сервер`, to: `/infra/nodes/${n.id}` })
    }
    for (const s of [HOME, ...SERVERS, ...RULES, SETTINGS]) {
      const Icon = s.icon
      out.push({ key: s.to, group: 'Разделы', icon: <Icon {...ICON} />, label: s.label, words: s.words, to: s.to })
    }
    for (const r of sets || []) {
      out.push({ key: 'r' + r.id, group: 'Наборы правил', icon: <IconListDetails {...ICON} />, label: r.name, note: `${fmtNum(r.state.count)}`, words: `${r.slug} ${r.description} набор`, to: `/rulesets/${r.id}` })
    }
    for (const c of certs || []) {
      out.push({ key: 'c' + c.id, group: 'Сертификаты', icon: <IconCertificate {...ICON} />, label: c.name, words: `${c.domains.join(' ')} сертификат`, to: `/infra/certs/${c.id}` })
    }
    for (const b of buckets || []) {
      out.push({ key: 'b' + b.name, group: 'Хранилище', icon: <IconBox {...ICON} />, label: b.name, words: 'бакет файлы', to: `/storage/${b.name}` })
    }
    for (const m of mirrors || []) {
      out.push({ key: 'm' + m.id, group: 'Зеркала', icon: <IconVersions {...ICON} />, label: m.name, note: m.state.version, words: `${m.id} зеркало`, to: '/mirror' })
    }
    return out
  }, [nodes, sets, certs, buckets, mirrors])

  const hits = useMemo<Hit[]>(() => {
    const raw = text.trim()
    if (!raw) return everything.filter((h) => h.group === 'Ноды' || h.group === 'Разделы' || h.group === 'Действия')
    const out: Hit[] = []
    const checks: Hit[] = []
    if (looksLikeAddress(raw)) {
      const q = encodeURIComponent(raw)
      const group = 'Проверить'
      checks.push({ key: '?audit', group, icon: <IconStethoscope {...ICON} />, label: `В каких наборах есть ${raw}`, to: `/audit?q=${q}` })
      checks.push({ key: '?xray', group, icon: <IconFileSearch {...ICON} />, label: `Кто из клиентов ходил на ${raw}`, to: `/infra/xray?q=${q}` })
      if (looksLikeIP(raw)) {
        checks.push({ key: '?xip', group, icon: <IconFileSearch {...ICON} />, label: `Кто подключался с ${raw}`, to: `/infra/xray?kind=ip&q=${q}` })
        checks.push({ key: '?sec', group, icon: <IconShieldLock {...ICON} />, label: `Срабатывания защиты на ${raw}`, to: `/infra/security?q=${q}` })
      }
    }
    const find = (q: string) => {
      const words = q.split(/\s+/).filter(Boolean)
      const found: { h: Hit; v: number }[] = []
      for (const h of everything) {
        const v = Math.max(score(h.label, words) * 2, score(`${h.label} ${h.words || ''}`, words))
        if (v) found.push({ h, v })
      }
      // «франкфурт защита»: a tab of a server.
      if (words.length > 1)
        for (const n of nodes || [])
          for (const [tab, name, more] of NODE_TABS) {
            const v = score(`${n.name} ${name} ${more}`, words)
            if (v) found.push({ h: { key: n.id + tab, group: 'Ноды', icon: <IconServer2 {...ICON} />, label: `${n.name}: ${name}`, to: `/infra/nodes/${n.id}?tab=${tab}` }, v })
          }
      return found.sort((a, b) => b.v - a.v)
    }
    let found = find(norm(raw))
    if (!found.length) found = find(otherLayout(raw))
    // Groups go by their best answer.
    const best = new Map<string, number>()
    for (const { h, v } of found) best.set(h.group, Math.max(best.get(h.group) || 0, v))
    const per = new Map<string, number>()
    for (const g of [...best.keys()].sort((a, b) => best.get(b)! - best.get(a)!)) {
      for (const { h } of found) {
        if (h.group !== g || (per.get(g) || 0) >= 7) continue
        per.set(g, (per.get(g) || 0) + 1)
        out.push(h)
      }
    }
    // The address of one's own server is most likely asked for the server.
    const own = checks.length > 0 && out.some((h) => h.words?.toLowerCase().split(' ').includes(raw.toLowerCase()))
    return own ? [...out, ...checks] : [...checks, ...out]
  }, [text, everything, nodes])

  const cur = Math.min(at, hits.length - 1)
  // The list follows the arrows, never the mouse: under it nothing may move.
  const byKeys = useRef(false)
  useEffect(() => {
    if (byKeys.current) list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
    byKeys.current = false
  }, [cur])
  const step = (to: number) => {
    byKeys.current = true
    setAt(to)
  }

  const pick = (h?: Hit) => {
    if (!h) return
    onClose()
    // The page that is open reads its address once: it starts anew.
    if (h.to.includes('?') && h.to.split('?')[0] === pathname) onSame()
    go(h.to)
  }

  return (
    <>
      <label className="finder-field">
        <IconSearch size={20} aria-hidden />
        <input
          autoFocus
          value={text}
          placeholder="Нода, набор, раздел, домен или IP"
          aria-label="Что найти"
          role="combobox"
          aria-expanded="true"
          aria-controls="finder-hits"
          aria-activedescendant={hits[cur] ? `hit-${cur}` : undefined}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => {
            setText(e.target.value)
            setAt(0)
            list.current?.scrollTo(0, 0)
          }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') step((cur + 1) % Math.max(1, hits.length))
            else if (e.key === 'ArrowUp') step((cur - 1 + hits.length) % Math.max(1, hits.length))
            else if (e.key === 'Enter') pick(hits[cur])
            else return
            e.preventDefault()
          }}
        />
      </label>
      <div className="finder-hits" id="finder-hits" role="listbox" aria-label="Найденное" ref={list}>
        {hits.length === 0 && <div className="finder-none">Ничего не нашлось</div>}
        {hits.map((h, i) => (
          <div key={h.key} className="contents">
            {hits[i - 1]?.group !== h.group && <h3>{h.group}</h3>}
            <div
              id={`hit-${i}`}
              role="option"
              aria-selected={i === cur}
              className="finder-hit"
              onPointerMove={(e) => i !== cur && (e.movementX || e.movementY) && setAt(i)}
              onClick={() => pick(h)}
            >
              {h.icon}
              <span className="truncate">{h.label}</span>
              {h.note && <em className={h.tone && `is-${h.tone}`}>{h.note}</em>}
            </div>
          </div>
        ))}
      </div>
    </>
  )
}
