import { type ReactNode, createContext, useCallback, useContext, useEffect, useState } from 'react'
import { ApiError, api, setCsrf, setUnauthorizedHandler } from '../lib/api'
import { forgetShared } from '../lib/live'
import type { Me } from '../lib/types'

interface AuthState {
  me: Me | null
  ready: boolean
  /** The panel did not answer at all: not a reason to ask for the password. */
  offline: boolean
  login: (username: string, password: string, code?: string) => Promise<void>
  logout: () => Promise<void>
  refresh: () => Promise<void>
}

const AuthContext = createContext<AuthState | null>(null)

export function AuthProvider({ children }: { children: ReactNode }) {
  const [me, setMe] = useState<Me | null>(null)
  const [ready, setReady] = useState(false)
  const [offline, setOffline] = useState(false)

  const accept = useCallback((m: Me | null) => {
    setCsrf(m?.csrf || '')
    if (!m) forgetShared()
    setMe(m)
  }, [])

  useEffect(() => {
    setUnauthorizedHandler(() => accept(null))
    let timer = 0
    let gone = false
    const ask = async () => {
      let me: Me | null = null
      try {
        me = await api.get<Me>('auth/me')
      } catch (e) {
        // No link, or the proxy speaks for a panel that is restarting.
        if (e instanceof ApiError && (e.status === 0 || e.status >= 500)) {
          if (gone) return
          setOffline(true)
          timer = window.setTimeout(() => void ask(), 3000)
          return
        }
      }
      if (gone) return
      accept(me)
      setReady(true)
    }
    void ask()
    return () => {
      gone = true
      window.clearTimeout(timer)
    }
  }, [accept])

  const login = useCallback(
    async (username: string, password: string, code?: string) => {
      accept(await api.post<Me>('auth/login', { username, password, code: code || '' }))
    },
    [accept],
  )

  const refresh = useCallback(async () => {
    accept(await api.get<Me>('auth/me'))
  }, [accept])

  const logout = useCallback(async () => {
    try {
      await api.post('auth/logout')
    } finally {
      accept(null)
    }
  }, [accept])

  return <AuthContext.Provider value={{ me, ready, offline, login, logout, refresh }}>{children}</AuthContext.Provider>
}

export function useAuth(): AuthState {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('AuthProvider missing')
  return ctx
}

export function useMe(): Me {
  const { me } = useAuth()
  if (!me) throw new Error('not signed in')
  return me
}
