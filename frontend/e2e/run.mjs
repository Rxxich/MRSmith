// Walks through the panel as a person would, on an empty panel started for it:
//   npm run test:ui                     builds the panel from ../backend
//   npm run test:ui -- path/to/mrsmith  takes a built one
// The interface must be built first (npm run build). Nothing outside is asked.
import { execFileSync, spawn } from 'node:child_process'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { openBrowser, wait } from './browser.mjs'
import { startNode } from './node.mjs'

const here = path.dirname(fileURLToPath(import.meta.url))
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'mrsmith-test-'))
const shots = path.join(here, 'failed')

// ---- the panel ---------------------------------------------------------------------

let bin = process.argv[2] && path.resolve(process.argv[2])
if (!bin) {
  bin = path.join(tmp, process.platform === 'win32' ? 'mrsmith.exe' : 'mrsmith')
  execFileSync('go', ['build', '-o', bin, './cmd/mrsmith'], { cwd: path.join(here, '../../backend'), stdio: 'inherit' })
}
fs.mkdirSync(path.join(tmp, 'backup')) // the panel makes none itself: it may be a folder of the host
// Nobody runs it here: the panel only has to have one to give.
fs.mkdirSync(path.join(tmp, 'agent'))
fs.writeFileSync(path.join(tmp, 'agent', 'mrsmith-agent-linux-amd64'), 'an agent')
const port = await new Promise((r) => {
  const s = net.createServer().listen(0, '127.0.0.1', () => {
    const { port: free } = s.address()
    s.close(() => r(free))
  })
})
const base = `http://127.0.0.1:${port}`
let log = ''
const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => !/^(MRSMITH_|TELEGRAM_|ADMIN_ID)/.test(k)))
const panel = spawn(bin, [], {
  cwd: tmp,
  env: {
    ...env,
    MRSMITH_LISTEN: `127.0.0.1:${port}`,
    MRSMITH_DATA_DIR: path.join(tmp, 'data'),
    MRSMITH_BACKUP_DIR: path.join(tmp, 'backup'),
    MRSMITH_AGENT_DIR: path.join(tmp, 'agent'),
    MRSMITH_PUBLIC_URL: base,
    MRSMITH_COOKIE_SECURE: 'false',
    // The steps must not depend on what is outside: nobody listens there.
    MRSMITH_FETCH_TIMEOUT: '1ms',
    MRSMITH_GITHUB_PROXY: 'socks5h://127.0.0.1:1',
  },
})
for (const s of [panel.stdout, panel.stderr]) s.on('data', (b) => (log += b))

let page
let node
const failed = []

async function tidy() {
  node?.stop()
  await page?.close().catch(() => {})
  const gone = new Promise((r) => panel.once('exit', r))
  if (panel.exitCode === null) {
    panel.kill()
    await Promise.race([gone, wait(5000)])
  }
  fs.rmSync(tmp, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 })
}

/** One thing a person does. The next ones go on from where it ended. */
async function step(name, run, expected) {
  const began = Date.now()
  try {
    await run()
    const bad = page.troubles(expected)
    if (bad.length) throw new Error(`Errors in the browser:\n    ${bad.join('\n    ')}`)
    console.log(`  ok    ${name} (${((Date.now() - began) / 1000).toFixed(1)} s)`)
  } catch (e) {
    failed.push(name)
    console.log(`  FAIL  ${name}\n    ${e.message}`)
    if (process.env.CI) console.log(`::error title=${name}::${e.message.replaceAll('\n', '%0A')}`)
    fs.mkdirSync(shots, { recursive: true })
    const file = path.join(shots, `${failed.length}.png`)
    await page.shot(file).then(() => console.log(`    picture: ${file}`), () => {})
    // The next one starts from a clean page, not from an open window.
    await page.go(base).catch(() => {})
    page.troubles()
  }
}

// ---- what is checked -----------------------------------------------------------------

