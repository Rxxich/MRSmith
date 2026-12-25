import { type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Link, NavLink, Outlet, useLocation } from 'react-router-dom'
import { IconBrandGithub, IconLogout, IconMenu2, IconSearch } from '@tabler/icons-react'
import { attention, waiting } from '../lib/attention'
import { fmtNum } from '../lib/format'
import { JOB_NAMES } from '../lib/jobs'
import { useAuth } from './auth'
import { Finder } from './Finder'
import { HOME, REPO, RULES, SERVERS, SETTINGS, type Section } from './sections'

export function AnvilMark({ size = 26 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" fill="currentColor" aria-hidden>
      <path d="M3 10h20c0 3.6-2.7 6.1-6.3 6.6V19h3v3.5H9.3V19h3v-2.4C7.6 16 4.6 13.6 3 10Z" />
      <path d="M23 10h6c-.8 2-2.8 3.2-6.2 3.4.2-1.1.2-2.2.2-3.4Z" opacity=".62" />
      <rect x="7" y="24.5" width="15.3" height="2.5" rx="1" opacity=".62" />
    </svg>
  )
}

const MAC = /Mac|iPhone|iPad/.test(navigator.platform)

function SideLink({ s, end, children }: { s: Section; end?: boolean; children?: ReactNode }) {
  const Icon = s.icon
  return (
    <NavLink to={s.to} end={end} className="side-link" title={undefined} data-tip={s.label}>
      <Icon size={18} stroke={1.7} aria-hidden />
      <span>{s.label}</span>
      {children}
    </NavLink>
  )
}

function Badge() {
  const list = waiting(attention.use().data)
  if (!list.length) return null
  const calm = !list.some((x) => x.level === 'bad')
  return (
    <em className={calm ? 'side-badge is-calm' : 'side-badge'} style={{ fontStyle: 'normal' }} aria-label={`требует внимания: ${list.length}`}>
      {list.length}
    </em>
  )
}

/** Work going on on the servers, whatever page is open. */
function Jobs() {
  const jobs = attention.use().data?.jobs || []
  return (
    <div className="side-jobs" aria-live="polite">
      {jobs.slice(0, 3).map((j) => (
        <Link key={j.id} className="side-job" to={`/infra/nodes/${j.node}?tab=${j.kind === 'packages' || j.kind === 'agent' ? 'charts' : JOB_NAMES[j.kind]?.tab || 'charts'}`}>
          <b className="truncate">{JOB_NAMES[j.kind]?.title || j.kind}</b>
          <span className="truncate">
            {j.name}
            {j.step ? `: ${j.step}` : ', ждёт агента'}
          </span>
          <div className="progress">
            <i style={{ width: `${j.total ? Math.max(6, ((j.done + 0.5) / j.total) * 100) : 6}%` }} />
          </div>
        </Link>
      ))}
    </div>
  )
}

