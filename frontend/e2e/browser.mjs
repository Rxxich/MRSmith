// A Chrome or Edge without a window, driven over its debugging port. Presses
// like a person: a button that is covered or off the screen does not count.
import { spawn } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'

export const wait = (ms) => new Promise((r) => setTimeout(r, ms))

const PLACES = [
  process.env.CHROME_PATH,
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser',
  '/usr/bin/microsoft-edge',
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
]

// Runs in the page: finds things by what is written on them.
const EYES = `window.__see = {
  kinds: { button: 'button, a.btn, summary', link: 'a', tab: '[role=tab]', switch: 'label.switch', row: '.srv-row, .att-row', item: '[role=menuitem]' },
  seen(e) { return e.getClientRects().length > 0 && !e.closest('[inert]') && e.checkVisibility({ opacityProperty: false, visibilityProperty: true }) },
  name(e) { return (e.getAttribute('aria-label') || e.innerText || '').replace(/\\s+/g, ' ').trim() },
  find(kind, name) {
    const all = [...document.querySelectorAll(this.kinds[kind] || kind)].filter((e) => this.seen(e))
    if (!name) return all[0]
    return all.find((e) => this.name(e) === name) || all.find((e) => this.name(e).startsWith(name)) || all.find((e) => this.name(e).includes(name))
  },
  field(label) {
    const l = [...document.querySelectorAll('label')].filter((e) => this.seen(e)).find((e) => this.name(e).startsWith(label))
    return l?.control || [...document.querySelectorAll('input, textarea')].find((e) => this.seen(e) && e.getAttribute('aria-label') === label)
  },
  async spot(get) {
    const e = get()
    if (!e) return null
    e.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    const at = () => { const r = e.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2] }
    const a = at()
    await new Promise((r) => setTimeout(r, 40))
    // Between frames a thing that slides seems to stand where it was.
    await new Promise((r) => requestAnimationFrame(r))
    const b = at()
    if (Math.abs(a[0] - b[0]) + Math.abs(a[1] - b[1]) > 0.5) return { why: 'moves' }
    if (e.disabled) return { why: 'is disabled' }
    const top = document.elementFromPoint(b[0], b[1])
    if (!top || !(e.contains(top) || top.contains(e) && top.tagName === 'LABEL')) return { why: 'is covered by ' + (top ? top.tagName + '.' + top.className : 'nothing: off the screen') }
    return { x: b[0], y: b[1] }
  },
}`

