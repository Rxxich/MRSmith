import { useEffect, useRef } from 'react'
import { api } from './api'
import { attention } from './attention'
import { useAsync, useInterval } from './hooks'
import type { RuWatch } from './types'

const CHANGED = 'mrsmith:russian'
const RULES = 'mrsmith:russian-rules'

/** Connections to Russian addresses the admin has not seen yet. Ask once a page: every call keeps asking. */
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

/** Marks the news as seen, turns the warning on or off, or saves the list of domains, the networks (add: one more) and the servers left out. */
export async function setRussian(patch: { on?: boolean; seen?: boolean; list?: string; skip?: string; add?: string; free?: string[] }) {
  const v = await api.put<RuWatch>('xray/russian', patch)
  window.dispatchEvent(new CustomEvent(CHANGED, { detail: v }))
  if ('list' in patch || 'skip' in patch || 'add' in patch || 'free' in patch) window.dispatchEvent(new Event(RULES))
  void attention.reload()
  return v
}

/** Calls fn once what counts as Russian was changed: the lists on the screen are asked for anew. */
export function useRussianRules(fn: () => unknown) {
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => {
    const on = () => void ref.current()
    window.addEventListener(RULES, on)
    return () => window.removeEventListener(RULES, on)
  }, [])
}
