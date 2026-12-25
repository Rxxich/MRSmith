import { useEffect } from 'react'
import { api } from './api'
import { useAsync, useInterval } from './hooks'
import type { RuWatch } from './types'

const CHANGED = 'mrsmith:russian'

/** Connections to Russian addresses the admin has not seen yet. The menu and the log page share it. */
export function useRussian() {
  const res = useAsync(() => api.get<RuWatch>('xray/russian'), [])
  const { setData, reload } = res
  useInterval(() => void reload(), 60_000)
  useEffect(() => {
    const on = (e: Event) => setData((e as CustomEvent<RuWatch>).detail)
    window.addEventListener(CHANGED, on)
    return () => window.removeEventListener(CHANGED, on)
  }, [setData])
  return res.data
}

/** Marks the news as seen, turns the warning on or off, or saves the list of domains and the networks left out (add: one more). */
export async function setRussian(patch: { on?: boolean; seen?: boolean; list?: string; skip?: string; add?: string }) {
  const v = await api.put<RuWatch>('xray/russian', patch)
  window.dispatchEvent(new CustomEvent(CHANGED, { detail: v }))
  return v
}
