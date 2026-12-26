import { Fragment, useEffect, useState } from 'react'
import { IconChevronDown, IconFilter, IconFlagOff, IconWorld, IconNetwork, IconServer2 } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, dateTime, flagOf, fmtNum, relTime } from '../lib/format'
import { useAsync, useDebounced, useInterval, useKept } from '../lib/hooks'
import { setRussian, useRussianRules } from '../lib/russian'
import type { AddrInfo, DestDetail, DestPart, DestReport, DestRow } from '../lib/types'
import { Button, CopyButton, Loading, Notice, SearchBox, Segmented, Select } from '../ui/core'
import { useOverlay } from '../ui/overlay'
import { Pager, usePages } from '../ui/pager'
import { RuMark } from './XrayRussian'

export type DestKind = 'site' | 'ip' | 'net'

const SORTS = ['conns', 'users', 'last', 'name'] as const
type Sort = (typeof SORTS)[number]

const NAMES: [string, string, string] = ['поддомен', 'поддомена', 'поддоменов']
const ADDRS: [string, string, string] = ['адрес', 'адреса', 'адресов']
const USERS: [string, string, string] = ['клиент', 'клиента', 'клиентов']

/** What usually listens on a port. */
const PORTS: Record<number, string> = {
  22: 'SSH',
  25: 'почта',
  53: 'DNS',
  80: 'HTTP',
  123: 'время',
  443: 'HTTPS',
  465: 'почта',
  587: 'почта',
  853: 'DNS',
  993: 'почта',
  1935: 'RTMP',
  3389: 'RDP',
  3478: 'звонки',
  5222: 'мессенджер',
  5223: 'push Apple',
  5228: 'push Google',
  6881: 'BitTorrent',
  51820: 'WireGuard',
}

const portText = (p: number) => (PORTS[p] ? `${p} ${PORTS[p]}` : String(p))
const isBlock = (out: string) => /block|black|reject|deny/i.test(out)

function share(n: number, of: number) {
  const v = of > 0 ? (n / of) * 100 : 0
  return v < 0.1 ? '<0,1%' : v < 10 ? `${v.toFixed(1).replace('.', ',')}%` : `${Math.round(v)}%`
}

