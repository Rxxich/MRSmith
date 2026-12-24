import { Link } from 'react-router-dom'
import { api } from '../lib/api'
import { ATTACK_KIND, attackKinds } from '../lib/attacks'
import { dateTime, fmtBits, fmtCompact } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { NodeAttack, NodeView } from '../lib/types'
import { Notice } from '../ui/core'
import { fmtSpan } from '../ui/chart'

const pps = (v: number) => `${fmtCompact(v)} пак/с`

/** Attacks on a node, asked again while its page is open. */
export function useAttacks(node: NodeView, active: boolean) {
  const list = useAsync(() => api.get<{ attacks: NodeAttack[] }>(`nodes/${node.id}/attacks`), [node.id, node.attack?.start])
  useInterval(() => void list.reload(), node.attack ? 10_000 : 60_000, active)
  return list.data?.attacks || []
}

/** What goes on right now, above the tabs. */
export function AttackBanner({ node }: { node: NodeView }) {
  const a = node.attack
  if (!a) return null
  const m = node.latest
  const guarded = node.protect || !!node.info.guard?.table
  const dropped = Object.values(m?.guard || {}).reduce((x, y) => x + y, 0)
  const measured = !!node.info.system?.probe?.net?.down
  const what = a.kinds.map((k) => ATTACK_KIND[k]?.what).filter(Boolean).join('; ')
  return (
    <Notice tone="error">
      <div className="stack-s">
        <span>
          <b>Похоже на атаку: {attackKinds(a)}.</b> Идёт {fmtSpan(Math.max(1e3, Date.now() - new Date(a.start).getTime()))}
          {m && node.online && (
            <>
              , входящий {pps(m.rxPps)} и {fmtBits(m.rxBps)}
              {dropped >= 1 && <>, защита отбивает {pps(dropped)}</>}
            </>
          )}
          .
        </span>
        <span className="small">
          {what && `${what[0].toUpperCase()}${what.slice(1)}. `}
          {a.full ? (
            <b>Канал забит целиком: с самого сервера это не остановить, пишите хостеру.</b>
          ) : guarded && dropped >= 1 ? (
            `${measured ? 'Канал не забит, лишнее' : 'Лишнее'} отбрасывается на сервере.`
          ) : guarded ? (
            a.kinds.some((k) => k === 'udp' || k === 'junk') && (
              <>
                Защита пока ничего не отбивает: проверьте, что в <Link to="/infra/protect">профиле</Link> включена «Защита от флуда».
              </>
            )
          ) : (
            <>
              Защита nftables на ноде выключена: включите её на вкладке «Защита», а «Защиту от флуда» — в <Link to="/infra/protect">профиле</Link>.
            </>
          )}
        </span>
      </div>
    </Notice>
  )
}

/** Past attacks; a click shows the charts of that time. */
export function AttackList({ attacks, onShow }: { attacks: NodeAttack[]; onShow: (from: number, to: number) => void }) {
  if (!attacks.length) return null
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Атаки</h2>
          <p>Нажмите на строку, чтобы увидеть это время на графиках</p>
        </div>
      </div>
      <div className="table-wrap">
        <table className="table">
          <thead>
            <tr>
              <th>Когда</th>
              <th>Что</th>
              <th className="num">Длилась</th>
              <th className="num">Пик входящего</th>
              <th className="num">Отбито</th>
              <th className="num">conntrack</th>
            </tr>
          </thead>
          <tbody>
            {attacks.map((a) => {
              const from = new Date(a.start).getTime()
              const to = a.end ? new Date(a.end).getTime() : Date.now()
              const pad = Math.max(120e3, (to - from) * 0.25)
              return (
                <tr key={a.start} className="atk-row" onClick={() => onShow(from - pad, Math.min(Date.now(), to + pad))}>
                  <td>
                    <button type="button" className="atk-when">
                      {dateTime(a.start)}
                    </button>
                  </td>
                  <td>
                    {attackKinds(a)}
                    {a.full && <span className="small pt-warn atk-full">канал был забит</span>}
                  </td>
                  <td className="num">{a.end ? fmtSpan(Math.max(1e3, to - from)) : <span className="rep-listed">идёт</span>}</td>
                  <td className="num">
                    {pps(a.rxPps)}
                    <div className="small muted">{fmtBits(a.rxBps)}</div>
                  </td>
                  <td className="num">{a.dropped >= 1 ? pps(a.dropped) : '—'}</td>
                  <td className="num">{a.conntrack ? `${Math.round(a.conntrack)}%` : '—'}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
    </section>
  )
}
