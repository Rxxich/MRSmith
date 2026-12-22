import { type ReactNode, useState } from 'react'
import { IconActivityHeartbeat } from '@tabler/icons-react'
import { count, fmtNum, relTime } from '../lib/format'
import type { NodeView, OptimizePlan, Probe, SystemStatus } from '../lib/types'
import { Button, Switch } from '../ui/core'
import { Modal } from '../ui/overlay'
import type { NodeJobs } from './NodeRemnanode'

const speed = (bps: number) => (bps >= 1e9 ? `${fmtNum(Math.round(bps / 1e8) / 10)} Гбит/с` : `${fmtNum(Math.round(bps / 1e6))} Мбит/с`)
/** Both directions; the line breaks between them, not inside one. */
const both = (n: { down: number; up: number }) => `↓ ${speed(n.down)} ↑ ${speed(n.up)}`.replace(/(?<=[↓↑\d]) /g, '\u00a0')
const TIMES: [string, string, string] = ['раз', 'раза', 'раз']
const ms = (v: number) => `${fmtNum(v < 10 ? Math.round(v * 10) / 10 : Math.round(v))} мс`

type Tone = 'ok' | 'warn' | 'muted'

interface Tile {
  title: string
  value: string
  more: string
  /** The same figure before the optimization. */
  was?: string
  note: string
  tone: Tone
}

/** What the numbers of a check mean, one tile per part of the server. */
function tiles(p: Probe, before?: Probe): Tile[] {
  const out: Tile[] = []
  const channel = p.net && !p.net.error ? Math.max(p.net.up, p.net.down) : 0
  if (p.cpu) {
    // Every byte of a client is decrypted once and encrypted once.
    const share = channel ? (2 * channel) / p.cpu.aesAll : 0
    const steal = p.cpu.steal >= 5
    out.push({
      title: 'Процессор',
      value: `AES ${speed(p.cpu.aesAll)}`,
      more: `на ядро ${speed(p.cpu.aesCore)}, ChaCha20 ${speed(p.cpu.chacha)}`,
      note: steal
        ? `хостер забирает процессор: steal ${fmtNum(p.cpu.steal)}%`
        : share
          ? `шифрование при полном канале займёт ${share < 0.01 ? 'меньше 1' : Math.round(share * 100)}% процессора`
          : `steal ${fmtNum(p.cpu.steal)}%`,
      tone: steal || share > 0.5 ? 'warn' : 'ok',
    })
  }
  if (p.net) {
    const old = before?.net && !before.net.error ? before.net : undefined
    out.push(
      p.net.error
        ? { title: 'Канал', value: 'не измерен', more: p.net.error, note: '', tone: 'warn' }
        : {
            title: 'Канал',
            value: both(p.net),
            was: old && both(old),
            more: `до ближайшего узла Cloudflare, ${ms(p.net.rttMs)}`,
            note: p.net.capped ? 'лимит трафика кончился раньше, чем канал разогнался: он может быть быстрее' : '',
            tone: 'ok',
          },
    )
  } else out.push({ title: 'Канал', value: 'не измерялся', more: 'включите измерение канала при проверке', note: '', tone: 'muted' })
  if (p.clients) {
    const c = p.clients
    const lossy = c.retrans >= 1
    out.push({
      title: 'Клиенты',
      value: `${ms(c.rttMs)} · повторов ${fmtNum(c.retrans)}%`,
      was: before?.clients && `${ms(before.clients.rttMs)} · ${fmtNum(before.clients.retrans)}%`,
      more: `${count(c.conns, ['соединение', 'соединения', 'соединений'])}, 9 из 10 ближе ${ms(c.rtt90Ms)}`,
      note: c.sndLimited > 5 ? `${fmtNum(c.sndLimited)}% времени скорость держал буфер отправки` : lossy ? 'путь до клиентов теряет пакеты' : '',
      tone: lossy || c.sndLimited > 5 ? 'warn' : 'ok',
    })
  } else out.push({ title: 'Клиенты', value: 'никого нет', more: 'проверьте ещё раз, когда люди подключены', note: '', tone: 'muted' })
  if (p.kernel) {
    const k = p.kernel
    const bad = [
      k.listenDrops > 0 && `потеряно подключений: ${fmtNum(k.listenDrops)}`,
      k.softnetDrops > 0 && `потеряно пакетов: ${fmtNum(k.softnetDrops)}`,
      k.conntrackDrops > 0 && `conntrack переполнялся: ${fmtNum(k.conntrackDrops)}`,
      k.memPressure > 0 && `TCP не хватило памяти ${count(k.memPressure, TIMES)}`,
    ].filter(Boolean) as string[]
    out.push({
      title: 'Ядро',
      value: bad.length ? 'упиралось в лимиты' : 'потерь нет',
      more: `за ${k.uptime < 172800 ? `${Math.max(1, Math.round(k.uptime / 3600))} ч` : `${Math.round(k.uptime / 86400)} дн`} работы${k.conntrackPeak ? `, пик соединений ${fmtNum(k.conntrackPeak)}` : ''}`,
      note: bad.join(', '),
      tone: bad.length ? 'warn' : 'ok',
    })
  }
  if (p.disk) {
    const slow = p.disk.syncMs > 20
    out.push({
      title: 'Диск',
      value: `${fmtNum(Math.round(p.disk.writeBps / 1e6))} МБ/с`,
      more: `надёжная запись ${ms(p.disk.syncMs)}`,
      note: slow ? 'медленный: на скорость прокси не влияет, но логи и обновления идут дольше' : '',
      tone: slow ? 'warn' : 'ok',
    })
  }
  return out
}

