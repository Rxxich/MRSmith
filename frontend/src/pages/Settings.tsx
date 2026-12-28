import { type FormEvent, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { IconArchive, IconBrandTelegram, IconDeviceDesktop, IconInfoCircle, IconKey, IconLogout, IconSend, IconServer2, IconWorld } from '@tabler/icons-react'
import { useAuth, useMe } from '../app/auth'
import { REPO } from '../app/sections'
import { api, errorText } from '../lib/api'
import { count, dateTime, describeBrowser, fmtBytes, publicBase, relTime } from '../lib/format'
import { useAsync, useTitle } from '../lib/hooks'
import type { Integrations, ProxyInfo, SessionInfo } from '../lib/types'
import { Button, Field, Input, Loading, Notice, Switch, type TabItem, Tabs } from '../ui/core'
import { useOverlay } from '../ui/overlay'
import { BackupsPanel } from './Backups'
import { IPInfoPanel } from '../ui/ipinfo'
import { Pager, usePages } from '../ui/pager'
import { RemnawaveSettings } from './NodeSettings'
import { TOTPPanel } from './TOTPPanel'

type Tab = 'access' | 'nodes' | 'notify' | 'ip' | 'backup' | 'server'
const TABS: TabItem<Tab>[] = [
  { value: 'access', label: 'Вход', icon: <IconKey size={17} /> },
  { value: 'nodes', label: 'Ноды', icon: <IconServer2 size={17} /> },
  { value: 'notify', label: 'GitHub и Telegram', icon: <IconBrandTelegram size={17} /> },
  { value: 'ip', label: 'Сведения об IP', icon: <IconWorld size={17} /> },
  { value: 'backup', label: 'Бэкапы', icon: <IconArchive size={17} /> },
  { value: 'server', label: 'О панели', icon: <IconInfoCircle size={17} /> },
]

export function Settings() {
  useTitle('Настройки')
  const [params, setParams] = useSearchParams()
  const asked = params.get('tab')
  const tab = TABS.find((x) => x.value === asked)?.value || 'access'
  return (
    <>
      <div className="page-head">
        <h1>Настройки</h1>
      </div>
      <Tabs label="Разделы настроек" value={tab} items={TABS} onChange={(t) => setParams(t === 'access' ? {} : { tab: t }, { replace: true })} />
      <div key={tab} className="stack page-in">
        {tab === 'access' && (
          <>
            <div className="grid-2 grid-even">
              <PasswordForm />
              <div className="stack">
                <TOTPPanel />
                <UsernameForm />
              </div>
            </div>
            <Sessions />
          </>
        )}
        {tab === 'nodes' && <RemnawaveSettings />}
        {tab === 'notify' && (
          <div className="page-narrow">
            <IntegrationsPanel />
          </div>
        )}
        {tab === 'ip' && (
          <div className="page-narrow">
            <IPInfoPanel />
          </div>
        )}
        {tab === 'backup' && <BackupsPanel />}
        {tab === 'server' && (
          <div className="page-narrow">
            <ServerPanel />
          </div>
        )}
      </div>
    </>
  )
}

function ServerPanel() {
  const me = useMe()
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>MRSmith {me.version}</h2>
          <p>
            <a href={`${REPO}/blob/main/CHANGELOG.md`} target="_blank" rel="noopener noreferrer">
              Что изменилось в версиях
            </a>
          </p>
        </div>
      </div>
      <div className="panel-body">
        <dl className="facts">
          <dt>Адрес ссылок</dt>
          <dd className="mono truncate">{publicBase(me)}</dd>
          <dt>Путь панели</dt>
          <dd className="mono">{me.panelPath}</dd>
          <dt>Лимит загрузки файла</dt>
          <dd>{fmtBytes(me.limits.maxUpload)}</dd>
          <dt>Лимит скачивания источника</dt>
          <dd>{fmtBytes(me.limits.maxFetch)}</dd>
        </dl>
        <p className="small muted mt-s">Эти параметры задаются переменными окружения MRSMITH_* в docker-compose.</p>
      </div>
    </section>
  )
}

