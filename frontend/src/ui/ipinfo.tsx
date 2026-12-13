import { Fragment, type ReactNode, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconExternalLink, IconRefresh, IconSearch, IconWorld } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, dateTime, fmtBytes, fmtNum, relTime } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { CatalogPreview, IPInfo, IPInfoStatus, OwnerShare, OwnersSummary } from '../lib/types'
import { Button, Loading, Notice, Switch } from './core'
import { Modal, useOverlay } from './overlay'

const NETWORKS: [string, string, string] = ['сеть', 'сети', 'сетей']

/** A rule that holds an IP address or network: 1.2.3.0/24, IP-CIDR,…, 2a00::/16. */
export function looksLikeNetwork(rule: string) {
  return rule.split(',').some((p) => /^\s*(\d{1,3}(\.\d{1,3}){3}|[0-9a-f]*:[0-9a-f:.]*)(\/\d{1,3})?\s*$/i.test(p) && /[\d]/.test(p))
}

/** Looks up the owners of the networks among rules, a page at a time. */
export function useIPInfo(rules: string[] | undefined) {
  const nets = (rules || []).filter(looksLikeNetwork)
  const key = nets.join('\n')
  const res = useAsync(
    async () => (nets.length ? api.post<{ ready: boolean; items: IPInfo[] }>('ipinfo/lookup', { items: nets }) : { ready: false, items: [] }),
    [key],
  )
  const map = new Map((res.data?.items || []).map((i) => [i.query, i]))
  return { ready: !!res.data?.ready, get: (rule: string) => map.get(rule) }
}

/** "Тайбэй, Тайвань" or just the country. */
export function placeText(i: IPInfo) {
  return [i.city, i.city && i.region && i.region !== i.city ? i.region : '', i.countryName].filter(Boolean).join(', ')
}

/** The owner and place under a rule in a list. */
export function OwnerLine({ info }: { info?: IPInfo }) {
  if (!info || info.notIp || (!info.asn && !info.country)) return null
  const place = placeText(info)
  return (
    <span className="ip-owner">
      {info.owners && info.owners > 1 ? (
        <span>{info.many ? 'много владельцев' : `${count(info.owners, ['владелец', 'владельца', 'владельцев'])}`}</span>
      ) : info.asn ? (
        <span>
          <span className="ip-asn">AS{info.asn}</span> {info.org}
        </span>
      ) : null}
      {place && <span className="ip-place">{place}</span>}
    </span>
  )
}

/** What the databases say about one network, with ways to go further. */
export function NetworkCard({
  rule,
  onClose,
  addTo,
}: {
  rule: string | null
  onClose: () => void
  /** Adds the networks of an autonomous system to the set being viewed. */
  addTo?: { name: string; add: (url: string) => Promise<void> }
}) {
  const res = useAsync(
    async () => (rule ? api.post<{ ready: boolean; items: IPInfo[] }>('ipinfo/lookup', { items: [rule] }) : null),
    [rule],
  )
  const info = res.data?.items[0]
  return (
    <Modal open={!!rule} onClose={onClose} title={info?.network || rule || ''}>
      {!res.data ? (
        <Loading />
      ) : !res.data.ready ? (
        <Notice>
          Сведения об IP выключены или базы ещё скачиваются. Включить можно в <Link to="/settings">настройках</Link>.
        </Notice>
      ) : info ? (
        <NetworkFacts info={info} addTo={addTo} />
      ) : null}
    </Modal>
  )
}

/** here: shown on the search page itself, so no link back to it. */
export function NetworkFacts({ info, addTo, here }: { info: IPInfo; addTo?: { name: string; add: (url: string) => Promise<void> }; here?: boolean }) {
  const net = info.network || info.query
  return (
    <div className="stack">
      <dl className="facts ip-facts">
        <dt>Владелец</dt>
        <dd>
          {info.asn ? (
            <>
              <span className="ip-asn">AS{info.asn}</span> {info.org}
            </>
          ) : (
            'неизвестен'
          )}
        </dd>
        {info.owners && info.owners > 1 ? (
          <>
            <dt>Внутри сети</dt>
            <dd>
              {info.many ? 'больше' : ''} {count(info.owners, ['владелец', 'владельца', 'владельцев'])}, выше показан владелец первого адреса
            </dd>
          </>
        ) : null}
        <dt>Страна</dt>
        <dd>{info.countryName || 'неизвестна'}</dd>
        {(info.city || info.region) && (
          <>
            <dt>Город</dt>
            <dd>{[info.city, info.region].filter(Boolean).join(', ')}</dd>
          </>
        )}
      </dl>
      {info.asn ? <ASNetworks asn={info.asn} org={info.org} addTo={addTo} /> : null}
      <div className="ip-links">
        {!here && (
          <Link className="btn btn-ghost btn-sm" to={`/audit?q=${encodeURIComponent(net)}`}>
            <IconSearch size={15} /> Где ещё встречается
          </Link>
        )}
        <a className="btn btn-ghost btn-sm" href={`https://bgp.tools/prefix/${net}`} target="_blank" rel="noopener noreferrer">
          <IconExternalLink size={15} /> bgp.tools
        </a>
        {info.asn ? (
          <a className="btn btn-ghost btn-sm" href={`https://bgp.he.net/AS${info.asn}`} target="_blank" rel="noopener noreferrer">
            <IconExternalLink size={15} /> bgp.he.net
          </a>
        ) : null}
      </div>
      <Attribution />
    </div>
  )
}