/** What to expect from the optimization on this server, in one sentence. */
function verdict(sys: SystemStatus): string {
  const p = sys.probe
  if (!p) return ''
  if (sys.optimized)
    return p.optimized ? 'Настройки подобраны и работают.' : 'Проверка сделана до оптимизации: повторите её, чтобы сравнить «было» и «стало».'
  if (sys.congestion === 'bbr') return 'BBR уже включён: оптимизация добавит буферы и запас по очередям, скорость изменится мало.'
  if (!p.clients) return 'Клиентов сейчас нет, поэтому прирост не оценить. Больше всего выигрывают мобильные и дальние клиенты: им помогает BBR.'
  if (p.clients.retrans >= 0.1)
    return `Клиентам повторно уходит ${fmtNum(p.clients.retrans)}% данных. ${sys.congestion || 'cubic'} сбрасывает скорость на каждой потере, BBR — нет: прирост будет заметным.`
  return 'Потерь почти нет: скорость вырастет мало, но под нагрузкой уменьшится задержка.'
}

/** The last check of the server, or an offer to make one. */
export function ProbeBlock({ sys, action }: { sys: SystemStatus; action: ReactNode }) {
  const p = sys.probe
  const before = p?.optimized && sys.before && sys.before.at !== p.at ? sys.before : undefined
  return (
    <div className="sys-row probe">
      <div className="sys-main">
        <b>Проверка сервера</b>
        {p ? (
          <span className="small muted">
            {relTime(p.at)} · {verdict(sys)}
          </span>
        ) : (
          <span className="small muted">
            Не делалась. Измеряет процессор, диск, канал и соединения клиентов, а оптимизация подбирает значения под эти цифры.
          </span>
        )}
      </div>
      <div className="sys-actions">{action}</div>
      {p && (
        <div className="probe-grid">
          {tiles(p, before).map((t) => (
            <div key={t.title} className={`probe-tile is-${t.tone}`}>
              <span className="probe-title">{t.title}</span>
              <b>{t.value}</b>
              {t.was && <span className="small muted">до оптимизации {t.was}</span>}
              <span className="small muted">{t.more}</span>
              {t.note && <span className={`small ${t.tone === 'warn' ? 'pt-warn' : 'muted'}`}>{t.note}</span>}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

export function ProbeDialog({ node, jobs, onClose }: { node: NodeView; jobs: NodeJobs; onClose: () => void }) {
  const [network, setNetwork] = useState(true)
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'probe', probe: { network } })
    setBusy(false)
    if (ok) onClose()
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={`Проверка ${node.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconActivityHeartbeat size={16} />} busy={busy} onClick={submit}>
            Проверить
          </Button>
        </>
      }
    >
      <div className="stack">
        <p className="small muted">
          Занимает до минуты и ничего не меняет и не ставит на сервер. На несколько секунд загрузит процессор и канал. Лучше запускать, когда
          подключены клиенты: по их соединениям видно задержку и потери.
        </p>
        <Switch
          checked={network}
          onChange={setNetwork}
          label="Измерить канал"
          hint="скачает и отправит до 300 МБ через speed.cloudflare.com; без этого размер буферов подбирается только по памяти"
        />
      </div>
    </Modal>
  )
}

/** The kernel settings the plan changes: as they are, and as they will be. */
export function PlanTable({ plan, now }: { plan: OptimizePlan; now?: Record<string, string> }) {
  const v = (k: string) => now?.[k]
  const num = (s?: string) => (s && /^\d+$/.test(s) ? fmtNum(Number(s)) : s)
  const top = (s?: string) => {
    const n = Number(s?.split(' ')[2])
    return n ? `${fmtNum(Math.round((n / 1048576) * 10) / 10)} МБ` : undefined
  }
  const buf = `${Math.round(plan.sockMax / 1048576)} МБ`
  const on = (s: string | undefined, yes: string, no: string) => (s === undefined ? undefined : s === '0' ? no : yes)
  const cc = [v('net.ipv4.tcp_congestion_control'), v('net.core.default_qdisc')].filter(Boolean).join(' + ')
  const rows: [string, string | undefined, string, string][] = [
    ['Управление скоростью', cc, 'bbr + fq', 'главное: BBR не сбрасывает скорость при потерях, fq держит задержку низкой'],
    ['Буфер отправки', top(v('net.ipv4.tcp_wmem')), buf, 'быстрые соединения с далёкими клиентами'],
    ['Буфер приёма', top(v('net.ipv4.tcp_rmem')), buf, 'то же для скачивания самой нодой'],
    ['Очередь подключений', num(v('net.core.somaxconn')), fmtNum(65535), 'всплески новых клиентов'],
    ['Очередь SYN', num(v('net.ipv4.tcp_max_syn_backlog')), fmtNum(plan.synBacklog), 'SYN-флуд'],
    ['Входная очередь', num(v('net.core.netdev_max_backlog')), fmtNum(plan.backlog), 'всплески пакетов'],
    ['conntrack', num(v('net.netfilter.nf_conntrack_max')), fmtNum(plan.conntrack), 'сколько соединений помнит фаервол'],
    [
      'Разгон после паузы',
      on(v('net.ipv4.tcp_slow_start_after_idle'), 'с нуля', 'сразу'),
      'сразу',
      'страницы и видео с паузами между загрузками',
    ],
    ['Подбор MTU', on(v('net.ipv4.tcp_mtu_probing'), 'включён', 'выключен'), 'включён', 'сети, где большие пакеты пропадают'],
  ]
  return (
    <div className="table-wrap">
      <table className="table plan-table">
        <thead>
          <tr>
            <th>Настройка</th>
            <th className="num">Сейчас</th>
            <th className="num">Станет</th>
            <th>Для чего</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(([name, was, will, why]) => (
            <tr key={name} className={was === will ? 'is-same' : undefined}>
              <td>{name}</td>
              <td className="num">{was || '—'}</td>
              <td className="num">{will}</td>
              <td className="small muted">{why}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/** Why the plan differs from the one for the amount of RAM. */
export function PlanNotes({ plan }: { plan: OptimizePlan }) {
  if (!plan.notes?.length) return null
  return (
    <ul className="plan-notes">
      {plan.notes.map((n) => (
        <li key={n.what} className={n.changed ? 'is-changed' : undefined}>
          <b>{n.what}</b>
          <span className="small muted">{n.why}</span>
        </li>
      ))}
    </ul>
  )
}
