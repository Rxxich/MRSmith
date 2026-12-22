import { type ReactNode, useState } from 'react'
import { IconActivityHeartbeat } from '@tabler/icons-react'
import { count, flagOf, relTime } from '../lib/format'
import type { NodeView, RegionCheck, RegionItem, SiteResult, SitesCheck } from '../lib/types'
import { Button, Switch } from '../ui/core'
import { Modal } from '../ui/overlay'
import { ProbeBlock, ms, speed } from './NodeProbe'
import { JobCard, type NodeJobs } from './NodeRemnanode'
import { Reputation } from './NodeReputation'

/** Everything about how good the server is for clients: itself, the way to sites, its address. */
export function CheckPanel({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const sys = node.info.system
  const [open, setOpen] = useState(false)
  const shown = jobs.shown('check')
  const can = node.info.mode === 'manage' && node.online && !jobs.busy && !!sys?.now
  const checked = !!(sys?.probe || sys?.sites || sys?.region)
  return (
    <>
      <section className="panel">
        <div className="panel-head">
          <div>
            <h2>Проверка ноды</h2>
            <p>Сам сервер, дорога до сайтов и то, какой страной считают его адрес</p>
          </div>
          <Button variant={checked ? undefined : 'primary'} icon={<IconActivityHeartbeat size={16} />} disabled={!can} onClick={() => setOpen(true)}>
            {checked ? 'Проверить снова' : 'Проверить'}
          </Button>
        </div>
        {!sys?.now && <div className="panel-body small muted">Агент этой версии не умеет проверять сервер: обновите его.</div>}
        {sys?.now && !sys.checks && (
          <div className="panel-body small muted">Этот агент проверяет только сам сервер. Для сайтов и региона обновите его.</div>
        )}
        {shown && (
          <div className="panel-body">
            <JobCard job={shown} onHide={() => jobs.hide(shown.id)} />
          </div>
        )}
        {sys?.now && <ProbeBlock sys={sys} />}
      </section>
      {sys?.sites && <Sites c={sys.sites} />}
      {sys?.region && <Region c={sys.region} />}
      <section className="panel">
        <div className="panel-body">
          <Reputation node={node} />
        </div>
      </section>
      {open && sys && <CheckDialog node={node} full={!!sys.checks} jobs={jobs} onClose={() => setOpen(false)} />}
    </>
  )
}

function CheckDialog({ node, full, jobs, onClose }: { node: NodeView; full: boolean; jobs: NodeJobs; onClose: () => void }) {
  const [server, setServer] = useState(true)
  const [network, setNetwork] = useState(true)
  const [sites, setSites] = useState(full)
  const [region, setRegion] = useState(full)
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'probe', probe: { network: server && network, sites, region, only: !server } })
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
          <Button
            variant="primary"
            icon={<IconActivityHeartbeat size={16} />}
            busy={busy}
            disabled={!server && !sites && !region}
            onClick={submit}
          >
            Проверить
          </Button>
        </>
      }
    >
      <div className="stack">
        <p className="small muted">
          Занимает около минуты, ничего не меняет и не ставит. Канал на это время будет занят. Лучше запускать, когда подключены клиенты: по их
          соединениям видно задержку и потери.
        </p>
        <Switch checked={server} onChange={setServer} label="Сам сервер" hint="процессор, диск, счётчики ядра, соединения клиентов" />
        <Switch
          checked={server && network}
          disabled={!server}
          onChange={setNetwork}
          label="Канал"
          hint="до 300 МБ через speed.cloudflare.com; по нему подбирается размер буферов"
        />
        {full && (
          <>
            <Switch
              checked={sites}
              onChange={setSites}
              label="Сайты и скорость до них"
              hint="откроет YouTube, Telegram, Netflix и ещё два десятка сайтов, скачает до 200 МБ из четырёх мест"
            />
            <Switch checked={region} onChange={setRegion} label="Регион IP" hint="спросит у сайтов и баз адресов, какой страной они считают сервер" />
          </>
        )}
      </div>
    </Modal>
  )
}

function Head({ title, text, at, aside }: { title: string; text: ReactNode; at: string; aside?: ReactNode }) {
  return (
    <div className="panel-head">
      <div>
        <h2>{title}</h2>
        <p>
          {text} · {relTime(at)}
        </p>
      </div>
      {aside}
    </div>
  )
}

