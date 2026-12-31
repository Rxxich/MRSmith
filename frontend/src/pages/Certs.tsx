import { type FormEvent, useEffect, useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { IconCertificate, IconKey, IconPlus, IconTrash, IconWorldWww } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count, dateTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { Cert, CertInput, CertSettings, CertsPage, DNSAccount, DNSProvider, NodeList, NodeView } from '../lib/types'
import { Button, Empty, Field, Input, Loading, Notice, Select, Switch, Textarea } from '../ui/core'
import { Modal, useOverlay } from '../ui/overlay'
import { useListMotion } from '../ui/motion'

const NODES: [string, string, string] = ['нода', 'ноды', 'нод']

export function daysLeft(iso?: string): number {
  if (!iso) return 0
  return Math.floor((new Date(iso).getTime() - Date.now()) / 86400e3)
}

/** One short line about the state of a certificate. */
export function CertState({ c }: { c: Cert }) {
  switch (c.status) {
    case 'issuing':
      return (
        <span className="cert-state">
          <span className="dot dot-pending" aria-hidden />
          {c.step || 'Выпускается'}…
        </span>
      )
    case 'pending':
      return (
        <span className="cert-state">
          <span className="dot dot-pending" aria-hidden />
          Ждёт выпуска
        </span>
      )
    case 'expired':
      return (
        <span className="cert-state text-error">
          <span className="dot dot-error" aria-hidden />
          Истёк {dateTime(c.issued?.notAfter)}
        </span>
      )
    case 'error':
      return (
        <span className="cert-state text-error">
          <span className="dot dot-error" aria-hidden />
          {c.issued ? `Не продлился, действует ещё ${count(daysLeft(c.issued.notAfter), ['день', 'дня', 'дней'])}` : 'Не выпустился'}
        </span>
      )
    default: {
      const d = daysLeft(c.issued?.notAfter)
      return (
        <span className="cert-state">
          <span className={`dot ${d < 7 ? 'dot-error' : 'dot-ok'}`} aria-hidden />
          До {new Date(c.issued!.notAfter).toLocaleDateString('ru', { day: 'numeric', month: 'short' })}, ещё {count(d, ['день', 'дня', 'дней'])}
          {c.issued?.staging && <span className="tag tag-muted">тестовый</span>}
        </span>
      )
    }
  }
}

function deploySummary(c: Cert): string {
  if (c.deploy.length === 0) return 'не раздаётся на ноды'
  const ok = c.deploy.filter((d) => d.state === 'ok').length
  const bad = c.deploy.filter((d) => d.state === 'error').length
  const nodes = new Set(c.deploy.map((d) => d.node)).size
  const places = c.deploy.length
  const where = nodes === places ? count(nodes, NODES) : `${count(nodes, NODES)}, ${count(places, ['место', 'места', 'мест'])}`
  const parts = [ok === places ? (places === 1 ? 'на месте' : 'везде на месте') : `${ok} из ${places} на месте`]
  if (bad) parts.push(`${bad} с ошибкой`)
  return `${where}: ${parts.join(', ')}`
}

export function Certs() {
  const certsRef = useListMotion<HTMLDivElement>()
  useTitle('Сертификаты')
  useNow()
  const page = useAsync(() => api.get<CertsPage>('certs'), [])
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const issuing = !!page.data?.certs.some((c) => c.status === 'issuing' || c.status === 'pending')
  useInterval(() => page.poll(), issuing ? 2000 : 30_000)
  const [form, setForm] = useState(false)
  const [addAccount, setAddAccount] = useState(false)
  const d = page.data

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <h1>Сертификаты</h1>
          <p>
            Let's Encrypt через DNS: панель сама создаёт TXT-записи, выпускает сертификаты (в том числе *.домен), продлевает их за треть срока до
            конца и раскладывает по нодам.
          </p>
        </div>
        <Button variant="primary" icon={<IconPlus size={17} />} disabled={!d || d.accounts.length === 0} onClick={() => setForm(true)}>
          Новый сертификат
        </Button>
      </div>
      {page.error && <Notice tone="error">{page.error.message}</Notice>}
      {!d ? (
        <Loading />
      ) : (
        <>
          {d.customCA && <Notice tone="warn">Сертификаты выпускает тестовый центр из MRSMITH_ACME_DIRECTORY, а не Let's Encrypt.</Notice>}
          {d.accounts.length === 0 ? (
            <section className="panel">
              <Empty
                icon={<IconKey size={30} />}
                title="Сначала дайте доступ к DNS"
                action={
                  <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setAddAccount(true)}>
                    Добавить DNS-доступ
                  </Button>
                }
              >
                Let's Encrypt проверяет, что домен ваш, по TXT-записи. Панель создаст её сама через API вашего DNS: Cloudflare, Gcore, Bunny.net,
                Timeweb Cloud, Reg.ru или Beget.
              </Empty>
            </section>
          ) : d.certs.length === 0 ? (
            <section className="panel">
              <Empty
                icon={<IconCertificate size={30} />}
                title="Сертификатов пока нет"
                action={
                  <Button variant="primary" icon={<IconPlus size={17} />} onClick={() => setForm(true)}>
                    Новый сертификат
                  </Button>
                }
              >
                Укажите домены, например example.com и *.example.com, и отметьте ноды, куда его положить.
              </Empty>
            </section>
          ) : (
            <section className="panel">
              <div className="cert-list" ref={certsRef}>
                {d.certs.map((c) => (
                  <Link key={c.id} to={`/infra/certs/${c.id}`} className="cert-row">
                    <div className="truncate">
                      <div className="truncate">
                        <b>{c.name}</b>
                      </div>
                      <div className="small muted truncate mono">{c.domains.join(', ')}</div>
                    </div>
                    <CertState c={c} />
                    <span className="small muted">{deploySummary(c)}</span>
                  </Link>
                ))}
              </div>
            </section>
          )}
          <div className="grid-2">
            <AccountsPanel accounts={d.accounts} onAdd={() => setAddAccount(true)} onChanged={() => void page.reload()} />
            <SettingsPanel settings={d.settings} onSaved={(st) => page.setData({ ...d, settings: st })} />
          </div>
        </>
      )}
      {d && (
        <CertForm
          open={form}
          onClose={() => setForm(false)}
          accounts={d.accounts}
          nodes={nodes.data?.nodes || []}
          staging={d.settings.staging}
          onSaved={() => {
            setForm(false)
            void page.reload()
          }}
        />
      )}
      {d && (
        <AccountForm
          open={addAccount}
          providers={d.providers}
          onClose={() => setAddAccount(false)}
          onSaved={() => {
            setAddAccount(false)
            void page.reload()
          }}
        />
      )}
    </div>
  )
}