async function run() {
  const login = await (async () => {
    for (let i = 0; i < 200; i++) {
      const name = /логин:\s*(\S+)/.exec(log)?.[1]
      const password = /пароль:\s*(\S+)/.exec(log)?.[1]
      if (password && (await fetch(`${base}/healthz`).then((r) => r.ok, () => false))) return { name, password }
      if (panel.exitCode !== null) break
      await wait(50)
    }
    throw new Error(`The panel did not start:\n${log}`)
  })()
  page = await openBrowser()
  const api = (p) => page.get(`fetch('/api/${p}').then((r) => r.json())`)
  const send = async (method, p, body) => {
    const { csrf } = await api('auth/me')
    const init = { method, headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'MRSmith', 'X-CSRF-Token': csrf }, body: body && JSON.stringify(body) }
    const status = await page.get(`fetch('/api/${p}', ${JSON.stringify(init)}).then((r) => r.status)`)
    if (status >= 400) throw new Error(`${method} ${p}: ${status}`)
  }
  const sets = async () => {
    const r = await api('rulesets')
    return Array.isArray(r) ? r : r.rulesets
  }
  const side = (name) => page.click('.side a', name)

  await step(
    'A wrong password is refused, the right one lets in',
    async () => {
      await page.go(base)
      await page.type('Логин', login.name)
      await page.type('Пароль', 'not-the-password')
      await page.click('button', 'Войти')
      await page.text('неверный логин или пароль')
      await page.type('Пароль', login.password)
      await page.click('button', 'Войти')
      await page.text('Требует внимания')
    },
    /401/,
  )

  await step('A rule set from typed rules is built and served', async () => {
    await side('Наборы правил')
    await page.click('a', 'Новый набор')
    await page.type('Название', 'Проверка набора')
    await page.type('Добавить', '+.example.com\nexample.org')
    await page.click('button', 'Создать набор')
    await page.until('the page of the set', `/\\/rulesets\\/[0-9a-f]+$/.test(location.pathname)`)
    await page.text('2 правила')
    const [{ slug }] = await sets()
    const link = `${base}/r/${slug}.mrs`
    const got = await fetch(link)
    const file = new Uint8Array(await got.arrayBuffer())
    if (!got.ok || file.length < 20) throw new Error(`${link}: ${got.status}, ${file.length} bytes`)
  })

  await step(
    'A rule that is refused stays in its field, one with a comma after it is added',
    async () => {
      const field = `document.querySelector('.add-form input')`
      const [{ id }] = await sets()
      await page.type('Добавить правило', 'NONSENSE,example.net')
      await page.click('.add-form button', 'Добавить')
      await page.text('не удалось разобрать: NONSENSE,example.net')
      const left = await page.get(`${field}.value`)
      if (left !== 'NONSENSE,example.net') throw new Error(`The field says «${left}»`)
      await page.type('Добавить правило', '+.example.net,')
      await page.click('.add-form button', 'Добавить')
      await page.until('an empty field', `${field}.value === ''`)
      const { items } = await api(`rulesets/${id}/entries?q=example.net`)
      if (items.length !== 1) throw new Error(`Rules found: ${JSON.stringify(items)}`)
    },
    /HTTP 4\d\d .*\/entries/,
  )

  await step('A set whose source does not open says so in «Внимание»', async () => {
    const set = { name: 'Недоступный', behavior: 'domain', formats: ['mrs'], intervalMin: 60, sources: [{ type: 'url', url: 'https://127.0.0.1/a-rather-long-address-without-a-single-space/that-has-to-wrap-somewhere/list.txt' }] }
    await send('POST', 'rulesets', set)
    await side('Внимание')
    await page.click('row', 'Недоступный', 20_000)
    await page.until('its reason', `document.querySelector('.issue')?.innerText.length > 20`)
  })

  await step('A late answer about one link of a mirror does not get into another', async () => {
    const held = []
    const more = async (n) => {
      for (let i = 0; i < 100 && held.length < n; i++) await wait(50)
      if (held.length < n) throw new Error(`The link was asked about ${held.length} times, not ${n}`)
    }
    const answer = async (n, name) => {
      const body = JSON.stringify({ kind: 'file', name, id: name, files: [{ name: `${name}.exe`, size: 1000 }] })
      await page.cmd('Fetch.fulfillRequest', { requestId: held[n], responseCode: 200, responseHeaders: [{ name: 'Content-Type', value: 'application/json' }], body: Buffer.from(body).toString('base64') })
      await wait(300)
    }
    const found = `document.querySelector('dialog[open] .mirror-found')`
    await page.go(`${base}/mirror`)
    await page.cmd('Fetch.enable', { patterns: [{ urlPattern: '*/api/mirrors/inspect' }] })
    page.onPaused((id) => held.push(id))
    await page.click('main button', 'Добавить ссылку')
    await page.type('Ссылка', 'https://example.com/first.exe')
    await page.click('dialog[open] button', 'Проверить ссылку')
    await more(1)
    await page.type('Ссылка', 'https://example.com/second.exe')
    await answer(0, 'first')
    if (await page.get(`!!${found}`)) throw new Error('What was found behind the first link is shown for the second')
    await page.click('dialog[open] button', 'Проверить ссылку')
    await more(2)
    await answer(1, 'second')
    await page.until('what the second link leads to', `${found}?.innerText.includes('second.exe')`)
    await page.cmd('Fetch.disable')
    await page.click('dialog[open] button', 'Отмена')
  })

  await step('A new server joins while the window is open', async () => {
    await side('Ноды')
    await page.click('button', 'Добавить ноду')
    const command = await page.until('the command', `document.querySelector('.node-command code')?.innerText`)
    const code = /-s -- '?([\w-]+)/.exec(command)?.[1]
    if (!code) throw new Error(`No code in the command: ${command}`)
    node = await startNode(base, code, (await api('auth/me')).version)
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    await page.until('the row', `__see.find('row', 'test-1')`)
  })

  // Answers as they should be: this server says nothing of Docker, and nothing outside is asked where the ISS flies.
  const usual = /HTTP 409 .*\/containers|HTTP 502 .*\/iss/
  await step('The server slides out, its tabs open, Esc closes it', async () => {
    await page.click('row', 'test-1')
    await page.until('the panel', `document.querySelector('.drawer')?.getBoundingClientRect().right <= innerWidth + 1`)
    await page.until('charts', `document.querySelectorAll('.drawer .chart-box').length >= 4`)
    for (const t of ['Docker', 'Защита', 'Сервер', 'Обновления', 'Проверка', 'Сертификаты', 'Мониторинг']) {
      await page.click('.drawer [role=tab]', t)
      await page.until(`tab «${t}»`, `[...document.querySelectorAll('.drawer [role=tab][aria-selected=true]')].some((x) => x.innerText.includes('${t}')) && !document.querySelector('.drawer :is(.loading, .chart-ahead)')`)
    }
    // The window of a chart stays while its period changes.
    await page.click('.drawer .chart button', 'CPU')
    await page.until('the window of the chart', `document.querySelector('dialog[open] .chart')`)
    await page.get(`(() => { const d = document.querySelector('dialog[open]'); window.__gone = 0; const look = () => { if (!d.open || !d.isConnected) window.__gone++; else requestAnimationFrame(look) }; look() })()`)
    await page.click('dialog[open] .segmented button', '1 мин')
    await wait(700)
    await page.click('dialog[open] .segmented button', '24 часа')
    await wait(300)
    if (await page.get('window.__gone')) throw new Error('The window closed when another period was chosen')
    await page.key('Escape', 27)
    await page.until('the window to close', `!document.querySelector('dialog[open]')`)
    await page.key('Escape', 27)
    await page.until('the panel to close', `!document.querySelector('.drawer') && location.pathname === '/infra/nodes'`)
  }, usual)

  await step('A server closed from «Docker» leaves with it: «Мониторинг» does not come up', async () => {
    await page.click('row', 'test-1')
    await page.click('.drawer [role=tab]', 'Docker')
    // The address changes some frames before the tab does.
    await page.until('the tab', `document.querySelector('.drawer [role=tab][aria-selected=true]')?.textContent.includes('Docker') && !document.querySelector('.drawer .loading')`)
    // Every frame until it is gone: the tab that is open and whether there are charts.
    await page.get(`(() => {
      const w = (window.__leaves = { frames: 0, tabs: {} })
      const look = () => {
        const d = document.querySelector('.drawer')
        if (!d) return (w.gone = true)
        const t = d.querySelector('[role=tab][aria-selected=true]')?.textContent.trim() + (d.querySelector('.chart') ? ' with charts' : '')
        w.tabs[t] = (w.tabs[t] || 0) + 1
        if (location.pathname === '/infra/nodes') w.frames++
        requestAnimationFrame(look)
      }
      look()
    })()`)
    await page.click('.drawer button', 'Закрыть')
    await page.until('the panel to close', `window.__leaves.gone`)
    const { frames, tabs } = await page.get('window.__leaves')
    if (Object.keys(tabs).join() !== 'Docker') throw new Error(`While it left, it showed: ${JSON.stringify(tabs)}`)
    if (frames < 3) throw new Error(`It left in ${frames} frames: nothing was checked`)
  }, usual)

  await step('The page under the window of a server stays in its place, with a scrollbar and without', async () => {
    const right = `document.querySelector('.fleet').getBoundingClientRect().right`
    try {
      for (const h of [1300, 420]) {
        await page.size(1366, h)
        await page.go(`${base}/infra/nodes`)
        await page.until('the charts', `document.querySelector('.fleet .chart')`)
        const before = await page.get(right)
        await page.click('row', 'test-1')
        await page.until('the panel', `document.querySelector('.drawer')?.getBoundingClientRect().right <= innerWidth + 1`)
        const under = await page.get(right)
        await page.click('.drawer button', 'Закрыть')
        await page.until('the panel to close', `!document.querySelector('.drawer')`)
        if (Math.abs(under - before) > 0.5) throw new Error(`In a window ${h} px high the page moved by ${under - before} px`)
      }
    } finally {
      await page.size(1366, 860)
    }
  }, usual)

  await step('A server gets another name', async () => {
    await side('Ноды')
    await page.click('row', 'test-1')
    await page.click('.drawer button', 'Ещё')
    await page.click('item', 'Переименовать')
    await page.type('Название', 'Испытание')
    await page.click('dialog[open] button', 'Сохранить')
    await page.until('the new name', `document.querySelector('.drawer h2, .drawer h1')?.innerText.includes('Испытание')`)
    await page.click('.drawer button', 'Закрыть')
    await page.until('the row', `__see.find('row', 'Испытание')`)
  })

  await step('A full disk comes to «Внимание» and can be put off', async () => {
    node.disk = 0.97
    await node.sync()
    await side('Внимание')
    await page.click('row', 'Испытание', 20_000) // it is asked for every 15 s
    await page.text('97')
    await page.click('button', 'Отложить на день')
    await page.text('Отложено: 1')
    await page.until('the row to go', `!__see.find('row', 'Испытание')`)
    node.disk = 0.4
  })

  await step('A notice stays switched after a reload', async () => {
    const read = () => page.get(`__see.find('switch', 'Нода не отвечает').control.checked`)
    await page.go(`${base}/settings?tab=notify`)
    await page.until('the switch', `__see.find('switch', 'Нода не отвечает')`)
    const was = await read()
    await page.click('switch', 'Нода не отвечает')
    await page.until('the answer', `__see.find('switch', 'Нода не отвечает').control.checked === ${!was} && !__see.find('switch', 'Нода не отвечает').control.disabled`)
    await page.go(`${base}/settings?tab=notify`)
    await page.until('the switch', `__see.find('switch', 'Нода не отвечает')`)
    if ((await read()) === was) throw new Error('The switch went back')
  })

  await step('Downloads go through the proxy only once it is switched on', async () => {
    const see = `__see.find('switch', 'Автоматически переключаться на прокси')`
    const on = async () => (await api('integrations')).spareOn
    await page.until('the switch', `${see} && !${see}.control.checked`)
    if (await on()) throw new Error('On from the start')
    await page.click('switch', 'Автоматически переключаться на прокси')
    await page.until('the answer', `${see}.control.checked && !${see}.control.disabled`)
    if (!(await on())) throw new Error('Not saved')
    await page.click('switch', 'Автоматически переключаться на прокси')
    await page.until('the answer', `!${see}.control.checked && !${see}.control.disabled`)
  })

  await step('Changes of «Защита» wait for «Сохранить», also on another page', async () => {
    await side('Защита')
    await page.click('tab', 'Профиль')
    await page.type('Белый список', '198.51.100.7')
    await page.until('the bar', `document.querySelector('.save-bar.is-in')`)
    if ((await api('guard')).settings.whitelist.length) throw new Error('Sent before «Сохранить»')
    await side('Ноды')
    await page.until('the servers', `__see.find('row', 'Испытание')`)
    await side('Защита')
    await page.click('.save-bar.is-in button', 'Сохранить')
    await page.until('the bar to go', `!document.querySelector('.save-bar.is-in')`)
    const kept = (await api('guard')).settings.whitelist
    if (kept.join() !== '198.51.100.7') throw new Error(`Kept: ${kept}`)
  })

  await step('The level of a block list waits for «Сохранить» and is kept', async () => {
    const firehol = async () => (await api('guard')).lists.find((l) => l.id === 'firehol')
    if ((await firehol()).level !== 1) throw new Error('Not level 1 at first')
    await page.click('tab', 'Блок-листы')
    await page.until('the slider', `document.querySelector('.pt-level input[aria-label^="FireHOL"]')`)
    await page.get(`document.querySelector('.pt-level input[aria-label^="FireHOL"]').focus()`)
    await page.key('End', 35)
    await page.text('Уровень 3.')
    await page.until('the bar', `document.querySelector('.save-bar.is-in')`)
    if ((await firehol()).level !== 1) throw new Error('Sent before «Сохранить»')
    await page.click('.save-bar.is-in button', 'Сохранить')
    await page.until('the bar to go', `!document.querySelector('.save-bar.is-in')`)
    const kept = await firehol()
    if (kept.level !== 3 || kept.urls.length !== 3 || kept.enabled) throw new Error(`Kept: ${JSON.stringify(kept)}`)
  })

  await step('A backup is made with the servers in it, under a password', async () => {
    await page.go(`${base}/settings?tab=backup`)
    await page.click('button', 'Задать пароль')
    await page.type('Пароль', 'long-enough-word')
    await page.type('Повторите пароль', 'long-enough-word')
    await page.click('dialog[open] button', 'Сохранить')
    await page.until('the window to close', `!document.querySelector('dialog[open]')`)
    await page.click('button', 'Создать бэкап')
    await page.until('the file', `__see.find('button', 'Восстановить')`)
    await page.text('1 нода')
  })

  await step('What was deleted comes back from the backup', async () => {
    const lost = (await sets()).find((s) => s.name === 'Проверка набора')
    await send('DELETE', `rulesets/${lost.id}`)
    await page.click('button', 'Восстановить')
    await page.until('the question', `document.querySelector('dialog[open]')?.innerText.includes('Вместе с нодами')`)
    await page.click('dialog[open] button', 'Восстановить')
    await page.text('Восстановлено из', 20_000)
    const back = (await sets()).find((s) => s.name === lost.name)
    if (back?.slug !== lost.slug) throw new Error(`Sets now: ${(await sets()).map((s) => s.name)}`)
  })

  const addNode = async (other) => {
    await page.click('button', 'Добавить ноду')
    const command = await page.until('the command', `document.querySelector('dialog[open] .node-command code')?.innerText`)
    return startNode(base, /-s -- '?([\w-]+)/.exec(command)[1], (await api('auth/me')).version, other)
  }
  const askDelete = async (name) => {
    await side('Ноды')
    await page.click('row', name)
    await page.click('.drawer button', 'Ещё')
    await page.click('item', 'Удалить ноду')
    await page.until('the question', `document.querySelector('dialog[open]')?.innerText.includes('Удалить полностью')`)
  }

  await step('A deleted server is remembered: it comes back by a button, or when it joins again', async () => {
    const was = node.id
    await askDelete('Испытание')
    await page.click('dialog[open] button', 'Удалить, данные оставить')
    await page.until('the list of deleted ones', `!document.querySelector('.drawer') && document.querySelector('.nodes-kept')?.innerText.includes('Испытание')`)
    await page.click('.nodes-kept button', 'Вернуть')
    await page.until('the row', `!document.querySelector('.nodes-kept') && __see.find('row', 'Испытание')`)
    await node.sync()

    // The system is installed anew: the same machine, another name, no old agent.
    await askDelete('Испытание')
    await page.click('dialog[open] button', 'Удалить, данные оставить')
    await page.until('the list of deleted ones', `!document.querySelector('.drawer') && document.querySelector('.nodes-kept')`)
    node.stop()
    node = await addNode({ hostname: 'debian' })
    await page.text('занял место ноды', 15_000)
    if (node.id !== was) throw new Error('It became another node')
    await page.click('dialog[open] button', 'Готово')
    await page.until('the row', `!document.querySelector('.nodes-kept') && __see.find('row', 'Испытание')`)
  })

  await step('A server deleted for good leaves nothing', async () => {
    const second = await addNode({ hostname: 'test-2', cpus: 8, addrs: ['203.0.113.8'] })
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    await askDelete('test-2')
    second.stop()
    await page.click('dialog[open] .choice', 'Удалить полностью')
    await page.click('dialog[open] button', 'Удалить полностью')
    await page.until('the row to go', `!document.querySelector('.drawer') && !__see.find('row', 'test-2')`)
    const { nodes, kept } = await api('nodes')
    if (nodes.length !== 1 || kept.length) throw new Error(`Left: ${JSON.stringify([nodes.map((n) => n.name), kept])}`)
  })

  await step('Servers stay where they are dragged to, also after a reload', async () => {
    const others = []
    for (const [hostname, cpus] of [['Альфа', 2], ['Омега', 6]]) {
      others.push(await addNode({ hostname, cpus, addrs: [`203.0.113.${20 + cpus}`] }))
      await page.text('подключилась', 15_000)
      await page.click('dialog[open] button', 'Готово')
      await page.until('the window to close', `!document.querySelector('dialog[open]')`)
    }
    const row = (name) => `[...document.querySelectorAll('.srv-item')].find((x) => x.innerText.includes('${name}'))`
    const order = (...names) => page.until(`the order ${names.join(', ')}`, `[...document.querySelectorAll('.srv-item .srv-name b')].map((x) => x.innerText).join() === '${names.join()}'`)
    await order('Альфа', 'Испытание', 'Омега')
    await page.drag(row('Омега'), row('Альфа'))
    await order('Омега', 'Альфа', 'Испытание')
    if ((await page.get('location.pathname')) !== '/infra/nodes') throw new Error('The end of the drag opened a server')
    await page.get(`(${row('Омега')}).querySelector('.srv-grip').focus()`)
    await page.key('ArrowDown', 40)
    await order('Альфа', 'Омега', 'Испытание')
    // By another column nothing is dragged, and the own order is still there after it.
    await page.click('button', 'Память')
    await page.until('no grips', `!document.querySelector('.srv-grip')`)
    await page.click('button', 'Свой порядок')
    await order('Альфа', 'Омега', 'Испытание')
    await page.go(`${base}/infra/nodes`)
    await order('Альфа', 'Омега', 'Испытание')
    for (const n of others) {
      n.stop()
      await send('DELETE', `nodes/${n.id}`)
    }
  })

  await step("The panel's own server is marked and keeps its outside address", async () => {
    const own = await addNode({ hostname: 'Панельный', cpus: 12, addrs: ['203.0.113.90'], local: '127.0.0.1:8090', packages: { at: new Date().toISOString(), lists: new Date().toISOString(), total: 1, every: 6 } })
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    const items = [{ name: 'docker-ce', from: '5:29.1.0', to: '5:29.1.3', effect: 'node', source: 'Docker CE' }]
    await own.sync({ packages: { items } })
    await page.until('the mark', `[...document.querySelectorAll('.srv-item')].some((x) => x.innerText.includes('Панельный') && x.innerText.includes('203.0.113.90') && x.innerText.includes('сервер панели'))`)
    await page.go(`${base}/infra/nodes/${own.id}?tab=updates`)
    await page.until('the mark on its page', `document.querySelector('.drawer .node-info')?.innerText.includes('сервер панели')`)
    await page.text('docker-ce')
    await page.click('.drawer button', 'Обновить')
    await page.text('На этом сервере стоит сама панель')
    await page.click('dialog[open] button', 'Отмена')
    own.stop()
    await send('DELETE', `nodes/${own.id}`)
  })

  await step('Xray errors are cleared, the order of the lists stays after a reload', async () => {
    const at = new Date(Math.floor(Date.now() / 300_000) * 300_000 - 300_000).toISOString()
    await node.sync({
      xrayErrors: [{ at: new Date().toISOString(), level: 'error', text: 'a made-up failure' }],
      xray: [{ from: at, conns: [{ u: '101', ip: '198.51.100.9', n: 3 }], dests: [{ u: '101', h: 'example.com', n: 3 }] }],
    })
    await page.go(`${base}/infra/xray?tab=errors`)
    await page.text('a made-up failure')
    await page.click('button', 'Очистить')
    await page.click('dialog[open] button', 'Очистить')
    await page.until('the line to go', `!document.querySelector('main').innerText.includes('a made-up failure')`)
    for (const p of ['/infra/xray', '/infra/xray?tab=users']) {
      const order = `[...document.querySelectorAll('main select')].find((s) => [...s.options].some((o) => o.value === 'name'))`
      await page.go(base + p)
      await page.until('the order', order)
      await page.get(`(() => { const s = ${order}; Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value').set.call(s, 'name'); s.dispatchEvent(new Event('change', { bubbles: true })) })()`)
      await page.go(base + p)
      await page.until('the order chosen before', `${order}?.value === 'name'`)
    }
  })

  await step('The journal tells who went where and when, by one client and by one site', async () => {
    const from = Math.floor(Date.now() / 300_000) * 300_000 - 600_000
    const ips = ['198.51.100.9', '2001:db8::9']
    await node.sync({
      xray: [
        {
          from: new Date(from).toISOString(),
          conns: [{ u: '101', ip: ips[0], n: 3 }, { u: '202', ip: ips[1], n: 1 }],
          dests: [
            { u: '101', ip: ips[0], h: 'one.example', p: 443, n: 2, s: 61 },
            { u: '202', ip: ips[1], h: 'one.example', p: 443, n: 1, s: 122 },
            { u: '101', ip: ips[0], h: '203.0.113.77', p: 443, n: 1, s: 30 },
          ],
        },
      ],
    })
    const rows = (n) => page.until(`${n} visits`, `document.querySelectorAll('.visit-item').length === ${n} && [...document.querySelectorAll('.visit-item')].map((x) => x.innerText).join('|')`)
    await page.go(`${base}/infra/xray?tab=visits&q=one.example&kind=host`)
    const both = await rows(2)
    const time = await page.get(`new Date(${from + 122_000}).toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit' })`)
    if (!both.startsWith(time) && !both.split('|')[0].includes(time)) throw new Error(`No ${time} in the first row: ${both}`)
    if (!both.split('|')[0].includes('202')) throw new Error(`The latest is not first: ${both}`)
    await page.click('.visit-item', '101')
    await page.text(ips[0])
    await page.click('button', 'Только клиент 101')
    const own = await page.until('the visits of one client', `(() => { const x = [...document.querySelectorAll('.visit-item')].map((r) => r.innerText); return x.length && x.every((r) => r.includes('101')) && x.join('|') })()`)
    if (own.includes('202')) throw new Error(`Others are there too: ${own}`)
  })

  await step('The summary tells how clients split by servers, a line of it opens the server', async () => {
    await page.go(`${base}/?at=summary`)
    const [sum, ...rows] = await page.until('the clients', `(() => {
      const d = [...document.querySelectorAll('.donut:not(.is-ahead)')].find((x) => x.querySelector('h3').innerText.includes('Клиенты'))
      return d && [d.querySelector('.donut-ring b').textContent, ...[...d.querySelectorAll('li')].map((x) => [...x.querySelectorAll('span.truncate, b, small')].map((y) => y.textContent).join(' '))]
    })()`)
    // How many there are may be as old as a minute: the panel remembers its answers.
    if (!Number(sum) || rows.length !== 1 || rows[0] !== `Испытание ${sum} 100%`) throw new Error(`Not all clients at the only server: ${sum}: ${rows.join(', ')}`)
    await page.click('.donut li a', 'Испытание')
    await page.until('the server', `location.pathname === '/infra/nodes/${node.id}' && document.querySelector('.drawer')`)
  }, usual)

  await step('The rings of the summary are of the chosen period, also after a reload', async () => {
    const at = (title) => page.until(title, `document.querySelector('.shares-head h2')?.innerText === '${title}' && document.querySelector('.donuts:not(.is-waiting) .donut:not(.is-ahead)')`)
    await page.go(`${base}/?at=summary`)
    await at('За 24 часа')
    await page.click('.shares-head button', '7 дней')
    await at('За 7 дней')
    await page.go(`${base}/?at=summary`)
    await at('За 7 дней')
    await page.click('.shares-head button', '24 часа')
    await at('За 24 часа')
    // Beside the clients: how much went through each server. No block list has met anybody here.
    const names = await page.get(`[...document.querySelectorAll('.donut h3')].map((x) => x.innerText.trim())`)
    if (names.filter((n) => n !== 'Блок-листы').join() !== 'Клиенты,Трафик') throw new Error(`Rings: ${names}`)
  })

  await step('The parts of a ring slide to their new places when the period changes', async () => {
    await page.go(`${base}/?at=summary`)
    await page.until('the rings', `document.querySelector('.donuts .donut:not(.is-ahead) .donut-ring path')`)
    // The server under test is young, every period knows the same of it: a week gets figures of its own.
    const [seen, frames] = await page.get(`(async () => {
      const real = window.fetch
      window.fetch = async (...a) => {
        const r = await real(...a)
        if (!String(a[0].url || a[0]).includes('shares?range=week')) return r
        const v = await r.json()
        return Response.json({ ...v, clients: [...v.clients, { name: 'another', count: 40 }] })
      }
      const ring = () => [...document.querySelectorAll('.donut')].find((d) => d.querySelector('h3').innerText.includes('Клиенты'))
      const seen = new Set()
      let frames = 0
      ;[...document.querySelectorAll('.shares-head button')].find((b) => b.innerText === '7 дней').click()
      const end = performance.now() + 1500
      await new Promise((done) => {
        const look = () => {
          frames++
          seen.add([...ring().querySelectorAll('path')].map((x) => x.getAttribute('d')).join('|'))
          if (performance.now() < end) requestAnimationFrame(look)
          else done()
        }
        look()
      })
      window.fetch = real
      return [seen.size, frames]
    })()`)
    if (seen < 8) throw new Error(`The ring had ${seen} shapes in ${frames} frames: it jumped`)
    await page.click('.shares-head button', '24 часа')
  })

  await step(
    'The first page opens also when the figures of the rings do not come',
    async () => {
      await page.cmd('Fetch.enable', { patterns: [{ urlPattern: '*/api/shares*' }] })
      page.onPaused((requestId) => page.cmd('Fetch.fulfillRequest', { requestId, responseCode: 500, responseHeaders: [{ name: 'Content-Type', value: 'application/json' }], body: Buffer.from('{"error":"нет"}').toString('base64') }))
      await page.go(`${base}/?at=summary`)
      await page.until('the summary without the rings', `document.querySelector('main h1') && !document.querySelector('.donuts')`)
      await wait(300)
      await page.noText('Страница не открылась', 1000)
      await page.cmd('Fetch.disable')
      await page.go(`${base}/?at=summary`)
      await page.until('the rings', `document.querySelector('.donuts .donut:not(.is-ahead)')`)
    },
    /500 \/api\/shares/,
  )

  await step('A chart over the servers opens large, shows one of them alone and another period', async () => {
    await page.go(`${base}/infra/nodes`)
    await page.click('.fleet .chart', 'Соединения')
    const title = (t) => page.until(t, `document.querySelector('dialog[open] .fleet-sheet:not(.is-waiting) .chart h3')?.innerText === '${t}'`)
    await title('Все ноды вместе')
    await page.click('dialog[open] .by-node button', 'Испытание')
    await title('Испытание')
    await page.click('dialog[open] .by-node-head button', 'Все ноды')
    await title('Все ноды вместе')
    await page.click('dialog[open] .period button', '7 дней')
    await page.until('the same period on the page', `document.querySelector('.page-head .period [aria-pressed="true"]')?.innerText === '7 дней'`)
    await page.click('dialog[open] .period button', '24 часа')
    await page.click('dialog[open] .modal-head button', 'Закрыть')
    await page.until('the page again', `!document.querySelector('dialog[open]')`)
  })

  await step('Torrents are counted and cut off on a server and told of, the report names nobody', async () => {
    await page.go(`${base}/infra/nodes`)
    const own = await addNode({ hostname: 'Раздающий', torrent: { mode: 'watch' }, xray: { accessLog: '/var/log/remnanode/access.log' } })
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    await page.go(`${base}/infra/torrents`)
    const box = `[...document.querySelectorAll('.tor-node')].find((x) => x.innerText.includes('Раздающий'))`
    const press = (label) => page.get(`[...${box}.querySelectorAll('button')].find((x) => x.innerText === '${label}').click()`)
    const says = (what, text, mode) => page.until(what, `${box}?.querySelector('small').innerText.startsWith('${text}') && ${box}.querySelector('[aria-pressed="true"]').innerText === '${mode}'`, 15_000)
    await says('the switch', 'выключается', 'Выкл')
    await press('Считать')
    await says('the watch', 'считает', 'Считать')
    await press('Блокировать')
    await page.click('dialog[open] button', 'Отмена')
    await says('the watch after «Отмена»', 'считает', 'Считать')
    await press('Блокировать')
    await page.click('dialog[open] button', 'Блокировать')
    await says('an agent that cannot block', 'пока только считает', 'Блокировать')
    own.info.torrent = { mode: 'block', block: true }
    await says('the blocking', 'блокирует', 'Блокировать')
    await page.type('Порты участников, которые не блокировать', '27032, 80')
    await page.click('.tor-ports button', 'Сохранить')
    await page.text('не порт: 80')
    await page.type('Порты участников, которые не блокировать', '27032 6112')
    await page.click('.tor-ports button', 'Сохранить')
    await page.until('the ports', `document.querySelector('.tor-ports input').value === '6112, 27032'`)
    const told = await own.sync()
    if (JSON.stringify(told.torrent) !== '{"mode":"block","ports":[6112,27032]}') throw new Error(`The node is told ${JSON.stringify(told.torrent)}`)
    const ago = (windows) => new Date((Math.floor(Date.now() / 300_000) - windows) * 300_000).toISOString()
    const from = ago(1)
    await own.sync({
      // It counted for the whole hour, but for 20 minutes in the middle.
      torrent: [...[2, 3, 4, 9, 10, 11, 12].map((n) => ({ from: ago(n), secs: 300 })), {
        from, secs: 300, all: 4e9, udp: 9e8, tcp: 1e8, web: 2e9, rest: 6e8, block: true, cut: 37,
        users: [{ u: 'качает', ip: '198.51.100.9', ports: 1, conns: 2, udp: 8e8, tcp: 1e8, guess: 6e7, maybe: 4, maybeTcp: 5e8, cut: 36, peers: 10, swarm: [{ p: 27032, n: 8 }] }, { ports: 1, udp: 1e8 }],
        others: [{ u: 'играет', ip: '198.51.100.10', h: '203.0.113.5', p: 5222, n: 3, cut: true }],
      }],
    })
    await page.go(`${base}/infra/torrents?range=hour`)
    await page.until('the client', `[...document.querySelectorAll('.dest-row')].some((x) => x.innerText.includes('качает') && x.innerText.includes('858 МБ') && x.innerText.includes('до 10 собеседников') && x.innerText.includes('похоже на обновление игры'))`)
    await page.until('whom blocking would hit', `[...document.querySelectorAll('.rej-tr')].some((x) => x.innerText.includes('203.0.113.5:5222') && x.innerText.includes('играет') && x.innerText.includes('оборвало'))`)
    await page.text('25% трафика')
    await page.until('the chart from edge to edge, the hole explained', `(() => {
      const c = [...document.querySelectorAll('.chart')].find((x) => x.innerText.includes('Торренты за 5 минут'))
      const line = c?.querySelector('path[stroke-linecap]')?.getAttribute('d') || ''
      const [first, last] = [/^M([\\d.]+),/, /([\\d.]+),[\\d.]+$/].map((x) => Number(x.exec(line)?.[1]))
      return line.split('M').length === 3 && first < 47 && last > Number(c.querySelector('svg').getAttribute('width')) - 11 && document.body.innerText.includes('Где на графике нет линии, торренты не считались')
    })()`)
    await page.text('37 участников раздач оборвано')
    await page.text('оборвано 36 участников')
    await page.text('ещё под вопросом: 477 МБ')
    await page.text('из них по поведению: 57 МБ')
    await page.text('торренты 954 МБ, под вопросом 477 МБ, сайты 1,9 ГБ, другой TCP 95 МБ, прочее 381 МБ.')
    const text = await page.get(`fetch('api/torrents/report?range=hour', { headers: { 'X-Requested-With': 'MRSmith' } }).then((r) => r.text())`)
    if (!text.includes('клиент 1: 762.9 МБ / 95.4 МБ / 57.2 МБ')) throw new Error(`Not in the report: ${text}`)
    for (const name of ['качает', 'играет', '198.51.100', '203.0.113', 'Раздающий']) if (text.includes(name)) throw new Error(`The report tells ${name}`)
    own.stop()
    await send('DELETE', `nodes/${own.id}`)
  }, /HTTP 400 .*\/torrents\/ports/)

  await step('A node with the core fork offers another release of it, «Переустановить» starts with its settings', async () => {
    const setup = { version: 'v9.9.9', nodePort: 3333, stub: 'none', xhttpPath: '/own/', grpcPath: '/rpc', core: true, logs: true, logDays: 9 }
    await page.go(`${base}/infra/nodes`)
    const own = await addNode({ hostname: 'Со своим ядром', nodeImages: ['legiz'], remnanode: { installed: true, byAgent: true, base: 'remnanode', domain: 'de.example.com', image: 'remnawave/node:v9.9.9', state: 'running', core: '26.11.10-1249', customCore: true, setup } })
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    const block = `[...document.querySelectorAll('.panel')].find((x) => x.querySelector('h2')?.innerText === 'Remnanode')`
    const has = (label) => `[...(${block}?.querySelectorAll('button') || [])].some((x) => x.innerText === '${label}')`
    const value = (label) => `(() => { const l = [...document.querySelectorAll('dialog[open] label')].find((x) => x.innerText.startsWith('${label}')); return l && document.getElementById(l.htmlFor)?.value })()`
    await page.go(`${base}/infra/nodes/${own.id}?tab=docker`)
    await page.until('the button', has('Обновить ядро'))

    await page.click('button', 'Переустановить')
    for (const [label, want] of [['Образ', ''], ['Тег образа', 'v9.9.9'], ['Порт ноды', '3333'], ['XHTTP', '/own/'], ['gRPC', '/rpc'], ['Версия ядра', 'v26.11.10-1249'], ['Хранить логи', '9']]) {
      await page.until(`${label}: ${want}`, `${value(label)} === '${want}'`)
    }
    await page.get(`(() => { const s = [...document.querySelectorAll('dialog[open] select')].find((x) => [...x.options].some((o) => o.value === 'legiz')); s.value = 'legiz'; s.dispatchEvent(new Event('change', { bubbles: true })) })()`)
    await page.until('no core beside the one in the image', `${value('Версия ядра')} === undefined && document.querySelector('dialog[open]').innerText.includes('Уже встроено в образ legiz')`)
    await page.click('dialog[open] button', 'Отмена')

    await page.click('button', 'Обновить ядро')
    await page.type('Версия ядра', 'v26.11.10-1249')
    await page.text('Эта версия уже стоит')
    await page.type('Версия ядра', 'v26.12.23-1733')
    await page.click('dialog[open] button', 'Обновить ядро')
    await page.until('the job', `!document.querySelector('dialog[open]') && ${block}.innerText.includes('Обновление ядра Xray')`)
    const { jobs } = await api(`nodes/${own.id}/jobs`)
    if (jobs[0].kind !== 'core' || jobs[0].core.tag !== 'v26.12.23-1733') throw new Error(`The job is ${JSON.stringify(jobs[0])}`)

    // The core of the image is not ours to change.
    own.info.remnanode.customCore = false
    await own.sync()
    await page.go(`${base}/infra/nodes/${own.id}?tab=docker`)
    await page.until('no button', `${has('Обновить')} && !${has('Обновить ядро')}`)
    own.stop()
    await send('DELETE', `nodes/${own.id}`)
  }, /HTTP 409 .*\/containers/) // this server has no Docker to ask

  await step('The help of «Торренты» says that it is an experiment, and closes', async () => {
    await page.go(`${base}/infra/torrents`)
    await page.click('button', 'Справка')
    await page.until('the help', `document.querySelector('dialog[open]')?.innerText.includes('экспериментальный режим')`)
    await page.click('dialog[open] button', 'Понятно')
    await page.until('the help to close', `!document.querySelector('dialog[open]')`)
  })

  await step('«Россия» passes over a server ticked in its settings', async () => {
    // Well before the visits of the journal above: sent for the same five minutes, these would take their place.
    const from = Math.floor(Date.now() / 300_000) * 300_000 - 1_800_000
    await node.sync({ xray: [{ from: new Date(from).toISOString(), conns: [{ u: '101', ip: '198.51.100.9', n: 7 }], dests: [{ u: '101', ip: '198.51.100.9', h: 'shop.ozon.ru', p: 443, n: 7, s: 10 }] }] })
    const settings = async () => {
      await page.click('.ru-filter .btn-ghost')
      await page.until('the servers to tick', `!!document.querySelector('.ru-nodes input')`)
    }
    const warned = `document.body.innerText.includes('Клиенты ходили на российские адреса')`
    await page.go(`${base}/infra/xray?ru=1`)
    await page.until('the warning', warned)
    await page.until('the site', `document.querySelector('.dest-item, .panel')?.closest('main').innerText.includes('ozon.ru')`)
    await settings()
    await page.click('.ru-nodes label')
    await page.click('.modal button', 'Сохранить')
    await page.text('Она исключена в настройках фильтра')
    await page.until('no warning', `!(${warned})`)
    await page.text('За этот период пусто') // at once, not with the next question in a minute
    await page.go(`${base}/infra/xray?ru=1`)
    await page.text('За этот период пусто')
    if (await page.get(warned)) throw new Error('The warning is back after a reload')
    await settings()
    if (!(await page.until('the tick', `document.querySelector('.ru-nodes input').checked`))) throw new Error('The tick is gone')
  })

  await step('A short address and its copy button stand in one line', async () => {
    await page.go(`${base}/infra/xray?list=ip`)
    const tall = await page.until('the address', `(() => { const b = [...document.querySelectorAll('.dest-ip b')].find((x) => x.innerText === '203.0.113.77'); return b && { h: b.getBoundingClientRect().height, line: parseFloat(getComputedStyle(b).lineHeight) || 20 } })()`)
    if (tall.h > tall.line * 1.5) throw new Error(`It takes ${tall.h} px, a line is ${tall.line} px`)
  })

  await step('«Загрузки» name the client by the address it connected to a node from', async () => {
    const at = new Date(Math.floor(Date.now() / 300_000) * 300_000 - 300_000).toISOString()
    const ip = '198.51.100.30'
    await node.sync({ xray: [{ from: at, conns: [{ u: '303', ip, n: 1 }], dests: [{ u: '303', ip, h: 'two.example', p: 443, n: 1, s: 9 }] }] })
    const [{ slug }] = (await sets()).filter((s) => s.name === 'Проверка набора')
    // The address comes from the proxy in front of the panel.
    for (const agent of ['mihomo/1.19.34', 'clash-verge/v2.4.3']) await fetch(`${base}/r/${slug}.mrs`, { headers: { 'User-Agent': agent, 'X-Forwarded-For': ip } }).then((r) => r.arrayBuffer())
    await page.go(`${base}/downloads`)
    // One client, however many programs it has.
    const rows = await page.until('the client', `document.querySelectorAll('.fetcher-item').length && [...document.querySelectorAll('.fetcher-item')].map((x) => x.innerText)`)
    const its = rows.filter((r) => r.includes('303') || r.includes(ip))
    if (its.length !== 1 || !its[0].includes('303') || !its[0].includes(ip)) throw new Error(`Clients: ${rows.join('|')}`)
    await page.click('.fetcher-item', '303')
    await page.text('Clash Verge')
    await page.click('button', 'Все его запросы')
    await page.until('the requests', `document.querySelectorAll('.hit:not(.fetcher-th)').length === 2 && document.querySelector('.who-chip')?.innerText.includes('303')`)
  })

  await step('Digits that turn stay under the server opened over them', async () => {
    await page.go(`${base}/infra/nodes`)
    await page.until('a digit that turns', `document.querySelector('.srv-item .ctr-cell')`, 30_000)
    // Every frame while it slides out: what lies on top where a digit is behind it.
    await page.get(`(() => {
      const w = (window.__digits = { under: 0, over: 0 })
      const look = () => {
        const edge = document.querySelector('.drawer')?.getBoundingClientRect().left ?? Infinity
        for (const c of document.querySelectorAll('.srv-item .ctr-cell')) {
          const r = c.getBoundingClientRect()
          if (c.style.visibility !== 'hidden' && r.left > edge) w[document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2) === c ? 'over' : 'under']++
        }
        requestAnimationFrame(look)
      }
      look()
    })()`)
    await page.click('row', 'Испытание')
    await page.until('the panel', `document.querySelector('.drawer')?.getBoundingClientRect().right <= innerWidth + 1`)
    const { under, over } = await page.get('window.__digits')
    if (over) throw new Error(`Digits lay over the server ${over} times`)
    if (!under) throw new Error('No digit turned while the server was opened: nothing was checked')
  }, usual)

  await step('The last minute has no holes: after the hour, and after a tab that was hidden', async () => {
    await page.go(`${base}/infra/nodes`)
    const own = await addNode({ hostname: 'Живой' })
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    const asked = () => page.get(`performance.getEntriesByType('resource').filter((e) => e.name.includes('/metrics')).length`)
    const pieces = `[...document.querySelectorAll('.drawer .chart path[stroke-linecap]')].map((x) => x.getAttribute('d').split('M').length - 1)`
    const whole = async (when) => {
      await page.until(`samples of a second ${when}`, `document.querySelectorAll('.drawer .chart-box').length >= 4`)
      await wait(2500)
      await own.report() // later than the first of them, as it happens
      await page.until(`lines without holes ${when}`, `(() => { const n = ${pieces}; return n.length >= 6 && n.every((x) => x === 1) })()`, 5000).catch(async (e) => {
        throw new Error(`${e.message}; pieces: ${await page.get(`${pieces}.join()`)}`)
      })
    }
    const show = (yes) => page.get(`(() => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => ${!yes} }); document.dispatchEvent(new Event('visibilitychange')) })()`)
    try {
      await page.go(`${base}/infra/nodes/${own.id}`)
      await page.until('the hour', `document.querySelectorAll('.drawer .chart-box').length >= 4`)
      own.everySecond()
      own.pass(40)
      await page.click('.drawer .segmented button', '1 мин')
      await whole('after the hour')
      await show(false)
      own.pass(40)
      await wait(500)
      await show(true)
      await whole('after a hidden tab')
      const before = await asked()
      await page.click('.drawer .segmented button', 'Час')
      for (let i = 0; i < 30 && (await asked()) === before; i++) await wait(100)
      if ((await asked()) === before) throw new Error('The hour stands still for a while on the way back')
    } finally {
      own.stop()
      await send('DELETE', `nodes/${own.id}`)
    }
  }, usual)

  await step('Breaks of the connection are listed, one opens the charts around it', async () => {
    await page.go(`${base}/infra/nodes`)
    const own = await addNode({ hostname: 'Обрывистый', breaks: true })
    await page.text('подключилась', 15_000)
    await page.click('dialog[open] button', 'Готово')
    try {
      await page.go(`${base}/infra/nodes/${own.id}`)
      await page.text('обрывов не было')
      const at = (ago) => new Date(Date.now() - ago * 1000).toISOString()
      await own.sync({ breaks: [{ from: at(600), to: at(572), kind: 'net' }, { from: at(300), to: at(275), kind: 'stall' }] })
      await page.go(`${base}/infra/nodes/${own.id}`)
      await page.text('Сервер был без интернета')
      await page.text('Сервер замирал')
      await page.text('28 с')
      await page.size(390, 844)
      const over = await page.get(`(() => { const t = document.querySelector('.brk-table').parentElement; return t.scrollWidth - t.clientWidth })()`)
      await page.size(1366, 860)
      if (over > 0) throw new Error(`On a phone it goes ${over} px past the edge`)
      await page.click('.drawer .atk-row', 'Сервер был без интернета')
      await page.until('the charts around it', `document.querySelector('.drawer .zoombar')`)
    } finally {
      own.stop()
      await send('DELETE', `nodes/${own.id}`)
    }
  }, usual)

  // A month of a chart is made of averages: a surge must not drown in them.
  await step('A surge stays visible on the chart of a month', async () => {
    const from = Date.now()
    const calm = { load: [0, 0, 0], memUsed: 1e9, memTotal: 8e9, swapUsed: 0, swapTotal: 0, diskUsed: 1e9, diskTotal: 4e10, rxBps: 0, txBps: 0, rxPps: 0, txPps: 0, conntrack: 0, conntrackMax: 0, tcpEstab: 0, synCookies: 0, listenDrops: 0 }
    await node.sync({ samples: [5, 97, 5].map((cpu, i) => ({ ...calm, at: new Date(from + i * 300).toISOString(), cpu })) })
    await page.go(`${base}/infra/nodes/${node.id}`)
    await page.click('.drawer .segmented button', '30 дней')
    // The former period stays on the chart until the month has come.
    let tip = ''
    for (let i = 0; i < 40 && !/среднее за .* [чд]$/.test(tip); i++) {
      await wait(100)
      await page.get(`document.querySelector('.drawer .chart-box')?.focus()`)
      await page.key('ArrowLeft', 37)
      tip = (await page.get(`document.querySelector('.drawer .chart-tip')?.innerText`)) || ''
    }
    if (!tip.includes('пик 97%')) throw new Error(`The hint says: ${tip}`)
  })

  await step('What is said of updates leads to «Обновления»', async () => {
    await page.go(`${base}/infra/nodes`)
    const other = await addNode({ hostname: 'updates-1', system: { updates: 'agent', rebootRequired: true }, packages: { total: 3, security: 1 } })
    try {
      const there = `location.pathname.endsWith('${other.id}') && location.search === '?tab=updates'`
      await page.go(`${base}/infra/nodes/${other.id}?tab=server`)
      await page.click('.drawer a', 'Список во вкладке')
      await page.until('the tab', there)
      await send('POST', `nodes/${other.id}/jobs`, { kind: 'packages' })
      await page.go(`${base}/infra/nodes`)
      await page.click('.side-job', 'Проверка обновлений')
      await page.until('the tab', there)
    } finally {
      other.stop()
      await send('DELETE', `nodes/${other.id}`)
    }
    await page.go(`${base}/infra/nodes`)
    await page.until('the row', `__see.find('row', 'Испытание')`)
  })

  await step('Old agents are all updated with one button', async () => {
    await page.go(`${base}/infra/nodes`)
    const one = await addNode({ hostname: 'old-1', agent: '1.0.0' })
    await page.go(`${base}/infra/nodes`)
    const two = await addNode({ hostname: 'old-2', agent: '1.0.0' })
    const row = (n, text) => page.until(`«${text}» at ${n.info.hostname}`, `[...document.querySelectorAll('dialog[open] .agents-row')].some((x) => x.innerText.includes('${n.info.hostname}') && x.innerText.includes('${text}'))`)
    const says = async (n, status, more = {}) => {
      const { job } = await n.sync()
      n.job = job || n.job
      if (n.job?.kind !== 'agent') throw new Error(`${n.info.hostname} got the job ${JSON.stringify(n.job)}`)
      await n.sync({ job: { id: n.job.id, kind: 'agent', status, ...more } })
    }
    try {
      await page.go(`${base}/infra/nodes`)
      await page.click('.nodes-bar button', 'Обновить агентов: 2')
      await page.click('dialog[open] .modal-foot button', 'Обновить: 2 ноды')
      await row(one, 'Ждёт агента')
      await row(two, 'Ждёт агента')
      await says(one, 'running', { steps: [{ name: 'download', title: 'Скачивание агента', status: 'run' }] })
      await says(two, 'failed', { error: 'места нет' })
      await row(one, 'Скачивание агента')
      await row(two, 'места нет')
      await says(one, 'done')
      await row(one, 'Перезапускается')
      one.info.agent = (await api('auth/me')).version
      await one.sync()
      await row(one, 'Обновлён')
      // The one that failed can be tried again.
      await page.click('dialog[open] .modal-foot button', 'Обновить: 1 нода')
      await row(two, 'Ждёт агента')
      two.info.agent = one.info.agent
      await says(two, 'done')
      await row(two, 'Обновлён')
      await page.until('nothing left to update', `!document.querySelector('dialog[open] .modal-foot .btn-primary')`)
      await page.click('dialog[open] .modal-foot button', 'Закрыть')
      await page.until('no button any more', `!document.querySelector('.nodes-bar').innerText.includes('Обновить агентов')`)
    } finally {
      for (const n of [one, two]) {
        n.stop()
        await send('DELETE', `nodes/${n.id}`)
      }
    }
  })

  await step('«Обновления» shows new Docker images and updates the chosen containers', async () => {
    const at = new Date().toISOString()
    const items = [
      { name: 'caddy', image: 'caddy:2', version: '2.10.1', built: '2026-11-14T00:43:31Z', new: true },
      { name: 'byhand', image: 'redis:7', new: true, fixed: true, note: 'запущен не через docker compose: обновите его на сервере' },
      { name: 'remnanode', image: 'remnawave/node:latest', role: 'node', new: true },
      { name: 'remnanode-proxy', image: 'nginx:latest', role: 'nginx' },
    ]
    const other = await addNode({ hostname: 'images-1', nodeImages: ['legiz'], packages: { total: 2, security: 0 }, docker: { at, every: 12, items } })
    try {
      await page.go(`${base}/infra/nodes/${other.id}?tab=updates`)
      const rows = `[...document.querySelectorAll('#images .img-row')].map((x) => x.innerText.replace(/\\s+/g, ' '))`
      await page.until('the containers', `${rows}.length === 4`)
      const got = await page.get(rows)
      const buttons = await page.get(`[...document.querySelectorAll('#images .img-row')].map((x) => x.querySelectorAll('button').length).join('')`)
      if (!got[1].includes('не через docker compose') || !got[3].includes('Последний') || buttons !== '1010') throw new Error(`${buttons}: ${JSON.stringify(got)}`)
      if ((await page.get(`document.querySelector('.drawer .node-tabs .tab-count')?.innerText`)) !== '4') throw new Error('The tab does not count them')
      await page.click('#images button', 'Обновить все: 2')
      await page.until('the warnings', `/caddy, remnanode[^]*Клиенты этой ноды отключатся[^]*сначала сделайте её копию/.test(document.querySelector('dialog[open]')?.innerText)`)
      await page.click('dialog[open] button', 'Обновить 2 контейнера')
      await page.until('the job', `!document.querySelector('dialog[open]') && document.querySelector('#images')?.innerText.includes('Обновление образов: caddy, remnanode')`)
      const { jobs } = await api(`nodes/${other.id}/jobs`)
      if (jobs[0].kind !== 'images' || jobs[0].images.names.join() !== 'caddy,remnanode') throw new Error(`The job is ${JSON.stringify(jobs[0])}`)
    } finally {
      other.stop()
      await send('DELETE', `nodes/${other.id}`)
    }
    await page.go(`${base}/infra/nodes`)
    await page.until('the row', `__see.find('row', 'Испытание')`)
  })

  await step('The search finds a server and a page', async () => {
    await page.key('k', 75, { code: 'KeyK', modifiers: 2 })
    await page.until('the search', `document.activeElement?.closest('dialog, .finder')`)
    await page.cmd('Input.insertText', { text: 'испыт' })
    await page.until('the server', `document.querySelector('dialog[open]').innerText.includes('Испытание')`)
    await page.key('Enter', 13)
    await page.until('its panel', `/nodes\\/\\w+/.test(location.pathname) && document.querySelector('.drawer')`)
    await page.until('the search to leave', `!document.querySelector('.finder input')`)
    await page.key('k', 75, { code: 'KeyK', modifiers: 2 })
    await page.until('the search', `document.activeElement?.closest('.finder')`)
    await page.cmd('Input.insertText', { text: 'испыт обновления' })
    await page.until('the page of updates', `document.querySelector('dialog[open]')?.innerText.includes('Испытание: Обновления')`)
    await page.key('Enter', 13)
    await page.until('the tab', `location.search === '?tab=updates'`)
  })

  // Every page, wide and as on a phone: something on it, nothing broken, nothing past the edge.
  const [set, bad] = (await sets()).sort((a) => (a.name === 'Недоступный' ? 1 : -1)).map((r) => r.id)
  const pages = [
    '/', '/infra/nodes', `/infra/nodes/${node.id}`, ...['docker', 'protect', 'server', 'updates', 'check', 'certs'].map((t) => `/infra/nodes/${node.id}?tab=${t}`),
    '/infra/map', '/infra/protect', '/infra/protect?tab=profile', '/infra/protect?tab=lists', '/infra/security', '/infra/security?tab=bans', '/infra/security?tab=lists',
    '/infra/xray', '/infra/xray?tab=visits', '/infra/xray?tab=users', '/infra/xray?tab=errors', '/infra/torrents', '/infra/certs', '/rulesets', '/rulesets/new', `/rulesets/${set}`, `/rulesets/${set}/edit`, `/rulesets/${bad}`,
    '/audit', '/convert', '/storage', '/mirror', '/downloads', ...['access', 'nodes', 'notify', 'ip', 'backup', 'server'].map((t) => `/settings?tab=${t}`),
  ]
  for (const [w, h, name] of [[1366, 860, 'on a computer'], [390, 844, 'on a phone']]) {
    await step(
      `All ${pages.length} pages open ${name}`,
      async () => {
        await page.size(w, h)
        const wrong = []
        for (const p of pages) {
          await page.go(base + p)
          await page.until(`${p}: something on it`, `(document.querySelector('.drawer') || document.querySelector('main'))?.innerText.trim().length > 20 && !document.querySelector(':is(main, .drawer) :is(.loading, .chart-ahead, .donut.is-ahead)')`)
          await wait(120)
          const bad = await page.get(`(() => {
            const text = document.body.innerText, out = []
            const odd = /\\b(undefined|NaN|Invalid Date)\\b|\\[object /.exec(text)
            if (odd) out.push('says ' + odd[0])
            if (text.includes('Страница не открылась')) out.push('fell over')
            const over = document.documentElement.scrollWidth - innerWidth
            if (over > 1) out.push('goes ' + over + ' px past the edge')
            return out
          })()`)
          wrong.push(...bad.map((b) => `${p} ${b}`), ...page.troubles(usual).map((t) => `${p} ${t}`))
        }
        if (wrong.length) throw new Error(wrong.join('\n    '))
      },
    )
  }
  await step('A ban on a phone says for what, where and until when', async () => {
    await node.sync({ crowdsec: [{ id: 7, value: '203.0.113.50', scope: 'Ip', type: 'ban', origin: 'crowdsec', scenario: 'crowdsecurity/ssh-bf', until: new Date(Date.now() + 3 * 3600_000).toISOString() }] })
    await page.go(`${base}/infra/security?tab=bans`)
    const row = await page.until('the ban', `[...document.querySelectorAll('.cs-tr')].find((x) => x.innerText.includes('203.0.113.50'))?.innerText.replace(/\\s+/g, ' ')`)
    for (const want of ['ssh-bf', 'Испытание', 'до ', 'Разбанить']) if (!row.includes(want)) throw new Error(`No «${want}» in it: ${row}`)
  }, usual)
  await step('Taps on a phone do not reload the page: it is not pulled down', async () => {
    await page.go(`${base}/infra/nodes`)
    const how = await page.get('getComputedStyle(document.documentElement).overscrollBehaviorY')
    if (how !== 'contain') throw new Error(`The browser may pull the page down: ${how}`)
  }, usual)
  await step('The list of servers on the map fits on a phone', async () => {
    await page.go(`${base}/infra/map`)
    await page.click('button', 'Ноды на карте')
    await page.click('.map-nodes-menu button', 'Скрыть')
    const over = await page.get('document.documentElement.scrollWidth - innerWidth')
    if (over > 1) throw new Error(`The page goes ${over} px past the edge`)
  }, usual)
  await step('Dates chosen in the calendar fit on a phone', async () => {
    await page.go(`${base}/infra/nodes`)
    await page.click('button', 'Выбрать даты')
    await page.click('button', 'Весь месяц')
    await page.until('the calendar to close', `!document.querySelector('.cal-pop:popover-open')`)
    await wait(200)
    const over = await page.get('document.documentElement.scrollWidth - innerWidth')
    if (over > 1) throw new Error(`The page goes ${over} px past the edge`)
  })
  await page.size(1366, 860)

  // A machine without a video card shows the former globe instead: both are right, an empty page is not.
  await step('The map opens the Earth with its journal, or the former globe', async () => {
    await page.go(`${base}/infra/map`)
    await page.until('a map', `document.querySelector('.earth-globe.is-on') || (!document.querySelector('.earth') && document.querySelector('main canvas'))`, 20_000)
    if (await page.get(`!document.querySelector('.earth')`)) return
    for (const w of [1024, 1180, 1366, 1440, 1600]) {
      await page.size(w, 860)
      await wait(300)
      const over = await page.get(`(() => {
        const all = [...document.querySelectorAll('.earth-top > *, .earth-right, .earth-says > *, .earth-now')].map((e) => [e.className, e.getBoundingClientRect()]).filter(([, r]) => r.width)
        return all.flatMap(([a, p], i) => all.slice(i + 1).filter(([, q]) => p.left < q.right - 1 && q.left < p.right - 1 && p.top < q.bottom - 1 && q.top < p.bottom - 1).map(([b]) => a + ' and ' + b))
      })()`)
      if (over.length) throw new Error(`At ${w} px one lies over another: ${over}`)
    }
    await page.size(1366, 860)
    await page.click('button', 'Карта на весь экран')
    await page.until('the whole screen', `document.documentElement.classList.contains('earth-wide') && !document.querySelector('.side')?.offsetWidth`)
    // a browser without a window does not give the screen: the page says so
    await page.until('the screen or a word about it', `document.fullscreenElement || [...document.querySelectorAll('.toast')].some((t) => t.innerText.includes('весь экран'))`)
    await page.click('button', 'Выйти из полного экрана')
    await page.until('the menu again', `!document.documentElement.classList.contains('earth-wide') && document.querySelector('.side').offsetWidth`)
    await page.click('button', 'Журнал')
    await page.until('the journal', `document.querySelector('.earth-journal.is-open')`)
    await page.click('button', 'Свернуть журнал')
    await page.until('the journal to close', `!document.querySelector('.earth-journal.is-open')`)
    await page.click('button', 'Настройки карты')
    // borders and names come with their switches
    for (const name of ['Границы стран', 'Названия стран', 'Названия городов']) await page.click('.earth-menu label', name)
    await page.until('the borders and the names', `['borders.bin', 'places.bin'].every((f) => performance.getEntriesByType('resource').some((e) => e.name.endsWith(f)))`)
    for (const name of ['Границы стран', 'Названия стран', 'Названия городов']) await page.click('.earth-menu label', name)
    await page.click('.earth-menu button', 'Плоская')
    await page.until('the flat map', `!document.querySelector('.earth') && document.querySelector('main canvas')`)
    await page.click('.wm-side button', 'Земля')
    await page.until('the Earth again', `document.querySelector('.earth-globe.is-on')`, 20_000)
  }, usual)

  await step(
    'A tab left open over an update takes the new version',
    async () => {
      await page.go(`${base}/`)
      // The file of the page is gone, as after an update; the reload finds the new one.
      let lost = 0
      await page.cmd('Network.setCacheDisabled', { cacheDisabled: true })
      await page.cmd('Fetch.enable', { patterns: [{ urlPattern: '*/assets/Converter-*.js' }] })
      page.onPaused((requestId) => (lost++ ? page.cmd('Fetch.continueRequest', { requestId }) : page.cmd('Fetch.failRequest', { requestId, errorReason: 'Failed' })))
      await page.go(`${base}/convert`)
      await page.until('the page', `document.querySelector('main h1')?.innerText.includes('Конвертер')`)
      await page.cmd('Fetch.disable')
      await page.cmd('Network.setCacheDisabled', { cacheDisabled: false })
      if (lost < 2) throw new Error(`The file was asked for ${lost} times, not twice`)
    },
    /Failed|ERR_|module/i,
  )
}

console.log(`Interface tests, ${base}`)
const began = Date.now()
// Two minutes are usual. Far beyond that something hangs.
setTimeout(() => {
  console.log('  FAIL  not finished in 4 minutes')
  void tidy().finally(() => process.exit(1))
}, 240_000).unref()
try {
  await run()
} catch (e) {
  failed.push('run')
  console.log(`  FAIL  ${e.stack}`)
} finally {
  await tidy()
}
console.log(failed.length ? `\n${failed.length} failed` : `\nAll passed in ${Math.round((Date.now() - began) / 1000)} s`)
process.exit(failed.length ? 1 : 0)
