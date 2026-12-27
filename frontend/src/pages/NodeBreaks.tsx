import { useState } from 'react'
import { api } from '../lib/api'
import { dateTime } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { NodeBreak, NodeBreaks, NodeView } from '../lib/types'
import { Button } from '../ui/core'
import { fmtSpan } from '../ui/chart'

const WHAT: Record<NodeBreak['kind'], { name: string; note?: string }> = {
  net: { name: 'Сервер был без интернета' },
  stall: { name: 'Сервер замирал', note: 'не работало ничего: так бывает, когда хостер копирует или переносит сервер' },
  reboot: { name: 'Сервер перезагружался' },
}
const FEW = 10
/** Shown on the charts before and after a break. */
const AROUND = 5 * 60e3

/** Times the server was cut off; a click shows the charts around one. */
export function BreakList({ node, onShow }: { node: NodeView; onShow: (from: number, to: number) => void }) {
  const got = useAsync(() => api.get<NodeBreaks>(`nodes/${node.id}/breaks`), [node.id])
  useInterval(() => got.poll(), 15_000)
  const [all, setAll] = useState(false)
  const b = got.data
  if (!b?.since) return null
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Обрывы связи</h2>
          <p>Агент каждые 5 секунд проверяет, есть ли у сервера интернет. Обрыв короче 10 секунд может сюда не попасть</p>
        </div>
      </div>
      {b.list.length > 0 && (
        <div className="table-wrap">
          <table className="table brk-table">
            <thead>
              <tr>
                <th>Когда</th>
                <th>Что</th>
                <th className="num">Длился</th>
              </tr>
            </thead>
            <tbody>
              {(all ? b.list : b.list.slice(0, FEW)).map((x) => {
                const from = new Date(x.from).getTime()
                const to = new Date(x.to).getTime()
                const what = WHAT[x.kind]
                return (
                  <tr key={`${x.kind}${x.from}`} className="atk-row" onClick={() => onShow(from - AROUND, Math.min(Date.now(), to + AROUND))}>
                    <td>
                      <button type="button" className="atk-when" title={new Date(x.from).toLocaleString('ru')}>
                        {dateTime(x.from)}
                      </button>
                    </td>
                    <td>
                      {what?.name || x.kind}
                      {what?.note && <div className="small muted">{what.note}</div>}
                    </td>
                    {/* A restart is known by the samples before and after it. */}
                    <td className="num">
                      {x.kind === 'reboot' && 'до '}
                      {fmtSpan(to - from)}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <div className="panel-body stack-s">
        {b.list.length > FEW && !all && (
          <div>
            <Button size="sm" onClick={() => setAll(true)}>
              Показать все {b.list.length}
            </Button>
          </div>
        )}
        {b.list.length === 0 && <p>С {dateTime(b.since)} обрывов не было.</p>}
        <p className="small muted">Если сервер у вас пропадал, а здесь за это время ничего нет, дело в сети между вами и сервером.</p>
      </div>
    </section>
  )
}
