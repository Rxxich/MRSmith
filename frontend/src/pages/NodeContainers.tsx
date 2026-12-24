import { type ReactNode, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { IconArrowDown, IconCopy, IconDownload, IconFileText } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, dateTime, fmtBytes, fmtNum } from '../lib/format'
import { useAsync, useInterval } from '../lib/hooks'
import type { ContainerLine, NodeContainer, NodeJob, NodeView } from '../lib/types'
import { Button, Loading, Notice, SearchBox, Segmented, Select, Switch } from '../ui/core'
import { useOverlay } from '../ui/overlay'
import type { NodeJobs } from './NodeRemnanode'

type Level = '' | 'warn' | 'error'

const ROLE: Record<string, string> = { node: 'Remnanode', nginx: 'nginx ноды' }
const STATE: Record<string, string> = {
  running: 'работает',
  restarting: 'перезапускается',
  exited: 'остановлен',
  created: 'не запущен',
  paused: 'на паузе',
  dead: 'сломан',
}
const LINES: [string, string, string] = ['строка', 'строки', 'строк']

/** How many lines the page keeps while following a log. */
const KEEP = 5000

/** "Up 3 days (healthy)" in Russian; Docker's words are few. */
function upText(c: NodeContainer) {
  const m = /^(?:Up|Exited \((\d+)\)) (.+?)(?: ago)?(?: \((.+)\))?$/.exec(c.status || '')
  if (!m) return STATE[c.state] || c.state
  const t = m[2]
    .replace(/^About an? (minute|hour)$/, '1 $1')
    .replace(/^Less than a second$/, '0 seconds')
    .replace(/^(\d+) seconds?$/, '$1 с')
    .replace(/^(\d+) minutes?$/, '$1 мин')
    .replace(/^(\d+) hours?$/, '$1 ч')
    .replace(/^(\d+) days?$/, '$1 д')
    .replace(/^(\d+) weeks?$/, '$1 нед')
    .replace(/^(\d+) months?$/, '$1 мес')
  if (c.state !== 'running') return `остановлен ${t} назад${m[1] && m[1] !== '0' ? `, код ${m[1]}` : ''}`
  return m[3] === 'unhealthy' ? `${t}, проверка не проходит` : t
}

/** How serious a line is, by its words or the HTTP status nginx wrote. */
function levelOf(text: string): Level {
  const http = /HTTP\/[\d.]+" (\d{3}) /.exec(text)
  if (http) return http[1] >= '500' ? 'error' : http[1] >= '400' ? 'warn' : ''
  if (/\b(error|err|fatal|panic|crit|critical|emerg|alert|exception)\b/i.test(text)) return 'error'
  if (/\bwarn(ing)?\b/i.test(text)) return 'warn'
  return ''
}

/** The containers of a node with their load, and the log of the chosen one. */
export function Containers({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const manage = node.info.mode === 'manage'
  const res = useAsync(() => (node.online ? api.get<{ containers: NodeContainer[] }>(`nodes/${node.id}/containers`) : Promise.resolve(undefined)), [node.id, node.online])
  const old = /обновите его/.test(res.error?.message || '')
  useInterval(() => void res.reload(), 10_000, node.online && !old)
  const list = res.data?.containers
  const [picked, setPicked] = useState('')
  const cur = list?.find((c) => c.name === picked) || list?.[0]
  if (!node.online) return null
  if (old) return <OldLogs node={node} jobs={jobs} />
  const memTop = Math.max(1, ...(list || []).map((c) => c.mem))

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Контейнеры</h2>
          <p>Всё, что запущено в Docker на этом сервере. Нажмите контейнер, чтобы увидеть его лог</p>
        </div>
      </div>
      {!list ? (
        res.error && !node.info.remnanode && /не установлен или не запущен/.test(res.error.message) ? (
          <div className="panel-body small muted">Docker на этом сервере не установлен или не запущен.</div>
        ) : res.error ? (
          <div className="panel-body">
            <Notice tone="warn">{res.error.message}</Notice>
          </div>
        ) : (
          <Loading>Спрашиваю у ноды…</Loading>
        )
      ) : list.length === 0 ? (
        <div className="panel-body small muted">Контейнеров нет.</div>
      ) : (
        <div className="cont">
          <div className="cont-list" role="listbox" aria-label="Контейнеры">
            {list.map((c) => (
              <button key={c.name} type="button" role="option" aria-selected={c.name === cur?.name} className="cont-item" onClick={() => setPicked(c.name)}>
                <span className="cont-top">
                  <span className={`dot ${c.state === 'running' ? (/unhealthy/.test(c.status || '') ? 'dot-pending' : 'dot-ok') : c.state === 'exited' ? 'dot-off' : 'dot-error'}`} aria-hidden />
                  <b className="truncate">{c.name}</b>
                  {c.role && <span className="tag">{ROLE[c.role]}</span>}
                </span>
                <small className="mono truncate">{c.image}</small>
                <span className="cont-load">
                  <small>{upText(c)}</small>
                  {c.state === 'running' && (
                    <>
                      <small title="Процент одного ядра">
                        CPU <b>{c.cpu < 10 ? c.cpu.toFixed(1) : Math.round(c.cpu)}%</b>
                      </small>
                      <small>
                        RAM <b>{fmtBytes(c.mem)}</b>
                      </small>
                    </>
                  )}
                </span>
                {c.state === 'running' && (
                  <span className="cont-bar" aria-hidden title="Память">
                    <i style={{ width: `${(c.mem / memTop) * 100}%` }} />
                  </span>
                )}
              </button>
            ))}
          </div>
          {cur &&
            (manage ? (
              <LiveLog key={cur.name} node={node.id} name={cur.name} running={cur.state === 'running'} />
            ) : (
              <div className="cont-log">
                <Notice>Агент в режиме «только наблюдать»: логи контейнеров он не отдаёт.</Notice>
              </div>
            ))}
        </div>
      )}
    </section>
  )
}