/** All networks of an autonomous system, from the MetaCubeX catalog. */
function ASNetworks({ asn, org, addTo }: { asn: number; org?: string; addTo?: { name: string; add: (url: string) => Promise<void> } }) {
  const { toast } = useOverlay()
  const [p, setP] = useState<CatalogPreview | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const look = async () => {
    setBusy(true)
    setErr('')
    try {
      setP(await api.post<CatalogPreview>('catalog/preview', { kind: 'asn', name: String(asn) }))
    } catch (e) {
      setErr(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const add = async () => {
    if (!p || !addTo) return
    setBusy(true)
    try {
      await addTo.add(p.url)
      toast(`Сети AS${asn} добавлены источником в «${addTo.name}»`)
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="ip-asnets">
      <div className="spread">
        <span className="small">
          Все сети AS{asn}
          {org ? ` (${org})` : ''} есть готовым списком у MetaCubeX.
        </span>
        {!p && (
          <Button size="sm" busy={busy} onClick={() => void look()}>
            Показать
          </Button>
        )}
      </div>
      {err && <span className="small text-error">{err}</span>}
      {p && (
        <div className="stack-s">
          <span className="small muted">
            В списке {count(p.count, NETWORKS)}. Он обновляется вместе с набором, куда его добавить.
          </span>
          <div className="row-flex">
            {addTo && (
              <Button size="sm" variant="primary" busy={busy} onClick={() => void add()}>
                Добавить в «{addTo.name}»
              </Button>
            )}
            <Link className="btn btn-sm btn-secondary" to={`/rulesets/new?url=${encodeURIComponent(p.url)}`}>
              Новый набор из них
            </Link>
          </div>
        </div>
      )}
    </div>
  )
}

/** The credit the DB-IP licence asks for. */
export function Attribution() {
  return (
    <p className="small muted">
      Данные:{' '}
      <a href="https://db-ip.com" target="_blank" rel="noopener noreferrer">
        IP Geolocation by DB-IP
      </a>
      , приблизительные.
    </p>
  )
}

// ---- owners of a set ---------------------------------------------------------

/** Whom the networks of a set belong to: the top owners and countries. */
export function OwnersPanel({ id, version }: { id: string; version: number }) {
  const res = useAsync(() => api.get<{ ready: boolean; summary: OwnersSummary }>(`rulesets/${id}/owners`), [id, version])
  const [all, setAll] = useState(false)
  const s = res.data?.summary
  if (!res.data?.ready || !s || s.networks === 0) return null
  const shown = all ? 10 : 5
  return (
    <section className="panel owners">
      <div className="panel-head">
        <div>
          <h2>Кому принадлежат сети</h2>
          <p>
            {count(s.networks, NETWORKS)} по владельцам и странам
            {s.unknown ? `, у ${count(s.unknown, ['сети', 'сетей', 'сетей'])} владелец неизвестен` : ''}
          </p>
        </div>
        {(s.owners.length > 5 || s.countries.length > 5) && (
          <button type="button" className="link-btn small" onClick={() => setAll((v) => !v)} aria-expanded={all}>
            {all ? 'Свернуть' : 'Показать десять'}
          </button>
        )}
      </div>
      <div className="owners-grid">
        <ShareList
          title="Владельцы"
          total={s.networks}
          rows={s.owners.slice(0, shown)}
          rest={s.otherOwners + s.owners.slice(shown).reduce((n, x) => n + x.count, 0)}
          label={(x) => (
            <>
              <span className="ip-asn">AS{x.asn}</span> {x.org}
            </>
          )}
        />
        <ShareList
          title="Страны"
          total={s.networks}
          rows={s.countries.slice(0, shown)}
          rest={s.otherCountries + s.countries.slice(shown).reduce((n, x) => n + x.count, 0)}
          label={(x) => <>{x.name || x.country}</>}
        />
      </div>
      <div className="panel-body owners-foot">
        <Attribution />
      </div>
    </section>
  )
}

function ShareList({ title, total, rows, rest, label }: { title: string; total: number; rows: OwnerShare[]; rest: number; label: (x: OwnerShare) => ReactNode }) {
  const max = Math.max(1, ...rows.map((r) => r.count))
  const pct = (n: number) => {
    const v = (n / total) * 100
    return v < 1 ? '<1%' : `${Math.round(v)}%`
  }
  return (
    <div className="share-list">
      <h3 className="share-title">{title}</h3>
      {rows.map((r) => (
        <div key={r.asn || r.country} className="share-row" title={`${count(r.count, NETWORKS)} из ${fmtNum(total)}, ${pct(r.count)}`}>
          <span className="share-label truncate">{label(r)}</span>
          <span className="share-num">
            {fmtNum(r.count)} <span className="muted">{pct(r.count)}</span>
          </span>
          <span className="share-track" aria-hidden>
            <i style={{ width: `${Math.max(2, (r.count / max) * 100)}%` }} />
          </span>
        </div>
      ))}
      {rest > 0 && (
        <p className="small muted">
          Остальные: {count(rest, NETWORKS)}, {pct(rest)}
        </p>
      )}
    </div>
  )
}

// ---- settings ----------------------------------------------------------------

const BASE_LABEL: Record<string, string> = { asn: 'Владельцы сетей', country: 'Страны', city: 'Города и страны' }

const MONTHS = ['январь', 'февраль', 'март', 'апрель', 'май', 'июнь', 'июль', 'август', 'сентябрь', 'октябрь', 'ноябрь', 'декабрь']

function monthText(m: string) {
  const [y, mm] = m.split('-')
  const i = Number(mm) - 1
  return MONTHS[i] ? `${MONTHS[i]} ${y}` : m
}

/** The IP databases: on or off, cities or not, what is on the server. */
export function IPInfoPanel() {
  const { toast } = useOverlay()
  const st = useAsync(() => api.get<IPInfoStatus>('ipinfo'), [])
  const [busy, setBusy] = useState(false)
  useInterval(() => void st.reload(), st.data?.updating ? 2000 : 60_000)
  const d = st.data
  const save = async (next: { enabled: boolean; cities: boolean }) => {
    setBusy(true)
    try {
      st.setData(await api.put<IPInfoStatus>('ipinfo', next))
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  const update = async () => {
    try {
      st.setData(await api.post<IPInfoStatus>('ipinfo/update'))
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>
            <IconWorld size={17} className="muted" aria-hidden /> Сведения об IP-адресах
          </h2>
          <p>Владелец сети (AS), страна и город рядом с IP в наборах</p>
        </div>
      </div>
      <div className="panel-body stack">
        {!d ? (
          <Loading />
        ) : (
          <>
            <Switch checked={d.enabled} onChange={(v) => void save({ enabled: v, cities: d.cities })} label="Показывать сведения" disabled={busy} />
            {d.enabled && (
              <div className="stack-s">
                <Switch checked={d.cities} onChange={(v) => void save({ enabled: true, cities: v })} label="С городами" disabled={busy} />
                <p className="small muted">
                  {d.cities
                    ? 'База городов: около 60 МБ для скачивания, на сервере около 130 МБ.'
                    : 'Без городов базы занимают около 20 МБ. С городами ещё около 130 МБ.'}
                </p>
              </div>
            )}
            {d.enabled && (
              <>
                {d.bases.length > 0 && (
                  <dl className="facts">
                    {d.bases.map((b) => (
                      <Fragment key={b.kind}>
                        <dt>{BASE_LABEL[b.kind]}</dt>
                        <dd title={`собрана ${dateTime(b.built)}`}>
                          {monthText(b.month.slice(0, 7))}, {fmtBytes(b.size)}
                        </dd>
                      </Fragment>
                    ))}
                  </dl>
                )}
                {d.updating ? (
                  <Loading>Скачиваю базы DB-IP…</Loading>
                ) : d.error ? (
                  <Notice tone="error">Не удалось скачать: {d.error}. Панель попробует снова через несколько часов.</Notice>
                ) : null}
                <div className="spread">
                  <span className="small muted">
                    Новые базы выходят в начале месяца, панель забирает их сама
                    {d.checkedAt ? `, последняя проверка ${relTime(d.checkedAt)}` : ''}.
                  </span>
                  <Button size="sm" variant="ghost" icon={<IconRefresh size={15} />} disabled={d.updating} onClick={() => void update()}>
                    Проверить сейчас
                  </Button>
                </div>
              </>
            )}
            <Attribution />
          </>
        )}
      </div>
    </section>
  )
}
