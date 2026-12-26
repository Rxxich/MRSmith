import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { IconFileDownload } from '@tabler/icons-react'
import { api, errorText, saveBlob } from '../lib/api'
import { nameOf } from '../lib/attention'
import { count, dateTime, fmtBytes, fmtNum, relTime } from '../lib/format'
import { useAsync, useInterval, useTitle } from '../lib/hooks'
import type { NodeList, NodeView, TorrentReport } from '../lib/types'
import { Button, Loading, Notice, Segmented, Select, Switch } from '../ui/core'
import { LineChart } from '../ui/chart'
import { OwnerLine } from '../ui/ipinfo'
import { useOverlay } from '../ui/overlay'

type Range = 'hour' | 'day' | 'week'
const RANGES: { value: Range; label: string }[] = [
  { value: 'hour', label: 'Час' },
  { value: 'day', label: '24 часа' },
  { value: 'week', label: '7 дней' },
]
const RANGE_MS: Record<Range, number> = { hour: 3600e3, day: 86400e3, week: 7 * 86400e3 }
const CLIENTS: [string, string, string] = ['клиент', 'клиента', 'клиентов']
const PEERS: [string, string, string] = ['собеседника', 'собеседников', 'собеседников']
const CONNS: [string, string, string] = ['подключение', 'подключения', 'подключений']

const percent = (part: number, all: number) => (all > 0 ? `${((part / all) * 100).toLocaleString('ru', { maximumFractionDigits: 1 })}%` : '—')

/** A client is counted by windows of five minutes. */
const spent = (windows: number) => (windows < 24 ? `${windows * 5} мин` : `${fmtNum(Math.round(windows / 12))} ч`)

/** What a node says of the watch, and whether that is trouble. */
function stateOf(n: NodeView): [text: string, bad?: boolean] {
  const st = n.info.torrent
  if (n.info.mode !== 'manage') return ['агент в режиме «только наблюдать»: включить нельзя']
  if (!n.online) return [n.torrent ? 'нода не на связи' : 'выключено, нода не на связи']
  if (!st) return n.torrent ? ['заработает после обновления агента', true] : ['выключено, сначала обновите агент']
  if (!n.torrent) return [st.mode ? 'выключается…' : 'выключено']
  if (st.error) return [st.error, true]
  if (!st.mode) return ['включается, до минуты…']
  if (!n.info.xray?.accessLog) return ['считает, но без имён: агент не видит access.log Xray', true]
  if (st.noTcp) return ['считает, но ядро старое: часть торрентов в TCP не видна']
  return ['считает']
}

