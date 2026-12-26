import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { IconAlertTriangle, IconBan, IconEraser, IconFileAlert, IconListDetails, IconShieldX, IconUser, IconUsers, IconWorldSearch, IconX } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { nameOf } from '../lib/attention'
import { dateTime, fmtCompact, fmtNum, relTime } from '../lib/format'
import { useAsync, useDebounced, useInterval, useTitle } from '../lib/hooks'
import { useRussian, useRussianRules } from '../lib/russian'
import type { LogLine, NodeList, Paged, XrayIPRow, XrayReport } from '../lib/types'
import { Button, Loading, Notice, SearchBox, Segmented, Select, Tabs } from '../ui/core'
import { LineChart } from '../ui/chart'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Roll } from '../ui/counter'
import { useOverlay } from '../ui/overlay'
import { Pager, usePages } from '../ui/pager'
import { Clients } from './XrayClients'
import { Dests, type DestKind } from './XrayDests'
import { RuAlert, RuFilter, RuFree } from './XrayRussian'
import { Visits } from './XrayVisits'

type Range = 'hour' | 'day' | 'week'
type Kind = 'host' | 'user' | 'ip'
type Tab = 'dests' | 'visits' | 'users' | 'rejects' | 'errors'
const TABS: Tab[] = ['dests', 'visits', 'users', 'rejects', 'errors']

const RANGE_MS: Record<Range, number> = { hour: 3600e3, day: 86400e3, week: 7 * 86400e3 }
const KIND_HINT: Record<Kind, string> = {
  host: 'Сайт или IP, куда ходили: x.com найдёт и все его поддомены',
  user: 'ID клиента — то, что в логе после «email:»',
  ip: 'Адрес, с которого подключался клиент',
}