export async function openBrowser({ width = 1366, height = 860 } = {}) {
  const exe = PLACES.find((p) => p && fs.existsSync(p))
  if (!exe) throw new Error('No Chrome or Edge found: set CHROME_PATH')
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'mrsmith-ui-'))
  const args = ['--headless=new', '--remote-debugging-port=0', `--user-data-dir=${home}`, '--no-first-run', '--no-default-browser-check', '--disable-background-networking', '--disable-component-update', '--disable-sync', '--lang=ru']
  if (process.env.CI) args.push('--no-sandbox')
  const proc = spawn(exe, [...args, 'about:blank'], { stdio: 'ignore' })
  const portFile = path.join(home, 'DevToolsActivePort')
  let target
  for (let i = 0; i < 150 && !target; i++) {
    await wait(100)
    try {
      const port = fs.readFileSync(portFile, 'utf8').split('\n')[0]
      target = (await (await fetch(`http://127.0.0.1:${port}/json`)).json()).find((t) => t.type === 'page')
    } catch {
      // not up yet
    }
  }
  if (!target) throw new Error('The browser did not start')
  const ws = new WebSocket(target.webSocketDebuggerUrl)
  await new Promise((r, no) => ((ws.onopen = r), (ws.onerror = no)))

  let seq = 0
  const waiting = new Map()
  /** What went wrong in the page since it was last asked. */
  let troubles = []
  let paused = null
  ws.onmessage = (m) => {
    const d = JSON.parse(m.data)
    if (d.id) {
      waiting.get(d.id)?.(d)
      waiting.delete(d.id)
    } else if (d.method === 'Runtime.exceptionThrown') {
      const x = d.params.exceptionDetails
      troubles.push(`exception: ${x.exception?.description || x.text}`)
    } else if (d.method === 'Runtime.consoleAPICalled' && d.params.type === 'error') {
      troubles.push(`console: ${d.params.args.map((a) => a.value ?? a.description ?? '').join(' ')}`)
    } else if (d.method === 'Fetch.requestPaused') {
      paused?.(d.params.requestId)
    } else if (d.method === 'Network.responseReceived' && d.params.response.status >= 400) {
      troubles.push(`HTTP ${d.params.response.status} ${new URL(d.params.response.url).pathname}`)
    }
  }
  const cmd = (method, params = {}) =>
    new Promise((done, no) => {
      const id = ++seq
      waiting.set(id, (d) => (d.error ? no(new Error(`${method}: ${d.error.message}`)) : done(d.result)))
      ws.send(JSON.stringify({ id, method, params }))
    })
  /** The value of an expression in the page. */
  const get = async (expression) => {
    const r = await cmd('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true })
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text)
    return r.result.value
  }
  /** Waits until the expression is true-ish; between pages there may be nothing to ask. */
  const until = async (what, expression, ms = 10_000) => {
    const end = Date.now() + ms
    for (;;) {
      // An element cannot leave the page: that it is there will do.
      const v = await get(`((v) => (v instanceof Element ? true : v))(${expression})`).catch(() => undefined)
      if (v) return v
      if (Date.now() > end) throw new Error(`Waited ${ms / 1000} s for: ${what}`)
      await wait(60)
    }
  }
  const press = async (what, find, ms = 10_000) => {
    let why = 'is not there'
    const end = Date.now() + ms
    for (;;) {
      const at = await get(`__see.spot(() => ${find})`).catch(() => null)
      if (at?.x !== undefined) {
        for (const type of ['mouseMoved', 'mousePressed', 'mouseReleased']) await cmd('Input.dispatchMouseEvent', { type, x: at.x, y: at.y, button: type === 'mouseMoved' ? 'none' : 'left', clickCount: 1 })
        return
      }
      if (at) why = at.why
      if (Date.now() > end) throw new Error(`Cannot press ${what}: it ${why}`)
      await wait(60)
    }
  }
  const q = JSON.stringify
  const click = (kind, name, ms) => press(`${kind} «${name || ''}»`, `__see.find(${q(kind)}, ${q(name)})`, ms)
  const key = async (name, code, more = {}) => {
    for (const type of ['keyDown', 'keyUp']) await cmd('Input.dispatchKeyEvent', { type, key: name, windowsVirtualKeyCode: code, ...more })
  }
  /** Takes one thing by its middle and carries it to the middle of another. */
  const drag = async (from, to) => {
    const spot = (e) => until(e, `(() => { const r = (${e})?.getBoundingClientRect(); return r && { x: r.x + r.width / 2, y: r.y + r.height / 2 } })()`)
    const a = await spot(from)
    const b = await spot(to)
    const mouse = (type, x, y, more = {}) => cmd('Input.dispatchMouseEvent', { type, x, y, button: 'left', clickCount: 1, ...more })
    await mouse('mouseMoved', a.x, a.y, { button: 'none' })
    await mouse('mousePressed', a.x, a.y)
    for (let i = 1; i <= 12; i++) {
      await mouse('mouseMoved', a.x, a.y + ((b.y - a.y) * i) / 12, { buttons: 1 })
      await wait(16)
    }
    await wait(60)
    await mouse('mouseReleased', a.x, b.y)
  }
  const page = {
    cmd,
    drag,
    get,
    until,
    click,
    key,
    /** Types into the field under this label, in place of what is there. */
    async type(label, text) {
      await press(`field «${label}»`, `__see.field(${q(label)})`)
      await get(`__see.field(${q(label)}).select()`)
      await cmd('Input.insertText', { text })
    },
    text: (t, ms) => until(`text «${t}»`, `document.body.innerText.replace(/\\s+/g, ' ').includes(${q(t)})`, ms),
    noText: (t, ms) => until(`no text «${t}»`, `!document.body.innerText.replace(/\\s+/g, ' ').includes(${q(t)})`, ms),
    async go(url) {
      await cmd('Page.navigate', { url })
      await until('the page', `document.readyState === 'complete' && window.__see && document.querySelector('#root')?.children.length > 0`)
    },
    size: (w, h) => cmd('Emulation.setDeviceMetricsOverride', { width: w, height: h, deviceScaleFactor: 1, mobile: false }),
    async shot(file) {
      const r = await cmd('Page.captureScreenshot', { format: 'png' })
      fs.writeFileSync(file, Buffer.from(r.data, 'base64'))
    },
    /** What to do with the requests held by Fetch.enable. */
    onPaused(fn) {
      paused = fn
    },
    /** What went wrong since the last call, without what was expected. */
    troubles(but) {
      const all = troubles.filter((t) => !but?.test(t))
      troubles = []
      return all
    },
    async close() {
      const gone = new Promise((r) => proc.once('exit', r))
      await Promise.race([cmd('Browser.close').catch(() => {}), wait(1000)])
      await Promise.race([gone, wait(3000)])
      proc.kill()
      fs.rmSync(home, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 })
    },
  }
  for (const d of ['Page', 'Runtime', 'Network']) await cmd(`${d}.enable`)
  await cmd('Page.addScriptToEvaluateOnNewDocument', { source: EYES })
  await page.size(width, height)
  return page
}
