import { Fragment, useState } from 'react'
import { IconChevronDown, IconFilter } from '@tabler/icons-react'
import { api } from '../lib/api'
import { count, dateTime, fmtNum, relTime } from '../lib/format'
import { useAsync, useDebounced, useInterval, useKept } from '../lib/hooks'
import { useRussianRules } from '../lib/russian'
import type { Paged, XrayUserRow } from '../lib/types'
import { Button, CopyButton, Loading, Notice, SearchBox, Select } from '../ui/core'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Pager, usePages } from '../ui/pager'
import { LastVisits } from './XrayVisits'

const ADDRS: [string, string, string] = ['адрес', 'адреса', 'адресов']
const PLACES: [string, string, string] = ['место', 'места', 'мест']

const SORTS = ['conns', 'ips', 'hosts', 'last', 'name'] as const
type Sort = (typeof SORTS)[number]

interface Props {
  /** The query string of the page's filters. */
  filter: string
  empty: string
  nodeName: (id: string) => string
  onUser: (u: string) => void
  /** The journal of a client, at one site or everywhere. */
  onVisits: (u: string, host?: string) => void
  onIP: (ip: string) => void
}

/** Who connected: a client a row, all of its addresses inside. */
export function Clients({ filter, empty, nodeName, onUser, onVisits, onIP }: Props) {
  const [text, setText] = useState('')
  const [sort, setSort] = useKept('sort.clients', SORTS, 'conns')
  const q = useDebounced(text.trim(), 300)
  const list = `${filter}&sort=${sort}${q ? `&q=${encodeURIComponent(q)}` : ''}`
  const at = usePages('clients', list)
  const [open, setOpen] = useState({ list, user: null as string | null })
  const shown = open.list === list ? open.user : null
  const qs = `${list}&page=${at.page}&size=${at.size}`
  const res = useAsync(() => api.get<Paged<XrayUserRow>>(`xray/clients?${qs}`), [qs])
  useInterval(() => res.poll(), 60_000)
  useRussianRules(res.reload)
  const r = res.data
  const info = useIPInfo(r?.rows.flatMap((u) => u.addrs.slice(0, 1).map((a) => a.ip)))
  const top = Math.max(1, ...(r?.rows || []).map((u) => u.conns))

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Клиенты</h2>
          <p>Рядом с клиентом — последний адрес, с которого он подключался. Нажмите строку: внутри последние заходы на сайты и все адреса</p>
        </div>
      </div>
      <div className="dest-tools">
        <SearchBox value={text} onChange={setText} placeholder="ID клиента или начало его адреса" />
        <Select value={sort} onChange={(e) => setSort(e.target.value as Sort)} aria-label="Порядок">
          <option value="conns">По подключениям</option>
          <option value="ips">По числу адресов</option>
          <option value="hosts">По числу мест</option>
          <option value="last">Сначала новые</option>
          <option value="name">По имени</option>
        </Select>
      </div>
      {res.error && (
        <div className="panel-body">
          <Notice tone="error">{res.error.message}</Notice>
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
              <span role="columnheader">Клиент и последний адрес</span>
              <span role="columnheader">Подключения</span>
              <span role="columnheader">Адресов</span>
              <span role="columnheader">Куда ходил</span>
              <span role="columnheader">Последнее</span>
            </div>
            {r.rows.map((u) => {
              const on = shown === u.user
              const last = u.addrs[0]
              return (
                <Fragment key={u.user}>
                  <div
                    className={on ? 'dest-row dest-item is-open' : 'dest-row dest-item'}
                    role="row"
                    onClick={() => {
                      // text being selected with the mouse is not a click
                      if (!window.getSelection()?.toString()) setOpen({ list, user: on ? null : u.user })
                    }}
                  >
                    <span role="cell" className="dest-name">
                      {/* its click is the row's; here for the keyboard */}
                      <button type="button" className="dest-toggle" aria-expanded={on} aria-label={`Подробнее о клиенте ${u.user || 'без ID'}`}>
                        <IconChevronDown size={15} aria-hidden />
                      </button>
                      <span>
                        <span className="cl-id">
                          <b className="mono truncate">{u.user || <span className="muted">без ID</span>}</b>
                          {last && <span className="mono cl-ip">{last.ip}</span>}
                          {!!u.ru && (
                            <span className="ru-mark" title="Подключения к российским адресам за период">
                              Россия {fmtNum(u.ru)}
                            </span>
                          )}
                        </span>
                        <small>{last ? <OwnerLine info={info.get(last.ip)} /> : 'адрес неизвестен'}</small>
                      </span>
                    </span>
                    <span role="cell" className="dest-conns">
                      <b>{fmtNum(u.conns)}</b>
                      <span className="dest-bar" aria-hidden>
                        <i style={{ width: `${Math.max(1, (u.conns / top) * 100)}%` }} />
                      </span>
                    </span>
                    <span role="cell" className="tnum">
                      {fmtNum(u.ips)}
                    </span>
                    <span role="cell" className="small">
                      {count(u.hosts, PLACES)}
                    </span>
                    <span role="cell" className="small muted" title={dateTime(u.last)}>
                      {relTime(u.last)}
                    </span>
                  </div>
                  {on && <Inside u={u} filter={filter} nodeName={nodeName} onUser={onUser} onVisits={onVisits} onIP={onIP} />}
                </Fragment>
              )
            })}
          </div>
          <Pager at={at} total={r.total} />
        </>
      )}
    </section>
  )
}

function Inside({ u, filter, nodeName, onUser, onVisits, onIP }: { u: XrayUserRow } & Omit<Props, 'empty'>) {
  const info = useIPInfo(u.addrs.map((a) => a.ip))
  return (
    <div className="dest-detail">
      {u.user && <LastVisits user={u.user} filter={filter} nodeName={nodeName} onHost={(h) => onVisits(u.user, h)} onAll={() => onVisits(u.user)} />}
      <div className="dest-parts">
        <h3>{count(u.ips, ADDRS)}, последние сверху</h3>
        <div className="dest-scroll">
          {u.addrs.map((a) => (
            <div key={a.ip} className="dest-part cl-addr">
              <span className="dest-part-name">
                <span className="cl-id">
                  <button type="button" className="link-btn mono" title="Показать всех, кто подключался с этого адреса" onClick={() => onIP(a.ip)}>
                    {a.ip}
                  </button>
                  <CopyButton text={a.ip} label="Скопировать адрес" />
                </span>
                <small>
                  <OwnerLine info={info.get(a.ip)} />
                </small>
              </span>
              <span className="small muted truncate" title={(a.nodes || []).map(nodeName).join(', ')}>
                {(a.nodes || []).map(nodeName).join(', ')}
              </span>
              <span className="small muted" title={dateTime(a.last)}>
                {relTime(a.last)}
              </span>
              <span className="tnum small" title="подключений с этого адреса">
                {fmtNum(a.conns)}
              </span>
            </div>
          ))}
          {u.ips > u.addrs.length && <p className="small muted">И ещё {count(u.ips - u.addrs.length, ADDRS)}, они были раньше.</p>}
        </div>
      </div>
      {u.user && (
        <div>
          <Button size="sm" variant="ghost" icon={<IconFilter size={15} />} onClick={() => onUser(u.user)}>
            Куда он ходил
          </Button>
        </div>
      )}
    </div>
  )
}
