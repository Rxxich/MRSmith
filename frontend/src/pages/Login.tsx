import { type FormEvent, useState } from 'react'
import { IconArrowLeft, IconLogin } from '@tabler/icons-react'
import { useAuth } from '../app/auth'
import { AnvilMark } from '../app/Shell'
import { ApiError, errorText } from '../lib/api'
import { useTitle } from '../lib/hooks'
import { Button, Field, Input, Notice } from '../ui/core'

export function Login() {
  useTitle('Вход')
  const { login } = useAuth()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  // The second step: a code from the app, when sign-in codes are on.
  const [needCode, setNeedCode] = useState(false)
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await login(username.trim(), password, needCode ? code : '')
    } catch (err) {
      const kind = err instanceof ApiError ? err.body?.code : undefined
      if (kind === 'totp_required') {
        setNeedCode(true)
      } else if (kind === 'totp_bad') {
        setError(errorText(err))
        setCode('')
      } else {
        setError(errorText(err))
        setPassword('')
        setNeedCode(false)
        setCode('')
      }
    } finally {
      setBusy(false)
    }
  }

  const back = () => {
    setNeedCode(false)
    setCode('')
    setPassword('')
    setError('')
  }

  return (
    <div className="login">
      <form className="login-card" onSubmit={submit}>
        <div className="temper" aria-hidden />
        <div className="login-body">
          <div className="login-mark">
            <AnvilMark size={38} />
            <h1>
              MR<span>S</span>mith
            </h1>
          </div>
          <p className="login-lead">Наборы правил для mihomo: сборка, конвертация и хранение файлов.</p>
          {error && <Notice tone="error">{error}</Notice>}
          {needCode ? (
            <>
              <Field label="Код из приложения" hint="6 цифр из приложения-аутентификатора. Нет телефона — введите резервный код.">
                {(id) => (
                  <Input
                    id={id}
                    mono
                    autoComplete="one-time-code"
                    inputMode="numeric"
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    required
                    autoFocus
                    maxLength={20}
                  />
                )}
              </Field>
              <Button type="submit" variant="primary" busy={busy} icon={<IconLogin size={17} />}>
                Войти
              </Button>
              <Button variant="ghost" icon={<IconArrowLeft size={16} />} onClick={back}>
                Другой логин
              </Button>
            </>
          ) : (
            <>
              <Field label="Логин">
                {(id) => <Input id={id} autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />}
              </Field>
              <Field label="Пароль">
                {(id) => (
                  <Input
                    id={id}
                    type="password"
                    autoComplete="current-password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    required
                  />
                )}
              </Field>
              <Button type="submit" variant="primary" busy={busy} icon={<IconLogin size={17} />}>
                Войти
              </Button>
            </>
          )}
        </div>
      </form>
    </div>
  )
}
