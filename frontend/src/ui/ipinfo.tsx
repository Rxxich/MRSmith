import { Fragment, type ReactNode, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconExternalLink, IconRefresh, IconSearch, IconWorld } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, dateTime, fmtBytes, fmtNum, relTime } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { CatalogPreview, IPInfo, IPInfoStatus, OwnerShare, OwnersSummary } from '../lib/types'
import { Button, Loading, Notice, Segmented, Switch } from './core'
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

const DOUBT = 'Город приблизительный: две базы не подтверждают друг друга'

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
      {place && (
        <span className="ip-place" title={info.doubt && info.city ? DOUBT : undefined}>
          {info.doubt && info.city ? '≈ ' : ''}
          {place}
        </span>
      )}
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
          Сведения об IP выключены или базы ещё скачиваются. Включить можно в <Link to="/settings?tab=ip">настройках</Link>.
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
            <dd>
              {[info.city, info.region].filter(Boolean).join(', ')}
              {info.doubt && info.city && <span className="small muted ip-doubt">{DOUBT}</span>}
            </dd>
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

/** The credits the licences of the databases ask for. */
export function Attribution({ credits }: { credits?: IPInfoStatus['credits'] }) {
  const st = useAsync(async () => credits ?? (await api.get<IPInfoStatus>('ipinfo')).credits, [credits])
  const list = credits ?? st.data ?? []
  if (!list.length) return null
  return (
    <p className="small muted">
      Данные:{' '}
      {list.map((c, i) => (
        <Fragment key={c.url}>
          {i > 0 && ', '}
          <a href={c.url} target="_blank" rel="noopener noreferrer">
            {c.text}
          </a>
        </Fragment>
      ))}
      . Места приблизительные.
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

const BASE_LABEL: Record<string, string> = {
  asn: 'Владельцы: DB-IP',
  country: 'Страны: DB-IP',
  city: 'Города: DB-IP',
  geolite4: 'Города: GeoLite2, IPv4',
  geolite6: 'Города: GeoLite2, IPv6',
  geoasn: 'Владельцы: GeoLite2',
  bgpasn: 'Владельцы: маршруты BGP',
}

type Depth = 'country' | 'city' | 'precise'

const DEPTHS: { value: Depth; label: string; text: string }[] = [
  { value: 'country', label: 'Страны', text: 'Владелец сети и страна. На сервере около 20 МБ.' },
  { value: 'city', label: 'Города', text: 'База городов DB-IP. Скачать 60 МБ, на сервере около 135 МБ.' },
  {
    value: 'precise',
    label: 'Города точнее',
    text: 'К DB-IP добавляются GeoLite2 и владельцы по маршрутам BGP. Скачать ещё 67 МБ, на сервере около 200 МБ. Город верен чаще: в пределах 25 км 67% вместо 58%, у адресов России и соседей 78% вместо 74%, у дата-центров 72% вместо 68% (проверено на 14 600 устройствах RIPE Atlas). Знак ≈ стоит там, где базы расходятся.',
  },
]

const MONTHS = ['январь', 'февраль', 'март', 'апрель', 'май', 'июнь', 'июль', 'август', 'сентябрь', 'октябрь', 'ноябрь', 'декабрь']

function monthText(m: string) {
  const [y, mm, dd] = m.split('-')
  const i = Number(mm) - 1
  if (dd) return `${dd}.${mm}.${y}`
  return MONTHS[i] ? `${MONTHS[i]} ${y}` : m
}

/** The IP databases: on or off, cities or not, what is on the server. */
export function IPInfoPanel() {
  const { toast } = useOverlay()
  const st = useAsync(() => api.get<IPInfoStatus>('ipinfo'), [])
  const [busy, setBusy] = useState(false)
  useInterval(() => void st.reload(), st.data?.updating ? 2000 : 60_000)
  const d = st.data
  const depth: Depth = d?.precise ? 'precise' : d?.cities ? 'city' : 'country'
  const save = async (enabled: boolean, to: Depth) => {
    setBusy(true)
    try {
      st.setData(await api.put<IPInfoStatus>('ipinfo', { enabled, cities: to !== 'country', precise: to === 'precise' }))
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
            <Switch checked={d.enabled} onChange={(v) => void save(v, depth)} label="Показывать сведения" disabled={busy} />
            {d.enabled && (
              <div className="stack-s">
                <Segmented value={depth} options={DEPTHS} onChange={(v) => void save(true, v)} label="Подробность" />
                <p className="small muted">{DEPTHS.find((x) => x.value === depth)?.text}</p>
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
                          {monthText(b.month)}, {fmtBytes(b.size)}
                        </dd>
                      </Fragment>
                    ))}
                  </dl>
                )}
                {d.updating ? (
                  <Loading>Скачиваю базы…</Loading>
                ) : d.error ? (
                  <Notice tone="error">Не удалось скачать: {d.error}. Панель попробует снова через несколько часов.</Notice>
                ) : null}
                <div className="spread">
                  <span className="small muted">
                    {d.precise ? 'DB-IP выходит раз в месяц, остальные дважды в неделю' : 'Новые базы выходят в начале месяца'}, панель забирает их сама
                    {d.checkedAt ? `, последняя проверка ${relTime(d.checkedAt)}` : ''}.
                  </span>
                  <Button size="sm" variant="ghost" icon={<IconRefresh size={15} />} disabled={d.updating} onClick={() => void update()}>
                    Проверить сейчас
                  </Button>
                </div>
              </>
            )}
            <Attribution credits={d.credits} />
          </>
        )}
      </div>
    </section>
  )
}
