import { useState } from 'react'
import { IconDownload, IconShieldLock } from '@tabler/icons-react'
import { useAuth, useMe } from '../app/auth'
import { api, errorText } from '../lib/api'
import { dateTime } from '../lib/format'
import { Button, CopyButton, Field, Input, Notice } from '../ui/core'
import { useOverlay } from '../ui/overlay'

interface Setup {
  secret: string
  uri: string
  qr: string
  size: number
}

/** Sign-in codes: asked only when signing in, never for actions. */
export function TOTPPanel() {
  const me = useMe()
  const { refresh } = useAuth()
  const { toast } = useOverlay()
  const [setup, setSetup] = useState<Setup | null>(null)
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [recovery, setRecovery] = useState<string[] | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const on = me.user.totp

  const act = async (fn: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try {
      await fn()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  const start = () => act(async () => setSetup(await api.post<Setup>('auth/totp/setup')))
  const confirm = () =>
    act(async () => {
      const res = await api.post<{ recovery: string[] }>('auth/totp/enable', { code })
      setRecovery(res.recovery)
      setSetup(null)
      setCode('')
      await refresh()
      toast('Вход по коду включён')
    })
  const disable = () =>
    act(async () => {
      await api.post('auth/totp/disable', { password })
      setPassword('')
      await refresh()
      toast('Вход по коду выключен')
    })
  const save = () => {
    const text = `MRSmith, резервные коды входа (${me.user.username}), ${dateTime(new Date().toISOString())}\nКаждый код срабатывает один раз.\n\n${recovery!.join('\n')}\n`
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
    a.download = 'mrsmith-recovery-codes.txt'
    a.click()
    URL.revokeObjectURL(a.href)
  }

  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>Вход по коду</h2>
          <p>{on ? `Включён · резервных кодов: ${me.user.recoveryLeft}` : 'Выключен'}</p>
        </div>
      </div>
      <div className="panel-body stack">
        {error && <Notice tone="error">{error}</Notice>}
        <p className="small muted">
          Кроме пароля при входе панель спросит 6 цифр из приложения на телефоне (Google Authenticator, Aegis, 2FAS, Bitwarden). Только при входе —
          действия в панели код не спрашивают. Потеряли телефон: резервный код или <span className="mono">mrsmith reset-password</span> на сервере.
        </p>
        {recovery && (
          <Notice tone="warn">
            <div className="stack-s">
              <b>Резервные коды — сохраните их сейчас, больше они не покажутся.</b>
              <span>Каждый срабатывает один раз вместо кода из приложения.</span>
              <div className="totp-codes mono">
                {recovery.map((c) => (
                  <span key={c}>{c}</span>
                ))}
              </div>
              <div className="row-flex">
                <Button size="sm" icon={<IconDownload size={15} />} onClick={save}>
                  Скачать .txt
                </Button>
                <CopyButton text={recovery.join('\n')} label="Скопировать" />
                <Button size="sm" variant="ghost" onClick={() => setRecovery(null)}>
                  Я сохранил
                </Button>
              </div>
            </div>
          </Notice>
        )}
        {!on && !setup && (
          <div>
            <Button icon={<IconShieldLock size={16} />} busy={busy} onClick={start}>
              Включить
            </Button>
          </div>
        )}
        {!on && setup && (
          <div className="totp-setup">
            <svg className="totp-qr" viewBox={`-4 -4 ${setup.size + 8} ${setup.size + 8}`} role="img" aria-label="QR-код для приложения">
              <rect x="-4" y="-4" width={setup.size + 8} height={setup.size + 8} fill="#fff" />
              <path d={setup.qr} fill="#000" shapeRendering="crispEdges" />
            </svg>
            <div className="stack-s">
              <span className="small">Отсканируйте QR-код приложением или введите ключ вручную:</span>
              <span className="mono totp-secret">{setup.secret.replace(/(.{4})/g, '$1 ').trim()}</span>
              <Field label="Код из приложения">
                {(id) => (
                  <Input
                    id={id}
                    mono
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={8}
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                  />
                )}
              </Field>
              <div className="row-flex">
                <Button variant="primary" busy={busy} disabled={code.trim().length < 6} onClick={confirm}>
                  Подтвердить
                </Button>
                <Button variant="ghost" onClick={() => setSetup(null)}>
                  Отмена
                </Button>
              </div>
            </div>
          </div>
        )}
        {on && (
          <div className="row-flex totp-off">
            <Input
              type="password"
              autoComplete="current-password"
              placeholder="Пароль, чтобы выключить"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
            <Button variant="danger" busy={busy} disabled={!password} onClick={disable}>
              Выключить
            </Button>
          </div>
        )}
      </div>
    </section>
  )
}