function AccountsPanel({ accounts, onAdd, onChanged }: { accounts: DNSAccount[]; onAdd: () => void; onChanged: () => void }) {
  const { toast, confirm } = useOverlay()
  const remove = async (a: DNSAccount) => {
    const ok = await confirm({ title: `Удалить «${a.name}»?`, body: 'Панель забудет ключ доступа к этому DNS.', confirm: 'Удалить', danger: true })
    if (!ok) return
    try {
      await api.del(`certs/accounts/${a.id}`)
      onChanged()
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>DNS-доступы</h2>
          <p>Ключи API, которыми панель создаёт TXT-записи</p>
        </div>
        <Button size="sm" icon={<IconPlus size={15} />} onClick={onAdd}>
          Добавить
        </Button>
      </div>
      {accounts.length === 0 ? (
        <div className="panel-body small muted">Пока нет.</div>
      ) : (
        <div className="dns-list">
          {accounts.map((a) => (
            <div key={a.id} className="dns-row">
              <IconWorldWww size={17} className="muted" aria-hidden />
              <div className="grow truncate">
                <div className="truncate">
                  <b>{a.name}</b> <span className="small muted">{a.providerName}</span>
                </div>
                <div className="small muted">
                  {a.hint && <span className="mono">{a.hint} · </span>}
                  {a.certs ? count(a.certs, ['сертификат', 'сертификата', 'сертификатов']) : 'не используется'}
                </div>
              </div>
              <Button size="sm" variant="ghost" iconOnly icon={<IconTrash size={15} />} title="Удалить" aria-label={`Удалить ${a.name}`} onClick={() => void remove(a)} />
            </div>
          ))}
        </div>
      )}
      <div className="panel-body small muted">Ключи хранятся в базе панели в зашифрованном виде. В бэкап они попадают, только если на него задан пароль.</div>
    </section>
  )
}

function SettingsPanel({ settings, onSaved }: { settings: CertSettings; onSaved: (s: CertSettings) => void }) {
  const { toast } = useOverlay()
  const [email, setEmail] = useState(settings.email)
  const [busy, setBusy] = useState(false)
  const save = async (next: CertSettings) => {
    setBusy(true)
    try {
      onSaved(await api.put<CertSettings>('certs/settings', next))
      toast('Сохранено')
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setBusy(false)
    }
  }
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Let's Encrypt</h2>
          <p>Аккаунт, от имени которого выпускаются сертификаты</p>
        </div>
      </div>
      <form
        className="panel-body stack"
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          void save({ ...settings, email })
        }}
      >
        <Field label="Почта (необязательно)" hint="Let's Encrypt пишет на неё только о важных изменениях сервиса. О сроках сертификатов сообщит сама панель в Telegram.">
          {(id) => (
            <div className="row-flex">
              <Input id={id} type="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="admin@example.com" className="input grow" />
              <Button type="submit" busy={busy} disabled={email === settings.email}>
                Сохранить
              </Button>
            </div>
          )}
        </Field>
        <Switch
          checked={settings.staging}
          onChange={(v) => void save({ ...settings, email, staging: v })}
          disabled={busy}
          label="Тестовый режим"
          hint="Сертификаты от тестового Let's Encrypt: браузеры им не доверяют, зато нет лимитов. Удобно, чтобы проверить DNS-доступ и раздачу на ноды. Выключите, и следующий выпуск будет настоящим."
        />
      </form>
    </section>
  )
}

