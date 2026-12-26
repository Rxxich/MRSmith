import { Fragment, useState } from 'react'
import { IconChevronDown, IconUser, IconWorldSearch } from '@tabler/icons-react'
import { api } from '../lib/api'
import { count, dateTime, dayTitle, dayTime, fmtDuration, fmtNum } from '../lib/format'
import { useAsync, useDebounced, useInterval } from '../lib/hooks'
import { useRussianRules } from '../lib/russian'
import type { Paged, Visit, VisitRow } from '../lib/types'
import { Button, CopyButton, Loading, Notice, SearchBox } from '../ui/core'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Pager, usePages } from '../ui/pager'
import { Owner } from './XrayDests'
import { RuMark } from './XrayRussian'

const NODES: [string, string, string] = ['нода', 'ноды', 'нод']
const VISITS: [string, string, string] = ['заход', 'захода', 'заходов']

/** How exactly the time of a visit is known, when it is not to the second. */
function doubt(v: Visit) {
  if (v.rough) return v.hourly ? 'Время известно с точностью до часа' : 'Запись от агента прежней версии: время известно с точностью до 5 минут'
  return v.hourly ? 'Записи старше суток хранятся по часам: начало захода приблизительное' : undefined
}

/** "14:05 – 15:32", with the day where it began on another one. */
function when(v: Visit) {
  const from = dayTime(v.first)
  const to = dayTime(v.last)
  const about = v.rough ? '≈ ' : ''
  if (from === to) return about + to
  const day = new Date(v.first).toDateString() === new Date(v.last).toDateString()
  return `${about}${day ? from : dateTime(v.first)} – ${to}`
}

interface Props {
  /** The query string of the page's filters. */
  filter: string
  empty: string
  nodeName: (id: string) => string
  onUser: (u: string) => void
  onHost: (h: string) => void
}

/** Who went where and when, the latest first. */
export function Visits({ filter, empty, nodeName, onUser, onHost }: Props) {
  const [text, setText] = useState('')
  const q = useDebounced(text.trim(), 350)
  const list = `${filter}${q ? `&q=${encodeURIComponent(q)}` : ''}`
  const at = usePages('visits', list)
  const qs = `${list}&page=${at.page}&size=${at.size}`
  const res = useAsync(() => api.get<Paged<Visit> & { more?: boolean }>(`xray/visits?${qs}`), [qs])
  useInterval(() => res.poll(), 60_000)
  useRussianRules(res.reload)
  const [open, setOpen] = useState<Visit | null>(null)
  // A visit goes on while the page is open: it is the same one if they overlap.
  const isOpen = (v: Visit) => !!open && open.user === v.user && open.key === v.key && v.first <= open.last && v.last >= open.first
  const r = res.data
  const seen = new Map<string, number>()
  let day = ''

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Журнал</h2>
          <p>Кто, куда и когда ходил, последние сверху. Заходы на один сайт без перерыва собраны в одну строку. Нажмите её: внутри время каждого подключения и IP</p>
        </div>
      </div>
      <div className="dest-tools">
        <SearchBox value={text} onChange={setText} placeholder="ID клиента, сайт или начало IP-адреса" />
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
          <div className="visits" role="table" aria-busy={res.loading}>
            <div className="visit visit-th" role="row">
              <span role="columnheader">Когда</span>
              <span role="columnheader">Клиент</span>
              <span role="columnheader">Куда</span>
              <span role="columnheader">Подключений</span>
              <span role="columnheader">Нода</span>
            </div>
            {r.rows.map((v) => {
              const id = `${v.user}\n${v.key}`
              const nth = seen.get(id) || 0
              seen.set(id, nth + 1)
              const title = dayTitle(v.last)
              const fresh = title !== day
              day = title
              const on = isOpen(v)
              const long = new Date(v.last).getTime() - new Date(v.first).getTime()
              return (
                <Fragment key={`${id}\n${nth}`}>
                  {fresh && (
                    <div className="visit-day" role="row">
                      <span role="cell">{title}</span>
                    </div>
                  )}
                  <div
                    className={`visit visit-item${v.ru && !v.blocked ? ' dest-ru' : ''}${on ? ' is-open' : ''}`}
                    role="row"
                    onClick={() => {
                      // text being selected with the mouse is not a click
                      if (!window.getSelection()?.toString()) setOpen(on ? null : v)
                    }}
                  >
                    <span role="cell" className="visit-when" title={doubt(v)}>
                      {/* its click is the row's; here for the keyboard */}
                      <button type="button" className="dest-toggle" aria-expanded={on} aria-label={`Подробнее: клиент ${v.user || 'без ID'}, ${v.title || v.key}`}>
                        <IconChevronDown size={15} aria-hidden />
                      </button>
                      <span>
                        <b>{when(v)}</b>
                        {long >= 60_000 && <small>{fmtDuration(long / 1000)}</small>}
                      </span>
                    </span>
                    <span role="cell" className="visit-who">
                      <b className="mono truncate">{v.user || <span className="muted">без ID</span>}</b>
                      <small className="mono">
                        {v.ip || 'адрес неизвестен'}
                        {v.ips > 1 && <span title={`За этот заход у клиента было адресов: ${v.ips}. Показан последний`}> +{v.ips - 1}</span>}
                      </small>
                    </span>
                    <span role="cell" className="visit-where">
                      <b className={v.site ? 'truncate' : 'mono truncate'} title={v.title || v.key}>
                        {v.title || v.key}
                      </b>
                      <small>
                        <RuMark why={v.ru} blocked={v.blocked} />
                        {v.blocked && !v.ru && <span className="dest-block">заблокировано</span>}
                        {!v.site && <Owner i={v} place={false} />}
                      </small>
                    </span>
                    <span role="cell" className="tnum visit-n">
                      {fmtNum(v.conns)}
                    </span>
                    <span role="cell" className="small muted truncate" title={v.nodes.map(nodeName).join(', ')}>
                      {nodeName(v.nodes[0])}
                      {v.nodes.length > 1 && ` +${v.nodes.length - 1}`}
                    </span>
                  </div>
                  {on && <Rows v={v} filter={filter} nodeName={nodeName} onUser={onUser} onHost={onHost} />}
                </Fragment>
              )
            })}
          </div>
          <Pager at={at} total={r.total} />
          {r.more && (
            <p className="panel-body small muted">
              Показаны последние {count(r.total, VISITS)}. Более ранние найдёт поиск или фильтр по клиенту, сайту или ноде.
            </p>
          )}
        </>
      )}
    </section>
  )
}

