import { Link, NavLink, Outlet, useLocation } from 'react-router-dom'
import {
  IconAdjustments,
  IconArrowsExchange,
  IconCertificate,
  IconBox,
  IconBrandGithub,
  IconDownload,
  IconLayoutDashboard,
  IconListDetails,
  IconLogout,
  IconServer2,
  IconShieldLock,
  IconFileSearch,
  IconSettings,
  IconStethoscope,
  IconWorld,
  IconShieldCheck,
} from '@tabler/icons-react'
import { Notice } from '../ui/core'
import { useRussian } from '../lib/russian'
import { useAuth } from './auth'

export function AnvilMark({ size = 26 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 32 32" aria-hidden>
      <path d="M3 10h20c0 3.6-2.7 6.1-6.3 6.6V19h3v3.5H9.3V19h3v-2.4C7.6 16 4.6 13.6 3 10Z" fill="var(--straw)" />
      <path d="M23 10h6c-.8 2-2.8 3.2-6.2 3.4.2-1.1.2-2.2.2-3.4Z" fill="var(--straw)" opacity=".65" />
      <rect x="7" y="24.5" width="15.3" height="2.5" rx="1" fill="var(--bronze)" />
    </svg>
  )
}

const RULES_NAV = [
  { to: '/', label: 'Обзор', icon: IconLayoutDashboard, end: true },
  { to: '/rulesets', label: 'Наборы правил', icon: IconListDetails },
  { to: '/convert', label: 'Конвертер', icon: IconArrowsExchange },
  { to: '/audit', label: 'Аудит', icon: IconStethoscope },
  { to: '/storage', label: 'Хранилище', icon: IconBox },
]

/** The second part of the panel, the server manager: servers with the agent. */
const INFRA_NAV = [
  { to: '/infra/nodes', label: 'Ноды', icon: IconServer2, end: false },
  { to: '/infra/map', label: 'Карта', icon: IconWorld, end: false },
  { to: '/infra/certs', label: 'Сертификаты', icon: IconCertificate, end: false },
  { to: '/infra/xray', label: 'Логи Xray', icon: IconFileSearch, end: false },
  { to: '/infra/security', label: 'Безопасность', icon: IconShieldLock, end: false },
  { to: '/infra/protect', label: 'Защита', icon: IconShieldCheck, end: false },
  { to: '/infra/settings', label: 'Настройки нод', icon: IconAdjustments, end: false },
]

const REPO = 'https://github.com/Rxxich/MRSmith'

export function Shell() {
  const { me, logout } = useAuth()
  const infra = useLocation().pathname.startsWith('/infra')
  const NAV = infra ? INFRA_NAV : RULES_NAV
  const russian = (useRussian()?.report?.conns || 0) > 0
  return (
    <div className="shell">
      <aside className="sidebar">
        <NavLink to="/" className="brand" aria-label="MRSmith — на главную">
          <AnvilMark />
          <span className="brand-name">
            MR<span>S</span>mith
          </span>
        </NavLink>
        <nav className="area-switch" aria-label="Часть панели">
          <Link to="/" aria-current={infra ? undefined : 'true'} title="Правила и файлы для mihomo">
            <IconListDetails size={16} stroke={1.8} aria-hidden />
            <span>Правила</span>
          </Link>
          <Link to="/infra/nodes" aria-current={infra ? 'true' : undefined} title="Менеджер серверов: ноды с агентом MRSmith">
            <IconServer2 size={16} stroke={1.8} aria-hidden />
            <span>Менеджер</span>
            {!infra && russian && <i className="nav-alert" role="img" aria-label="Клиенты ходили на российские адреса" title="Клиенты ходили на российские адреса" />}
          </Link>
        </nav>
        <nav className="nav" aria-label="Разделы">
          {NAV.map(({ to, label, icon: Icon, end }) => (
            <NavLink key={to} to={to} end={end} title={label} viewTransition>
              <Icon size={18} stroke={1.7} aria-hidden />
              <span>{label}</span>
              {to === '/infra/xray' && russian && (
                <i className="nav-alert" role="img" aria-label="Клиенты ходили на российские адреса" title="Клиенты ходили на российские адреса" />
              )}
            </NavLink>
          ))}
        </nav>
        <div className="sidebar-foot">
          {!infra && (
            <nav className="nav" aria-label="Журнал">
              <NavLink to="/downloads" title="Загрузки: кто скачивал файлы по ссылкам">
                <IconDownload size={18} stroke={1.7} aria-hidden />
                <span>Загрузки</span>
              </NavLink>
            </nav>
          )}
          <div className="foot-row">
            <nav className="nav" aria-label="Аккаунт">
              <NavLink to="/settings" title="Настройки">
                <IconSettings size={18} stroke={1.7} aria-hidden />
                <span>Настройки</span>
              </NavLink>
            </nav>
            <a href={REPO} target="_blank" rel="noopener noreferrer" className="repo-link" title="MRSmith на GitHub" aria-label="MRSmith на GitHub">
              <IconBrandGithub size={18} stroke={1.7} aria-hidden />
            </a>
          </div>
          <div className="who">
            <span className="truncate">
              {me?.user.username}
              <small className="who-version">v{me?.version}</small>
            </span>
            <button type="button" className="btn btn-ghost btn-sm btn-icon" onClick={() => void logout()} title="Выйти" aria-label="Выйти">
              <IconLogout size={16} />
            </button>
          </div>
        </div>
      </aside>
      <main className="main" id="main">
        {me?.user.mustChangePassword && (
          <div className="banner">
            <Notice tone="warn">
              Вы вошли с паролем, сгенерированным при установке. <Link to="/settings">Смените пароль</Link> — и, если хотите, логин.
            </Notice>
          </div>
        )}
        <Outlet />
      </main>
    </div>
  )
}