/** Where the clients went: sites, bare addresses, and whose networks those are. */
export function Dests({
  filter,
  empty,
  kind,
  onKind,
  nodeName,
  onUser,
  onHost,
  onIP,
}: {
  /** The query string of the page's filters. */
  filter: string
  /** What to say when there is nothing. */
  empty: string
  kind: DestKind
  onKind: (k: DestKind) => void
  nodeName: (id: string) => string
  /** The journal of a client, at this destination if it can be named. */
  onUser: (u: string, host?: string) => void
  onHost: (h: string) => void
  onIP: (ip: string) => void
}) {
  const [text, setText] = useState('')
  const [sort, setSort] = useKept('sort.dests', SORTS, 'conns')
  const [open, setOpen] = useState('')
  // the address looked up last stays marked: easy to find on the way back
  const [looked, setLooked] = useState('')
  const q = useDebounced(text.trim(), 300)
  useEffect(() => setOpen(''), [filter, kind, q, sort])
  const list = `${filter}&kind=${kind}&sort=${sort}${q ? `&q=${encodeURIComponent(q)}` : ''}`
  const at = usePages('dests', list)
  const qs = `${list}&page=${at.page}&size=${at.size}`
  const res = useAsync(() => api.get<{ report: DestReport; owners: boolean }>(`xray/dests?${qs}`), [qs])
  useInterval(() => res.poll(), 60_000)
  useRussianRules(res.reload)
  const r = res.data?.report
  const top = Math.max(1, ...(r?.rows || []).map((x) => x.conns))
  const n = (v?: number) => (v === undefined ? '' : ` ${fmtNum(v)}`)

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Куда ходили</h2>
          <p>
            {kind === 'site'
              ? 'Сайты по имени. Нажмите строку: внутри поддомены и клиенты'
              : kind === 'ip'
                ? 'Подключения сразу по IP, без имени сайта: мессенджеры, звонки, игры, DNS'
                : 'Те же IP-адреса, собранные по владельцам сетей (AS)'}
          </p>
        </div>
        <Segmented
          label="Что показать"
          value={kind}
          onChange={onKind}
          options={[
            { value: 'site', label: `Сайты${n(r?.sites)}`, icon: <IconWorld size={15} aria-hidden /> },
            { value: 'ip', label: `IP-адреса${n(r?.ips)}`, icon: <IconServer2 size={15} aria-hidden /> },
            { value: 'net', label: `Сети${n(r?.nets)}`, icon: <IconNetwork size={15} aria-hidden /> },
          ]}
        />
      </div>
      <div className="dest-tools">
        <SearchBox
          value={text}
          onChange={setText}
          placeholder={kind === 'site' ? 'Имя сайта или поддомена' : kind === 'ip' ? 'Адрес, владелец, AS или страна' : 'Владелец, AS или адрес'}
        />
        <Select value={sort} onChange={(e) => setSort(e.target.value as Sort)} aria-label="Порядок">
          <option value="conns">По подключениям</option>
          <option value="users">По числу клиентов</option>
          <option value="last">Сначала новые</option>
          <option value="name">По имени</option>
        </Select>
      </div>
      {res.error && (
        <div className="panel-body">
          <Notice tone="error">{res.error.message}</Notice>
        </div>
      )}
      {kind !== 'site' && res.data && !res.data.owners && (
        <div className="panel-body">
          <Notice>Чтобы видеть владельцев и страны, включите сведения об IP-адресах в настройках.</Notice>
        </div>
      )}
      {!r ? (
        !res.error && <Loading />
      ) : r.total === 0 ? (
        <div className="panel-body small muted">{q ? 'Ничего не нашлось.' : empty}</div>
      ) : (
        <>
          <div className="dest-list" role="table" aria-busy={res.loading}>
            <div className="dest-row dest-th" role="row">
              <span role="columnheader">{kind === 'site' ? 'Сайт' : kind === 'ip' ? 'Адрес и владелец' : 'Владелец'}</span>
              <span role="columnheader">Подключения</span>
              <span role="columnheader">Клиенты</span>
              <span role="columnheader">Активность</span>
              <span role="columnheader">Последнее</span>
            </div>
            {r.rows.map((d) => (
              <Fragment key={d.key}>
                <div
                  className={`dest-row dest-item${d.ruConns ? ' dest-ru' : ''}${open === d.key ? ' is-open' : ''}`}
                  role="row"
                  onClick={() => {
                    // text being selected with the mouse is not a click
                    if (!window.getSelection()?.toString()) setOpen(open === d.key ? '' : d.key)
                  }}
                >
                  <span role="cell" className="dest-name">
                    {/* its click is the row's; here for the keyboard */}
                    <button type="button" className="dest-toggle" aria-expanded={open === d.key} aria-label={`Подробнее: ${d.title || d.org || d.key}`}>
                      <IconChevronDown size={15} aria-hidden />
                    </button>
                    <span>
                      {kind === 'ip' ? <Address ip={d.key} looked={looked === d.key} onLook={() => setLooked(d.key)} /> : <Title d={d} kind={kind} />}
                      <small>
                        <Under d={d} kind={kind} />
                      </small>
                    </span>
                  </span>
                  <span role="cell" className="dest-conns">
                    <span>
                      <b>{fmtNum(d.conns)}</b> <small>{share(d.conns, r.conns)}</small>
                    </span>
                    <span className="dest-bar" aria-hidden>
                      <i style={{ width: `${Math.max(1, (d.conns / top) * 100)}%` }} />
                    </span>
                  </span>
                  <span role="cell" className="tnum">
                    {fmtNum(d.users)}
                  </span>
                  <span role="cell">
                    <Bars values={d.spark} />
                  </span>
                  <span role="cell" className="small muted" title={dateTime(d.last)}>
                    {relTime(d.last)}
                  </span>
                </div>
                {open === d.key && <Detail d={d} kind={kind} filter={filter} nodeName={nodeName} onUser={onUser} onHost={onHost} onIP={onIP} />}
              </Fragment>
            ))}
          </div>
          <Pager at={at} total={r.total} />
        </>
      )}
    </section>
  )
}

/** An address: a click looks it up on ipinfo.io, the button copies it. */
function Address({ ip, looked, onLook }: { ip: string; looked: boolean; onLook: () => void }) {
  return (
    <span className="dest-ip" onClick={(e) => e.stopPropagation()}>
      <b className="mono">
        <a
          className={looked ? 'is-looked' : undefined}
          href={`https://ipinfo.io/${ip}`}
          target="_blank"
          rel="noopener noreferrer"
          title="Открыть на ipinfo.io"
          onClick={onLook}
          onAuxClick={onLook}
        >
          {/* only an IPv6 address may go on in the next line, and only between its parts */}
          {ip.split(/(?<=:)/).map((part, i) => (
            <Fragment key={i}>
              {i > 0 && <wbr />}
              {part}
            </Fragment>
          ))}
        </a>
      </b>
      <CopyButton text={ip} label="Скопировать адрес" />
    </span>
  )
}