/** One visit in full: every five minutes of it, with the exact name, address and node. */
function Rows({ v, filter, nodeName, onUser, onHost }: { v: Visit; filter: string } & Omit<Props, 'filter' | 'empty'>) {
  const params = new URLSearchParams(filter)
  params.set('who', v.user)
  params.set('key', v.key)
  params.set('from', v.first)
  params.set('to', v.last)
  const qs = params.toString()
  const res = useAsync(() => api.get<{ rows: VisitRow[]; more: number }>(`xray/visit?${qs}`), [qs])
  const rows = res.data?.rows
  const info = useIPInfo([...new Set((rows || []).map((x) => x.ip || ''))].filter(Boolean))
  const about = doubt(v)
  return (
    <div className="dest-detail">
      {res.error && <Notice tone="error">{res.error.message}</Notice>}
      {!rows ? (
        !res.error && <Loading />
      ) : (
        <div className="dest-scroll visit-rows">
          {rows.map((x, i) => (
            <div key={i} className="visit-row">
              <span className="tnum nowrap" title={dateTime(x.at)}>
                {new Date(x.at).toDateString() === new Date(v.last).toDateString() ? '' : `${dateTime(x.at).split(',')[0]}, `}
                {x.rough && '≈ '}
                {dayTime(x.at, !v.hourly && !x.rough)}
              </span>
              <span className="visit-host">
                <span className="mono">
                  {x.host}
                  {!!x.port && <span className="muted">:{x.port}</span>}
                </span>
                <small>
                  {[nodeName(x.node), x.out].filter(Boolean).join(', ')}
                </small>
              </span>
              <span className="visit-ip">
                {x.ip ? (
                  <>
                    <span className="mono nowrap">{x.ip}</span>
                    <CopyButton text={x.ip} label="Скопировать адрес клиента" />
                    <OwnerLine info={info.get(x.ip)} />
                  </>
                ) : (
                  <span className="muted">адрес неизвестен</span>
                )}
              </span>
              <span className="tnum" title="подключений">
                {fmtNum(x.conns)}
              </span>
            </div>
          ))}
          {!!res.data?.more && <p className="small muted">И ещё {fmtNum(res.data.more)}, они были раньше.</p>}
        </div>
      )}
      <p className="small muted">
        {about || 'Агент присылает сводку раз в 5 минут: в каждой строке время последнего подключения (до 5 секунд) и их число'}.
        {v.nodes.length > 1 && ` Заход шёл через ${count(v.nodes.length, NODES)}.`}
      </p>
      <div className="row-flex">
        {v.user && (
          <Button size="sm" variant="ghost" icon={<IconUser size={15} />} onClick={() => onUser(v.user)}>
            Только клиент {v.user}
          </Button>
        )}
        <Button size="sm" variant="ghost" icon={<IconWorldSearch size={15} />} onClick={() => onHost(v.key)}>
          Только {v.title || v.key}
        </Button>
      </div>
    </div>
  )
}

/** The last visits of a client in short. */
export function LastVisits({ user, filter, nodeName, onHost, onAll }: { user: string; filter: string; nodeName: (id: string) => string; onHost: (h: string) => void; onAll: () => void }) {
  const params = new URLSearchParams(filter)
  params.set('user', user)
  params.set('size', '8')
  const qs = params.toString()
  const res = useAsync(() => api.get<Paged<Visit>>(`xray/visits?${qs}`), [qs])
  const r = res.data
  return (
    <div className="dest-parts">
      <h3>Последние заходы</h3>
      {res.error ? (
        <Notice tone="error">{res.error.message}</Notice>
      ) : !r ? (
        <Loading />
      ) : r.total === 0 ? (
        <p className="small muted">Куда он ходил, агент не сообщил.</p>
      ) : (
        <>
          {r.rows.map((v, i) => (
            <div key={i} className="visit-short">
              <span className="tnum small muted nowrap" title={doubt(v)}>
                {v.rough ? '≈ ' : ''}
                {dateTime(v.last)}
              </span>
              <button type="button" className="link-btn truncate" title="Когда он сюда заходил" onClick={() => onHost(v.key)}>
                {v.title || v.key}
              </button>
              <span className="small muted truncate">{v.blocked ? 'заблокировано' : nodeName(v.nodes[0])}</span>
              <span className="tnum small" title="подключений">
                {fmtNum(v.conns)}
              </span>
            </div>
          ))}
          <Button size="sm" variant="ghost" onClick={onAll}>
            Весь журнал клиента
          </Button>
        </>
      )}
    </div>
  )
}
