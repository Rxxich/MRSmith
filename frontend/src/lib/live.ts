import { useCallback, useEffect, useSyncExternalStore } from 'react'

export interface Shared<T> {
  data?: T
  error?: Error
}

const all = new Set<() => void>()

/** Forgets what every store holds: another person may sign in. */
export function forgetShared() {
  all.forEach((f) => f())
}

/**
 * One answer of the server for every part of the page that needs it: asked
 * for on a timer while someone looks at it, and kept between pages, so a
 * page opens with what is already known instead of a spinner.
 */
export function shared<T>(load: () => Promise<T>, every: number) {
  let state: Shared<T> = {}
  let at = 0
  let run: Promise<void> | null = null
  let timer = 0
  let seq = 0
  const subs = new Set<() => void>()
  const say = (next: Shared<T>) => {
    state = next
    subs.forEach((f) => f())
  }

  const reload = () => {
    // An answer asked for earlier says nothing about a change made since.
    const my = ++seq
    run = load()
      .then((data) => {
        if (my !== seq) return
        at = Date.now()
        say({ data })
      })
      .catch((e: Error) => {
        if (my !== seq) return
        at = Date.now()
        say({ data: state.data, error: e })
      })
      .finally(() => {
        if (my === seq) run = null
      })
    return run
  }
  const tick = () => {
    if (!document.hidden && !run && Date.now() - at >= every - 50) void reload()
  }
  const subscribe = (f: () => void) => {
    subs.add(f)
    if (subs.size === 1) {
      timer = window.setInterval(tick, Math.min(every, 5000))
      document.addEventListener('visibilitychange', tick)
      if (!run && Date.now() - at > Math.min(every, 3000)) void reload()
    }
    return () => {
      subs.delete(f)
      if (subs.size) return
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', tick)
    }
  }
  all.add(() => {
    seq++
    run = null
    at = 0
    state = {}
  })

  return {
    reload,
    /** The same on a timer: waits for the answer that is on its way instead of starting over. */
    poll: () => {
      if (!run) void reload()
    },
    get: () => state.data,
    /** Puts in a known change at once, before the server says it too. */
    set: (f: (v: T) => T) => {
      if (state.data !== undefined) say({ data: f(state.data) })
    },
    use: () => useSyncExternalStore(subscribe, () => state),
  }
}

/** Runs f when the keys are pressed outside of a field. */
export function useKeys(map: Record<string, (e: KeyboardEvent) => void>, active = true) {
  const on = useCallback(
    (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return
      const t = e.target as HTMLElement
      if (t.closest('input:not([type=checkbox]), textarea, select, [contenteditable], dialog[open], [popover], [role=tablist], .chart-box')) return
      const f = map[e.key] || map[e.code]
      if (f && !document.querySelector('dialog[open]')) f(e)
    },
    [map],
  )
  useEffect(() => {
    if (!active) return
    window.addEventListener('keydown', on)
    return () => window.removeEventListener('keydown', on)
  }, [on, active])
}