export function XrayLogs() {
  useTitle('Логи Xray')
  const [params, setParams] = useSearchParams()
  const node = params.get('node') || ''
  const range = (params.get('range') as Range) || 'day'
  const kind = (params.get('kind') as Kind) || 'host'
  const list = (params.get('list') as DestKind) || 'site'
  const ru = params.get('ru') === '1'
  const blocked = params.get('block') === '1'
  const wanted = params.get('tab') as Tab
  // Refused before they went anywhere: no rule there.
  const tab: Tab = TABS.includes(wanted) && !(blocked && wanted === 'rejects') ? wanted : 'dests'
  const [text, setText] = useState(params.get('q') || '')
  // What is typed waits for a pause; what is clicked is looked for at once,
  // or the old words would be asked for in the new field meanwhile.
  const [q, setQ] = useState(text.trim())
  useEffect(() => {
    const id = window.setTimeout(() => setQ(text.trim()), 350)
    return () => window.clearTimeout(id)
  }, [text])
  // A client beside the site or the address looked for.
  const who = kind === 'user' ? '' : params.get('who') || ''
  const set = (patch: Record<string, string>) => {
    const next = new URLSearchParams(params)
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v)
      else next.delete(k)
    }
    setParams(next, { replace: true })
  }
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const all = nodes.data?.nodes || []
  const watch = useRussian()
  const qs = new URLSearchParams({ range, ...(node ? { node } : {}), ...(who ? { user: who } : {}), ...(q ? { [kind]: q } : {}), ...(ru ? { ru: '1' } : {}), ...(blocked ? { block: '1' } : {}) }).toString()
  const rep = useAsync(() => api.get<{ report: XrayReport; keepDays: number }>(`xray?${qs}`), [qs])
  useRussianRules(rep.reload)
  const errs = useAsync(() => api.get<Paged<LogLine>>(`xray/errors?size=1${node ? `&node=${node}` : ''}`), [node])
  useInterval(() => {
    rep.poll()
    errs.poll()
  }, 60_000)

  const nodeName = (id: string) => nameOf(nodes.data, id, '—')
  // A node without a link reads nothing now, whatever it said last.
  const withLogs = all.filter((n) => n.online && n.info.xray?.accessLog)
  const without = all.filter((n) => n.online && !n.info.xray?.accessLog)
  const look = (patch: Record<string, string>) => {
    if ('q' in patch) {
      setText(patch.q)
      setQ(patch.q)
    }
    set(patch)
    window.scrollTo({ top: 0, behavior: 'smooth' })
  }
  // One client or site narrows what is chosen already: a site stays when a
  // client is added and the other way round. An address starts anew.
  const toUser = (u: string, t: Tab, host = kind === 'host' ? q : '') =>
    look(host ? { kind: '', q: host, who: u, tab: t === 'dests' ? '' : t } : { kind: 'user', q: u, who: '', tab: t === 'dests' ? '' : t })
  const toHost = (h: string, t: Tab) => look({ kind: '', q: h, who: kind === 'user' ? q : who, tab: t === 'dests' ? '' : t })
  const toIP = (ip: string) => look({ kind: 'ip', q: ip, who: '', tab: 'users' })
  const r = rep.data?.report

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Логи Xray</h1>
          <p>
            Кто подключался к нодам, откуда и куда ходил. Агент читает access.log и раз в 5 минут присылает сводку: сами строки лога остаются на ноде.
          </p>
        </div>
      </div>

      <RuAlert
        watch={watch}
        nodeName={nodeName}
        onShow={(r) => {
          setText('')
          setQ('')
          set({ ru: '1', block: '', q: '', who: '', node: '', range: 'day', list: r.sites > 0 ? '' : 'ip', tab: '' })
        }}
      />

      <div className="xray-filters">
        <Select value={node} onChange={(e) => set({ node: e.target.value })} aria-label="Нода">
          <option value="">Все ноды</option>
          {all.map((n) => (
            <option key={n.id} value={n.id}>
              {n.name}
            </option>
          ))}
        </Select>
        <Segmented
          label="Период"
          value={range}
          onChange={(v) => set({ range: v })}
          options={[
            { value: 'hour', label: 'Час' },
            { value: 'day', label: '24 часа' },
            { value: 'week', label: '7 дней' },
          ]}
        />
        <Segmented
          label="Что искать"
          value={kind}
          onChange={(v) => set({ kind: v, q: text.trim(), ...(v === 'user' ? { who: '' } : {}) })}
          options={[
            { value: 'host', label: 'Куда' },
            { value: 'user', label: 'Клиент' },
            { value: 'ip', label: 'IP клиента' },
          ]}
        />
        <button
          type="button"
          className="btn btn-secondary ru-toggle"
          aria-pressed={blocked}
          onClick={() => set({ block: blocked ? '' : '1' })}
          title="Показать только то, что Xray заблокировал"
        >
          <IconBan size={16} aria-hidden />
          BLOCK
        </button>
        <RuFilter on={ru} onChange={(v) => set({ ru: v ? '1' : '' })} watch={watch} nodes={all} />
        <SearchBox
          className="xray-search"
          value={text}
          onChange={(v) => {
            setText(v)
            set({ q: v.trim() })
          }}
          placeholder={kind === 'host' ? 'x.com' : kind === 'user' ? '101' : '203.0.113.7'}
          label={KIND_HINT[kind]}
        />
        {who && (
          <button type="button" className="btn btn-secondary who-chip" onClick={() => set({ who: '' })} title="Показать всех клиентов">
            <IconUser size={16} aria-hidden />
            Клиент <b className="mono truncate">{who}</b>
            <IconX size={15} aria-label="Убрать" />
          </button>
        )}
      </div>

      {ru && <RuFree watch={watch} nodes={all} node={node} />}
      {nodes.data && withLogs.length === 0 && (
        <Notice tone="warn">
          Ни одна нода пока не присылает логи Xray. Агент ищет их в /var/log/remnanode/access.log (или в папке xray_log_dir из agent.yaml).
          {without[0]?.info.xray?.note && ` ${without[0].name}: ${without[0].info.xray.note}.`}
        </Notice>
      )}
      {rep.error && <Notice tone="error">{rep.error.message}</Notice>}
      {!r ? (
        <Loading />
      ) : (
        <>
          <div className="ledger">
            <div>
              <b>
                <Roll text={String(fmtNum(r.conns))} />
              </b>
              <span>
                подключений{ru ? ' в Россию' : (q || who) && !blocked ? ' по запросу' : ''}
                {blocked && ' заблокировано'}
              </span>
            </div>
            <div>
              <b>
                <Roll text={String(fmtNum(r.users))} />
              </b>
              <span>клиентов</span>
            </div>
            <div>
              <b>
                <Roll text={String(fmtNum(r.ips))} />
              </b>
              <span>адресов клиентов</span>
            </div>
            {/* refused before they went anywhere: no rule there */}
            {!blocked && (
              <div>
                <b>
                  <Roll text={String(fmtNum(r.rejected))} />
                </b>
                <span>отклонено Xray</span>
              </div>
            )}
          </div>
          {r.dropped > 0 && (
            <Notice tone="warn">Часть строк ({fmtNum(r.dropped)}) не вошла в сводки: за 5 минут было слишком много разных адресов.</Notice>
          )}
          {r.timeline.length > 0 && (
            <section className="panel">
              <LineChart
                title={`${blocked ? 'Заблокированные подключения' : 'Подключения'}${ru ? ' в Россию' : ''} за ${r.step > 300 ? 'час' : '5 минут'}`}
                times={r.timeline.map((p) => new Date(p.at).getTime())}
                series={[{ name: 'Подключения', values: r.timeline.map((p) => p.conns) }]}
                from={Date.now() - RANGE_MS[range]}
                to={Date.now()}
                step={r.step}
                format={(v) => fmtNum(Math.round(v))}
                axisFormat={fmtCompact}
                integer
                height={130}
              />
            </section>
          )}
        </>
      )}

      <Tabs
        label="Подробности"
        value={tab}
        onChange={(t) => set({ tab: t === 'dests' ? '' : t })}
        items={[
          { value: 'dests', label: 'Куда ходили', icon: <IconWorldSearch size={16} aria-hidden /> },
          { value: 'visits', label: 'Журнал', icon: <IconListDetails size={16} aria-hidden /> },
          { value: 'users', label: 'Клиенты', icon: <IconUsers size={16} aria-hidden />, extra: r && <span className="tab-count">{fmtNum(r.users)}</span> },
          ...(blocked ? [] : [{ value: 'rejects' as const, label: 'Отклонённые', icon: <IconShieldX size={16} aria-hidden />, extra: r && <span className="tab-count">{fmtNum(r.rejectIps)}</span> }]),
          { value: 'errors', label: 'Ошибки Xray', icon: <IconFileAlert size={16} aria-hidden />, extra: !!errs.data?.total && <span className="tab-count">{fmtNum(errs.data.total)}</span> },
        ]}
      />
      <div key={tab} className="stack page-in">
        {tab === 'dests' && (
          <Dests
            filter={qs}
            empty={blocked ? 'За этот период Xray ничего такого не блокировал.' : 'За этот период пусто.'}
            kind={list}
            onKind={(v) => set({ list: v === 'site' ? '' : v })}
            nodeName={nodeName}
            onUser={(u, host) => toUser(u, 'visits', host)}
            onHost={(h) => toHost(h, 'dests')}
            onIP={toIP}
          />
        )}
        {tab === 'visits' && (
          <Visits
            filter={qs}
            empty={blocked ? 'За этот период Xray ничего такого не блокировал.' : 'За этот период пусто.'}
            nodeName={nodeName}
            onUser={(u) => toUser(u, 'visits')}
            onHost={(h) => toHost(h, 'visits')}
          />
        )}
        {tab === 'users' && (
          <Clients
            filter={qs}
            empty={blocked ? 'За этот период ни у кого ничего не блокировалось.' : 'За этот период никто не подключался.'}
            nodeName={nodeName}
            onUser={(u) => toUser(u, 'dests')}
            onVisits={(u, h) => (h ? look({ kind: '', q: h, who: u, tab: 'visits' }) : toUser(u, 'visits'))}
            onIP={toIP}
          />
        )}
        {tab === 'rejects' && <Rejects filter={qs} nodeName={nodeName} />}
        {tab === 'errors' && <Errors node={node} nodeName={nodeName} onCleared={() => void errs.reload()} />}
        {rep.data && <p className="small muted">Сводки хранятся {rep.data.keepDays} дней (MRSMITH_TELEMETRY_DAYS).</p>}
      </div>
    </div>
  )
}

