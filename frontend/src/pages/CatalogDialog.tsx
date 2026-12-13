import { useEffect, useState } from 'react'
import { ApiError, api, errorText } from '../lib/api'
import { count, fmtNum } from '../lib/format'
import { useAsync, useDebounced } from '../lib/hooks'
import type { ASEntry, CatalogKind, CatalogList, CatalogPreview } from '../lib/types'
import { Button, Loading, Notice, SearchBox } from '../ui/core'
import { Modal } from '../ui/overlay'

const LISTS: [string, string, string] = ['список', 'списка', 'списков']

const TABS: { kind: CatalogKind; label: string; hint: string }[] = [
  { kind: 'site', label: 'Сайты', hint: 'Домены сервисов и категорий: google, youtube, telegram, category-ads-all и другие.' },
  { kind: 'ip', label: 'Страны и сервисы', hint: 'IP-сети стран (ru, de, us) и сервисов (telegram, cloudflare, google).' },
  { kind: 'asn', label: 'ASN', hint: 'Все сети одной автономной системы. Ищите по номеру (13335) или по названию (cloudflare).' },
]

/** How many names the list shows before asking to narrow the search. */
const SHOWN = 300

type Pick = { kind: CatalogKind; name: string; label: string }

const key = (p: { kind: CatalogKind; name: string }) => `${p.kind}:${p.name}`

/** Picks ready-made lists of MetaCubeX to add as sources of a set. */
export function CatalogDialog({ open, onClose, onAdd, existing }: { open: boolean; onClose: () => void; onAdd: (urls: string[]) => void; existing: string[] }) {
  const [tab, setTab] = useState<CatalogKind>('site')
  const [q, setQ] = useState('')
  const dq = useDebounced(q)
  const [picked, setPicked] = useState<Map<string, Pick>>(new Map())
  const [shown, setShown] = useState<Pick | null>(null)
  const list = useAsync(async () => (open ? api.get<CatalogList>('catalog') : null), [open])

  useEffect(() => {
    if (open) {
      setPicked(new Map())
      setShown(null)
      setQ('')
    }
  }, [open])

  const url = (p: { kind: CatalogKind; name: string }) => {
    const l = list.data?.links?.[p.kind]
    return l ? l[0] + p.name + l[1] : ''
  }
  const toggle = (p: Pick) =>
    setPicked((m) => {
      const n = new Map(m)
      if (n.has(key(p))) n.delete(key(p))
      else n.set(key(p), p)
      return n
    })
  const kinds = new Set([...picked.values()].map((p) => (p.kind === 'site' ? 'site' : 'ip')))

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Каталог MetaCubeX"
      wide
      footer={
        <>
          <span className="small muted grow">{picked.size ? `Выбрано: ${count(picked.size, LISTS)}` : 'Отметьте списки, они станут источниками набора'}</span>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button
            variant="primary"
            disabled={!picked.size || !list.data}
            onClick={() => {
              onAdd([...picked.values()].map(url).filter(Boolean))
              onClose()
            }}
          >
            {picked.size ? `Добавить ${count(picked.size, LISTS)}` : 'Добавить'}
          </Button>
        </>
      }
    >
      <div className="stack">
        <div className="tabs catalog-tabs" role="tablist">
          {TABS.map((t) => (
            <button
              key={t.kind}
              type="button"
              role="tab"
              aria-selected={tab === t.kind}
              onClick={() => {
                setTab(t.kind)
                setQ('')
                setShown(null)
              }}
            >
              {t.label}
              {t.kind !== 'asn' && list.data && <span className="tab-count">{fmtNum(t.kind === 'site' ? list.data.sites.length : list.data.ips.length)}</span>}
            </button>
          ))}
        </div>
        <p className="small muted">{TABS.find((t) => t.kind === tab)!.hint}</p>
        {kinds.size > 1 && (
          <Notice>Выбраны и сайты, и IP-сети. Для MRS их лучше держать в разных наборах: один файл MRS хранит что-то одно.</Notice>
        )}
        {list.error ? (
          <Notice tone="error">{list.error.message}</Notice>
        ) : !list.data ? (
          <Loading>Загружаю список MetaCubeX…</Loading>
        ) : (
          // The dialog sits inside the set's form: Enter must not submit it.
          <div className="catalog" onKeyDown={(e) => e.key === 'Enter' && e.preventDefault()}>
            <div className="catalog-list">
              <SearchBox
                value={q}
                onChange={setQ}
                placeholder={tab === 'asn' ? 'Номер или название, например cloudflare' : 'Найти по названию'}
                label="Поиск по каталогу"
              />
              {tab === 'asn' ? (
                <ASResults q={dq} picked={picked} existing={existing} url={url} toggle={toggle} show={setShown} shown={shown} />
              ) : (
                <NameResults
                  names={tab === 'site' ? list.data.sites : list.data.ips}
                  kind={tab}
                  q={dq}
                  picked={picked}
                  existing={existing}
                  url={url}
                  toggle={toggle}
                  show={setShown}
                  shown={shown}
                />
              )}
            </div>
            <PreviewPane pick={shown} />
          </div>
        )}
      </div>
    </Modal>
  )
}

