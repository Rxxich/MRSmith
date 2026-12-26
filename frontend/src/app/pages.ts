import { type ReactNode, createElement, lazy, useState } from 'react'

const RELOADED = 'mrsmith.reloaded'

type Page = () => ReactNode
const loaders: (() => Promise<unknown>)[] = []

/**
 * A page as a file of its own. After the panel was updated an open tab still
 * asks for files of the old version, and those are gone: the tab takes the
 * new version instead of failing. Once: if it fails again, that is not why.
 */
function page(load: () => Promise<Page>): Page {
  let here: Page | undefined
  const get = () => load().then((p) => (here = p))
  loaders.push(get)
  const later = lazy(() => {
    // Firefox fails a file on its way when the page is left: a reload then
    // would call back whoever is going to another one.
    let leaving = false
    const leave = () => (leaving = true)
    window.addEventListener('beforeunload', leave)
    return get()
      .then((p) => ({ default: p }))
      .catch(async (e) => {
        if (leaving) await new Promise((r) => setTimeout(r, 15_000)) // still here: nobody left
        let last = 0
        try {
          last = Number(sessionStorage.getItem(RELOADED))
          sessionStorage.setItem(RELOADED, String(Date.now()))
        } catch {
          last = Date.now() // nowhere to remember it: better not to start a circle
        }
        if (Date.now() - last < 60_000) throw e
        window.location.reload()
        return new Promise<never>(() => {})
      })
      .finally(() => window.removeEventListener('beforeunload', leave))
  })
  // One that is here already opens in the same frame, without «Загрузка…».
  return function Page() {
    const [part] = useState(() => here ?? later)
    return createElement(part)
  }
}

/** Fetches the other pages while nothing else is going on: they open at once later. */
export function fetchPages() {
  const next = () => {
    const f = loaders.shift()
    if (f) void f().then(later, () => {})
  }
  const later = () => {
    if (window.requestIdleCallback) window.requestIdleCallback(next, { timeout: 3000 })
    else window.setTimeout(next, 200)
  }
  later()
}

export const Attention = page(() => import('../pages/Attention').then((m) => m.Attention))
export const Nodes = page(() => import('../pages/Nodes').then((m) => m.Nodes))
export const Rulesets = page(() => import('../pages/Rulesets').then((m) => m.Rulesets))
export const RulesetForm = page(() => import('../pages/RulesetForm').then((m) => m.RulesetForm))
export const Protect = page(() => import('../pages/Protect').then((m) => m.Protect))
export const Security = page(() => import('../pages/Security').then((m) => m.Security))
export const XrayLogs = page(() => import('../pages/XrayLogs').then((m) => m.XrayLogs))
export const Torrents = page(() => import('../pages/Torrents').then((m) => m.Torrents))
export const Certs = page(() => import('../pages/Certs').then((m) => m.Certs))
export const CertDetail = page(() => import('../pages/CertDetail').then((m) => m.CertDetail))
export const Settings = page(() => import('../pages/Settings').then((m) => m.Settings))
export const Audit = page(() => import('../pages/Audit').then((m) => m.Audit))
export const Converter = page(() => import('../pages/Converter').then((m) => m.Converter))
export const Buckets = page(() => import('../pages/Buckets').then((m) => m.Buckets))
export const BucketBrowser = page(() => import('../pages/BucketBrowser').then((m) => m.BucketBrowser))
export const Mirrors = page(() => import('../pages/Mirrors').then((m) => m.Mirrors))
export const Journal = page(() => import('../pages/Journal').then((m) => m.Journal))
// The map brings d3-geo and the world outline: the heaviest, so the last.
export const AttackMap = page(() => import('../pages/AttackMap').then((m) => m.default))