/** How much torrent traffic goes through the nodes and whose it is. */
export function Torrents() {
  useTitle('Торренты')
  const { toast } = useOverlay()
  const [params, setParams] = useSearchParams()
  const node = params.get('node') || ''
  const range = RANGES.find((r) => r.value === params.get('range'))?.value || 'day'
  const set = (k: string, v: string) => {
    const next = new URLSearchParams(params)
    if (v) next.set(k, v)
    else next.delete(k)
    setParams(next, { replace: true })
  }
  const [busy, setBusy] = useState('')
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const qs = new URLSearchParams({ range, ...(node ? { node } : {}) }).toString()
  const res = useAsync(() => api.get<TorrentReport>(`torrents?${qs}`), [qs])
  useInterval(() => res.poll(), 60_000)
  useInterval(() => nodes.poll(), 10_000)

  const all = nodes.data?.nodes || []
  const nodeName = (id: string) => nameOf(nodes.data, id, '—')
  const r = res.data
  const found = r ? r.udp + r.tcp : 0
  const top = Math.max(1, ...(r?.clients || []).map((c) => c.udp + c.tcp))

  const turn = async (n: NodeView, on: boolean) => {
    setBusy(n.id)
    try {
      await api.put(`nodes/${n.id}/torrents`, { mode: on ? 'watch' : '' })
      await nodes.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy('')
    }
  }
  const save = async () => {
    setBusy('report')
    try {
      saveBlob(await api.get<Blob>(`torrents/report?${qs}`), `torrents-${new Date().toISOString().slice(0, 10)}.txt`)
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Торренты</h1>
          <p>Сколько торрентов идёт через ноды и у каких клиентов. Это только наблюдение: ничего не блокируется и никто не банится.</p>
        </div>
        <Button icon={<IconFileDownload size={17} />} busy={busy === 'report'} disabled={!r || r.secs === 0} onClick={save} title="Текстовый файл без имён, ID и IP клиентов: его можно передать для разбора">
          Скачать отчёт
        </Button>
      </div>

      <section className="panel">
        <div className="panel-head">
          <div>
            <h2>Где наблюдать</h2>
            <p>Агент ставит на ноде отдельную таблицу nftables, которая только считает. При выключении она удаляется</p>
          </div>
        </div>
        {nodes.error && (
          <div className="panel-body">
            <Notice tone="error">{nodes.error.message}</Notice>
          </div>
        )}
        {!nodes.data ? (
          !nodes.error && <Loading />
        ) : all.length === 0 ? (
          <div className="panel-body small muted">Нод пока нет.</div>
        ) : (
          <div className="tor-nodes">
            {all.map((n) => {
              const [text, bad] = stateOf(n)
              return (
                <Switch
                  key={n.id}
                  checked={!!n.torrent}
                  disabled={busy === n.id || (n.info.mode !== 'manage' && !n.torrent)}
                  onChange={(v) => void turn(n, v)}
                  label={n.name}
                  hint={<span className={bad ? 'tor-bad' : undefined}>{text}</span>}
                />
              )
            })}
          </div>
        )}
      </section>

      <div className="xray-filters">
        <Select value={node} onChange={(e) => set('node', e.target.value)} aria-label="Нода">
          <option value="">Все ноды</option>
          {all.map((n) => (
            <option key={n.id} value={n.id}>
              {n.name}
            </option>
          ))}
        </Select>
        <Segmented label="Период" value={range} onChange={(v) => set('range', v === 'day' ? '' : v)} options={RANGES} />
      </div>

      {res.error && <Notice tone="error">{res.error.message}</Notice>}
      {!r ? (
        !res.error && <Loading />
      ) : r.secs === 0 ? (
        <Notice>За этот период данных нет. Включите наблюдение на ноде: первые цифры придут через 5–6 минут.</Notice>
      ) : (
        <>
          <div className="ledger">
            <div>
              <b>{fmtBytes(found)}</b>
              <span>торрентов, {percent(found, r.all)} трафика</span>
            </div>
            <div>
              <b>{fmtNum(r.clientsTotal)}</b>
              <span>клиентов с торрентами</span>
            </div>
            <div title="Торрент виден, но в логах Xray не нашлось, кто туда ходил">
              <b>{percent(r.unknown, found)}</b>
              <span>торрентов без найденного клиента</span>
            </div>
            {r.game > 0 && (
              <div title="Лаунчеры некоторых игр качают обновления через BitTorrent. Их собеседники почти все на одном порту, у торрент-программ порты разные">
                <b>{fmtBytes(r.game)}</b>
                <span>похоже на обновления игр</span>
              </div>
            )}
            <div title="Сколько подключений на IP без имени остановил сам Xray своим правилом BLOCK. Обычно это торренты, но не всегда">
              <b>{fmtNum(r.xrayBlocked)}</b>
              <span>подключений на IP остановил Xray</span>
            </div>
          </div>

          <section className="panel">
            <LineChart
              title={`Торренты за ${r.step >= 86400 ? 'сутки' : r.step >= 3600 ? count(r.step / 3600, ['час', 'часа', 'часов']) : `${r.step / 60} минут`}`}
              times={r.timeline.map((p) => new Date(p.at).getTime())}
              series={[
                { name: 'UDP', values: r.timeline.map((p) => p.udp) },
                { name: 'TCP', values: r.timeline.map((p) => p.tcp) },
              ]}
              from={Date.now() - RANGE_MS[range]}
              to={Date.now()}
              step={r.step}
              format={(v) => fmtBytes(Math.round(v))}
              bytes
              stacked
              height={150}
            />
          </section>

          <section className="panel">
            <div className="panel-head">
              <div>
                <h2>Клиенты</h2>
                <p>Торрент засчитан, только если собеседник тоже ответил как торрент. Клиент найден по логам Xray</p>
              </div>
            </div>
            {r.clients.length === 0 ? (
              <div className="panel-body small muted">Торрентов ни у кого не замечено.</div>
            ) : (
              <div className="dest-list" role="table">
                <div className="dest-row dest-th" role="row">
                  <span role="columnheader">Клиент</span>
                  <span role="columnheader">Торренты</span>
                  <span role="columnheader">Подкл. TCP</span>
                  <span role="columnheader">Ноды</span>
                  <span role="columnheader">Последний раз</span>
                </div>
                {r.clients.map((c) => (
                  <div key={c.user} className="dest-row" role="row">
                    <span role="cell" className="dest-name">
                      <span>
                        <Link className="mono truncate" to={`/infra/xray?kind=user&q=${encodeURIComponent(c.user)}&tab=visits`} title="Открыть его журнал">
                          {c.user}
                        </Link>
                        <small>
                          <span>{c.times > 0 ? `около ${spent(c.times)} с торрентом` : 'нового трафика не было'}</span>
                          {c.peers > 0 && <span title="Со сколькими участниками раздач шёл обмен за 5 минут, самое большее">до {count(c.peers, PEERS)}</span>}
                          {c.game > 0 && (
                            <span className="tor-game" title={`Больше половины собеседников были на порту ${c.gamePort}: так качают обновления лаунчеры игр`}>
                              {c.game * 2 > c.udp + c.tcp ? 'похоже на обновление игры' : `из них похоже на обновление игры: ${fmtBytes(c.game)}`}
                            </span>
                          )}
                          {c.maybe > 0 && <span title="Подключения на IP без имени, похожие на торрент, но без доказательства">ещё под вопросом: {fmtNum(c.maybe)}</span>}
                        </small>
                      </span>
                    </span>
                    <span role="cell" className="dest-conns">
                      <b title={`UDP ${fmtBytes(c.udp)}, TCP ${fmtBytes(c.tcp)}`}>{fmtBytes(c.udp + c.tcp)}</b>
                      <span className="dest-bar" aria-hidden>
                        <i style={{ width: `${Math.max(1, ((c.udp + c.tcp) / top) * 100)}%` }} />
                      </span>
                    </span>
                    <span role="cell" className="tnum" title="Подключений TCP к участникам раздач">
                      {fmtNum(c.conns)}
                    </span>
                    <span role="cell" className="small truncate" title={(c.nodes || []).map(nodeName).join(', ')}>
                      {(c.nodes || []).map(nodeName).join(', ')}
                    </span>
                    <span role="cell" className="small muted" title={`Первый раз ${dateTime(c.first)}, последний ${dateTime(c.last)}`}>
                      {relTime(c.last)}
                    </span>
                  </div>
                ))}
              </div>
            )}
            {r.clientsTotal > r.clients.length && <div className="panel-body small muted">Показаны первые {fmtNum(r.clients.length)} из {fmtNum(r.clientsTotal)}.</div>}
          </section>

          <section className="panel">
            <div className="panel-head">
              <div>
                <h2>Кого задела бы блокировка по ошибке</h2>
                <p>
                  {r.otherConns > 0
                    ? `${count(r.otherConns, CONNS)}, ${count(r.otherUsers, CLIENTS)}: у них торрента не видно, но они ходили на адрес и порт участника раздачи`
                    : 'Клиенты без торрента, которые ходили на адрес и порт участника раздачи'}
                </p>
              </div>
            </div>
            {r.others.length === 0 ? (
              <div className="panel-body small muted">Никого.</div>
            ) : (
              <div className="xray-table" role="table">
                <div className="xray-tr xray-th rej-tr" role="row">
                  <span role="columnheader">Адрес и чей он</span>
                  <span role="columnheader">Подключений</span>
                  <span role="columnheader">Клиенты</span>
                  <span role="columnheader">Последнее</span>
                </div>
                {r.others.map((o) => {
                  const where = o.host.includes(':') ? `[${o.host}]:${o.port}` : `${o.host}:${o.port}`
                  return (
                    <div key={where} className="xray-tr rej-tr" role="row">
                      <span role="cell" className="sec-addr">
                        <span className="mono truncate line">{where}</span>
                        <OwnerLine info={{ query: o.host, ...o }} />
                      </span>
                      <span role="cell">{fmtNum(o.conns)}</span>
                      <span role="cell" className="small truncate" title={(o.users || []).join(', ')}>
                        {(o.users || []).join(', ') || '—'}
                      </span>
                      <span role="cell" className="small muted" title={dateTime(o.last)}>
                        {relTime(o.last)}
                      </span>
                    </div>
                  )
                })}
              </div>
            )}
            {r.othersTotal > r.others.length && <div className="panel-body small muted">Показаны первые {fmtNum(r.others.length)} из {fmtNum(r.othersTotal)}.</div>}
          </section>
          <p className="small muted">
            Не видны: зашифрованные торренты с ещё не замеченными участниками и трафик, который уходит с ноды через WARP или другой сервер. Данные хранятся {fmtNum(r.keepDays)} дней.
          </p>
        </>
      )}
    </div>
  )
}