type ResultProps = {
  picked: Map<string, Pick>
  existing: string[]
  url: (p: Pick) => string
  toggle: (p: Pick) => void
  show: (p: Pick) => void
  shown: Pick | null
}

function NameResults({ names, kind, q, ...rest }: { names: string[]; kind: CatalogKind; q: string } & ResultProps) {
  const s = q.trim().toLowerCase()
  // Names that start with the query first, then the ones that contain it.
  const found = s ? [...names.filter((n) => n.startsWith(s)), ...names.filter((n) => !n.startsWith(s) && n.includes(s))] : names
  return (
    <>
      <div className="catalog-rows" role="list">
        {found.slice(0, SHOWN).map((n) => (
          <Row key={n} pick={{ kind, name: n, label: n }} {...rest} />
        ))}
        {found.length === 0 && <p className="small muted catalog-empty">Ничего не нашлось по запросу «{q}».</p>}
      </div>
      {found.length > SHOWN && (
        <p className="small muted">
          Показаны {SHOWN} из {fmtNum(found.length)}, уточните поиск.
        </p>
      )}
    </>
  )
}

function ASResults({ q, ...rest }: { q: string } & ResultProps) {
  const s = q.trim()
  const res = useAsync(async () => (s ? api.get<ASEntry[]>(`ipinfo/as?q=${encodeURIComponent(s)}`) : []), [s])
  const num = s.replace(/^as/i, '')
  const noDB = res.error instanceof ApiError && res.error.status === 503
  if (!s) return <p className="small muted catalog-empty">Начните вводить номер или название.</p>
  if (noDB) {
    // Without the ASN database only a number can be looked up.
    return (
      <>
        <p className="small muted">Поиск по названию работает, когда в настройках включены сведения об IP. Номер можно ввести и так.</p>
        {/^\d{1,10}$/.test(num) && (
          <div className="catalog-rows" role="list">
            <Row pick={{ kind: 'asn', name: num, label: `AS${num}` }} {...rest} />
          </div>
        )}
      </>
    )
  }
  if (res.error) return <Notice tone="error">{res.error.message}</Notice>
  if (!res.data) return <Loading />
  return (
    <div className="catalog-rows" role="list">
      {res.data.map((a) => (
        <Row key={a.asn} pick={{ kind: 'asn', name: String(a.asn), label: `AS${a.asn}` }} note={`${a.org}, ${count(a.networks, ['сеть', 'сети', 'сетей'])} в базе`} {...rest} />
      ))}
      {res.data.length === 0 && <p className="small muted catalog-empty">Ничего не нашлось по запросу «{q}».</p>}
    </div>
  )
}

function Row({ pick, note, picked, existing, url, toggle, show, shown }: { pick: Pick; note?: string } & ResultProps) {
  const added = existing.includes(url(pick))
  const on = picked.has(key(pick))
  const label = note ? `${pick.label} ${note}` : pick.label
  return (
    <div className={shown && key(shown) === key(pick) ? 'catalog-row is-shown' : 'catalog-row'} role="listitem">
      <input type="checkbox" className="pick" checked={on || added} disabled={added} onChange={() => toggle(pick)} aria-label={`Выбрать ${label}`} />
      <button type="button" className="catalog-name" onClick={() => show(pick)} title="Показать, что внутри">
        <span className="mono-soft">{pick.label}</span>
        {note && <span className="small muted catalog-note">{note}</span>}
      </button>
      {added && <span className="tag tag-muted">уже в наборе</span>}
    </div>
  )
}

/** The start of a list: how many rules and the first of them. */
function PreviewPane({ pick }: { pick: Pick | null }) {
  const res = useAsync(async () => (pick ? api.post<CatalogPreview>('catalog/preview', { kind: pick.kind, name: pick.name }) : null), [pick?.kind, pick?.name])
  return (
    <div className="catalog-preview" aria-live="polite">
      {!pick ? (
        <p className="small muted">Нажмите на название, чтобы увидеть, что в списке.</p>
      ) : res.error ? (
        <Notice tone="error">{errorText(res.error)}</Notice>
      ) : !res.data ? (
        <Loading />
      ) : (
        <div className="stack-s">
          <h3 className="mirror-sub mono">{pick.label}</h3>
          <span className="small">{count(res.data.count, ['правило', 'правила', 'правил'])}</span>
          <pre className="code catalog-sample">{res.data.sample.join('\n')}</pre>
          {res.data.count > res.data.sample.length && <span className="small muted">и ещё {fmtNum(res.data.count - res.data.sample.length)}</span>}
        </div>
      )}
    </div>
  )
}
