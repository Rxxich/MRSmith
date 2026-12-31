import { type ReactNode, useMemo, useState } from 'react'
import { IconBrandDocker, IconCircleCheck, IconDownload, IconPower, IconRefresh, IconShieldExclamation } from '@tabler/icons-react'
import { api } from '../lib/api'
import { count, dateTime, relTime } from '../lib/format'
import { useAsync } from '../lib/hooks'
import { type Change, type PackageSort, changeOf, shortVersion, sortPackages, versionDiff } from '../lib/packages'
import type { NodeView, PackageUpdate } from '../lib/types'
import { Button, Loading, Notice, SearchBox, Segmented, Select } from '../ui/core'
import { Modal } from '../ui/overlay'
import { JobCard, type NodeJobs } from './NodeRemnanode'

const UPDATES: [string, string, string] = ['обновление', 'обновления', 'обновлений']
const PACKAGES: [string, string, string] = ['пакет', 'пакета', 'пакетов']
const FIRST = 12
/** Lists older than this may miss new updates. */
const STALE = 2 * 24 * 3600e3
const HOURS: [string, string, string] = ['час', 'часа', 'часов']

const CHANGE: Record<Change, { label: string; tone: string; title: string }> = {
  major: { label: 'Мажорное', tone: 'tag-warn', title: 'новая большая версия: поведение могло измениться' },
  minor: { label: 'Минорное', tone: 'tag-domain', title: 'новые возможности в той же большой версии' },
  patch: { label: 'Патч', tone: 'tag-ok', title: 'только исправления' },
}

type Filter = 'all' | 'security' | 'node' | 'reboot'
const matches = (p: PackageUpdate, f: Filter) => f === 'all' || (f === 'security' ? !!p.security : p.effect === f)

