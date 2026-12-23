import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { IconAlertTriangle, IconBan, IconX } from '@tabler/icons-react'
import { api } from '../lib/api'
import { count, dateTime, fmtClock, fmtCompact, fmtNum } from '../lib/format'
import { useAsync, useDebounced, useInterval, useTitle } from '../lib/hooks'
import type { LogLine, NodeList, XrayReport } from '../lib/types'
import { Button, Input, Loading, Notice, Segmented, Select } from '../ui/core'
import { LineChart } from '../ui/chart'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { Roll } from '../ui/counter'
import { Dests, type DestKind } from './XrayDests'
import { RuAlert, RuFilter } from './XrayRussian'

type Range = 'hour' | 'day' | 'week'
type Kind = 'host' | 'user' | 'ip'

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
  const [text, setText] = useState(params.get('q') || '')
  const q = useDebounced(text.trim(), 350)
  const set = (patch: Record<string, string>) => {
    const next = new URLSearchParams(params)
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v)
      else next.delete(k)
    }
    setParams(next, { replace: true })
  }
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const qs = new URLSearchParams({ range, ...(node ? { node } : {}), ...(q ? { [kind]: q } : {}), ...(ru ? { ru: '1' } : {}), ...(blocked ? { block: '1' } : {}) }).toString()
  const rep = useAsync(() => api.get<{ report: XrayReport; keepDays: number }>(`xray?${qs}`), [qs])
  const errs = useAsync(() => api.get<LogLine[]>(`xray/errors${node ? `?node=${node}` : ''}`), [node])
  useInterval(() => {
    void rep.reload()
    void errs.reload()
  }, 60_000)

  const nodeName = (id: string) => nodes.data?.nodes.find((n) => n.id === id)?.name || '—'
  // A node without a link reads nothing now, whatever it said last.
  const withLogs = (nodes.data?.nodes || []).filter((n) => n.online && n.info.xray?.accessLog)
  const without = (nodes.data?.nodes || []).filter((n) => n.online && !n.info.xray?.accessLog)
  const drill = (k: Kind, v: string) => {
    setText(v)
    set({ kind: k, q: v })
  }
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
        nodeName={nodeName}
        onShow={(r) => {
          setText('')
          set({ ru: '1', block: '', q: '', node: '', range: 'day', list: r.sites > 0 ? '' : 'ip' })
        }}
      />

      <div className="xray-filters">
        <Select value={node} onChange={(e) => set({ node: e.target.value })} aria-label="Нода">
          <option value="">Все ноды</option>
          {(nodes.data?.nodes || []).map((n) => (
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
            { value: 'day', label: 'Сутки' },
            { value: 'week', label: 'Неделя' },
          ]}
        />
        <Segmented
          label="Что искать"
          value={kind}
          onChange={(v) => set({ kind: v, q: text.trim() })}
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
        <RuFilter on={ru} onChange={(v) => set({ ru: v ? '1' : '' })} />
        <div className="xray-search">
          <Input
            mono
            value={text}
            onChange={(e) => {
              setText(e.target.value)
              set({ q: e.target.value.trim() })
            }}
            placeholder={kind === 'host' ? 'x.com' : kind === 'user' ? '101' : '203.0.113.7'}
            aria-label={KIND_HINT[kind]}
            title={KIND_HINT[kind]}
          />
          {text && (
            <Button
              variant="ghost"
              size="sm"
              iconOnly
              icon={<IconX size={15} />}
              aria-label="Сбросить поиск"
              onClick={() => {
                setText('')
                set({ q: '' })
              }}
            />
          )}
        </div>
      </div>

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
                подключений{ru ? ' в Россию' : q && !blocked ? ' по запросу' : ''}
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
            <LineChart
              title={`${blocked ? 'Заблокированные подключения' : 'Подключения'}${ru ? ' в Россию' : ''} за 5 минут`}
              times={r.timeline.map((p) => new Date(p.at).getTime())}
              series={[{ name: 'Подключения', values: r.timeline.map((p) => p.conns) }]}
              from={Date.now() - RANGE_MS[range]}
              to={Date.now()}
              step={300}
              format={(v) => fmtNum(Math.round(v))}
              axisFormat={fmtCompact}
              integer
              height={130}
            />
          )}
          <Dests
            filter={qs}
            empty={blocked ? 'За этот период Xray ничего такого не блокировал.' : 'За этот период пусто.'}
            kind={list}
            onKind={(v) => set({ list: v === 'site' ? '' : v })}
            nodeName={nodeName}
            onUser={(u) => drill('user', u)}
            onHost={(h) => drill('host', h)}
          />
          <TopUsers rows={r.topUsers} nodeName={nodeName} onPick={(u) => drill('user', u)} />
          <div className={blocked ? undefined : 'grid-2'}>
            <TopIPs title="Адреса клиентов" hint={blocked ? 'Откуда эти клиенты подключались в то же время' : 'Откуда подключались'} rows={r.topIps} onPick={(ip) => drill('ip', ip)} />
            {!blocked && <TopIPs title="Отклонённые" hint="Неверный ID, сканеры, пробы протокола" rows={r.rejects} onPick={(ip) => drill('ip', ip)} />}
          </div>
          <p className="small muted">Сводки хранятся {rep.data?.keepDays} дней (MRSMITH_TELEMETRY_DAYS).</p>
        </>
      )}

      <section className="panel">
        <div className="panel-head">
          <div>
            <h2>Ошибки Xray</h2>
            <p>Строки [Error] и [Warning] из error.log</p>
          </div>
        </div>
        {!errs.data ? (
          <Loading />
        ) : errs.data.length === 0 ? (
          <div className="panel-body small muted">Ошибок нет.</div>
        ) : (
          <div className="log-lines">
            {errs.data.slice(0, 100).map((l, i) => (
              <div key={i} className="log-line">
                {l.level === 'error' && <IconAlertTriangle size={14} className="text-error" aria-label="ошибка" />}
                <span className="small muted nowrap">
                  {dateTime(l.at)} · {nodeName(l.node)}
                </span>
                <code>{l.text}</code>
              </div>
            ))}
          </div>
        )}
      </section>
    </div>
  )
}