/** The places a node offers for certificates, from its agent. */
function targetsOf(n: NodeView) {
  return n.info.targets?.length ? n.info.targets : []
}

interface CertFormProps {
  open: boolean
  onClose: () => void
  accounts: DNSAccount[]
  nodes: NodeView[]
  staging: boolean
  cert?: Cert
  onSaved: (c: Cert) => void
}

export function CertForm({ open, onClose, accounts, nodes, staging, cert, onSaved }: CertFormProps) {
  const nav = useNavigate()
  const [domains, setDomains] = useState('')
  const [account, setAccount] = useState('')
  const [keyType, setKeyType] = useState('ec256')
  const [name, setName] = useState('')
  // node → the places on it
  const [deploy, setDeploy] = useState<Record<string, string[]>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!open) return
    setDomains(cert ? cert.domains.join('\n') : '')
    setAccount(cert?.account || accounts[0]?.id || '')
    setKeyType(cert?.keyType || 'ec256')
    setName(cert?.name || '')
    const init: Record<string, string[]> = {}
    for (const d of cert?.deploy || []) init[d.node] = [...(init[d.node] || []), d.target]
    setDeploy(init)
    setError('')
    // the form is filled once, when it opens
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  const list = domains.split(/[\s,;]+/).filter(Boolean)
  // "example.com" alone: offer the wildcard too, and the other way round.
  const suggest = useMemo(() => {
    const out: string[] = []
    for (const d of list) {
      const twin = d.startsWith('*.') ? d.slice(2) : `*.${d}`
      if (!list.includes(twin) && !out.includes(twin) && d.includes('.')) out.push(twin)
    }
    return out.slice(0, 3)
  }, [list])

  const toggle = (n: NodeView, on: boolean) => {
    setDeploy((d) => {
      const next = { ...d }
      if (on) {
        const ts = targetsOf(n)
        next[n.id] = [(ts.find((t) => t.name === 'remnanode' && t.ready) || ts.find((t) => t.ready) || ts[0])?.name || 'files']
      } else delete next[n.id]
      return next
    })
  }

  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    const body: CertInput = {
      name,
      domains: list,
      account,
      keyType,
      deploy: Object.entries(deploy).flatMap(([node, targets]) => targets.map((target) => ({ node, target }))),
    }
    try {
      const saved = cert ? await api.put<Cert>(`certs/${cert.id}`, body) : await api.post<Cert>('certs', body)
      onSaved(saved)
      if (!cert) nav(`/infra/certs/${saved.id}`)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      wide
      title={cert ? `Сертификат ${cert.name}` : 'Новый сертификат'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} disabled={list.length === 0 || !account} onClick={save}>
            {cert ? 'Сохранить' : 'Выпустить'}
          </Button>
        </>
      }
    >
      <form className="stack" onSubmit={save}>
        {error && <Notice tone="error">{error}</Notice>}
        <Field label="Домены" hint="По одному в строке или через пробел. *.example.com покрывает все поддомены первого уровня, но не сам example.com.">
          {(id) => <Textarea id={id} className="textarea mono" rows={3} value={domains} onChange={(e) => setDomains(e.target.value)} placeholder={'example.com\n*.example.com'} />}
        </Field>
        {suggest.length > 0 && (
          <div className="row-flex small">
            <span className="muted">Добавить:</span>
            {suggest.map((s) => (
              <button key={s} type="button" className="copy-chip" onClick={() => setDomains((v) => `${v.trimEnd()}\n${s}`)}>
                + {s}
              </button>
            ))}
          </div>
        )}
        <div className="form-grid">
          <Field label="DNS-доступ" hint="Где обслуживается домен">
            {(id) => (
              <Select id={id} value={account} onChange={(e) => setAccount(e.target.value)}>
                {accounts.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.name} ({a.providerName})
                  </option>
                ))}
              </Select>
            )}
          </Field>
          <Field label="Тип ключа" hint="EC быстрее и короче; RSA — для очень старых клиентов">
            {(id) => (
              <Select id={id} value={keyType} onChange={(e) => setKeyType(e.target.value)}>
                <option value="ec256">EC P-256</option>
                <option value="rsa2048">RSA 2048</option>
              </Select>
            )}
          </Field>
        </div>
        <Field label="Имя" hint="Папка сертификата на нодах. Пусто — по первому домену.">
          {(id) => <Input id={id} mono value={name} onChange={(e) => setName(e.target.value.toLowerCase())} placeholder={list[0]?.replace(/^\*\./, '') || 'example.com'} />}
        </Field>
        <div className="field">
          <span className="field-label">Куда положить</span>
          {nodes.length === 0 ? (
            <span className="small muted">
              Нод пока нет. Сертификат можно выпустить и без них, а ноды отметить позже. <Link to="/infra/nodes">Добавить ноду</Link>
            </span>
          ) : (
            <div className="cert-nodes">
              {nodes.map((n) => {
                const ts = targetsOf(n)
                const on = n.id in deploy
                const chosen = deploy[n.id] || []
                const pick = (t: string, v: boolean) =>
                  setDeploy((d) => {
                    const cur = (d[n.id] || []).filter((x) => x !== t)
                    const next = { ...d, [n.id]: v ? [...cur, t] : cur }
                    if (next[n.id].length === 0) delete next[n.id]
                    return next
                  })
                const certName = name || list[0]?.replace(/^\*\./, '') || '…'
                return (
                  <div key={n.id} className="cert-node">
                    <label className="row-flex">
                      <input type="checkbox" checked={on} onChange={(e) => toggle(n, e.target.checked)} />
                      <span className={`dot ${n.online ? 'dot-ok' : 'dot-error'}`} aria-hidden />
                      <b>{n.name}</b>
                    </label>
                    {on && (
                      <div className="cert-targets">
                        {(ts.length ? ts : [{ name: 'files', title: 'Только файлы', path: '/etc/mrsmith-agent/certs/{name}/', ready: true, note: '' }]).map((t) => (
                          <label key={t.name} className={`cert-target${t.ready || chosen.includes(t.name) ? '' : ' cert-target-off'}`}>
                            <input
                              type="checkbox"
                              checked={chosen.includes(t.name)}
                              disabled={!t.ready && !chosen.includes(t.name)}
                              onChange={(e) => pick(t.name, e.target.checked)}
                            />
                            <span>
                              <b>{t.title}</b>
                              <span className={`small ${t.ready ? 'muted' : 'text-error'}`}>
                                {' '}
                                <span className="mono">{t.path.replace('{name}', certName)}</span>
                                {t.note ? ` · ${t.note}` : ''}
                              </span>
                            </span>
                          </label>
                        ))}
                      </div>
                    )}
                  </div>
                )
              })}
            </div>
          )}
        </div>
        {!cert && (
          <p className="small muted">
            {staging
              ? 'Включён тестовый режим: сертификат будет от тестового Let\'s Encrypt.'
              : 'Выпуская сертификат, вы принимаете условия Let\'s Encrypt (letsencrypt.org/repository).'}{' '}
            Обычно выпуск занимает 1–3 минуты: столько DNS нужно, чтобы разнести TXT-запись.
          </p>
        )}
      </form>
    </Modal>
  )
}