/** The events a message may tell of; the server knows which are on at first. */
const NOTICES: { title: string; items: { kind: string; label: string; hint?: string }[] }[] = [
  {
    title: 'Ноды',
    items: [
      { kind: 'offline', label: 'Нода не отвечает', hint: 'Через три минуты без связи и ещё раз, когда связь вернулась. Если об этом уже пишет Remnawave, можно выключить.' },
      { kind: 'attack', label: 'Атака на ноду', hint: 'Когда похоже на DDoS и когда он закончился. Об одной ноде не чаще раза в 15 минут.' },
      { kind: 'remnanode', label: 'Remnanode остановился', hint: 'И когда снова заработал.' },
      { kind: 'space', label: 'Заканчивается диск или память', hint: 'Диск ноды занят на 85% и ещё раз на 93%, память на 95%, или на диске панели мало места.' },
      { kind: 'protect', label: 'Не работает защита или CrowdSec' },
      { kind: 'clientban', label: 'Забанен адрес клиента', hint: 'С ID клиента и его адресом.' },
      { kind: 'clientlist', label: 'Адрес клиента в блок-листе', hint: 'Клиент стучится, а блок-лист его не пускает.' },
      { kind: 'russian', label: 'Клиенты ходят на российские адреса' },
      { kind: 'packages', label: 'Вышли обновления безопасности' },
    ],
  },
  {
    title: 'Панель',
    items: [
      { kind: 'login', label: 'Вход с нового адреса', hint: 'Адрес новый, если с него не входили последние 90 дней.' },
      { kind: 'backup', label: 'Бэкап не создался' },
      { kind: 'cert', label: 'Сертификат выпущен или не выпускается' },
    ],
  },
  {
    title: 'Наборы и зеркала',
    items: [
      { kind: 'changes', label: 'В наборе изменились правила', hint: 'Для наборов, где включено «Сообщать в Telegram».' },
      { kind: 'errors', label: 'Набор или зеркало не обновляется', hint: 'О наборе — когда не помогли повторы через 1, 5 и 10 минут. Ещё одно сообщение придёт, когда всё починится.' },
    ],
  },
]

function proxyText(p: ProxyInfo) {
  return `${p.url}${p.auth ? ' с логином' : ''}, ${p.remoteDns ? 'DNS на стороне прокси' : 'DNS на этом сервере'}`
}

function IntegrationsPanel() {
  const { toast } = useOverlay()
  const info = useAsync(() => api.get<Integrations>('integrations'), [])
  const [sending, setSending] = useState(false)
  const [error, setError] = useState('')
  const test = async () => {
    setError('')
    setSending(true)
    try {
      await api.post('integrations/telegram/test')
      toast('Сообщение отправлено, проверьте Telegram')
    } catch (e) {
      setError(errorText(e))
    } finally {
      setSending(false)
    }
  }
  const d = info.data
  const [saving, setSaving] = useState('')
  const setNotice = async (kind: string, enabled: boolean) => {
    if (!d) return
    setSaving(kind)
    try {
      const r = await api.put<{ notices: Record<string, boolean> }>('integrations/telegram/notices', { kind, enabled })
      info.setData({ ...d, notices: r.notices })
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setSaving('')
    }
  }
  const setSpare = async (enabled: boolean) => {
    if (!d) return
    setSaving('spare')
    try {
      const r = await api.put<{ spareOn: boolean }>('integrations/spare-proxy', { enabled })
      info.setData({ ...d, spareOn: r.spareOn })
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setSaving('')
    }
  }
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>GitHub и Telegram</h2>
          <p>Прокси для загрузок и уведомления в Telegram</p>
        </div>
      </div>
      {!d ? (
        <Loading />
      ) : (
        <>
          <div className="panel-body stack">
            {error && <Notice tone="error">{error}</Notice>}
            <dl className="facts">
              <dt>Загрузка с GitHub</dt>
              <dd className={d.githubProxy ? 'mono-soft' : 'muted'}>{d.githubProxy ? `через ${proxyText(d.githubProxy)}` : 'напрямую'}</dd>
              <dt>Telegram</dt>
              <dd className={d.telegram.enabled ? undefined : 'muted'}>
                {d.telegram.enabled ? `включён, ${count(d.telegram.chats, ['получатель', 'получателя', 'получателей'])}` : 'выключен'}
              </dd>
              {d.telegram.enabled && (
                <>
                  <dt>Связь с Telegram</dt>
                  <dd className={d.telegram.proxy ? 'mono-soft' : 'muted'}>{d.telegram.proxy ? `через ${proxyText(d.telegram.proxy)}` : 'напрямую'}</dd>
                </>
              )}
            </dl>
            <Switch
              checked={!!d.spareProxy && d.spareOn}
              onChange={(v) => void setSpare(v)}
              disabled={!d.spareProxy || saving === 'spare'}
              label="Автоматически переключаться на прокси, если файл не скачивается"
              hint={
                d.spareProxy
                  ? `Если сайт не отвечает или загрузка оборвалась, панель скачает файл через прокси из .env: ${d.spareProxy.url}. Касается блок-листов, баз IP, наборов, зеркал и всего, что берётся с GitHub.`
                  : 'Сначала задайте прокси в .env: TELEGRAM_PROXY или MRSMITH_GITHUB_PROXY.'
              }
            />
            <div className="notices">
              <h3>О чём сообщать</h3>
              {!d.telegram.enabled && <Notice>Уведомления заработают, когда вы зададите TELEGRAM_TOKEN и ADMIN_ID в .env.</Notice>}
              {NOTICES.map((g) => (
                <fieldset key={g.title}>
                  <legend>{g.title}</legend>
                  {g.items.map((n) => (
                    <Switch
                      key={n.kind}
                      checked={!!d.notices[n.kind]}
                      onChange={(v) => void setNotice(n.kind, v)}
                      disabled={saving === n.kind}
                      label={n.label}
                      hint={n.hint}
                    />
                  ))}
                </fieldset>
              ))}
            </div>
            <p className="small muted">
              Прокси и бот задаются в .env: MRSMITH_GITHUB_PROXY, TELEGRAM_TOKEN, ADMIN_ID и TELEGRAM_PROXY. Прокси указывается как socks5:// или socks5h://. После правки перезапустите контейнер.
            </p>
          </div>
          {d.telegram.enabled && (
            <div className="panel-foot">
              <Button variant="secondary" busy={sending} onClick={test} icon={<IconSend size={16} />}>
                Отправить проверочное сообщение
              </Button>
            </div>
          )}
        </>
      )}
    </section>
  )
}

