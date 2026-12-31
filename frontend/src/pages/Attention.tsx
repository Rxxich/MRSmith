import { type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import {
  IconArrowLeft,
  IconBolt,
  IconBrush,
  IconChecks,
  IconChevronRight,
  IconClockPause,
  IconHistory,
  IconListDetails,
  IconLockOpen,
  IconPackage,
  IconRefresh,
  IconShieldCheck,
  IconVersions,
} from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { attackKinds } from '../lib/attacks'
import { type Attention as Page, type AttentionBan, type AttentionBlock, type AttentionItem, type AttentionNews, attention, putOff, waiting } from '../lib/attention'
import { count, dateTime, fmtBits, fmtClock, fmtCompact, fmtNum, plural, relTime, RULES, timeLeft } from '../lib/format'
import { guardDraft } from '../lib/guarddraft'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import { JOB_NAMES, jobTitle } from '../lib/jobs'
import { rulesetList } from '../lib/lists'
import { useKeys } from '../lib/live'
import { scenarioText } from '../lib/security'
import type { JobKind, NodeHistory, NodeView, Ruleset } from '../lib/types'
import { fmtSpan } from '../ui/chart'
import { Button, CopyField, Loading, Notice, Segmented } from '../ui/core'
import { Roll } from '../ui/counter'
import { OwnerLine, useIPInfo } from '../ui/ipinfo'
import { useListMotion } from '../ui/motion'
import { useOverlay } from '../ui/overlay'
import { AgentUpdate } from './NodeAgent'
import { AttackBanner, useAttacks } from './NodeAttacks'
import { FewCharts } from './NodeCharts'
import { Containers } from './NodeContainers'
import { CrowdSecCard } from './NodeCrowdSec'
import { PackagesPanel } from './NodePackages'
import { JobCard, ProtectCard, RemnanodePanel, useNodeJobs } from './NodeRemnanode'
import { SystemPanel } from './NodeSystem'
import { ICON, RU_CONNS, isNode, words } from './issues'
import { DiffDialog } from './parts'
import { Shares } from './Shares'

type Filter = 'all' | 'now' | 'wait'
const fits = (it: AttentionItem, f: Filter) => f === 'all' || (it.level === 'bad') === (f === 'now')

const SUMMARY = 'summary'

/** The first page: everything that waits for a person, and the state of the rest. */
export function Attention() {
  const { data, error } = attention.use()
  const [params, setParams] = useSearchParams()
  const [filter, setFilter] = useState<Filter>('all')
  const [showLater, setShowLater] = useState(false)
  const rowsRef = useListMotion<HTMLDivElement>()
  useNow()

  const items = data?.items || []
  const open = items.filter((x) => !x.later && fits(x, filter))
  const later = items.filter((x) => x.later)
  const asked = params.get('at')
  const known = asked === SUMMARY || items.some((x) => x.id === asked)
  // Without a choice the summary is open; on a phone the list comes first.
  const at = known ? asked! : SUMMARY
  const cur = items.find((x) => x.id === at)
  const badCount = items.filter((x) => !x.later && x.level === 'bad').length
  useTitle(badCount ? `(${badCount}) Внимание` : 'Внимание')

  const pick = (id: string) => setParams({ at: id }, { replace: known })
  const ids = [SUMMARY, ...open.map((x) => x.id), ...(showLater ? later.map((x) => x.id) : [])]
  const step = (by: number) => {
    const next = ids[Math.max(0, Math.min(ids.length - 1, ids.indexOf(at) + by))]
    if (next && next !== at) {
      pick(next)
      requestAnimationFrame(() => document.querySelector(`[data-row="${CSS.escape(next)}"]`)?.scrollIntoView({ block: 'nearest' }))
    }
  }
  const keys = useMemo<Record<string, (e: KeyboardEvent) => void>>(
    () => ({
      ArrowDown: (e) => (e.preventDefault(), step(1)),
      ArrowUp: (e) => (e.preventDefault(), step(-1)),
      KeyJ: () => step(1),
      KeyK: () => step(-1),
    }),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [at, ids.join()],
  )
  useKeys(keys)
  useEffect(() => {
    window.scrollTo(0, 0)
  }, [at])

  if (!data) return error ? <Notice tone="error">{error.message}</Notice> : <Loading />
  return (
    <div className={known ? 'split has-pick' : 'split'}>
      <section className="split-list" aria-label="Что требует внимания">
        <div className="split-head">
          <div className="split-title">
            <h1>Требует внимания</h1>
          </div>
          {items.length > 0 && (
            <Segmented
              label="Какие показать"
              value={filter}
              onChange={setFilter}
              options={[
                { value: 'all', label: 'Всё' },
                { value: 'now', label: `Срочное${badCount ? ` ${badCount}` : ''}` },
                { value: 'wait', label: 'Подождёт' },
              ]}
            />
          )}
        </div>
        <div className="split-rows" ref={rowsRef}>
          <button type="button" key={SUMMARY} data-row={SUMMARY} className="att-row" aria-current={at === SUMMARY || undefined} onClick={() => pick(SUMMARY)}>
            <span className="att-icon">
              <IconChecks {...ICON} />
            </span>
            <span className="att-text">
              <b className="truncate">{open.length || filter !== 'all' ? 'Сводка' : 'Всё спокойно'}</b>
              <span className="truncate">{restLine(data)}</span>
            </span>
          </button>
          {open.map((it) => (
            <Row key={it.id} it={it} on={it.id === at} onPick={() => pick(it.id)} />
          ))}
          {open.length === 0 && filter !== 'all' && items.length > 0 && (
            <p key="none" className="att-none">
              {filter === 'now' ? 'Срочного нет.' : 'Больше ничего не ждёт.'}
            </p>
          )}
          {later.length > 0 && (
            <button type="button" key="later" className="att-later" aria-expanded={showLater} onClick={() => setShowLater((v) => !v)}>
              <IconChevronRight size={15} aria-hidden />
              Отложено: {later.length}
            </button>
          )}
          {showLater && later.map((it) => <Row key={it.id} it={it} on={it.id === at} onPick={() => pick(it.id)} />)}
        </div>
      </section>
      <section className="split-view">
        <Button className="split-back" variant="ghost" size="sm" icon={<IconArrowLeft size={16} />} onClick={() => setParams({}, { replace: true })}>
          К списку
        </Button>
        <div key={at} className="split-in split-inner">
          {error && <Notice tone="error">{error.message}</Notice>}
          {cur ? <Issue it={cur} page={data} /> : <Summary page={data} />}
        </div>
      </section>
    </div>
  )
}

function restLine({ now }: Page) {
  const out = []
  if (now.waiting) out.push(`панель только что запустилась, ждём ответа ${count(now.waiting, ['ноды', 'нод', 'нод'])}`)
  else if (now.nodes) out.push(now.online === now.nodes ? `${count(now.nodes, ['нода', 'ноды', 'нод'])} на связи` : `на связи ${now.online} из ${now.nodes}`)
  if (now.rulesets) out.push(`${fmtNum(now.rulesets)} ${plural(now.rulesets, ['набор', 'набора', 'наборов'])}`)
  return out.join(', ') || 'Нод и наборов пока нет'
}

function Row({ it, on, onPick }: { it: AttentionItem; on: boolean; onPick: () => void }) {
  const w = words(it)
  return (
    <button type="button" data-row={it.id} className={`att-row att-${it.level}${it.later ? ' is-later' : ''}`} aria-current={on || undefined} onClick={onPick}>
      <span className="att-icon">{w.icon}</span>
      <span className="att-text">
        <b className="truncate">{w.title}</b>
        <span className="truncate">{it.later ? `Вернётся ${relTime(it.later)}` : w.line}</span>
      </span>
    </button>
  )
}

// ---- one issue --------------------------------------------------------------

function Issue({ it, page }: { it: AttentionItem; page: Page }) {
  const { toast } = useOverlay()
  const later = async (hours: number) => {
    try {
      await putOff(it, hours)
      if (hours) toast(hours === 24 ? 'Отложено на день. Если станет хуже, вернётся сразу' : 'Отложено на неделю. Если станет хуже, вернётся сразу')
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  const tools = it.later ? (
    <Button variant="ghost" icon={<IconClockPause size={16} />} onClick={() => void later(0)}>
      Вернуть в список
    </Button>
  ) : (
    <Button variant="ghost" icon={<IconClockPause size={16} />} title="Уйдёт из списка на день. Если станет хуже, вернётся сразу" onClick={() => void later(it.level === 'info' ? 24 * 7 : 24)}>
      {it.level === 'info' ? 'Отложить на неделю' : 'Отложить на день'}
    </Button>
  )
  if (isNode(it) && it.ref) return <NodeIssue key={it.ref} it={it} page={page} tools={tools} />
  if (it.kind === 'clientban') return <ClientBans it={it} tools={tools} />
  if (it.kind === 'clientlist') return <ClientBlocks it={it} tools={tools} />
  if (it.kind === 'ruleset') return <RulesetIssue it={it} page={page} tools={tools} />
  return <PlainIssue it={it} tools={tools} />
}

/** The card with what happened: in the colour of its weight. */
function Card({ it, children, actions }: { it: AttentionItem; children: ReactNode; actions?: ReactNode }) {
  const w = words(it)
  return (
    <div className={`issue issue-${it.level}`}>
      <span className="issue-icon">{w.icon}</span>
      <div className="issue-body">
        <b>{w.line || w.title}</b>
        <div className="issue-why">{children}</div>
        {actions && <div className="row-flex issue-actions">{actions}</div>}
      </div>
    </div>
  )
}

function Head({ title, to, tools }: { title: string; to?: { href: string; label: string }; tools: ReactNode }) {
  return (
    <div className="page-head issue-head">
      <h1>{title}</h1>
      <div className="row-flex">
        {to && (
          <Link className="btn btn-secondary" to={to.href}>
            {to.label}
          </Link>
        )}
        {tools}
      </div>
    </div>
  )
}

function NodeIssue({ it, page, tools }: { it: AttentionItem; page: Page; tools: ReactNode }) {
  const node = useAsync(() => api.get<NodeView>(`nodes/${it.ref}`), [it.ref])
  useInterval(() => node.poll(), 10_000)
  if (node.error && !node.data) return <Notice tone="error">{node.error.message}</Notice>
  if (!node.data) return <Loading />
  return <NodeFix it={it} n={node.data} page={page} tools={tools} reload={node.reload} />
}

function NodeFix({ it, n, page, tools, reload }: { it: AttentionItem; n: NodeView; page: Page; tools: ReactNode; reload: () => Promise<void> }) {
  const [range, setRange] = useState<'hour' | 'day'>(it.kind === 'offline' ? 'day' : 'hour')
  const hist = useAsync(() => api.get<NodeHistory>(`nodes/${n.id}/metrics${range === 'day' ? '?range=day' : ''}`), [n.id, range])
  useInterval(() => hist.poll(), range === 'hour' ? 10_000 : 60_000)
  const attacks = useAttacks(n, true)
  const [agent, setAgent] = useState(false)
  const jobs = useNodeJobs(n, () => {
    void reload()
    void attention.reload()
  })
  const page_ = `/infra/nodes/${n.id}`
  const old = page.items.filter((x) => x.kind === 'agent').length
  const failed = it.kind.startsWith('job-') ? jobs.all.find((j) => j.kind === it.kind.slice(4) && j.status === 'failed') : undefined

  return (
    <div className="stack">
      <Head title={n.name} to={{ href: page_, label: 'Открыть ноду' }} tools={tools} />
      {it.kind === 'attack' && (n.attack ? <AttackBanner node={n} /> : <Notice>Атака закончилась: через минуту строка уйдёт из списка.</Notice>)}
      {it.kind === 'offline' && (
        <Card it={it}>
          <p>
            Агент не выходит на связь. Remnanode от него не зависит: если сам сервер жив, клиенты могли ничего не заметить. Проверьте, что сервер
            включён у хостера, потом посмотрите на нём, что с агентом:
          </p>
          <CopyField value="systemctl status mrsmith-agent; journalctl -u mrsmith-agent -n 50" />
        </Card>
      )}
      {it.kind === 'remnanode' && (
        <Card it={it}>
          <p>Клиенты через эту ноду сейчас не подключатся. Перезапустите контейнеры, а если не помогло, посмотрите их логи: обе кнопки ниже.</p>
        </Card>
      )}
      {it.kind === 'packages' && (
        <Card it={it}>
          <p>Эти обновления закрывают известные уязвимости. Выберите, что ставить: Docker при обновлении перезапустится, и клиенты отключатся на минуту.</p>
        </Card>
      )}
      {it.kind === 'reboot' && (
        <Card it={it}>
          <p>Новые версии заработают после перезагрузки. Панель сама серверы не перезагружает: клиенты отключатся, пока сервер не поднимется. Команда на сервере:</p>
          <CopyField value="reboot" />
        </Card>
      )}
      {(it.kind === 'disk' || it.kind === 'memory') && (
        <Card it={it}>
          <p>
            {it.kind === 'disk'
              ? 'Когда место кончится, перестанут писаться логи и не поставятся обновления. «Очистка» уберёт неиспользуемые образы Docker, скачанные пакеты и старые журналы.'
              : 'Если память кончится, ядро начнёт завершать программы, и первой может оказаться Xray. Посмотрите, что её занимает: на вкладке «Сервер» есть список программ.'}
          </p>
        </Card>
      )}
      {(it.kind === 'guard' || it.kind === 'crowdsec') && (
        <Card it={it}>
          <p>{it.kind === 'guard' ? 'Правила nftables не действуют: сервер открыт для сканеров и флуда.' : 'Баны и срабатывания этой ноды не видны в «Безопасности» и на карте.'}</p>
        </Card>
      )}
      {it.kind === 'tuning' && (
        <Card it={it}>
          <p>Эти параметры ядра не держатся: их перебивает другой файл или их не даёт менять контейнер.</p>
          <p className="mono small issue-list">{it.list?.join('\n')}</p>
        </Card>
      )}
      {it.kind === 'agent' && (
        <Card
          it={it}
          actions={
            <>
              <Button variant="primary" icon={<IconRefresh size={16} />} onClick={() => setAgent(true)}>
                Обновить агента
              </Button>
              {old > 1 && (
                <Link className="btn btn-secondary" to="/infra/nodes?agents=1">
                  Обновить на всех нодах
                </Link>
              )}
            </>
          }
        >
          <p>Обновление занимает несколько секунд и не трогает Remnanode и клиентов.</p>
        </Card>
      )}
      {it.kind.startsWith('job-') &&
        (failed ? <JobCard job={failed} onHide={undefined} /> : <Card it={it}><p>{it.error}</p></Card>)}
      {it.kind.startsWith('job-') && (
        <div>
          <Link className="btn btn-secondary" to={`${page_}?tab=${JOB_NAMES[it.kind.slice(4) as JobKind]?.tab || 'charts'}`}>
            Попробовать снова на странице ноды
          </Link>
        </div>
      )}

      {it.kind === 'remnanode' && <RemnanodePanel node={n} jobs={jobs} />}
      {it.kind === 'remnanode' && <Containers node={n} jobs={jobs} />}
      {it.kind === 'packages' && <PackagesPanel node={n} jobs={jobs} />}
      {it.kind === 'guard' && <ProtectCard node={n} onChanged={() => void reload()} />}
      {it.kind === 'attack' && !n.protect && <ProtectCard node={n} onChanged={() => void reload()} />}
      {it.kind === 'crowdsec' && <CrowdSecCard node={n} jobs={jobs} />}
      {(it.kind === 'tuning' || it.kind === 'disk') && <SystemPanel node={n} jobs={jobs} only={it.kind === 'disk' ? 'memory' : 'optimize'} />}

      <section>
        <div className="spread issue-charts-head">
          <h2>Нагрузка</h2>
          <Segmented
            label="Период"
            value={range}
            onChange={setRange}
            options={[
              { value: 'hour', label: 'Час' },
              { value: 'day', label: '24 часа' },
            ]}
          />
        </div>
        {hist.data ? <FewCharts samples={hist.data.samples} step={hist.data.step} range={range} attacks={attacks} /> : <Loading />}
      </section>
      <News news={page.news.filter((x) => x.node === n.id).slice(0, 12)} title="Что было на этой ноде" short />
      {jobs.modal}
      <AgentUpdate open={agent} onClose={() => setAgent(false)} node={n} jobs={jobs} />
    </div>
  )
}

function RulesetIssue({ it, page, tools }: { it: AttentionItem; page: Page; tools: ReactNode }) {
  const { toast } = useOverlay()
  const [busy, setBusy] = useState(false)
  const rs = rulesetList.use().data?.find((x) => x.id === it.ref)
  const again = async () => {
    setBusy(true)
    try {
      const r = await api.post<{ ruleset: Ruleset }>(`rulesets/${it.ref}/refresh`)
      const ok = r.ruleset.state.status === 'ok'
      toast(ok ? 'Набор обновлён' : 'Снова не вышло: источник не отвечает', ok ? 'ok' : 'error')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
      void attention.reload()
      void rulesetList.reload()
    }
  }
  const failed = rs?.sources.filter((s) => s.state.error) || []
  return (
    <div className="stack">
      <Head title={it.name || 'Набор'} to={{ href: `/rulesets/${it.ref}`, label: 'Открыть набор' }} tools={tools} />
      <Card
        it={it}
        actions={
          <>
            <Button variant="primary" icon={<IconRefresh size={16} />} busy={busy} disabled={rs?.running || rs?.queued} onClick={() => void again()}>
              Обновить сейчас
            </Button>
            <Link className="btn btn-secondary" to={`/rulesets/${it.ref}/edit`}>
              Изменить источники
            </Link>
          </>
        }
      >
        {it.error && <p className="issue-error">{it.error}</p>}
        <p>
          {it.level === 'bad'
            ? 'По ссылкам этого набора ничего не отдаётся: ни одной удачной сборки ещё не было.'
            : `Клиенты получают прошлую сборку${it.n ? `, в ней ${count(it.n, RULES)}` : ''}.`}
          {it.next && ` Панель сама попробует снова ${relTime(it.next)}.`}
        </p>
      </Card>
      {failed.length > 0 && (
        <section className="panel">
          <div className="panel-head">
            <h2>Источники с ошибкой</h2>
          </div>
          <div className="dns-list">
            {failed.map((s) => (
              <div key={s.id} className="dns-row">
                <span className="dot dot-error" aria-hidden />
                <div className="grow">
                  <b className="mono">{s.url || `${s.bucket}/${s.key}`}</b>
                  <div className="small text-error">{s.state.error}</div>
                </div>
              </div>
            ))}
          </div>
        </section>
      )}
      <News news={page.news.filter((x) => x.build && x.build.rulesetId === it.ref).slice(0, 12)} title="Последние сборки" short />
    </div>
  )
}

/** Clients that cannot reach a server: their addresses are among its bans. */
function ClientBans({ it, tools }: { it: AttentionItem; tools: ReactNode }) {
  const { toast } = useOverlay()
  const bans = it.bans || []
  // Asked just now, until the server says it of itself.
  const [asked, setAsked] = useState<Record<string, number>>({})
  const lifts = (b: AttentionBan) => b.lifting || Date.now() - (asked[b.ip + b.seen] || 0) < 30_000
  const left = bans.filter((b) => !lifts(b))
  useInterval(() => attention.poll(), 3_000, left.length < bans.length)
  const info = useIPInfo(bans.map((b) => b.ip))
  const w = words(it)
  const mark = (list: AttentionBan[], at: number) => setAsked((s) => ({ ...s, ...Object.fromEntries(list.map((b) => [b.ip + b.seen, at])) }))
  const unban = async (list: AttentionBan[]) => {
    mark(list, Date.now())
    for (const b of list) {
      try {
        await api.post('security/unban', { node: it.ref, ip: b.ip })
      } catch (e) {
        mark(list.slice(list.indexOf(b)), 0)
        toast(errorText(e), 'error')
        break
      }
    }
    void attention.reload()
  }
  const all = bans.every((b) => b.ports === 'ssh')
  return (
    <div className="stack">
      <Head title={w.title} to={{ href: `/infra/nodes/${it.ref}?tab=protect`, label: 'Защита ноды' }} tools={tools} />
      <Card
        it={it}
        actions={
          <>
            <Button variant="primary" icon={<IconLockOpen size={16} />} disabled={!left.length} onClick={() => void unban(left)}>
              {left.length === 0 ? 'Нода снимает баны' : left.length > 1 ? `Разбанить все ${left.length}` : 'Разбанить'}
            </Button>
            <Link className="btn btn-secondary" to={`/infra/security?tab=bans&clients=1&node=${it.ref}`}>
              Открыть в «Банах»
            </Link>
          </>
        }
      >
        <p>
          {all
            ? 'Закрыт только SSH: на подключение клиентов этот бан не влияет.'
            : 'С этих адресов ваши клиенты подключались к нодам, а теперь эта нода их не пускает. Часто это адрес оператора, за которым сидят тысячи людей.'}{' '}
          Чтобы адрес больше не банился, добавьте его в <Link to="/infra/protect?tab=profile">белый список</Link>.
        </p>
      </Card>
      <section className="panel">
        <div className="dns-list">
          {bans.map((b) => {
            const lifting = lifts(b)
            return (
              <div key={b.ip} className="dns-row client-ban">
                <div className="grow">
                  <span className="cl-id">
                    <b className="mono">{b.ip}</b>
                    <Link className="client-tag" to={`/infra/xray?kind=ip&q=${encodeURIComponent(b.ip)}&tab=users`} title={`Подключался ${relTime(b.last)}. Открыть в логах Xray`}>
                      клиент {b.user || 'без ID'}
                    </Link>
                  </span>
                  <OwnerLine info={info.get(b.ip)} />
                </div>
                <div className="small client-why">
                  <span className="truncate line" title={b.scenario}>
                    {scenarioText(b.scenario)}
                  </span>
                  <span className="muted line" title={`с ${dateTime(b.seen)} до ${dateTime(b.until)}`}>
                    {b.ports === 'ssh' ? 'закрыт только SSH' : 'закрыты все порты'}, снимется {relTime(b.until)}
                  </span>
                </div>
                <Button size="sm" variant="ghost" icon={<IconLockOpen size={14} />} busy={lifting} onClick={() => void unban([b])}>
                  {lifting ? 'Снимаю' : 'Разбанить'}
                </Button>
              </div>
            )
          })}
        </div>
        {(it.n || 0) > bans.length && <p className="panel-body small muted">И ещё {count((it.n || 0) - bans.length, ['адрес', 'адреса', 'адресов'])}: они в «Банах».</p>}
      </section>
    </div>
  )
}

/** Clients the block lists keep out of the servers. */
function ClientBlocks({ it, tools }: { it: AttentionItem; tools: ReactNode }) {
  const { toast, confirm } = useOverlay()
  const [busy, setBusy] = useState('')
  const blocks = it.blocks || []
  const ours = blocks.filter((b) => !b.foreign)
  const info = useIPInfo(blocks.map((b) => b.ip))
  const pass = async (list: AttentionBlock[], key: string) => {
    const one = list.length === 1
    const ok = await confirm({
      title: one ? `Пропускать ${list[0].ip}?` : `Пропускать ${count(list.length, ['адрес', 'адреса', 'адресов'])}?`,
      body: `${one ? 'Адрес попадёт' : 'Адреса попадут'} в исключения: блок-листы перестанут ${one ? 'его' : 'их'} останавливать на всех нодах.${
        list.some((b) => b.key) ? ' Среди списков есть российские госсети или сканеры, сначала проверьте, чей это адрес.' : ''
      }`,
      confirm: 'Пропускать',
    })
    if (!ok) return
    setBusy(key)
    try {
      await api.post('guard/pass', { ips: list.map((b) => b.ip) })
      guardDraft.pass(list.map((b) => b.ip))
      toast(one ? 'Адрес в исключениях, ноды получат их в течение минуты' : 'Адреса в исключениях, ноды получат их в течение минуты')
      await attention.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy('')
    }
  }
  return (
    <div className="stack">
      <Head title={words(it).title} to={{ href: '/infra/protect?tab=lists', label: 'Блок-листы' }} tools={tools} />
      <Card
        it={it}
        actions={
          <>
            {ours.length > 1 && (
              <Button variant="primary" icon={<IconShieldCheck size={16} />} busy={busy === 'all'} disabled={!!busy} onClick={() => void pass(ours, 'all')}>
                Пропускать все {ours.length}
              </Button>
            )}
            <Link className="btn btn-secondary" to="/infra/security?tab=lists&clients=1">
              Открыть в «Безопасности»
            </Link>
          </>
        }
      >
        <p>
          За последние 7 дней с этих адресов подключались ваши клиенты, а теперь блок-лист отбивает оттуда все пакеты. Если адрес попал в список зря, пропускайте его:
          он ляжет в <Link to="/infra/protect?tab=lists">исключения</Link>, убрать его можно там же.
        </p>
      </Card>
      <section className="panel">
        <div className="dns-list">
          {blocks.map((b) => (
            <div key={b.ip} className="dns-row client-ban">
              <div className="grow">
                <span className="cl-id">
                  <b className="mono">{b.ip}</b>
                  <Link className="client-tag" to={`/infra/xray?kind=ip&q=${encodeURIComponent(b.ip)}&tab=users`} title={`Подключался ${relTime(b.last)}. Открыть в логах Xray`}>
                    клиент {b.user || 'без ID'}
                  </Link>
                </span>
                <OwnerLine info={info.get(b.ip)} />
              </div>
              <div className="small client-why">
                <span className="truncate line" title={b.lists.join(', ')}>
                  {b.lists.join(', ')}
                </span>
                <span className="muted line truncate" title={`${b.nodes.join(', ')}, последняя попытка ${dateTime(b.hit)}`}>
                  {b.nodes.length > 1 ? count(b.nodes.length, ['нода', 'ноды', 'нод']) : b.nodes[0]}, {relTime(b.hit)}
                </span>
              </div>
              {b.foreign ? (
                <span className="small muted" title="Списки на этой ноде поставила не панель, исключение нужно добавить на самом сервере">
                  не из панели
                </span>
              ) : (
                <Button size="sm" variant="ghost" icon={<IconShieldCheck size={14} />} busy={busy === b.ip} disabled={!!busy} onClick={() => void pass([b], b.ip)}>
                  Пропускать
                </Button>
              )}
            </div>
          ))}
        </div>
        {(it.n || 0) > blocks.length && <p className="panel-body small muted">И ещё {count((it.n || 0) - blocks.length, ['адрес', 'адреса', 'адресов'])}: они в «Безопасности».</p>}
      </section>
    </div>
  )
}

/** Issues with one thing to do about them. */
function PlainIssue({ it, tools }: { it: AttentionItem; tools: ReactNode }) {
  const { toast } = useOverlay()
  const [busy, setBusy] = useState(false)
  const w = words(it)
  const act = async (path: string, done: string) => {
    setBusy(true)
    try {
      await api.post(path)
      toast(done)
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
      void attention.reload()
    }
  }
  const link = (to: string, label: string, primary = true) => (
    <Link className={primary ? 'btn btn-primary' : 'btn btn-secondary'} to={to}>
      {label}
    </Link>
  )
  const again = (path: string, label: string, done: string) => (
    <Button variant="primary" icon={<IconRefresh size={16} />} busy={busy} onClick={() => void act(path, done)}>
      {label}
    </Button>
  )
  let why: ReactNode = null
  let actions: ReactNode = null
  switch (it.kind) {
    case 'mirror':
      why = 'По ссылкам зеркала отдаётся то, что скачано раньше.'
      actions = (
        <>
          {again(`mirrors/${encodeURIComponent(it.ref || '')}/sync`, 'Проверить сейчас', 'Проверка началась')}
          {link('/mirror', 'Открыть зеркала', false)}
        </>
      )
      break
    case 'cert':
      why = !it.until
        ? 'Сертификата ещё нет, раскладывать на ноды нечего.'
        : `${
            timeLeft(it.until)
              ? `Действует до ${dateTime(it.until)}. Когда срок выйдет, клиенты перестанут подключаться к нодам с этим именем.`
              : `Срок вышел ${dateTime(it.until)}. Клиенты не могут подключиться к нодам с этим именем, пока нет нового сертификата.`
          }${it.next ? ` Панель сама попробует снова ${relTime(it.next)}.` : ''}`
      actions = (
        <>
          {again(`certs/${it.ref}/renew`, it.until ? 'Перевыпустить сейчас' : 'Выпустить сейчас', 'Выпуск начался, обычно это 1–3 минуты')}
          {link(`/infra/certs/${it.ref}`, 'Открыть сертификат', false)}
        </>
      )
      break
    case 'deploy':
      why = 'Сертификат выпущен, но агент не смог положить его на место. На ноде остаётся прежний.'
      actions = link(`/infra/certs/${it.ref}`, 'Открыть сертификат')
      break
    case 'blocklist':
      why = 'На нодах действует прошлая версия списка. Панель попробует снова при следующем обновлении.'
      actions = (
        <>
          {again('guard/update', 'Обновить списки', 'Списки обновляются')}
          {link('/infra/protect', 'Открыть «Защиту»', false)}
        </>
      )
      break
    case 'russian':
      why = 'За последние сутки. Если ноду найдут по таким обращениям, её адрес могут заблокировать. В «Логах Xray» видно, кто и куда ходил, там же настраивается список, а кнопка «Скрыть до новых» уберёт это предупреждение.'
      actions = link('/infra/xray?ru=1', 'Посмотреть в логах')
      break
    case 'backup':
      why = `Без свежей копии после поломки сервера панель придётся настраивать заново.${it.next ? ` Следующая попытка ${relTime(it.next)}.` : ''}`
      actions = link('/settings?tab=backup', 'Открыть резервные копии')
      break
    case 'backupsend':
      why = `Файл ${it.name} лежит в папке backup на сервере, но если сервер сломается, пропадёт и он. Первый час панель пробует отправить его раз в 5–10 минут, потом раз в 6 часов.${it.next ? ` Следующая попытка ${relTime(it.next)}.` : ''}`
      actions = (
        <>
          {again('backups/send', 'Отправить сейчас', 'Отправляю')}
          {link('/settings?tab=backup', 'Открыть резервные копии', false)}
        </>
      )
      break
    case 'paneldisk':
      why = 'Пока места мало, логи Xray, баны и срабатывания с нод не записываются. Ноды и их защита работают как обычно. Освободите место на сервере панели, например удалите старые бэкапы.'
      actions = link('/settings?tab=backup', 'Открыть резервные копии')
      break
    case 'password':
      why = 'Этот пароль остался в логах установки. Задайте свой, а заодно и логин.'
      actions = link('/settings', 'Сменить пароль')
      break
  }
  return (
    <div className="stack">
      <Head title={w.title} tools={tools} />
      <Card it={it} actions={actions}>
        {it.error && !w.line.includes(it.error) && <p className="issue-error">{it.error}</p>}
        <p>{why}</p>
      </Card>
    </div>
  )
}

// ---- the calm rest ------------------------------------------------------------

function Summary({ page }: { page: Page }) {
  const { now, items, news } = page
  const wait = waiting(page).length
  // What the number in the menu does not count.
  const small = items.filter((x) => !x.later).length - wait
  const cells: { value: string; label: string; to: string }[] = []
  if (now.nodes) {
    cells.push({ value: now.online === now.nodes ? String(now.nodes) : `${now.online} из ${now.nodes}`, label: now.waiting ? 'нод на связи, остальных ждём' : 'нод на связи', to: '/infra/nodes' })
    cells.push({ value: fmtBits(now.rx + now.tx), label: 'идёт через все ноды', to: '/infra/nodes' })
    cells.push({ value: fmtNum(now.conns), label: plural(now.conns, RU_CONNS), to: '/infra/nodes' })
  }
  cells.push({ value: fmtNum(now.rules), label: `${plural(now.rules, RULES)} в ${count(now.rulesets, ['наборе', 'наборах', 'наборах'])}${now.failed ? `, с ошибкой ${now.failed}` : ''}`, to: '/rulesets' })
  const left = now.certEnds && timeLeft(now.certEnds)
  if (now.certs) cells.push({ value: left || (now.certEnds ? 'истёк' : '—'), label: left || !now.certEnds ? 'до конца ближайшего сертификата' : 'один из сертификатов', to: '/infra/certs' })
  cells.push({ value: now.backup ? relTime(now.backup) : 'нет', label: 'последняя резервная копия', to: '/settings?tab=backup' })
  return (
    <div className="stack">
      <div className="page-head issue-head">
        <div>
          <h1>{wait || small ? 'Сводка' : 'Всё спокойно'}</h1>
          <p>
            {wait
              ? `Внимания ${plural(wait, ['ждёт', 'ждут', 'ждут'])} ${count(wait, ['дело', 'дела', 'дел'])}${small ? ` и ещё ${count(small, ['несрочное', 'несрочных', 'несрочных'])}` : ''}.`
              : small
                ? `Срочного ничего нет, есть ${count(small, ['несрочное дело', 'несрочных дела', 'несрочных дел'])}.`
                : 'Ничего делать не нужно. Если что-то сломается, оно появится здесь.'}
          </p>
        </div>
      </div>
      <div className="now-grid">
        {cells.map((c) => (
          <Link key={c.label.replace(/\d+/g, '')} to={c.to} className="now-cell">
            <b>
              <Roll text={c.value} />
            </b>
            <span>{c.label}</span>
          </Link>
        ))}
      </div>
      {now.nodes > 0 && <Shares />}
      <News news={news} title="Что было за неделю" />
    </div>
  )
}

/** What happened lately, grouped by day. */
function News({ news, title, short }: { news: AttentionNews[]; title: string; short?: boolean }) {
  const [diff, setDiff] = useState<AttentionNews['build'] | null>(null)
  const last = useRef('')
  if (!news.length) return short ? null : (
    <section>
      <h2 className="news-title">{title}</h2>
      <p className="muted">Пока ничего не происходило: здесь появятся атаки, задания на нодах и обновления наборов.</p>
    </section>
  )
  last.current = ''
  return (
    <section>
      <h2 className="news-title">{title}</h2>
      <div className="news">
        {news.map((x, i) => {
          const day = new Date(x.at).toLocaleDateString('ru', { day: 'numeric', month: 'long' })
          const today = new Date().toLocaleDateString('ru', { day: 'numeric', month: 'long' })
          const head = day !== last.current && day !== today ? day : ''
          last.current = day
          return (
            <div key={`${x.at}${x.kind}${i}`} className="contents">
              {head && <h3>{head}</h3>}
              <NewsLine x={x} own={short} onDiff={setDiff} />
            </div>
          )
        })}
      </div>
      <DiffDialog ev={diff} onClose={() => setDiff(null)} />
    </section>
  )
}

function NewsLine({ x, own, onDiff }: { x: AttentionNews; own?: boolean; onDiff: (ev: AttentionNews['build']) => void }) {
  let icon: ReactNode = null
  let tone = ''
  let body: ReactNode = null
  let note: ReactNode = null
  const node = !own && x.node && <Link to={`/infra/nodes/${x.node}`}>{x.name}</Link>
  if (x.attack) {
    const a = x.attack
    icon = <IconBolt {...ICON} />
    tone = 'bad'
    body = (
      <>
        {node && <>{node}: </>}
        {attackKinds(a)}, {a.end ? `${fmtSpan(Math.max(1e3, new Date(a.end).getTime() - new Date(a.start).getTime()))}` : 'идёт'}
      </>
    )
    note = `до ${fmtCompact(a.rxPps)} пакетов/с${a.dropped >= 1 ? `, отбито ${fmtCompact(a.dropped)}` : ''}${a.full ? ', канал был забит' : ''}`
  } else if (x.job) {
    const bad = x.job.status === 'failed'
    icon = bad ? <IconHistory {...ICON} /> : x.job.kind === 'packages' || x.job.kind === 'images' ? <IconPackage {...ICON} /> : x.job.kind === 'cleanup' ? <IconBrush {...ICON} /> : <IconShieldCheck {...ICON} />
    if (!['crowdsec', 'images'].includes(x.job.kind) && !bad && x.job.kind !== 'packages' && x.job.kind !== 'cleanup') icon = <IconChecks {...ICON} />
    tone = bad ? 'warn' : ''
    body = (
      <>
        {node && <>{node}: </>}
        <Link className="plain-link" to={`/infra/nodes/${x.node}?tab=${JOB_NAMES[x.job.kind]?.tab || 'charts'}`}>
          {jobTitle(x.job)}
        </Link>
      </>
    )
    note = bad ? <span className="text-error">{x.job.state?.error || 'не удалось'}</span> : 'готово'
  } else if (x.build) {
    const ev = x.build
    const bad = ev.kind === 'error'
    icon = ev.mirror ? <IconVersions {...ICON} /> : <IconListDetails {...ICON} />
    tone = bad ? 'warn' : ''
    body = ev.mirror ? (
      <>
        Зеркало <Link to="/mirror">{ev.rulesetName}</Link>
        {bad ? ' не обновилось' : ev.version ? `: версия ${ev.version}` : ' обновлено'}
      </>
    ) : (
      <>
        {!own && <Link to={`/rulesets/${ev.rulesetId}`}>{ev.rulesetName}</Link>}
        {own ? (bad ? 'Сборка не удалась' : 'Обновлён') : bad ? ': сборка не удалась' : ' обновлён'}
      </>
    )
    note = bad ? (
      <span className="text-error">{ev.message}</span>
    ) : ev.mirror ? (
      `скачано ${count(ev.added, ['файл', 'файла', 'файлов'])}`
    ) : (
      <span className="news-delta">
        <span className="plus">+{fmtNum(ev.added)}</span> <span className="minus">−{fmtNum(ev.removed)}</span>
        {ev.hasDiff && (
          <button type="button" className="link-btn" onClick={() => onDiff(ev)}>
            список
          </button>
        )}
      </span>
    )
  }
  return (
    <div className={`news-line${tone ? ` news-${tone}` : ''}`}>
      <time title={dateTime(x.at)}>{fmtClock(x.at).split(' ').pop()}</time>
      {icon}
      <span className="news-what">{body}</span>
      <span className="news-note">{note}</span>
    </div>
  )
}