function AccountForm({ open, providers, onClose, onSaved }: { open: boolean; providers: DNSProvider[]; onClose: () => void; onSaved: () => void }) {
  const [provider, setProvider] = useState('cloudflare')
  const [name, setName] = useState('')
  const [creds, setCreds] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!open) return
    setProvider('cloudflare')
    setName('')
    setCreds({})
    setError('')
  }, [open])
  const p = providers.find((x) => x.id === provider)
  const save = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await api.post('certs/accounts', { name, provider, creds })
      onSaved()
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="DNS-доступ"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" busy={busy} onClick={save}>
            Сохранить
          </Button>
        </>
      }
    >
      <form className="stack" onSubmit={save}>
        {error && <Notice tone="error">{error}</Notice>}
        <Field label="DNS-провайдер">
          {(id) => (
            <Select id={id} value={provider} onChange={(e) => setProvider(e.target.value)}>
              {providers.map((x) => (
                <option key={x.id} value={x.id}>
                  {x.name}
                </option>
              ))}
            </Select>
          )}
        </Field>
        {p?.fields.map((f) => (
          <Field key={f.key} label={f.label} hint={f.hint}>
            {(id) =>
              f.multiline ? (
                <Textarea id={id} className="textarea mono" rows={4} value={creds[f.key] || ''} onChange={(e) => setCreds((c) => ({ ...c, [f.key]: e.target.value }))} />
              ) : (
                <Input
                  id={id}
                  mono
                  type={f.secret ? 'password' : 'text'}
                  autoComplete="off"
                  value={creds[f.key] || ''}
                  onChange={(e) => setCreds((c) => ({ ...c, [f.key]: e.target.value }))}
                />
              )
            }
          </Field>
        ))}
        <Field label="Название" hint="Чтобы отличать доступы, например «Cloudflare, основной аккаунт»">
          {(id) => <Input id={id} value={name} onChange={(e) => setName(e.target.value)} placeholder={p?.name} />}
        </Field>
      </form>
    </Modal>
  )
}

