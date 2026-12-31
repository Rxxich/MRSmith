// A server that is not there: enrolls like the agent and reports made-up figures.
const GB = 1024 ** 3

export async function startNode(base, code, version, other = {}) {
  const post = async (path, body, token) => {
    const r = await fetch(base + path, { method: 'POST', headers: { 'Content-Type': 'application/json', ...(token && { Authorization: `Bearer ${token}` }) }, body: JSON.stringify(body) })
    if (!r.ok) throw new Error(`${path}: ${r.status} ${await r.text()}`)
    return r.json()
  }
  const info = { hostname: 'test-1', os: 'Debian GNU/Linux 13 (trixie)', kernel: '6.12.0', arch: 'amd64', cpus: 4, cpuCores: 2, cpuModel: 'Test CPU', memTotal: 8 * GB, diskTotal: 40 * GB, agent: version, mode: 'manage', addrs: ['203.0.113.7'], ...other }
  const { nodeId, token } = await post('/agent/v1/enroll', { code, info })
  let ahead = 0 // of our clock
  const held = []
  let told = 0 // samples: each has another CPU than the one before, or no digit would turn
  const sampleAt = (n) => ({
    at: new Date(n).toISOString(), cpu: 20 + (told++ % 7), load: [0.4, 0.3, 0.2], memUsed: 3 * GB, memTotal: 8 * GB, swapUsed: 0, swapTotal: 0,
    diskUsed: Math.round(40 * GB * node.disk), diskTotal: 40 * GB, rxBps: 2e6, txBps: 3e6, rxPps: 900, txPps: 800, conntrack: 300, conntrackMax: 262144, tcpEstab: 40, synCookies: 0, listenDrops: 0,
  })
  const node = {
    id: nodeId,
    info,
    /** Share of the disk in use. */
    disk: 0.4,
    sync: (more = {}) => post('/agent/v1/sync', { info, samples: [sampleAt(Date.now() + ahead)], ...more }, token),
    stop() {
      clearInterval(timer)
      clearInterval(seconds)
    },
    /** From here on its samples go as the agent sends them: those of a second at once, the usual ones with a report. */
    everySecond() {
      clearInterval(timer)
      seconds = setInterval(() => post('/agent/v1/live', { samples: [sampleAt(Date.now() + ahead)] }, token).catch(() => {}), 1000)
    },
    /** Time goes by on its clock: there are only usual samples of it, and they have not been sent. */
    pass(sec) {
      for (let s = 10; s < sec; s += 10) held.push(sampleAt(Date.now() + ahead + s * 1000))
      ahead += sec * 1000
    },
    report: () => node.sync({ samples: held.splice(0) }),
  }
  let seconds
  await node.sync()
  const timer = setInterval(() => node.sync().catch(() => {}), 2000)
  return node
}