/** A Russian address whose network the admin does not mind. */
function SkipNet({ d }: { d: DestRow }) {
  const { toast } = useOverlay()
  const [busy, setBusy] = useState(false)
  if (!d.asn || (d.ru !== 'as' && d.ru !== 'geo')) return null
  const skip = async () => {
    setBusy(true)
    try {
      await setRussian({ add: `AS${d.asn}${d.org ? ` # ${d.org.replaceAll('#', '')}` : ''}` })
      toast(`AS${d.asn} больше не считается российской. Вернуть можно в настройках фильтра «Россия»`)
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <Button size="sm" variant="ghost" busy={busy} icon={<IconFlagOff size={15} />} onClick={skip} title="Фильтр «Россия» перестанет срабатывать на адреса этой сети">
      Не считать AS{d.asn} российской
    </Button>
  )
}

function Title({ d, kind }: { d: DestRow; kind: DestKind }) {
  if (kind === 'site') return <b className="truncate">{d.title || d.key}</b>
  return <b className="truncate">{d.asn ? d.org || `AS${d.asn}` : 'Владелец неизвестен'}</b>
}

export function Owner({ i, place = true }: { i: AddrInfo; place?: boolean }) {
  return (
    <>
      {i.asn ? (
        <span>
          <span className="ip-asn">AS{i.asn}</span> {i.org}
        </span>
      ) : null}
      {place && i.country ? (
        <span>
          {flagOf(i.country)} {[i.city, i.countryName].filter(Boolean).join(', ')}
        </span>
      ) : null}
    </>
  )
}

function Under({ d, kind }: { d: DestRow; kind: DestKind }) {
  const blocked = d.outs?.filter(isBlock) || []
  return (
    <>
      <RuMark why={d.ru} blocked={!d.ruConns} />
      {kind === 'site' && d.names > 1 && <span>{count(d.names, NAMES)}</span>}
      {kind === 'ip' && (d.asn || d.country ? <Owner i={d} /> : <span>владелец неизвестен</span>)}
      {kind === 'net' && (
        <>
          {d.asn ? <span className="ip-asn">AS{d.asn}</span> : null}
          <span>{count(d.names, ADDRS)}</span>
        </>
      )}
      {d.ports && d.ports.length > 0 && (
        <span>
          {d.ports.length > 1 ? 'порты' : 'порт'} {d.ports.slice(0, 4).join(', ')}
        </span>
      )}
      {blocked.length > 0 && <span className="dest-block">правило {blocked.join(', ')}</span>}
    </>
  )
}

function Bars({ values }: { values: number[] }) {
  const hi = Math.max(1, ...values)
  const w = 100 / values.length
  return (
    <svg className="dest-spark" viewBox="0 0 100 24" preserveAspectRatio="none" aria-hidden>
      {values.map((v, i) => {
        const h = v ? Math.max(2, (v / hi) * 23) : 1
        return <rect key={i} x={i * w + 0.5} y={24 - h} width={w - 1} height={h} className={v ? '' : 'off'} />
      })}
    </svg>
  )
}

function Detail({
  d,
  kind,
  filter,
  nodeName,
  onUser,
  onHost,
  onIP,
}: {
  d: DestRow
  kind: DestKind
  filter: string
  nodeName: (id: string) => string
  /** The journal of a client, at this destination if it can be named. */
  onUser: (u: string, host?: string) => void
  onHost: (h: string) => void
  onIP: (ip: string) => void
}) {
  const res = useAsync(() => api.get<DestDetail>(`xray/dest?${filter}&kind=${kind}&key=${encodeURIComponent(d.key)}`), [filter, kind, d.key])
  useRussianRules(res.reload)
  const x = res.data
  return (
    <div className="dest-detail">
      <dl className="dest-facts">
        <div>
          <dt>Порты</dt>
          <dd>{d.ports?.length ? d.ports.map(portText).join(', ') : 'нет данных'}</dd>
        </div>
        <div>
          <dt>Куда направил Xray</dt>
          <dd>{d.outs?.length ? d.outs.join(', ') : 'нет данных'}</dd>
        </div>
        <div>
          <dt>Ноды</dt>
          <dd>{d.nodes.map(nodeName).join(', ')}</dd>
        </div>
        <div>
          <dt>Впервые за период</dt>
          <dd>{dateTime(d.first)}</dd>
        </div>
      </dl>
      {res.error && <Notice tone="error">{res.error.message}</Notice>}
      {!x ? (
        !res.error && <Loading />
      ) : (
        <div className="dest-cols">
          {kind !== 'ip' && (
            <Parts
              title={kind === 'site' ? count(d.names, NAMES) : count(d.names, ADDRS)}
              rows={x.names}
              more={x.moreNames}
              total={d.conns}
              under={(p) => (kind === 'net' ? <Owner i={{ country: p.country, countryName: p.countryName, city: p.city }} /> : null)}
              hint="Показать только его"
              onPick={onHost}
            />
          )}
          <Who title={count(d.users, USERS)} rows={x.userList} more={x.moreUsers} onUser={(u) => onUser(u, kind === 'net' ? undefined : d.key)} onIP={onIP} />
        </div>
      )}
      <div className="row-flex">
        {kind !== 'net' && (
          <Button size="sm" variant="ghost" icon={<IconFilter size={15} />} onClick={() => onHost(d.key)}>
            Отфильтровать всю страницу
          </Button>
        )}
        <SkipNet d={d} />
      </div>
    </div>
  )
}

function Parts({
  title,
  rows,
  more = 0,
  total,
  under,
  hint,
  onPick,
}: {
  title: string
  rows: DestPart[]
  more?: number
  total: number
  under?: (p: DestPart) => React.ReactNode
  hint: string
  onPick: (name: string) => void
}) {
  return (
    <div className="dest-parts">
      <h3>{title}</h3>
      <div className="dest-scroll">
        {rows.map((p) => (
          <div key={p.name} className={p.ru ? 'dest-part dest-ru' : 'dest-part'}>
            <span className="dest-part-name">
              {p.name ? (
                <button type="button" className="link-btn mono truncate" title={hint} onClick={() => onPick(p.name)}>
                  {p.name}
                </button>
              ) : (
                <span className="muted">без ID</span>
              )}
              {under && <small>{under(p)}</small>}
            </span>
            <span className="dest-bar" aria-hidden>
              <i style={{ width: `${Math.max(1, (p.conns / Math.max(1, total)) * 100)}%` }} />
            </span>
            <span className="tnum small" title={`последнее подключение ${dateTime(p.last)}`}>
              {fmtNum(p.conns)}
            </span>
          </div>
        ))}
        {more > 0 && <p className="small muted">И ещё {fmtNum(more)}, найти их можно поиском.</p>}
      </div>
    </div>
  )
}

/** The clients of a destination: when each was there last, and from which address. */
function Who({ title, rows, more = 0, onUser, onIP }: { title: string; rows: DestPart[]; more?: number; onUser: (u: string) => void; onIP: (ip: string) => void }) {
  const [all, setAll] = useState<Set<string>>(() => new Set())
  return (
    <div className="dest-parts">
      <h3>{title}, последние сверху</h3>
      <div className="dest-scroll">
        {rows.map((p) => {
          const addrs = p.addrs || []
          const open = all.has(p.name)
          return (
            <div key={p.name} className="dest-part dest-who">
              <span className="tnum small muted nowrap" title="Последнее подключение">
                {dateTime(p.last)}
              </span>
              {p.name ? (
                <button type="button" className="link-btn mono truncate" title="Когда этот клиент сюда заходил" onClick={() => onUser(p.name)}>
                  {p.name}
                </button>
              ) : (
                <span className="muted">без ID</span>
              )}
              <span className="who-ips">
                {(open ? addrs : addrs.slice(0, 1)).map((a) => (
                  <span key={a.ip} className="who-line">
                    <button type="button" className="who-ip mono" title={`Подключений отсюда: ${fmtNum(a.conns)}, последнее ${dateTime(a.last)}. Показать всех с этого адреса`} onClick={() => onIP(a.ip)}>
                      {a.ip}
                    </button>
                    {open && <small className="nowrap">{dateTime(a.last)}</small>}
                  </span>
                ))}
                {addrs.length > 1 && !open && (
                  <button type="button" className="link-btn small" onClick={() => setAll(new Set(all).add(p.name))}>
                    ещё {count(addrs.length - 1, ADDRS)}
                  </button>
                )}
                {!!p.unsure && (
                  <span className="muted" title="Агент на ноде старый: он не сообщает, с какого адреса шло подключение. Обновите его">
                    {addrs.length ? `${fmtNum(p.unsure)} без адреса` : 'адрес неизвестен'}
                  </span>
                )}
              </span>
              <span className="tnum small" title="подключений">
                {fmtNum(p.conns)}
              </span>
            </div>
          )
        })}
        {more > 0 && <p className="small muted">И ещё {fmtNum(more)}, найти их можно поиском.</p>}
      </div>
    </div>
  )
}