export function Shell() {
  const { me, logout } = useAuth()
  const { pathname } = useLocation()
  const now = attention.use().data?.now
  const ru = attention.use().data?.items.some((x) => x.kind === 'russian' && !x.later)
  const [finding, setFinding] = useState(false)
  const [menu, setMenu] = useState(false)
  // Bumped when the page that is open must start anew.
  const [epoch, setEpoch] = useState(0)
  const side = useRef<HTMLElement>(null)
  const pill = useRef<HTMLElement>(null)

  useEffect(() => {
    const on = (e: KeyboardEvent) => {
      const k = e.code === 'KeyK' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey
      const slash = e.key === '/' && !e.ctrlKey && !e.metaKey && !(e.target as HTMLElement).closest('input, textarea, select, [contenteditable]')
      if (!k && !slash) return
      e.preventDefault()
      setMenu(false)
      setFinding((v) => (k ? !v : true))
    }
    window.addEventListener('keydown', on)
    return () => window.removeEventListener('keydown', on)
  }, [])

  // The highlight runs to the section that is open.
  useLayoutEffect(() => {
    const box = side.current
    const el = pill.current
    if (!box || !el) return
    const place = () => {
      const a = box.querySelector<HTMLElement>('.side-link[aria-current="page"]')
      if (!a) return el.classList.remove('is-on')
      el.style.height = `${a.offsetHeight}px`
      el.style.transform = `translateY(${a.offsetTop}px)`
      if (!el.classList.contains('is-on')) {
        void el.offsetHeight // it appears in place, without a run from the top
        el.classList.add('is-on')
      }
    }
    place()
    const ro = new ResizeObserver(place)
    ro.observe(box)
    box.querySelectorAll('.side-link').forEach((x) => ro.observe(x))
    return () => ro.disconnect()
  }, [pathname])

  // A new page starts from its top; what opens over a page or beside a list keeps the place.
  const page = pathname.replace(/^(\/infra\/nodes)\/.*/, '$1').replace(/^\/rulesets\/(?!new$)[^/]+$/, '/rulesets')
  useLayoutEffect(() => {
    window.scrollTo(0, 0)
  }, [page])
  useEffect(() => setMenu(false), [pathname])
  const same = useCallback(() => setEpoch((n) => n + 1), [])

  return (
    <div className="app">
      <header className="topbar">
        <button type="button" className="btn btn-ghost btn-icon" aria-label="Меню" aria-expanded={menu} onClick={() => setMenu(true)}>
          <IconMenu2 size={21} />
          <Badge />
        </button>
        <Link to="/" className="brand" aria-label="MRSmith, на главную">
          <AnvilMark size={24} />
          <span>MRSmith</span>
        </Link>
        <button type="button" className="btn btn-ghost btn-icon" aria-label="Поиск" onClick={() => setFinding(true)}>
          <IconSearch size={20} />
        </button>
      </header>
      <div className={menu ? 'side-scrim is-in' : 'side-scrim'} onClick={() => setMenu(false)} aria-hidden />
      <aside className={menu ? 'side is-in' : 'side'} ref={side}>
        <i className="side-pill" ref={pill} aria-hidden />
        <Link to="/" className="brand" aria-label="MRSmith, на главную">
          <AnvilMark size={25} />
          <span>MRSmith</span>
        </Link>
        <button type="button" className="side-find" onClick={() => setFinding(true)} data-tip="Поиск">
          <IconSearch size={17} aria-hidden />
          <span>Поиск</span>
          <kbd>{MAC ? '⌘ K' : 'Ctrl K'}</kbd>
        </button>
        <nav aria-label="Разделы">
          <SideLink s={HOME} end>
            <Badge />
          </SideLink>
          <div className="side-group">
            <h2>Серверы</h2>
            {SERVERS.map((s) => (
              <SideLink key={s.to} s={s}>
                {s.to === '/infra/nodes' && !!now?.nodes && (
                  <em className="side-count" style={{ fontStyle: 'normal' }}>
                    {now.online + (now.waiting || 0) < now.nodes ? `${now.online} из ${now.nodes}` : now.nodes}
                  </em>
                )}
                {s.to === '/infra/xray' && ru && <i className="side-alert" role="img" aria-label="Клиенты ходили на российские адреса" title="Клиенты ходили на российские адреса" />}
              </SideLink>
            ))}
          </div>
          <div className="side-group">
            <h2>Правила</h2>
            {RULES.map((s) => (
              <SideLink key={s.to} s={s}>
                {s.to === '/rulesets' && !!now?.rulesets && (
                  <em className="side-count" style={{ fontStyle: 'normal' }}>
                    {fmtNum(now.rulesets)}
                  </em>
                )}
              </SideLink>
            ))}
          </div>
        </nav>
        <Jobs />
        <div className="side-foot">
          <SideLink s={SETTINGS} />
          <div className="side-who">
            <span className="truncate">
              {me?.user.username}
              <small>версия {me?.version}</small>
            </span>
            <a href={REPO} target="_blank" rel="noopener noreferrer" className="btn btn-ghost btn-sm btn-icon" title="MRSmith на GitHub" aria-label="MRSmith на GitHub">
              <IconBrandGithub size={17} stroke={1.7} />
            </a>
            <button type="button" className="btn btn-ghost btn-sm btn-icon" onClick={() => void logout()} title="Выйти" aria-label="Выйти">
              <IconLogout size={17} stroke={1.7} />
            </button>
          </div>
        </div>
      </aside>
      <main className="main" id="main">
        <div key={`${page}#${epoch}`} className="page">
          <Outlet />
        </div>
      </main>
      <Finder open={finding} onClose={() => setFinding(false)} onSame={same} />
    </div>
  )
}