/** The log of one container, read straight from the node; new lines come as they are written. */
function LiveLog({ node, name, running }: { node: string; name: string; running: boolean }) {
  const [lines, setLines] = useState<ContainerLine[]>()
  const [err, setErr] = useState('')
  const [want, setWant] = useState('300')
  const [follow, setFollow] = useState(true)
  const last = useRef('')
  const asking = useRef(false)
  const load = useCallback(
    async (since: string) => {
      if (asking.current) return
      asking.current = true
      try {
        const q = since ? `lines=2000&since=${encodeURIComponent(since)}` : `lines=${want}`
        const r = await api.get<{ lines: ContainerLine[] }>(`nodes/${node}/containers/${encodeURIComponent(name)}/log?${q}`)
        const at = r.lines.findLast((l) => l.at)?.at
        if (at) last.current = at
        setLines((prev) => (since && prev ? (r.lines.length ? [...prev, ...r.lines].slice(-KEEP) : prev) : r.lines))
        setErr('')
      } catch (e) {
        setErr(errorText(e))
      } finally {
        asking.current = false
      }
    },
    [node, name, want],
  )
  useEffect(() => {
    last.current = ''
    void load('')
  }, [load])
  useInterval(() => void load(last.current), 3000, follow && running && !!lines)

  return (
    <LogView
      name={name}
      lines={lines}
      error={err}
      tail={follow && running}
      tools={
        <>
          <Select value={want} onChange={(e) => setWant(e.target.value)} aria-label="Сколько строк">
            <option value="300">300 строк</option>
            <option value="1000">1000 строк</option>
            <option value="2000">2000 строк</option>
          </Select>
          {/* Stays for a stopped container too: the box would change its height. */}
          <Switch checked={follow && running} disabled={!running} onChange={setFollow} label="Следить" />
        </>
      }
    />
  )
}

