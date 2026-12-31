import { type FormEvent, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import {
  IconAdjustments,
  IconArrowBackUp,
  IconBox,
  IconCircleCheck,
  IconCode,
  IconDots,
  IconDownload,
  IconLink,
  IconLock,
  IconPencil,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconStethoscope,
  IconTrash,
  IconWorld,
  IconX,
} from '@tabler/icons-react'
import { useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { FORMAT_INFO, RULES, count, counterText, counterTitle, dateTime, droppedText, fixed, fmtBytes, fmtNum, providerSnippet, relTime, rulesetDownloads, rulesetLink } from '../lib/format'
import { useAsync, useDebounced, useInterval } from '../lib/hooks'
import { rulesetList } from '../lib/lists'
import type { OutputFormat, Ruleset, RulesetEvent, Source } from '../lib/types'
import { BehaviorTag, Button, CopyButton, CopyField, Input, Loading, Notice, RuleText, SearchBox, StatusDot, Tabs } from '../ui/core'
import { Pager, usePages } from '../ui/pager'
import { Menu } from '../ui/menu'
import { Modal, useOverlay } from '../ui/overlay'
import { Temper } from '../ui/temper'
import { EventList } from './parts'
import { ExcludeDialog, MODE_LABEL } from './ExcludeDialog'
import { NetworkCard, OwnerLine, OwnersPanel, looksLikeNetwork, useIPInfo } from '../ui/ipinfo'
import { toInput } from './RulesetForm'

type Tab = 'entries' | 'sources' | 'overrides' | 'history'
const TABS: Tab[] = ['entries', 'sources', 'overrides', 'history']

/** Everything about one set, beside the list of all of them. */
export function RulesetView({ id }: { id: string }) {
  const nav = useNavigate()
  const me = useMe()
  const { toast, confirm } = useOverlay()
  const res = useAsync(() => api.get<Ruleset>(`rulesets/${id}`), [id])
  // The list knows nearly all of it: the page opens with that at once.
  const listed = rulesetList.use().data?.find((x) => x.id === id)
  const rs = useMemo(() => res.data || (listed && { ...listed, include: listed.include || [], exclude: listed.exclude || [] }), [res.data, listed])
  const building = !!rs && (rs.running || rs.state.status === 'pending')
  useInterval(() => res.poll(), building || rs?.queued ? 1500 : 30_000)
  const [params, setParams] = useSearchParams()
  const asked = params.get('tab') as Tab
  const tab: Tab = TABS.includes(asked) ? asked : 'entries'
  const setTab = (t: Tab) => setParams(t === 'entries' ? {} : { tab: t }, { replace: true })
  const [refreshing, setRefreshing] = useState(false)
  const [snippet, setSnippet] = useState<OutputFormat | null>(null)
  const [version, setVersion] = useState(0) // bumps when contents change

  const hash = useRef<string>(undefined)
  useEffect(() => {
    if (!rs || building || hash.current === rs.state.hash) return
    if (hash.current !== undefined) setVersion((v) => v + 1)
    hash.current = rs.state.hash
  }, [rs?.state.hash, building]) // eslint-disable-line react-hooks/exhaustive-deps

  // What the page learned goes to the list too: the two never disagree.
  const loaded = res.data
  useEffect(() => {
    if (loaded) rulesetList.set((all) => all.map((x) => (x.id === loaded.id ? loaded : x)))
  }, [loaded])

  if (res.error && !res.data) return <Notice tone="error">{res.error.message}</Notice>
  if (!rs) return <Loading />

  const refresh = async () => {
    setRefreshing(true)
    try {
      const r = await api.post<{ ruleset: Ruleset; event: RulesetEvent }>(`rulesets/${id}/refresh`)
      res.setData(r.ruleset)
      const ev = r.event
      if (ev.kind === 'error') toast(ev.message || 'Сборка не удалась', 'error')
      else if (ev.kind === 'changed') toast(`Обновлено: +${fmtNum(ev.added)} −${fmtNum(ev.removed)}, всего ${fmtNum(ev.total)}`)
      else toast('Источники не изменились')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setRefreshing(false)
    }
  }

  const remove = async () => {
    const ok = await confirm({
      title: `Удалить «${rs.name}»?`,
      body: 'Ссылки на файлы этого набора перестанут работать у всех клиентов. Источники в хранилище останутся.',
      confirm: 'Удалить набор',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del(`rulesets/${id}`)
      toast('Набор удалён')
      rulesetList.set((all) => all.filter((x) => x.id !== id))
      nav('/rulesets', { replace: true })
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  const st = rs.state
  const sourceRules = rs.sources.reduce((n, s) => n + (s.state.rules || 0), 0)

  return (
    <div className="stack">
      <div className="page-head rs-top">
        <div className="grow">
          <div className="row-flex">
            <h1>{rs.name}</h1>
            <BehaviorTag behavior={st.behavior || rs.behavior} />
            {rs.private && (
              <span className="tag tag-muted">
                <IconLock size={12} aria-hidden /> по токену
              </span>
            )}
          </div>
          {rs.description && <p>{rs.description}</p>}
        </div>
        <div className="row-flex">
          <Button variant="primary" busy={refreshing || building} onClick={refresh} icon={<IconRefresh size={17} />}>
            {building ? 'Собирается…' : 'Обновить'}
          </Button>
          <Link to={`/rulesets/${id}/edit`} className="btn btn-secondary">
            <IconAdjustments size={17} /> Настройки
          </Link>
          <Menu
            label="Ещё"
            icon={<IconDots size={18} />}
            items={[
              { label: 'Проверить на пересечения', icon: <IconStethoscope size={17} />, to: '/audit' },
              { label: 'Кто скачивал', icon: <IconDownload size={17} />, to: '/downloads' },
              'line',
              { label: 'Удалить набор', icon: <IconTrash size={17} />, danger: true, onClick: () => void remove() },
            ]}
          />
        </div>
      </div>

      <Temper rs={rs} legend />

      {rs.queued && !building && <Notice>Набор в очереди на обновление: панель обновляет по два набора за раз.</Notice>}
      <RetryNotice rs={rs} />

      {st.status === 'error' && (
        <Notice tone="error">
          {st.error}.{' '}
          {Object.keys(st.outputs || {}).length > 0
            ? 'Клиенты продолжают получать последние собранные файлы.'
            : 'Ссылки на файлы заработают после первой удачной сборки.'}
        </Notice>
      )}
      {st.status === 'ok' && st.error && <Notice tone="warn">{st.error}</Notice>}

      <div className="pipeline-box">
      <div className="pipeline">
        <div className="stage">
          <div className="stage-title">
            <IconLink size={15} aria-hidden /> Источники
          </div>
          <div className="stage-list">
            {rs.sources.length === 0 && <span className="muted small">Только ручные правила</span>}
            {rs.sources.map((s) => (
              <div key={s.id} className="src-line" title={s.state.error || undefined}>
                <StatusDot status={building && s.state.status === 'pending' ? 'running' : s.state.status} />
                <span className="grow src-text">
                  <span className="truncate mono">{sourceLabel(s)}</span>
                  {s.state.status === 'error' && s.state.error && <span className="small text-error src-error">{s.state.error}</span>}
                </span>
                <span className="muted small nowrap">{s.state.rules ? fmtNum(s.state.rules) : '—'}</span>
              </div>
            ))}
            {rs.include.length > 0 && (
              <div className="src-line">
                <span className="dot" aria-hidden />
                <span className="grow">Добавлено вручную</span>
                <span className="muted small">{fmtNum(rs.include.length)}</span>
              </div>
            )}
          </div>
        </div>

        <div className="stage">
          <div className="stage-title">
            <IconAdjustments size={15} aria-hidden /> Обработка
          </div>
          <dl className="facts">
            <dt>Из источников</dt>
            <dd>{fmtNum(sourceRules)}</dd>
            {rs.exclude.length > 0 && (
              <>
                <dt>Исключений</dt>
                <dd>{fmtNum(rs.exclude.length)}</dd>
              </>
            )}
            {st.optimized > 0 && (
              <>
                <dt>Убрано перекрытых</dt>
                <dd>{fmtNum(st.optimized)}</dd>
              </>
            )}
            {st.skipped > 0 && (
              <>
                <dt>Не подошло к {st.behavior}</dt>
                <dd className="text-warn" title={droppedText(st.dropped)}>
                  {fmtNum(st.skipped)}
                </dd>
              </>
            )}
            <dt>Итого</dt>
            <dd>
              <b>{fmtNum(st.count)}</b>
            </dd>
          </dl>
          {st.count > 0 && (
            <p className="small muted mt-s">
              {[st.domains && `доменов ${fmtNum(st.domains)}`, st.cidrs && `сетей ${fmtNum(st.cidrs)}`, st.classical && `прочих ${fmtNum(st.classical)}`]
                .filter(Boolean)
                .join(', ')}
              {st.durationMs ? `, сборка ${st.durationMs < 1000 ? `${st.durationMs} мс` : `${fixed(st.durationMs / 1000, 1)} с`}` : ''}
            </p>
          )}
        </div>

        <div className="stage stage-files">
          <div className="stage-title">
            <IconDownload size={15} aria-hidden /> Файлы и ссылки
          </div>
          <div className="stage-list">
            {rs.formats.map((f) => {
              const o = st.outputs?.[f]
              return (
                <div key={f} className="output">
                  <div className="output-head">
                    <span className="output-fmt">{FORMAT_INFO[f].title}</span>
                    {o && !o.error && <span className="muted small">{fmtBytes(o.size)}</span>}
                    {o && !o.error && rs.downloads?.[f] && (
                      <span className="muted small nowrap" title={counterTitle(rs.downloads[f])}>
                        {fmtNum(rs.downloads[f]!.downloads)}
                        <IconDownload size={12} aria-label="скачиваний" className="inline-icon" />
                      </span>
                    )}
                    {o?.verified && (
                      <span className="tag tag-ok" title="Файл декодирован обратно и совпал с набором">
                        <IconCircleCheck size={12} aria-hidden /> проверен
                      </span>
                    )}
                    <span className="grow" />
                    {o && !o.error && (
                      <>
                        <Button size="sm" variant="ghost" iconOnly title="Конфиг для mihomo" aria-label={`Конфиг mihomo для ${f}`} onClick={() => setSnippet(f)} icon={<IconCode size={15} />} />
                        <a className="btn btn-ghost btn-sm btn-icon" href={`api/rulesets/${id}/download/${f}`} title="Скачать" aria-label={`Скачать ${f}`}>
                          <IconDownload size={15} />
                        </a>
                      </>
                    )}
                  </div>
                  {o?.error ? <span className="small text-error">{o.error}</span> : o ? <CopyField value={rulesetLink(me, rs, f)} /> : <span className="small muted">Появится после сборки</span>}
                  {o && !o.error && o.behavior && (
                    <span className="small muted">
                      Только {o.behavior === 'domain' ? count(o.count || 0, ['домен', 'домена', 'доменов']) : count(o.count || 0, ['IP-сеть', 'IP-сети', 'IP-сетей'])}
                      {o.translated ? `, из них ${fmtNum(o.translated)} из DOMAIN-REGEX` : ''}
                      {o.dropped ? `. Не вошли: ${droppedText(o.dropped)}` : ''}. В mihomo — behavior: {o.behavior}.
                    </span>
                  )}
                </div>
              )
            })}
          </div>
          <DownloadsLine rs={rs} />
        </div>
      </div>
      </div>

      <div>
        <Tabs
          label="Что показать о наборе"
          value={tab}
          onChange={setTab}
          items={[
            { value: 'entries', label: 'Содержимое', extra: <N n={st.count} /> },
            { value: 'sources', label: 'Источники', extra: <N n={rs.sources.length} /> },
            { value: 'overrides', label: 'Ручные правки', extra: <N n={rs.include.length + rs.exclude.length} /> },
            { value: 'history', label: 'История' },
          ]}
        />
        {tab === 'entries' && (
          <div className="stack">
            {st.cidrs > 0 && <OwnersPanel id={rs.id} version={version} />}
            <Entries rs={rs} version={version} onChanged={res.setData} />
          </div>
        )}
        {tab === 'sources' && <SourcesTab rs={rs} />}
        {tab === 'overrides' && <Overrides rs={rs} onChanged={res.setData} />}
        {tab === 'history' && <History id={id} version={version} />}
      </div>

      <Modal open={!!snippet} onClose={() => setSnippet(null)} title="Подключение в mihomo" wide>
        {snippet && (
          <div className="stack">
            <p className="dim">Добавьте блок в конфиг клиента и сошлитесь на провайдер в rules, например RULE-SET,{rs.slug},PROXY.</p>
            <div className="spread">
              <span className="muted small">config.yaml</span>
              <CopyButton text={providerSnippet(me, rs, snippet)} label="Скопировать конфиг" />
            </div>
            <pre className="code">{providerSnippet(me, rs, snippet)}</pre>
          </div>
        )}
      </Modal>
    </div>
  )
}

/** Says what happens after a failed automatic update: a retry soon, or,
 *  once the retries ran out, the planned interval. */
function RetryNotice({ rs }: { rs: Ruleset }) {
  const r = rs.retry
  if (!r || (!r.nextAt && !r.gaveUp)) return null
  const why = r.error ? ` Причина: ${r.error.replace(/\.$/, '')}.` : ''
  if (r.nextAt) {
    return (
      <Notice tone="warn">
        Обновление по расписанию не прошло. Повтор {r.failures || 1} из 3 {relTime(r.nextAt)}.{why}
      </Notice>
    )
  }
  return (
    <Notice tone="error">
      Набор не обновляется: обновление по расписанию и три повтора не прошли. Ссылки отдают прежние файлы, следующая попытка{' '}
      {relTime(rs.state.nextRunAt)}.{why}
    </Notice>
  )
}

function DownloadsLine({ rs }: { rs: Ruleset }) {
  const total = rulesetDownloads(rs)
  if (!total.downloads && !total.checks) {
    return <p className="small muted mt-s">По ссылкам ещё никто не скачивал.</p>
  }
  return (
    <p className="small muted mt-s" title={counterTitle(total)}>
      {counterText(total)}, последний раз {relTime(total.lastAt)}. <Link to="/downloads">Кто скачивал</Link>
    </p>
  )
}

/** The host or network a rule is about, for the "where else" search. */
function lookupTerm(rule: string) {
  const comma = rule.indexOf(',')
  const value = comma > 0 ? rule.slice(comma + 1).split(',')[0] : rule
  return value.replace(/^(\+\.|\.|\*\.)/, '')
}

function sourceLabel(s: Source) {
  if (s.type === 'object') return `${s.bucket}/${s.key}`
  try {
    const u = new URL(s.url || '')
    return u.host + u.pathname
  } catch {
    return s.url || ''
  }
}

const N = ({ n }: { n: number }) => (n > 0 ? <span className="tab-count">{fmtNum(n)}</span> : null)

// ---- contents --------------------------------------------------------------

function Entries({ rs, version, onChanged }: { rs: Ruleset; version: number; onChanged: (r: Ruleset) => void }) {
  const { toast } = useOverlay()
  const [q, setQ] = useState('')
  const dq = useDebounced(q)
  const pages = usePages('rules', `${rs.id} ${dq}`)
  const [add, setAdd] = useState('')
  const [busy, setBusy] = useState(false)
  const [excluding, setExcluding] = useState<string | null>(null)
  const [editing, setEditing] = useState<string | null>(null)
  const [draft, setDraft] = useState('')
  const [card, setCard] = useState<string | null>(null)
  const data = useAsync(
    () => api.get<{ total: number; items: string[] }>(`rulesets/${rs.id}/entries?q=${encodeURIComponent(dq)}&offset=${pages.offset}&limit=${pages.size}`),
    [rs.id, dq, pages.offset, pages.size, version],
  )
  const ip = useIPInfo(data.data?.items)

  // Adds the networks of an autonomous system as one more source of this set.
  const addSource = async (url: string) => {
    const input = toInput(rs)
    if (input.sources.some((s) => s.url === url)) throw new Error('Этот список уже есть в источниках набора')
    onChanged(await api.put<Ruleset>(`rulesets/${rs.id}`, { ...input, sources: [...input.sources, { type: 'url', url, format: 'auto', bareAsSuffix: false }] }))
  }

  const edit = async (body: { add?: string[] }, done: string) => {
    setBusy(true)
    try {
      onChanged(await api.post<Ruleset>(`rulesets/${rs.id}/entries`, body))
      toast(done)
      await data.reload()
      return true
    } catch (e) {
      toast(errorText(e), 'error')
      return false
    } finally {
      setBusy(false)
    }
  }

  const excluded = async (updated: Ruleset) => {
    setExcluding(null)
    onChanged(updated)
    await data.reload()
  }

  const startEdit = (rule: string) => {
    setEditing(rule)
    setDraft(rule)
  }

  const saveEdit = async (e: FormEvent) => {
    e.preventDefault()
    if (!editing) return
    const to = draft.trim()
    if (!to || to === editing) {
      setEditing(null)
      return
    }
    setBusy(true)
    try {
      onChanged(await api.post<Ruleset>(`rulesets/${rs.id}/entries/replace`, { from: editing, to }))
      toast(`${editing} заменено на ${to}`)
      setEditing(null)
      await data.reload()
    } catch (err) {
      toast(errorText(err), 'error')
    } finally {
      setBusy(false)
    }
  }

  const submitAdd = async (e: FormEvent) => {
    e.preventDefault()
    const items = add.split(/\s+/).map((s) => s.replace(/,+$/, '')).filter(Boolean)
    if (!items.length) return
    // what was not taken stays, to be put right
    if (await edit({ add: items }, items.length === 1 ? `${items[0]} добавлено` : `Добавлено ${count(items.length, RULES)}`)) setAdd('')
  }

  return (
    <div className="stack">
      <div className="spread">
        <form className="input-group add-form" onSubmit={submitAdd}>
          <Input
            mono
            value={add}
            onChange={(e) => setAdd(e.target.value)}
            placeholder="+.example.com, 1.2.3.0/24 или DOMAIN-KEYWORD,ads"
            aria-label="Добавить правило"
          />
          <Button type="submit" variant="secondary" busy={busy} icon={<IconPlus size={16} />} disabled={!add.trim()}>
            Добавить
          </Button>
        </form>
        <SearchBox value={q} onChange={setQ} placeholder="Поиск по правилам" className="input-group" />
      </div>
      {!data.data ? (
        <Loading />
      ) : data.data.total === 0 ? (
        <p className="muted">{dq ? `Ничего не найдено по «${dq}».` : 'Набор пока пуст.'}</p>
      ) : (
        <>
          <div className="entries">
            {data.data.items.map((e) =>
              editing === e ? (
                <form key={e} className="entry entry-edit" onSubmit={saveEdit}>
                  <Input
                    mono
                    autoFocus
                    value={draft}
                    onChange={(ev) => setDraft(ev.target.value)}
                    onKeyDown={(ev) => ev.key === 'Escape' && setEditing(null)}
                    aria-label={`Новое значение для ${e}`}
                  />
                  <Button type="submit" size="sm" variant="primary" busy={busy} disabled={!draft.trim()}>
                    Сохранить
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => setEditing(null)}>
                    Отмена
                  </Button>
                </form>
              ) : (
              <div key={e} className="entry">
                <span className="entry-text">
                  <RuleText rule={e} />
                  {ip.get(e) && (
                    <button type="button" className="ip-owner-btn" onClick={() => setCard(e)} title="Кому принадлежит сеть">
                      <OwnerLine info={ip.get(e)} />
                    </button>
                  )}
                </span>
                {looksLikeNetwork(e) && (
                  <Button
                    size="sm"
                    variant="ghost"
                    iconOnly
                    className="del"
                    onClick={() => setCard(e)}
                    title="Кому принадлежит сеть"
                    aria-label={`Кому принадлежит ${e}`}
                    icon={<IconWorld size={14} />}
                  />
                )}
                <Link className="btn btn-ghost btn-sm btn-icon del" to={`/audit?q=${encodeURIComponent(lookupTerm(e))}`} title="Где ещё встречается" aria-label={`Где ещё встречается ${e}`}>
                  <IconSearch size={14} />
                </Link>
                <Button
                  size="sm"
                  variant="ghost"
                  iconOnly
                  className="del"
                  disabled={busy}
                  onClick={() => startEdit(e)}
                  title="Изменить правило"
                  aria-label={`Изменить ${e}`}
                  icon={<IconPencil size={14} />}
                />
                <Button
                  size="sm"
                  variant="ghost"
                  iconOnly
                  className="del"
                  disabled={busy}
                  onClick={() => setExcluding(e)}
                  title="Исключить из набора"
                  aria-label={`Исключить ${e}`}
                  icon={<IconX size={14} />}
                />
              </div>
              ),
            )}
          </div>
          <Pager at={pages} total={data.data.total} />
        </>
      )}
      <ExcludeDialog rs={rs} rule={excluding} onClose={() => setExcluding(null)} onDone={excluded} />
      <NetworkCard rule={card} onClose={() => setCard(null)} addTo={{ name: rs.name, add: addSource }} />
    </div>
  )
}

// ---- sources ---------------------------------------------------------------

function SourcesTab({ rs }: { rs: Ruleset }) {
  if (rs.sources.length === 0) return <p className="muted">У набора нет источников — только ручные правила.</p>
  return (
    <div className="stack">
      {rs.sources.map((s, i) => (
        <section key={s.id} className="panel">
          <div className="panel-head">
            <div className="row-flex grow">
              <StatusDot status={s.state.status} />
              {s.type === 'object' ? <IconBox size={16} className="muted" aria-hidden /> : <IconLink size={16} className="muted" aria-hidden />}
              <span className="mono truncate grow">{s.type === 'url' ? s.url : `${s.bucket}/${s.key}`}</span>
            </div>
            <span className="muted small">Источник {i + 1}</span>
          </div>
          <div className="panel-body stack-s">
            {s.state.error && <Notice tone="error">{s.state.error}</Notice>}
            <dl className="facts narrow">
              <dt>Правил</dt>
              <dd>{fmtNum(s.state.rules)}</dd>
              <dt>Формат</dt>
              <dd>{s.state.detectedFormat || '—'}</dd>
              <dt>Содержимое</dt>
              <dd>{s.state.detectedBehavior ? <BehaviorTag behavior={s.state.detectedBehavior} /> : '—'}</dd>
              <dt>Размер</dt>
              <dd>{s.state.size ? fmtBytes(s.state.size) : '—'}</dd>
              <dt>Проверен</dt>
              <dd title={dateTime(s.state.checkedAt)}>{relTime(s.state.checkedAt)}</dd>
              <dt>Последнее изменение</dt>
              <dd title={dateTime(s.state.changedAt)}>{relTime(s.state.changedAt)}</dd>
              {s.state.cacheKey && (
                <>
                  <dt>Скачанная копия</dt>
                  <dd>
                    <Link to={`/storage/downloads?p=${encodeURIComponent(s.state.cacheKey.split('/')[0] + '/')}`} className="mono">
                      downloads/{s.state.cacheKey}
                    </Link>
                  </dd>
                </>
              )}
              {s.bareAsSuffix && (
                <>
                  <dt>Голые домены</dt>
                  <dd>с поддоменами</dd>
                </>
              )}
            </dl>
            {s.state.invalid > 0 && (
              <details>
                <summary className="text-warn small">Не распознано строк: {fmtNum(s.state.invalid)}</summary>
                <pre className="code mt-s">
                  {(s.state.invalidSample || []).join('\n')}
                </pre>
              </details>
            )}
          </div>
        </section>
      ))}
    </div>
  )
}

// ---- overrides ----------------------------------------------------------

function Overrides({ rs, onChanged }: { rs: Ruleset; onChanged: (r: Ruleset) => void }) {
  const { toast, confirm } = useOverlay()
  const [busy, setBusy] = useState(false)
  const [typed, setTyped] = useState('')
  const [excluding, setExcluding] = useState<string | null>(null)
  const clearAll = async (what: 'include' | 'exclude') => {
    const n = what === 'include' ? rs.include.length : rs.exclude.length
    const ok = await confirm(
      what === 'include'
        ? { title: `Отменить ${count(n, ['добавленное правило', 'добавленных правила', 'добавленных правил'])}?`, body: 'Правила, добавленные вручную, уйдут из набора. Правила из источников останутся.', confirm: 'Отменить все' }
        : { title: `Вернуть ${count(n, ['исключённое правило', 'исключённых правила', 'исключённых правил'])}?`, body: 'Все исключения снимутся, и правила из источников снова попадут в набор.', confirm: 'Вернуть все' },
    )
    if (!ok) return
    setBusy(true)
    try {
      onChanged(await api.post<Ruleset>(`rulesets/${rs.id}/overrides/clear`, what === 'include' ? { allInclude: true } : { allExclude: true }))
      toast(what === 'include' ? 'Ручные добавления отменены' : 'Все исключения сняты')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  const clear = async (include: string[], exclude: string[]) => {
    setBusy(true)
    try {
      onChanged(await api.post<Ruleset>(`rulesets/${rs.id}/overrides/clear`, { include, exclude }))
      toast('Правка отменена')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  const still = rs.state.still || []
  const stillBy = new Map(still.map((s) => [s.rule, s.by]))
  return (
    <div className="stack">
      <form
        className="input-group add-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (typed.trim()) setExcluding(typed.trim())
        }}
      >
        <Input mono value={typed} onChange={(e) => setTyped(e.target.value)} placeholder="Что исключить: link.example.com, +.example.com, 10.0.0.0/8" aria-label="Правило для исключения" />
        <Button type="submit" variant="secondary" disabled={!typed.trim()} icon={<IconX size={16} />}>
          Исключить…
        </Button>
      </form>
      <div className="grid-2">
        <section className="panel">
          <div className="panel-head">
            <h2>Добавлено вручную</h2>
            <div className="row-flex">
              <span className="muted small">{fmtNum(rs.include.length)}</span>
              {rs.include.length > 1 && (
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => clearAll('include')} icon={<IconArrowBackUp size={15} />}>
                  Отменить все
                </Button>
              )}
            </div>
          </div>
          {rs.include.length === 0 ? (
            <p className="panel-body muted">Правила, добавленные во вкладке «Содержимое», появятся здесь.</p>
          ) : (
            <div className="entries flat">
              {rs.include.slice(0, 500).map((e) => (
                <div key={e} className="entry">
                  <span className="entry-text">
                    <RuleText rule={e} />
                  </span>
                  <Button size="sm" variant="ghost" iconOnly className="del" disabled={busy} onClick={() => clear([e], [])} title="Отменить правку" aria-label={`Отменить правку ${e}`} icon={<IconArrowBackUp size={14} />} />
                </div>
              ))}
            </div>
          )}
        </section>
        <section className="panel">
          <div className="panel-head">
            <h2>Исключено</h2>
            <div className="row-flex">
              <span className="muted small">{fmtNum(rs.exclude.length)}</span>
              {rs.exclude.length > 1 && (
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => clearAll('exclude')} icon={<IconArrowBackUp size={15} />}>
                  Вернуть все
                </Button>
              )}
            </div>
          </div>
          {rs.exclude.length === 0 ? (
            <p className="panel-body muted">Исключённые правила появятся здесь. Они применяются при каждом обновлении источников.</p>
          ) : (
            <div className="entries flat">
              {rs.exclude.slice(0, 500).map((x) => (
                <div key={x.rule} className="entry exclusion">
                  <span className="entry-text">
                    <RuleText rule={x.rule} />
                    <span className="mode-tag">{MODE_LABEL[x.mode]}</span>
                    {stillBy.has(x.rule) && (
                      <span className="still" title="Адреса по-прежнему совпадают через более широкое правило">
                        совпадает через {stillBy.get(x.rule)}
                      </span>
                    )}
                  </span>
                  <span className="exclusion-actions">
                    <Button size="sm" variant="ghost" iconOnly className="del" disabled={busy} onClick={() => setExcluding(x.rule)} title="Изменить режим" aria-label={`Изменить режим для ${x.rule}`} icon={<IconAdjustments size={14} />} />
                    <Button size="sm" variant="ghost" iconOnly className="del" disabled={busy} onClick={() => clear([], [x.rule])} title="Вернуть в набор" aria-label={`Вернуть ${x.rule}`} icon={<IconArrowBackUp size={14} />} />
                  </span>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>
      <ExcludeDialog
        rs={rs}
        rule={excluding}
        initialMode={rs.exclude.find((x) => x.rule === excluding)?.mode}
        onClose={() => setExcluding(null)}
        onDone={(updated) => {
          setExcluding(null)
          setTyped('')
          onChanged(updated)
        }}
      />
    </div>
  )
}

function History({ id, version }: { id: string; version: number }) {
  const evs = useAsync(() => api.get<RulesetEvent[]>(`rulesets/${id}/events`), [id, version])
  if (!evs.data) return <Loading />
  return (
    <section className="panel">
      <EventList events={evs.data} />
    </section>
  )
}
