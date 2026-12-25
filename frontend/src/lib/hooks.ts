import { useCallback, useEffect, useRef, useState } from 'react'

export interface AsyncState<T> {
  data: T | undefined
  error: Error | undefined
  loading: boolean
  reload: () => Promise<void>
  /** The same on a timer: waits for the answer that is on its way instead of starting over. */
  poll: () => void
  setData: (v: T | undefined | ((prev: T | undefined) => T | undefined)) => void
}

/** Runs an async loader on mount and whenever deps change. */
export function useAsync<T>(load: () => Promise<T>, deps: unknown[]): AsyncState<T> {
  const [data, setData] = useState<T>()
  const [error, setError] = useState<Error>()
  const [loading, setLoading] = useState(true)
  const seq = useRef(0)
  const running = useRef(false)
  const loader = useRef(load)
  loader.current = load

  const reload = useCallback(async () => {
    const my = ++seq.current
    running.current = true
    setLoading(true)
    try {
      const v = await loader.current()
      if (my === seq.current) {
        setData(v)
        setError(undefined)
      }
    } catch (e) {
      if (my === seq.current) setError(e as Error)
    } finally {
      if (my === seq.current) {
        running.current = false
        setLoading(false)
      }
    }
  }, [])
  // On a slow line answers may take longer than the pause between them: asked
  // anew each time, none would ever be the last one, and the page would stand still.
  const poll = useCallback(() => {
    if (!running.current) void reload()
  }, [reload])

  useEffect(() => {
    void reload()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, deps)

  return { data, error, loading, reload, poll, setData }
}

/** Calls fn every `ms` while `active` is true. Nobody looks at a hidden tab: it catches up when shown. */
export function useInterval(fn: () => void, ms: number, active = true) {
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => {
    if (!active) return
    let missed = false
    const id = window.setInterval(() => {
      if (document.hidden) missed = true
      else ref.current()
    }, ms)
    const shown = () => {
      if (document.hidden || !missed) return
      missed = false
      ref.current()
    }
    document.addEventListener('visibilitychange', shown)
    return () => {
      window.clearInterval(id)
      document.removeEventListener('visibilitychange', shown)
    }
  }, [ms, active])
}

/** Re-renders periodically so relative times ("5 минут назад") stay fresh. */
export function useNow(ms = 30_000) {
  const [, setTick] = useState(0)
  useInterval(() => setTick((t) => t + 1), ms)
}

/** A choice from a list that is remembered in this browser. */
export function useKept<T extends string>(name: string, choices: readonly T[], usual: T): [T, (v: T) => void] {
  const key = `mrsmith.${name}`
  const [value, setValue] = useState<T>(() => {
    try {
      const v = localStorage.getItem(key) as T
      return choices.includes(v) ? v : usual
    } catch {
      return usual
    }
  })
  return [
    value,
    (v) => {
      setValue(v)
      try {
        localStorage.setItem(key, v)
      } catch {
        /* private window: for this visit only */
      }
    },
  ]
}

export function useDebounced<T>(value: T, ms = 250): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const id = window.setTimeout(() => setV(value), ms)
    return () => window.clearTimeout(id)
  }, [value, ms])
  return v
}

export function useTitle(title: string) {
  useEffect(() => {
    document.title = title ? `${title} — MRSmith` : 'MRSmith'
  }, [title])
}