/** Pending package updates of the server, and their installation. */
export function PackagesPanel({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const st = node.info.packages
  const res = useAsync(() => api.get<{ packages: PackageUpdate[] }>(`nodes/${node.id}/packages`), [node.id, st?.at])
  const [filter, setFilter] = useState<Filter>('all')
  const [text, setText] = useState('')
  const [sort, setSort] = useState<PackageSort>('weight')
  const [all, setAll] = useState(false)
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set())
  const [dialog, setDialog] = useState(false)
  const list = useMemo(() => res.data?.packages || [], [res.data])
  const n = (f: Filter) => list.filter((p) => matches(p, f)).length
  // The last update of a kind may be gone with its filter.
  const on: Filter = n(filter) ? filter : 'all'
  const q = text.trim().toLowerCase()
  const rows = useMemo(
    () => sortPackages(list, sort).filter((p) => matches(p, on) && (!q || p.name.includes(q) || (p.source || '').toLowerCase().includes(q))),
    [list, sort, on, q],
  )
  if (!st) return null

  const can = node.info.mode === 'manage' && node.online && !jobs.busy
  const shown = jobs.shown('packages')
  const chosen = list.filter((p) => picked.has(p.name))
  const visible = all || q ? rows : rows.slice(0, FIRST)
  const toggle = (name: string) =>
    setPicked((s) => {
      const next = new Set(s)
      if (!next.delete(name)) next.add(name)
      return next
    })
  const allOn = rows.length > 0 && rows.every((p) => picked.has(p.name))
  const toggleAll = () => setPicked(allOn ? new Set() : new Set([...picked, ...rows.map((p) => p.name)]))
  const stale = !!st.lists && Date.now() - new Date(st.lists).getTime() > STALE
  const foreign = [...new Set(list.map((p) => p.source || '').filter((s) => s && !/^(debian|ubuntu)/i.test(s)))]
  const filters = ([
    ['all', 'Все'],
    ['security', 'Безопасность'],
    ['node', 'Docker'],
    ['reboot', 'С перезагрузкой'],
  ] as const).filter(([f]) => f === 'all' || n(f) > 0)

  return (
    <section className="panel pkg-panel" id="packages">
      <div className="panel-head">
        <div>
          <h2>Обновления пакетов</h2>
          <p>
            {st.total ? count(st.total, UPDATES) : 'Обновлений нет'}
            {!!st.security && <span className="pkg-red"> · для безопасности: {st.security}</span>}
            {st.lists && (
              <span title={dateTime(st.lists)}>
                {' '}
                · проверено {relTime(st.lists)}
                {!!st.every && `, агент проверяет сам раз в ${count(st.every, HOURS)}`}
              </span>
            )}
          </p>
        </div>
        <div className="row-flex">
          <Button icon={<IconRefresh size={16} />} disabled={!can} onClick={() => void jobs.start({ kind: 'packages' })}>
            Проверить
          </Button>
          {st.total > 0 && (
            <Button variant="primary" icon={<IconDownload size={16} />} disabled={!can || !list.length} onClick={() => setDialog(true)}>
              {chosen.length ? `Обновить: ${chosen.length}` : 'Обновить'}
            </Button>
          )}
        </div>
      </div>
      {shown && (
        <div className="panel-body pkg-job">
          <JobCard job={shown} onHide={() => jobs.hide(shown.id)} />
        </div>
      )}
      {(st.error || !st.lists || stale || st.failed || !!st.gone?.length || node.info.system?.rebootRequired) && (
        <div className="panel-body pkg-notes">
          {st.error && <Notice tone="error">apt не смог посчитать обновления: {st.error}</Notice>}
          {!st.lists ? (
            <Notice>Сервер ещё ни разу не получал списки пакетов, поэтому обновлений не видно. Нажмите «Проверить».</Notice>
          ) : (
            stale && <Notice tone="warn">Последняя проверка была давно: с тех пор могли выйти новые обновления. Нажмите «Проверить».</Notice>
          )}
          {st.failed ? (
            <Notice tone="warn">Агент не смог проверить обновления: {st.failed}. Попробует снова в течение часа.</Notice>
          ) : (
            !!st.gone?.length && <Notice tone="warn">Не ответили: {st.gone.join(', ')}. Новых обновлений оттуда может быть не видно.</Notice>
          )}
          {node.info.system?.rebootRequired && <Notice tone="warn">Нужна перезагрузка: обновилось ядро или системные библиотеки.</Notice>}
        </div>
      )}
      {st.total === 0 ? (
        !st.error &&
        st.lists && (
          <div className="panel-body pkg-ok">
            <IconCircleCheck size={18} aria-hidden /> {stale || st.failed || st.gone?.length ? 'По последним данным обновлений нет' : 'Всё обновлено'}
          </div>
        )
      ) : res.error ? (
        <div className="panel-body">
          <Notice tone="error">{res.error.message}</Notice>
        </div>
      ) : !res.data ? (
        <Loading />
      ) : (
        <>
          <div className="dest-tools pkg-tools">
            {filters.length > 1 && (
              <Segmented label="Какие показать" value={on} onChange={setFilter} options={filters.map(([f, label]) => ({ value: f, label: `${label} ${n(f)}` }))} />
            )}
            <SearchBox value={text} onChange={setText} placeholder="Пакет или источник" />
            <Select value={sort} onChange={(e) => setSort(e.target.value as PackageSort)} aria-label="Порядок">
              <option value="weight">Сначала важные</option>
              <option value="change">По размеру изменения</option>
              <option value="name">По имени</option>
            </Select>
          </div>
          {rows.length === 0 ? (
            <div className="panel-body small muted">Ничего не нашлось.</div>
          ) : (
            <div role="table" aria-label="Обновления пакетов">
              <div className="pkg-row pkg-th" role="row">
                <span role="columnheader">
                  <input type="checkbox" className="pick" checked={allOn} onChange={toggleAll} aria-label="Выбрать все" />
                </span>
                <span role="columnheader">Пакет</span>
                <span role="columnheader">Версия</span>
                <span role="columnheader">Изменение</span>
                <span role="columnheader">Важно</span>
              </div>
              {visible.map((p) => (
                <Row key={p.name} p={p} on={picked.has(p.name)} onToggle={() => toggle(p.name)} />
              ))}
            </div>
          )}
          {visible.length < rows.length && (
            <div className="pkg-more">
              <Button size="sm" variant="ghost" onClick={() => setAll(true)}>
                Показать все {rows.length}
              </Button>
            </div>
          )}
        </>
      )}
      {(foreign.length > 0 || !!st.held?.length) && (
        <div className="pkg-foot small muted">
          {foreign.length > 0 && <p>{foreign.join(', ')}: эти репозитории не помечают, какие обновления закрывают уязвимости.</p>}
          {!!st.held?.length && (
            <p>
              apt придерживает: {st.held.join(', ')}. Они закреплены вручную или требуют удалить другие пакеты. Если нужно, обновите их на сервере:{' '}
              <span className="mono">apt full-upgrade</span>
            </p>
          )}
        </div>
      )}
      {dialog && (
        <UpdateDialog node={node} list={list} chosen={chosen} jobs={jobs} onClose={() => setDialog(false)} onDone={() => setPicked(new Set())} />
      )}
    </section>
  )
}