/** Lines of a log with a filter, levels and a way to take them along. */
function LogView({ name, lines, error, tail, tools }: { name: string; lines?: ContainerLine[]; error?: string; tail?: boolean; tools?: ReactNode }) {
  const { toast } = useOverlay()
  const [text, setText] = useState('')
  const [level, setLevel] = useState<Level>('')
  const rows = useMemo(() => (lines || []).map((l) => ({ ...l, level: levelOf(l.text) })), [lines])
  const nWarn = useMemo(() => rows.filter((l) => l.level === 'warn').length, [rows])
  const nErr = useMemo(() => rows.filter((l) => l.level === 'error').length, [rows])
  const q = text.trim().toLowerCase()
  const shown = useMemo(() => rows.filter((l) => (!level || l.level === level) && (!q || l.text.toLowerCase().includes(q))), [rows, level, q])

  // The end of the log stays in view until the reader scrolls up.
  const box = useRef<HTMLDivElement>(null)
  const [atEnd, setAtEnd] = useState(true)
  const toEnd = () => box.current?.scrollTo({ top: box.current.scrollHeight })
  useLayoutEffect(() => {
    if (atEnd) toEnd()
  }, [shown, atEnd])

  const all = () => shown.map((l) => (l.at ? `${l.at} ${l.text}` : l.text)).join('\n')
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(all())
      toast(`Скопировано: ${count(shown.length, LINES)}`)
    } catch {
      toast('Браузер не дал скопировать', 'error')
    }
  }
  const save = () => {
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([all() + '\n'], { type: 'text/plain' }))
    a.download = `${name}.log`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 10_000)
  }

  return (
    <div className="cont-log">
      <div className="cont-tools">
        <SearchBox value={text} onChange={setText} placeholder="Найти в логе" />
        <Segmented
          label="Важность"
          value={level}
          onChange={setLevel}
          options={[
            { value: '', label: 'Все' },
            { value: 'warn', label: `Предупреждения ${fmtNum(nWarn)}` },
            { value: 'error', label: `Ошибки ${fmtNum(nErr)}` },
          ]}
        />
        {tools}
        <span className="cont-take">
          <Button size="sm" variant="ghost" iconOnly icon={<IconCopy size={16} />} aria-label="Скопировать" title="Скопировать показанное" disabled={!shown.length} onClick={() => void copy()} />
          <Button size="sm" variant="ghost" iconOnly icon={<IconDownload size={16} />} aria-label="Скачать" title="Скачать показанное файлом" disabled={!shown.length} onClick={save} />
        </span>
      </div>
      {error && <Notice tone="warn">{error}</Notice>}
      {!lines && error ? null : !lines ? (
        // As big as the log: nothing under it moves while another one loads.
        <div className="cont-lines">
          <Loading>Читаю лог…</Loading>
        </div>
      ) : (
        <div className="cont-lines-box">
          <div
            ref={box}
            className="cont-lines"
            tabIndex={0}
            role="log"
            aria-live="off"
            aria-label={`Лог ${name}`}
            onScroll={(e) => {
              const el = e.currentTarget
              setAtEnd(el.scrollHeight - el.scrollTop - el.clientHeight < 24)
            }}
          >
            {shown.length === 0 ? (
              <p className="small muted">{lines.length ? 'Таких строк нет.' : 'Лог пуст.'}</p>
            ) : (
              shown.map((l, i) => (
                <div key={`${l.at}-${i}`} className={`cont-line ${l.level ? `cont-${l.level}` : ''}`}>
                  <time title={l.at ? dateTime(l.at) : undefined}>{clock(l.at)}</time>
                  <span>{mark(l.text, q)}</span>
                </div>
              ))
            )}
          </div>
          {!atEnd && (
            <button type="button" className="cont-end" onClick={() => setAtEnd(true)}>
              <IconArrowDown size={14} aria-hidden /> {tail ? 'К новым строкам' : 'В конец'}
            </button>
          )}
        </div>
      )}
    </div>
  )
}

function clock(at?: string) {
  if (!at) return ''
  const d = new Date(at)
  const t = d.toLocaleTimeString('ru', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
  return d.toDateString() === new Date().toDateString() ? t : `${d.toLocaleDateString('ru', { day: '2-digit', month: '2-digit' })} ${t}`
}

function mark(text: string, q: string): ReactNode {
  const i = q ? text.toLowerCase().indexOf(q) : -1
  if (i < 0) return text
  return (
    <>
      {text.slice(0, i)}
      <mark>{text.slice(i, i + q.length)}</mark>
      {text.slice(i + q.length)}
    </>
  )
}

// ---- agents that cannot answer at once -------------------------------------------

/** Splits the answer of the logs job: "==== name ====" starts a container. */
function splitLogs(output: string) {
  const parts = output.split(/^==== (.+) ====$/m)
  const out: { name: string; lines: ContainerLine[] }[] = []
  for (let i = 1; i < parts.length; i += 2) {
    out.push({
      name: parts[i],
      lines: parts[i + 1]
        .split('\n')
        .filter((l) => l.trim())
        .map((l) => {
          const m = /^(\d{4}-\d\d-\d\dT[\d:.]+Z) (.*)$/.exec(l)
          return m ? { at: m[1], text: m[2] } : { text: l }
        }),
    })
  }
  return out.length ? out : [{ name: 'контейнеры', lines: output.split('\n').map((text) => ({ text })) }]
}

export function JobLogs({ job }: { job: NodeJob }) {
  const parts = useMemo(() => splitLogs(job.state?.output || ''), [job])
  const [name, setName] = useState('')
  const cur = parts.find((p) => p.name === name) || parts[0]
  return (
    <div className="stack-s">
      {parts.length > 1 && <Segmented label="Контейнер" value={cur.name} onChange={setName} options={parts.map((p) => ({ value: p.name, label: p.name }))} />}
      <LogView key={cur.name} name={cur.name} lines={cur.lines} />
    </div>
  )
}

function OldLogs({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const manage = node.info.mode === 'manage'
  return (
    <section className="panel">
      <div className="panel-head">
        <h2>Контейнеры</h2>
        {node.info.remnanode?.installed && (
          <Button size="sm" icon={<IconFileText size={15} />} disabled={!manage || jobs.busy} onClick={() => void jobs.start({ kind: 'logs' })}>
            Собрать логи заданием
          </Button>
        )}
      </div>
      <div className="panel-body">
        <Notice>Список контейнеров и живые логи умеет агент 1.1.1 и новее. Обновите агент кнопкой рядом с его версией под именем ноды.</Notice>
      </div>
    </section>
  )
}