function UsernameForm() {
  const me = useMe()
  const { refresh } = useAuth()
  const { toast } = useOverlay()
  const [username, setUsername] = useState(me.user.username)
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      await api.post('auth/username', { username: username.trim(), password })
      await refresh()
      toast('Логин изменён')
      setPassword('')
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="panel" onSubmit={submit}>
      <div className="panel-head">
        <div>
          <h2>Логин</h2>
          <p>При установке он генерируется случайно — можно заменить на свой</p>
        </div>
      </div>
      <div className="panel-body stack">
        {error && <Notice tone="error">{error}</Notice>}
        <Field label="Новый логин" hint="От 3 до 64 символов: латиница, цифры, точка, дефис, подчёркивание">
          {(id) => <Input id={id} autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required pattern="[a-zA-Z0-9._\-]{3,64}" />}
        </Field>
        <Field label="Текущий пароль">
          {(id) => <Input id={id} type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />}
        </Field>
      </div>
      <div className="panel-foot">
        <Button type="submit" variant="secondary" busy={busy} disabled={username.trim() === me.user.username}>
          Сменить логин
        </Button>
      </div>
    </form>
  )
}

function PasswordForm() {
  const me = useMe()
  const { refresh } = useAuth()
  const { toast } = useOverlay()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [repeat, setRepeat] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    if (next !== repeat) {
      setError('Новый пароль и повтор не совпадают')
      return
    }
    setBusy(true)
    try {
      await api.post('auth/password', { current, next })
      await refresh()
      toast('Пароль изменён, остальные сессии завершены')
      setCurrent('')
      setNext('')
      setRepeat('')
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="panel" onSubmit={submit}>
      <div className="panel-head">
        <div>
          <h2>Пароль</h2>
          <p>Последняя смена {relTime(me.user.passwordChangedAt)}</p>
        </div>
      </div>
      <div className="panel-body stack">
        {error && <Notice tone="error">{error}</Notice>}
        <input type="text" autoComplete="username" value={me.user.username} readOnly hidden />
        <Field label="Текущий пароль">
          {(id) => <Input id={id} type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} required />}
        </Field>
        <Field label="Новый пароль" hint="Не короче 10 символов. Удобнее всего — фраза из нескольких слов.">
          {(id) => <Input id={id} type="password" autoComplete="new-password" minLength={10} value={next} onChange={(e) => setNext(e.target.value)} required />}
        </Field>
        <Field label="Повторите новый пароль">
          {(id) => <Input id={id} type="password" autoComplete="new-password" minLength={10} value={repeat} onChange={(e) => setRepeat(e.target.value)} required />}
        </Field>
      </div>
      <div className="panel-foot">
        <Button type="submit" variant="primary" busy={busy} icon={<IconKey size={17} />}>
          Сменить пароль
        </Button>
      </div>
    </form>
  )
}

function Sessions() {
  const { toast } = useOverlay()
  const list = useAsync(() => api.get<SessionInfo[]>('auth/sessions'), [])
  const revoke = async (s: SessionInfo) => {
    try {
      await api.del(`auth/sessions/${s.id}`)
      toast('Сессия завершена')
      void list.reload()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  const pages = usePages('sessions', '')
  const all = useMemo(() => [...(list.data || [])].sort((a, b) => Number(b.current) - Number(a.current) || b.lastSeen.localeCompare(a.lastSeen)), [list.data])
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Активные сессии</h2>
          <p>Устройства, на которых выполнен вход</p>
        </div>
      </div>
      {!list.data ? (
        <Loading />
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Устройство</th>
                <th>IP</th>
                <th>Вход</th>
                <th>Активность</th>
                <th className="actions" />
              </tr>
            </thead>
            <tbody>
              {all.slice(pages.offset, pages.offset + pages.size).map((s) => (
                <tr key={s.id}>
                  <td>
                    <div className="name-cell">
                      <span className="file-icon">
                        <IconDeviceDesktop size={16} />
                      </span>
                      <span className="truncate" title={s.userAgent}>
                        {describeBrowser(s.userAgent)}
                      </span>
                      {s.current && <span className="tag tag-ok">эта сессия</span>}
                    </div>
                  </td>
                  <td className="mono">{s.ip}</td>
                  <td className="muted nowrap">{dateTime(s.createdAt)}</td>
                  <td className="muted nowrap">{relTime(s.lastSeen)}</td>
                  <td className="actions">
                    {!s.current && (
                      <Button size="sm" variant="ghost" icon={<IconLogout size={15} />} onClick={() => revoke(s)}>
                        Завершить
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Pager at={pages} total={all.length} />
    </section>
  )
}
