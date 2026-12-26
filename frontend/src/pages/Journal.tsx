import { Fragment, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { IconChevronDown, IconListDetails, IconTrash, IconUser, IconWorldSearch, IconX } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { nameOf } from '../lib/attention'
import { CHECKS, DOWNLOADS, count, dateTime, describeAgent, fmtBytes, fmtNum, relTime } from '../lib/format'
import { useAsync, useDebounced, useInterval, useKept, useTitle } from '../lib/hooks'
import type { DownloadClient, DownloadHit, DownloadJournal, DownloadOutcome, NodeList } from '../lib/types'
import { Button, CopyButton, Loading, Notice, SearchBox, Segmented, Select } from '../ui/core'
import { Pager, usePages } from '../ui/pager'
import { useOverlay } from '../ui/overlay'
import { NetworkCard, OwnerLine, useIPInfo } from '../ui/ipinfo'

type View = 'clients' | 'recent'
type OutcomeFilter = '' | 'ok' | 'not-modified' | 'failed'

const FAILED: [string, string, string] = ['не прошёл', 'не прошли', 'не прошли']

const OUTCOME: Record<DownloadOutcome, { label: string; cls: string; hint: string }> = {
  ok: { label: 'скачал', cls: 'tag tag-ok', hint: 'Панель отдала файл целиком' },
  'not-modified': {
    label: 'не изменился',
    cls: 'tag tag-muted',
    hint: 'Клиент спросил, не изменился ли файл. Его копия актуальна, поэтому файл заново не передавался',
  },
  aborted: { label: 'оборвалась', cls: 'tag tag-warn', hint: 'Передача прервалась: соединение закрылось раньше, чем ушёл весь файл' },
  'bad-token': { label: 'неверный токен', cls: 'tag tag-error', hint: 'Набор приватный, а в ссылке нет токена или он неверный. Клиент получил 404' },
  missing: { label: 'нет файла', cls: 'tag tag-error', hint: 'Такого файла нет: набор ещё не собран, этот формат не публикуется или файл удалён. Клиент получил 404' },
  private: { label: 'бакет закрыт', cls: 'tag tag-warn', hint: 'Бакет не публичный, по прямой ссылке файлы из него не отдаются. Клиент получил 404' },
  error: { label: 'ошибка сервера', cls: 'tag tag-error', hint: 'Панель не смогла отдать файл, подробности в логах контейнера' },
}

/** Links a file name from the journal to where it lives in the panel. */
function FileRef({ hit }: { hit: Pick<DownloadHit, 'name' | 'rulesetId' | 'bucket' | 'key'> }) {
  if (hit.rulesetId) return <Link to={`/rulesets/${hit.rulesetId}`}>{hit.name}</Link>
  if (hit.bucket && hit.key) {
    const dir = hit.key.includes('/') ? hit.key.slice(0, hit.key.lastIndexOf('/') + 1) : ''
    return <Link to={`/storage/${hit.bucket}${dir ? `?p=${encodeURIComponent(dir)}` : ''}`}>{hit.name}</Link>
  }
  return <>{hit.name}</>
}

function Outcome({ hit }: { hit: DownloadHit }) {
  const o = OUTCOME[hit.outcome] || OUTCOME.ok
  const size =
    hit.outcome === 'aborted' && hit.size
      ? `${fmtBytes(hit.bytes || 0)} из ${fmtBytes(hit.size)}`
      : hit.outcome === 'ok' && hit.size
        ? fmtBytes(hit.size)
        : ''
  return (
    <span className="outcome" title={o.hint}>
      <span className={o.cls}>{o.label}</span>
      {size && <span className="small muted">{size}</span>}
    </span>
  )
}

const ADDRS: [string, string, string] = ['адрес', 'адреса', 'адресов']
const FILES: [string, string, string] = ['файл', 'файла', 'файлов']
const HITS: [string, string, string] = ['запрос', 'запроса', 'запросов']

const SORTS = ['last', 'hits', 'failed', 'name'] as const
type Sort = (typeof SORTS)[number]

/** "101", "101 или 205", "101, 205 или 207". */
function oneOf(users: string[]) {
  return users.length < 2 ? users.join('') : `${users.slice(0, -1).join(', ')} или ${users[users.length - 1]}`
}

/** The name a client goes by: its ID, the node it came through, or the address. */
function clientName(key: string, nodeName: (id: string) => string) {
  const v = key.slice(2)
  return key.startsWith('u:') ? `клиент ${v}` : key.startsWith('n:') ? `через ноду ${nodeName(v)}` : v
}

const keyOf = (h: DownloadHit) => (h.users?.length === 1 ? `u:${h.users[0]}` : h.node ? `n:${h.node}` : `i:${h.ip}`)

export function Journal() {
  useTitle('Загрузки')
  const { toast, confirm } = useOverlay()
  const [view, setView] = useState<View>('clients')
  const [q, setQ] = useState('')
  const dq = useDebounced(q.trim())
  const [outcome, setOutcome] = useState<OutcomeFilter>('')
  const [sort, setSort] = useKept('sort.downloads', SORTS, 'last')
  const [client, setClient] = useState('') // the key of the only one shown
  const [open, setOpen] = useState('')
  const query = new URLSearchParams({ view, q: dq, outcome, client, ...(view === 'clients' ? { sort } : {}) }).toString()
  const pages = usePages('journal', query)
  const journal = useAsync(() => api.get<DownloadJournal>(`downloads?${query}&offset=${pages.offset}&limit=${pages.size}`), [query, pages.offset, pages.size])
  useInterval(() => journal.poll(), 60_000)
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const nodeName = (id: string) => nameOf(nodes.data, id, 'удалённая нода')
  const ref = useRef<HTMLElement>(null)
  // Who owns the addresses on this page: a lookup per page, on the server.
  const shown = [...(journal.data?.clients || []).map((c) => c.addrs[0]?.name), ...(journal.data?.recent || []).map((h) => h.from || h.ip)]
  const ip = useIPInfo([...new Set(shown.filter(Boolean))])
  const [card, setCard] = useState<string | null>(null)

  const clear = async () => {
    const ok = await confirm({
      title: 'Очистить журнал скачиваний?',
      body: 'Список клиентов и запросов начнётся заново. Счётчики у наборов и файлов останутся.',
      confirm: 'Очистить журнал',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del('downloads')
      toast('Журнал очищен')
      setClient('')
      void journal.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  /** Shows every request of one client. */
  const showClient = (key: string) => {
    setClient(key)
    setQ('')
    setOutcome('')
    setView('recent')
    ref.current?.scrollIntoView({ block: 'start' })
  }

  const d = journal.data
  const t = d?.totals
  const empty = t && t.hits === 0
  const filtered = !!dq || !!outcome || !!client
  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Загрузки</h1>
          <p>
            Кто и когда забирал файлы по публичным ссылкам. Клиента панель узнаёт по логам Xray: с этого IP он подключался к ноде, или нода видела, как он
            обращался к панели.
          </p>
        </div>
      </div>
      <section className="panel" ref={ref}>
        <div className="panel-head">
          <div>
            <h2>Журнал запросов</h2>
            <p>
              {t && t.hits > 0
                ? `${count(t.hits, HITS)} с ${dateTime(t.since)}. По ID узнано клиентов: ${fmtNum(t.known)}`
                : 'Запросы к ссылкам /r/ и /f/ от клиентов mihomo, браузеров и скриптов'}
            </p>
          </div>
          {t && t.hits > 0 && (
            <div className="row-flex">
              <Segmented
                label="Вид журнала"
                value={view}
                onChange={setView}
                options={[
                  { value: 'clients', label: `Клиенты ${fmtNum(t.clients)}` },
                  { value: 'recent', label: 'Все запросы' },
                ]}
              />
              <Button size="sm" variant="ghost" onClick={clear} icon={<IconTrash size={15} />}>
                Очистить
              </Button>
            </div>
          )}
        </div>
        {journal.error ? (
          <div className="panel-body">
            <Notice tone="error">{journal.error.message}</Notice>
          </div>
        ) : !d || !t ? (
          <Loading />
        ) : empty ? (
          <div className="panel-body muted">Пока никто не скачивал файлы по ссылкам. Запросы из самой панели сюда не попадают.</div>
        ) : (
          <>
            <div className="panel-body stack-s journal-tools">
              <div className="spread">
                <div className="row-flex journal-find">
                  <SearchBox value={q} onChange={setQ} placeholder="ID клиента, IP, программа или файл" label="Поиск по журналу" className="journal-search" />
                  {client && (
                    <button type="button" className="btn btn-secondary who-chip" onClick={() => setClient('')} title="Показать всех">
                      <IconUser size={16} aria-hidden />
                      <b className="truncate">{clientName(client, nodeName)}</b>
                      <IconX size={15} aria-label="Убрать" />
                    </button>
                  )}
                  {view === 'clients' && (
                    <Select value={sort} onChange={(e) => setSort(e.target.value as Sort)} aria-label="Порядок">
                      <option value="last">Сначала новые</option>
                      <option value="hits">По скачиваниям</option>
                      <option value="failed">Сначала с ошибками</option>
                      <option value="name">По клиенту</option>
                    </Select>
                  )}
                </div>
                <Segmented
                  label="Результат"
                  value={outcome}
                  onChange={setOutcome}
                  options={[
                    { value: '', label: 'Все' },
                    { value: 'ok', label: 'Скачал' },
                    { value: 'not-modified', label: 'Не изменился' },
                    { value: 'failed', label: `Не прошли ${fmtNum(t.failed)}` },
                  ]}
                />
              </div>
              <p className="small muted">
                Не изменился: у клиента уже свежая копия, файл заново не передавался. Так mihomo сверяет наборы по interval. Не прошли: загрузка оборвалась,
                неверный токен, нет файла или бакет закрыт.
              </p>
            </div>
            {d.total === 0 ? (
              <div className="panel-body muted journal-empty">
                Ничего не найдено{dq ? ` по «${dq}»` : ''}.{' '}
                {filtered && (
                  <button
                    type="button"
                    className="link-btn"
                    onClick={() => {
                      setQ('')
                      setOutcome('')
                      setClient('')
                    }}
                  >
                    Сбросить поиск
                  </button>
                )}
              </div>
            ) : view === 'clients' ? (
              <div className="fetchers" role="table" aria-busy={journal.loading}>
                <div className="fetcher fetcher-th" role="row">
                  <span role="columnheader">Клиент</span>
                  <span role="columnheader">Что брал</span>
                  <span role="columnheader">Скачал</span>
                  <span role="columnheader" title="Клиент спросил, не изменился ли файл, и получил ответ «не изменился»">
                    Проверил
                  </span>
                  <span role="columnheader">Не прошли</span>
                  <span role="columnheader">Последний раз</span>
                </div>
                {d.clients.map((c) => {
                  const on = open === c.key
                  const a = c.addrs[0]
                  const files = c.files.length + (c.moreFiles || 0)
                  return (
                    <Fragment key={c.key}>
                      <div
                        className={on ? 'fetcher fetcher-item is-open' : 'fetcher fetcher-item'}
                        role="row"
                        onClick={() => {
                          // text being selected with the mouse is not a click
                          if (!window.getSelection()?.toString()) setOpen(on ? '' : c.key)
                        }}
                      >
                        <span role="cell" className="dest-name">
                          {/* its click is the row's; here for the keyboard */}
                          <button type="button" className="dest-toggle" aria-expanded={on} aria-label={`Подробнее: ${clientName(c.key, nodeName)}`}>
                            <IconChevronDown size={15} aria-hidden />
                          </button>
                          <span>
                            <Name c={c} nodeName={nodeName} />
                            <small>
                              {c.key.startsWith('n:') ? (
                                <span>{c.users?.length ? `кто-то из клиентов: ${oneOf(c.users)}` : 'чей запрос, нода не сообщила'}</span>
                              ) : c.key.startsWith('i:') && c.users?.length ? (
                                <span>с этого адреса подключались {oneOf(c.users)}</span>
                              ) : null}
                              {a && !c.key.startsWith('n:') && <OwnerLine info={ip.get(a.name)} />}
                            </small>
                          </span>
                        </span>
                        <span role="cell" className="fetcher-files" title={c.files.map((f) => f.name).join('\n')}>
                          <span className="mono-soft truncate">{c.files[0]?.name}</span>
                          {files > 1 && <small>и ещё {count(files - 1, FILES)}</small>}
                        </span>
                        <span role="cell" className="tnum">
                          {c.downloads ? fmtNum(c.downloads) : '—'}
                        </span>
                        <span role="cell" className="tnum muted">
                          {c.checks ? fmtNum(c.checks) : '—'}
                        </span>
                        <span role="cell" className="tnum muted">
                          {c.failed ? <span className="text-error">{fmtNum(c.failed)}</span> : '—'}
                        </span>
                        <span role="cell" className="small muted" title={`Последний запрос ${dateTime(c.lastAt)}, первый ${dateTime(c.firstAt)}`}>
                          {relTime(c.lastAt)}
                        </span>
                      </div>
                      {on && <Inside c={c} nodeName={nodeName} onAll={() => showClient(c.key)} onCard={setCard} />}
                    </Fragment>
                  )
                })}
              </div>
            ) : (
              <div className="fetchers" role="table" aria-busy={journal.loading}>
                <div className="hit fetcher-th" role="row">
                  <span role="columnheader">Время</span>
                  <span role="columnheader">Клиент</span>
                  <span role="columnheader">Файл</span>
                  <span role="columnheader">Результат</span>
                </div>
                {d.recent.map((h, i) => {
                  const key = keyOf(h)
                  const addr = h.from || h.ip
                  return (
                    <div key={h.time + i} className="hit" role="row">
                      <span role="cell" className="small muted nowrap tnum">
                        {dateTime(h.time)}
                      </span>
                      <span role="cell" className="hit-who">
                        <span className="cl-id">
                          <button type="button" className="link-btn mono truncate" title="Показать все его запросы" onClick={() => showClient(key)}>
                            {h.users?.length === 1 ? h.users[0] : h.node ? `через ${nodeName(h.node)}` : h.ip}
                          </button>
                          {(h.users?.length === 1 || h.node) && (
                            <span className="mono cl-ip" title={h.node ? (h.from ? `Запрос пришёл через ноду ${nodeName(h.node)}` : `Адрес ноды ${nodeName(h.node)}`) : undefined}>
                              {addr}
                            </span>
                          )}
                        </span>
                        <small>
                          {(h.users?.length || 0) > 1 && <span>{oneOf(h.users || [])}</span>}
                          <OwnerLine info={ip.get(addr)} />
                          <span title={h.userAgent || 'Клиент не прислал User-Agent'}>{describeAgent(h.userAgent)}</span>
                        </small>
                      </span>
                      <span role="cell" className="mono-soft hit-file">
                        <FileRef hit={h} />
                      </span>
                      <span role="cell">
                        <Outcome hit={h} />
                      </span>
                    </div>
                  )
                })}
              </div>
            )}
            <div className="panel-foot journal-foot">
              <Pager at={pages} total={d.total} />
              <p className="small muted">
                Журнал хранит последние {fmtNum(t.keep)} запросов. Всего за это время {count(t.downloads, DOWNLOADS)}, {count(t.checks, CHECKS)}
                {t.failed > 0 && ` и ${fmtNum(t.failed)} ${t.failed % 10 === 1 && t.failed % 100 !== 11 ? FAILED[0] : FAILED[1]}`}.
              </p>
            </div>
          </>
        )}
      </section>
      <NetworkCard rule={card} onClose={() => setCard(null)} />
    </div>
  )
}

function Name({ c, nodeName }: { c: DownloadClient; nodeName: (id: string) => string }) {
  const a = c.addrs[0]
  const v = c.key.slice(2)
  if (c.key.startsWith('n:')) return <b className="truncate">Через ноду {nodeName(v)}</b>
  if (c.key.startsWith('i:')) return <b className="mono truncate">{v}</b>
  return (
    <span className="cl-id">
      <b className="mono truncate">{v}</b>
      {a && <span className="mono cl-ip">{a.name}</span>}
    </span>
  )
}

/** Everything about one client: what it took, from where and with what. */
function Inside({ c, nodeName, onAll, onCard }: { c: DownloadClient; nodeName: (id: string) => string; onAll: () => void; onCard: (ip: string) => void }) {
  const info = useIPInfo(c.addrs.map((a) => a.name))
  const user = c.key.startsWith('u:') ? c.key.slice(2) : ''
  return (
    <div className="dest-detail">
      <div className="dest-parts">
        <h3>Файлы, последние сверху</h3>
        <div className="dest-scroll">
          {c.files.map((f) => (
            <div key={f.name} className="took">
              <span className="small muted nowrap tnum" title="Последний запрос">
                {dateTime(f.lastAt)}
              </span>
              <span className="mono-soft">
                <FileRef hit={f} />
              </span>
              <span className="small muted">
                {[
                  f.downloads && `скачал ${fmtNum(f.downloads)}`,
                  f.checks && `проверил ${fmtNum(f.checks)}`,
                  f.failed && `не прошло ${fmtNum(f.failed)}`,
                ]
                  .filter(Boolean)
                  .join(', ')}
              </span>
              <span className={(OUTCOME[f.outcome] || OUTCOME.ok).cls} title={`Последний раз. ${(OUTCOME[f.outcome] || OUTCOME.ok).hint}`}>
                {(OUTCOME[f.outcome] || OUTCOME.ok).label}
              </span>
            </div>
          ))}
          {!!c.moreFiles && <p className="small muted">И ещё {count(c.moreFiles, FILES)}.</p>}
        </div>
      </div>
      <div className="dest-cols">
        <div className="dest-parts">
          <h3>Откуда</h3>
          <div className="dest-scroll">
            {c.addrs.map((a) => (
              <div key={a.name} className="came">
                <span className="cl-id">
                  <button type="button" className="link-btn mono" title="Кому принадлежит адрес" onClick={() => onCard(a.name)}>
                    {a.name}
                  </button>
                  <CopyButton text={a.name} label="Скопировать адрес" />
                </span>
                <span className="small muted nowrap" title={dateTime(a.lastAt)}>
                  {relTime(a.lastAt)}
                </span>
                <small>
                  {a.node && <span>через ноду {nodeName(a.node)}</span>}
                  <OwnerLine info={info.get(a.name)} />
                </small>
              </div>
            ))}
            {!!c.moreAddrs && <p className="small muted">И ещё {count(c.moreAddrs, ADDRS)}, они были раньше.</p>}
          </div>
        </div>
        <div className="dest-parts">
          <h3>Программы</h3>
          <div className="dest-scroll">
            {c.agents.map((a) => (
              <div key={a.name} className="came">
                <span className="truncate" title={a.name || 'Клиент не прислал User-Agent'}>
                  {describeAgent(a.name)}
                </span>
                <span className="small muted nowrap" title={dateTime(a.lastAt)}>
                  {count(a.hits, HITS)}
                </span>
              </div>
            ))}
          </div>
        </div>
      </div>
      <div className="row-flex">
        <Button size="sm" variant="ghost" icon={<IconListDetails size={15} />} onClick={onAll}>
          Все его запросы
        </Button>
        {user && (
          <Link className="btn btn-ghost btn-sm" to={`/infra/xray?kind=user&q=${encodeURIComponent(user)}&tab=visits`}>
            <IconWorldSearch size={15} aria-hidden />
            Куда он ходил
          </Link>
        )}
      </div>
    </div>
  )
}