// ---- sites ------------------------------------------------------------------

const SITES: [string, string, string] = ['сайт', 'сайта', 'сайтов']

/** The dot of a site: red does not open, straw refuses or loses packets. */
function siteTone(s: SiteResult): 'ok' | 'warn' | 'error' {
  if (s.state === 'down') return 'error'
  return s.state === 'refused' || s.lost || (s.firstMs ?? 0) > 2000 ? 'warn' : 'ok'
}
const DOT = { ok: 'dot-ok', warn: 'dot-pending', error: 'dot-error' }

function siteTitle(s: SiteResult): string {
  return [
    s.connMs !== undefined && `соединение ${ms(s.connMs)}, худшее из ${s.tries} — ${ms(s.worstMs ?? s.connMs)}`,
    s.lost ? `потеряно ${s.lost} из ${s.tries}` : '',
    s.dnsMs !== undefined && `имя ${ms(s.dnsMs)}`,
    s.tlsMs !== undefined && `TLS ${ms(s.tlsMs)}`,
    s.firstMs !== undefined && `ответ сайта ${ms(s.firstMs)}`,
    s.status && `код ${s.status}`,
  ]
    .filter(Boolean)
    .join('\n')
}

function Sites({ c }: { c: SitesCheck }) {
  const down = c.sites.filter((s) => s.state === 'down')
  const refused = c.sites.filter((s) => s.state === 'refused')
  const lossy = c.sites.filter((s) => s.state === 'ok' && s.lost)
  const names = (l: SiteResult[]) => l.map((s) => s.name).join(', ')
  const text =
    [
      down.length && `не открываются: ${names(down)}`,
      refused.length && `отказывают адресу ноды: ${names(refused)}`,
      lossy.length && `теряются пакеты: ${names(lossy)}`,
    ]
      .filter(Boolean)
      .join('; ') || `открываются все ${count(c.sites.length, SITES)}, потерь нет`
  const groups = [...new Set(c.sites.map((s) => s.group))]
  const speeds = c.speeds || []
  const top = Math.max(1, ...speeds.map((s) => s.bps ?? 0))
  const good = speeds.filter((s) => s.bps)
  // The same speed everywhere means the server's own channel is the limit.
  const flat = good.length > 2 && Math.min(...good.map((s) => s.bps!)) > top * 0.85
  return (
    <section className="panel">
      <Head title="Как открываются сайты" text={text} at={c.at} />
      <div className="panel-body stack">
        {speeds.length > 0 && (
          <div>
            <div className="chk-speeds">
              {speeds.map((s) => (
                <div key={s.id} className="chk-speed">
                  <span>{s.name}</span>
                  <span className="chk-track">
                    <i style={{ width: `${((s.bps ?? 0) / top) * 100}%` }} />
                  </span>
                  {s.error && !s.bps ? (
                    <span className="small pt-warn chk-err" title={s.error}>
                      не измерено
                    </span>
                  ) : (
                    <b>{speed(s.bps ?? 0)}</b>
                  )}
                  <span className="small muted">{s.rttMs ? ms(s.rttMs) : ''}</span>
                </div>
              ))}
            </div>
            <p className="small muted">
              Скачивание в одно соединение, как у видео или загрузки файла.
              {flat && ' Скорость везде одинаковая: её ограничивает канал сервера, а не дорога до сайтов.'}
            </p>
          </div>
        )}
        <div className="chk-groups">
          {groups.map((g) => (
            <div key={g}>
              <h3 className="chk-group">{g}</h3>
              {c.sites
                .filter((s) => s.group === g)
                .map((s) => (
                  <div key={s.id} className="chk-site" title={siteTitle(s)}>
                    <span className={`dot ${DOT[siteTone(s)]}`} aria-hidden />
                    <span className="grow">
                      {s.name}
                      {(s.note || !!s.lost) && (
                        <span className={`small ${siteTone(s) === 'ok' ? 'muted' : 'pt-warn'}`}>
                          {[s.note, s.lost && s.state !== 'down' ? `потеряно ${s.lost} из ${s.tries}` : ''].filter(Boolean).join(', ')}
                        </span>
                      )}
                    </span>
                    <span className="chk-ms">{s.connMs === undefined ? '—' : ms(s.connMs)}</span>
                  </div>
                ))}
            </div>
          ))}
        </div>
      </div>
    </section>
  )
}