function Row({ p, on, onToggle }: { p: PackageUpdate; on: boolean; onToggle: () => void }) {
  const c = CHANGE[changeOf(p.from, p.to)]
  const from = shortVersion(p.from)
  const [head, diff, end] = versionDiff(from, shortVersion(p.to))
  return (
    <label className={p.security ? 'pkg-row pkg-sec' : 'pkg-row'} role="row">
      <span role="cell">
        <input type="checkbox" className="pick" checked={on} onChange={onToggle} aria-label={`Выбрать ${p.name}`} />
      </span>
      <span role="cell" className="pkg-name">
        <b>{p.name}</b>
        {p.source && <small>{p.source}</small>}
      </span>
      <span role="cell" className="pkg-ver mono" title={`${p.from} → ${p.to}`}>
        <span>{from}</span>
        <i aria-hidden>→</i>
        <span>
          {head}
          <b>{diff}</b>
          {end}
        </span>
      </span>
      <span role="cell">
        <span className={`tag ${c.tone}`} title={c.title}>
          {c.label}
        </span>
      </span>
      <span role="cell" className="pkg-marks">
        {p.security && (
          <span className="tag tag-error" title="Закрывает уязвимость">
            <IconShieldExclamation size={14} aria-hidden /> Безопасность
          </span>
        )}
        {p.effect === 'node' && (
          <span className="tag tag-ipcidr" title="Нода и клиенты отключатся примерно на минуту">
            <IconBrandDocker size={14} aria-hidden /> Перезапуск Docker
          </span>
        )}
        {p.effect === 'reboot' && (
          <span className="tag tag-muted" title="Новая версия заработает после перезагрузки сервера">
            <IconPower size={14} aria-hidden /> Перезагрузка
          </span>
        )}
      </span>
    </label>
  )
}

type Scope = 'picked' | 'security' | 'calm' | 'all'

/** What to install, and what the server will go through. */
function UpdateDialog({
  node,
  list,
  chosen,
  jobs,
  onClose,
  onDone,
}: {
  node: NodeView
  list: PackageUpdate[]
  chosen: PackageUpdate[]
  jobs: NodeJobs
  onClose: () => void
  onDone: () => void
}) {
  const security = list.filter((p) => p.security)
  const calm = list.filter((p) => p.effect !== 'node')
  const sets: { id: Scope; label: string; hint: ReactNode; items: PackageUpdate[] }[] = []
  if (chosen.length) sets.push({ id: 'picked', label: 'Выбранные', hint: 'отмеченные в списке', items: chosen })
  if (security.length) sets.push({ id: 'security', label: 'Только безопасность', hint: 'закрывают известные уязвимости', items: security })
  if (calm.length && calm.length < list.length) sets.push({ id: 'calm', label: 'Всё, кроме Docker', hint: 'нода не перезапустится', items: calm })
  sets.push({ id: 'all', label: 'Всё', hint: calm.length < list.length ? 'вместе с Docker' : 'все пакеты из списка', items: list })
  const [scope, setScope] = useState<Scope>(sets[0].id)
  const [busy, setBusy] = useState(false)
  const items = (sets.find((s) => s.id === scope) || sets[sets.length - 1]).items
  const docker = items.some((p) => p.effect === 'node')
  const reboot = items.some((p) => p.effect === 'reboot')
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'packages', packages: { names: items.map((p) => p.name) } })
    setBusy(false)
    if (ok) {
      onDone()
      onClose()
    }
  }
  return (
    <Modal
      open
      onClose={onClose}
      title={`Обновление пакетов: ${node.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconDownload size={16} />} busy={busy} onClick={submit}>
            Обновить {count(items.length, PACKAGES)}
          </Button>
        </>
      }
    >
      <div className="stack">
        <div className="choices" role="radiogroup" aria-label="Что обновить">
          {sets.map((s) => (
            <label key={s.id} className="choice">
              <input type="radio" name="pkg-scope" checked={scope === s.id} onChange={() => setScope(s.id)} />
              <span>
                <b>
                  {s.label} · {s.items.length}
                </b>
                <small>{s.hint}</small>
              </span>
            </label>
          ))}
        </div>
        {docker && (
          <Notice tone="warn">
            Docker перезапустится: нода и клиенты отключатся примерно на минуту, потом контейнеры поднимутся сами. Лучше делать это, когда клиентов мало.
          </Notice>
        )}
        {docker && node.info.local && (
          <Notice tone="warn">На этом сервере стоит сама панель, она тоже пропадёт на это время. Агент продолжит без неё, а страница подключится снова сама и покажет результат.</Notice>
        )}
        {reboot && <Notice>Обновится ядро или libc: новая версия заработает после перезагрузки. Сам сервер не перезагрузится.</Notice>}
        <p className="small muted">
          Агент сначала скачает всё, потом поставит. Пакеты он не удаляет, а изменённые вами файлы настроек оставляет как есть.
        </p>
      </div>
    </Modal>
  )
}