function Rows<T>({ title, hint, rows, head, cells, wide }: { title: string; hint: string; /** Takes the whole width: roomier columns. */ wide?: boolean; rows: T[]; head: string[]; cells: (r: T) => React.ReactNode[] }) {
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>{title}</h2>
          <p>{hint}</p>
        </div>
      </div>
      {rows.length === 0 ? (
        <div className="panel-body small muted">Пусто.</div>
      ) : (
        <div className={`xray-table ${wide ? 'xray-wide' : ''}`} role="table">
          <div className="xray-tr xray-th" role="row">
            {head.map((h) => (
              <span key={h} role="columnheader">
                {h}
              </span>
            ))}
          </div>
          {rows.slice(0, 30).map((r, i) => (
            <div key={i} className="xray-tr" role="row">
              {cells(r).map((c, j) => (
                <span key={j} role="cell">
                  {c}
                </span>
              ))}
            </div>
          ))}
        </div>
      )}
    </section>
  )
}

function Pick({ onClick, children }: { onClick: () => void; children: string }) {
  return (
    <button type="button" className="link-btn mono truncate" onClick={onClick} title={children}>
      {children}
    </button>
  )
}

function TopUsers({ rows, nodeName, onPick }: { rows: XrayReport['topUsers']; nodeName: (id: string) => string; onPick: (u: string) => void }) {
  return (
    <Rows
      title="Клиенты"
      hint="Больше всего подключений. Нажмите ID, чтобы увидеть всё только по нему"
      wide
      rows={rows}
      head={['Клиент', 'Подключения', 'Адресов', 'Куда ходил', 'Когда']}
      cells={(u) => [
        <span className="xray-user">
          {u.user ? <Pick onClick={() => onPick(u.user)}>{u.user}</Pick> : <span className="muted">без ID</span>}
          {!!u.ru && (
            <span className="ru-mark" title="Подключения к российским адресам за период">
              Россия {fmtNum(u.ru)}
            </span>
          )}
        </span>,
        fmtNum(u.conns),
        u.ips,
        count(u.hosts, ['место', 'места', 'мест']),
        <span className="small muted" title={u.nodes.map(nodeName).join(', ')}>
          {fmtClock(u.last)}
        </span>,
      ]}
    />
  )
}

function TopIPs({ title, hint, rows, onPick }: { title: string; hint: string; rows: XrayReport['topIps']; onPick: (ip: string) => void }) {
  const info = useIPInfo(rows.slice(0, 30).map((r) => r.ip))
  return (
    <Rows
      title={title}
      hint={hint}
      rows={rows}
      head={['Адрес', 'Раз', 'Клиенты', 'Когда']}
      cells={(r) => [
        <div className="truncate">
          <Pick onClick={() => onPick(r.ip)}>{r.ip}</Pick>
          <OwnerLine info={info.get(r.ip)} />
        </div>,
        fmtNum(r.conns),
        <span className="small mono truncate">{r.users?.join(', ') || '—'}</span>,
        <span className="small muted">{fmtClock(r.last)}</span>,
      ]}
    />
  )
}