// ---- region -----------------------------------------------------------------

const names = new Intl.DisplayNames(['ru'], { type: 'region' })
function countryName(iso: string): string {
  try {
    return names.of(iso) || iso
  } catch {
    return iso
  }
}
const SOURCES: [string, string, string] = ['источник', 'источника', 'источников']

/** Countries by the number of sources that named them. */
function votes(list: RegionItem[], of: (r: RegionItem) => string | undefined) {
  const m = new Map<string, RegionItem[]>()
  for (const r of list) {
    const c = of(r)
    if (c) m.set(c, [...(m.get(c) || []), r])
  }
  return [...m].sort((a, b) => b[1].length - a[1].length)
}

function Region({ c }: { c: RegionCheck }) {
  const country = (r: RegionItem) => r.v4 || r.v6
  const all = votes(c.list, country)
  const answered = all.reduce((n, [, l]) => n + l.length, 0)
  const main = all[0]?.[0]
  const other = all.slice(1)
  const both = !!c.ipv4 && !!c.ipv6
  const google = c.list.find((r) => r.id === 'google')
  const googleOff = !!google && !!country(google) && country(google) !== main
  const row = (r: RegionItem) => {
    const v = country(r)
    const split = both && r.v4 && r.v6 && r.v4 !== r.v6
    return (
      <div key={r.id} className={`chk-site ${v && v !== main ? 'is-other' : ''}`}>
        <span className="grow">
          {r.name}
          {r.note && <span className={`small ${r.bad ? 'pt-warn' : 'muted'}`}>{r.note}</span>}
        </span>
        {split ? (
          <span className="chk-country">
            {flagOf(r.v4)} {r.v4} <span className="small muted">IPv6</span> {flagOf(r.v6)} {r.v6}
          </span>
        ) : v ? (
          <span className="chk-country">
            {flagOf(v)} {countryName(v)}
          </span>
        ) : (
          <span className="small muted">нет ответа</span>
        )}
      </div>
    )
  }
  if (!main)
    return (
      <section className="panel">
        <Head title="Регион IP" text="ни один источник не ответил" at={c.at} />
      </section>
    )
  return (
    <section className="panel">
      <Head
        title="Регион IP"
        text={
          <>
            <span className="mono">{c.ipv4 || c.ipv6}</span>
            {both && (
              <>
                {' '}
                и <span className="mono">{c.ipv6}</span>
              </>
            )}
          </>
        }
        at={c.at}
      />
      <div className="panel-body stack">
        <div className="chk-region">
          <span className="chk-flag" aria-hidden>
            {flagOf(main)}
          </span>
          <div className="grow">
            <b className="chk-main">{countryName(main)}</b>
            <div className="small muted">
              {other.length ? `так считают ${all[0][1].length} из ${answered}` : `сходятся все ${count(answered, SOURCES)}`}
            </div>
            <div className="chk-share" aria-hidden>
              {all.map(([iso, l], i) => (
                <i key={iso} className={i ? 'is-other' : undefined} style={{ flexGrow: l.length }} title={`${countryName(iso)}: ${l.length}`} />
              ))}
            </div>
          </div>
        </div>
        {other.map(([iso, l]) => (
          <p key={iso} className="chk-differ">
            {flagOf(iso)} <b>{countryName(iso)}</b> — {l.map((r) => r.name).join(', ')}
          </p>
        ))}
        {googleOff && (
          <p className="small muted">
            Google определяет страну сам и меняет её долго. От неё зависят язык поиска, реклама и YouTube. Поправить можно через{' '}
            <a href="https://support.google.com/websearch/workflow/9308722" target="_blank" rel="noreferrer noopener">
              форму Google
            </a>
            , открыв её с этого адреса.
          </p>
        )}
        <div className="chk-groups chk-two">
          <div>
            <h3 className="chk-group">Сайты и сервисы</h3>
            {c.list.filter((r) => !r.base).map(row)}
          </div>
          <div>
            <h3 className="chk-group">Базы адресов</h3>
            {c.list.filter((r) => r.base).map(row)}
          </div>
        </div>
      </div>
    </section>
  )
}