type Level = '' | 'error' | 'warning'

function Errors({ node, nodeName, onCleared }: { node: string; nodeName: (id: string) => string; onCleared: () => void }) {
  const { toast, confirm } = useOverlay()
  const [text, setText] = useState('')
  const [level, setLevel] = useState<Level>('')
  const q = useDebounced(text.trim(), 300)
  const list = new URLSearchParams({ ...(node ? { node } : {}), ...(level ? { level } : {}), ...(q ? { q } : {}) }).toString()
  const at = usePages('xray-errors', list)
  const qs = `${list}&page=${at.page}&size=${at.size}`
  const res = useAsync(() => api.get<Paged<LogLine>>(`xray/errors?${qs}`), [qs])
  useInterval(() => res.poll(), 60_000)
  const r = res.data
  const clear = async () => {
    const ok = await confirm({
      title: node ? `Очистить ошибки ноды «${nodeName(node)}»?` : 'Очистить ошибки всех нод?',
      body: 'Панель забудет сохранённые строки, вернуть их нельзя. Файл error.log на сервере не меняется, новые ошибки появятся здесь как обычно.',
      confirm: 'Очистить',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del(`xray/errors${node ? `?node=${node}` : ''}`)
      toast('Ошибки Xray очищены')
      void res.reload()
      onCleared()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Ошибки Xray</h2>
          <p>Строки [Error] и [Warning] из error.log</p>
        </div>
        <Segmented
          label="Какие показать"
          value={level}
          onChange={setLevel}
          options={[
            { value: '', label: 'Все' },
            { value: 'error', label: 'Ошибки' },
            { value: 'warning', label: 'Предупреждения' },
          ]}
        />
      </div>
      <div className="dest-tools">
        <SearchBox value={text} onChange={setText} placeholder="Слова из строки, адрес или порт" />
        <Button variant="ghost" icon={<IconEraser size={16} />} disabled={!r || (r.total === 0 && !q && !level)} onClick={clear}>
          Очистить
        </Button>
      </div>
      {res.error && (
        <div className="panel-body">
          <Notice tone="error">{res.error.message}</Notice>
        </div>
      )}
      {!r ? (
        !res.error && <Loading />
      ) : r.total === 0 ? (
        <div className="panel-body small muted">{q || level ? 'Таких строк нет.' : 'Ошибок нет.'}</div>
      ) : (
        <>
          <div className="log-lines" aria-busy={res.loading}>
            {r.rows.map((l, i) => (
              <div key={i} className={l.level === 'error' ? 'log-line is-bad' : 'log-line'}>
                <span className="small muted nowrap">{dateTime(l.at)}</span>
                <span className="small nowrap truncate">{nodeName(l.node)}</span>
                <code>
                  {l.level === 'error' && <IconAlertTriangle size={14} aria-label="ошибка" />}
                  {l.text}
                </code>
              </div>
            ))}
          </div>
          <Pager at={at} total={r.total} />
        </>
      )}
    </section>
  )
}

function Rejects({ filter, nodeName }: { filter: string; nodeName: (id: string) => string }) {
  const at = usePages('rejects', filter)
  const qs = `${filter}&page=${at.page}&size=${at.size}`
  const res = useAsync(() => api.get<Paged<XrayIPRow>>(`xray/rejects?${qs}`), [qs])
  useInterval(() => res.poll(), 60_000)
  const r = res.data
  const info = useIPInfo(r?.rows.map((x) => x.ip))
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Отклонённые</h2>
          <p>Неверный ID, сканеры, пробы протокола</p>
        </div>
      </div>
      {res.error && (
        <div className="panel-body">
          <Notice tone="error">{res.error.message}</Notice>
        </div>
      )}
      {!r ? (
        !res.error && <Loading />
      ) : r.total === 0 ? (
        <div className="panel-body small muted">Пусто.</div>
      ) : (
        <>
          <div className="xray-table" role="table" aria-busy={res.loading}>
            <div className="xray-tr xray-th rej-tr" role="row">
              <span role="columnheader">Адрес</span>
              <span role="columnheader">Раз</span>
              <span role="columnheader">Ноды</span>
              <span role="columnheader">Последний</span>
            </div>
            {r.rows.map((x) => {
              const where = (x.nodes || []).map(nodeName).join(', ')
              return (
                <div key={x.ip} className="xray-tr rej-tr" role="row">
                  <span role="cell" className="sec-addr">
                    <span className="mono truncate line">{x.ip}</span>
                    <OwnerLine info={info.get(x.ip)} />
                  </span>
                  <span role="cell">{fmtNum(x.conns)}</span>
                  <span role="cell" className="small truncate" title={where}>
                    {where || '—'}
                  </span>
                  <span role="cell" className="small muted" title={dateTime(x.last)}>
                    {relTime(x.last)}
                  </span>
                </div>
              )
            })}
          </div>
          <Pager at={at} total={r.total} />
        </>
      )}
    </section>
  )
}
