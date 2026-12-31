import type { Behavior, Counter, InputFormat, Me, OutputFormat, Ruleset } from './types'

const pluralRules = new Intl.PluralRules('ru')

/** plural(5, ['правило', 'правила', 'правил']) → "правил" */
export function plural(n: number, forms: [string, string, string]): string {
  const rule = pluralRules.select(n)
  if (rule === 'one') return forms[0]
  if (rule === 'few') return forms[1]
  return forms[2]
}

const num = new Intl.NumberFormat('ru')
export const fmtNum = (n: number) => num.format(n)
// Kept ready: toLocaleString makes a new one for every number.
const num0 = new Intl.NumberFormat('ru', { maximumFractionDigits: 0 })
const num1 = new Intl.NumberFormat('ru', { maximumFractionDigits: 1 })
const num2 = new Intl.NumberFormat('ru', { maximumFractionDigits: 2 })
/** So many digits after the comma, always: "0,40". */
export const fixed = (n: number, digits: number) => n.toFixed(digits).replace('.', ',')
export const fmtNum1 = (n: number) => num1.format(n)
export const fmtNum2 = (n: number) => num2.format(n)

export function count(n: number, forms: [string, string, string]): string {
  return `${fmtNum(n)} ${plural(n, forms)}`
}

export const RULES: [string, string, string] = ['правило', 'правила', 'правил']
export const DOWNLOADS: [string, string, string] = ['скачивание', 'скачивания', 'скачиваний']
export const CHECKS: [string, string, string] = ['проверка обновления', 'проверки обновления', 'проверок обновления']

/** Sums the counters of every published format of a rule set. */
export function rulesetDownloads(rs: Ruleset): Counter {
  const total: Counter = { downloads: 0, checks: 0 }
  for (const c of Object.values(rs.downloads || {})) {
    if (!c) continue
    total.downloads += c.downloads
    total.checks += c.checks
    if (c.lastAt && (!total.lastAt || c.lastAt > total.lastAt)) total.lastAt = c.lastAt
  }
  return total
}

/** One line for a counter: "12 скачиваний, 40 проверок обновления". */
export function counterText(c?: Counter): string {
  if (!c || (!c.downloads && !c.checks)) return 'ещё не скачивали'
  const parts = [count(c.downloads, DOWNLOADS)]
  if (c.checks) parts.push(count(c.checks, CHECKS))
  return parts.join(', ')
}

const CHECK_HINT =
  'Проверка обновления: клиент спросил, не изменился ли файл, и получил ответ «не изменился», поэтому скачивать его заново не пришлось.'

export function counterTitle(c?: Counter): string {
  if (!c || (!c.downloads && !c.checks)) return 'По публичной ссылке файл ещё не запрашивали'
  return `${counterText(c)}. Последний запрос ${relTime(c.lastAt)}.${c.checks ? ' ' + CHECK_HINT : ''}`
}

const APPS: [RegExp, string][] = [
  [/mihomo/i, 'mihomo'],
  [/clash[-. ]?verge/i, 'Clash Verge'],
  [/flclash/i, 'FlClash'],
  [/clashx/i, 'ClashX'],
  [/clash[-. ]?meta/i, 'Clash Meta'],
  [/clash[-. ]?mi/i, 'Clash Mi'],
  [/stash/i, 'Stash'],
  [/sing-?box/i, 'sing-box'],
  [/hiddify/i, 'Hiddify'],
  [/nekobox|nekoray/i, 'NekoBox'],
  [/v2rayn/i, 'v2rayN'],
  [/karing/i, 'Karing'],
  [/koala/i, 'Koala Clash'],
  [/clash/i, 'Clash'],
  [/^curl\//i, 'curl'],
  [/^wget/i, 'Wget'],
  [/go-http-client/i, 'Go-клиент'],
]

/** A short name for the program behind a User-Agent. */
export function describeAgent(ua: string): string {
  if (!ua) return 'Без User-Agent'
  for (const [re, name] of APPS) {
    if (re.test(ua)) {
      const v = new RegExp(re.source + '[^/\\s]*/v?([0-9][\\w.\\-]*)', 'i').exec(ua)
      return v ? `${name} ${v[1]}` : name
    }
  }
  if (/Mozilla\//.test(ua)) return describeBrowser(ua)
  return ua.split(/[\s(]/)[0].slice(0, 40) || 'Неизвестный клиент'
}

export function describeBrowser(ua: string) {
  const browser = /Edg\//.test(ua) ? 'Edge' : /Firefox\//.test(ua) ? 'Firefox' : /Chrome\//.test(ua) ? 'Chrome' : /Safari\//.test(ua) ? 'Safari' : 'Браузер'
  const os = /Windows/.test(ua) ? 'Windows' : /Android/.test(ua) ? 'Android' : /iPhone|iPad/.test(ua) ? 'iOS' : /Mac OS/.test(ua) ? 'macOS' : /Linux/.test(ua) ? 'Linux' : ''
  return os ? `${browser}, ${os}` : browser
}

export function fmtBytes(n: number): string {
  if (n < 1024) return `${n} Б`
  const units = ['КБ', 'МБ', 'ГБ', 'ТБ']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${(v < 10 ? num1 : num0).format(v)} ${units[i]}`
}

const rtf = new Intl.RelativeTimeFormat('ru', { numeric: 'auto' })

/** days: how far it still counts in days; past that it is a date. */
export function relTime(iso?: string, days = 30): string {
  if (!iso) return 'никогда'
  const diff = (new Date(iso).getTime() - Date.now()) / 1000
  const abs = Math.abs(diff)
  if (abs < 45) return diff < 0 ? 'только что' : 'через несколько секунд'
  if (abs < 3600) return rtf.format(Math.round(diff / 60), 'minute')
  if (abs < 86400) return rtf.format(Math.round(diff / 3600), 'hour')
  if (abs < 86400 * days) return rtf.format(Math.round(diff / 86400), 'day')
  return new Date(iso).toLocaleDateString('ru', { day: 'numeric', month: 'long', year: 'numeric' })
}

/** How long is left: "5 минут", "16 часов", "47 дней"; nothing once it is over. */
export function timeLeft(iso: string): string {
  const s = (new Date(iso).getTime() - Date.now()) / 1000
  if (s <= 0) return ''
  if (s < 3600) return count(Math.ceil(s / 60), ['минута', 'минуты', 'минут'])
  if (s < 86400) return count(Math.round(s / 3600), ['час', 'часа', 'часов'])
  return count(Math.round(s / 86400), ['день', 'дня', 'дней'])
}

export function dateTime(iso?: string): string {
  if (!iso) return '—'
  return new Date(iso).toLocaleString('ru', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
}

export function fmtInterval(min: number): string {
  if (!min) return 'вручную'
  if (min % 10080 === 0) return min === 10080 ? 'раз в неделю' : `раз в ${count(min / 10080, ['неделю', 'недели', 'недель'])}`
  if (min % 1440 === 0) return min === 1440 ? 'раз в сутки' : `раз в ${count(min / 1440, ['день', 'дня', 'дней'])}`
  if (min % 60 === 0) return min === 60 ? 'каждый час' : `раз в ${count(min / 60, ['час', 'часа', 'часов'])}`
  return `раз в ${count(min, ['минуту', 'минуты', 'минут'])}`
}

export const BEHAVIOR_LABEL: Record<Behavior, string> = {
  auto: 'Определить автоматически',
  domain: 'domain — домены',
  ipcidr: 'ipcidr — IP-сети',
  classical: 'classical — любые правила',
}

export const INPUT_LABEL: Record<InputFormat, string> = {
  auto: 'Автоматически',
  mrs: 'MRS (бинарный mihomo)',
  yaml: 'YAML (payload:)',
  text: 'Текст — по правилу в строке',
}

export const FORMAT_INFO: Record<OutputFormat, { title: string; note: string }> = {
  mrs: { title: 'MRS', note: 'Бинарный формат mihomo: самый компактный и быстрый. Только domain и ipcidr.' },
  yaml: { title: 'YAML', note: 'payload: со списком правил — читается любым mihomo.' },
  txt: { title: 'TXT', note: 'По правилу в строке в синтаксисе mihomo: +.example.com, 1.2.3.0/24.' },
  list: { title: 'LIST', note: 'Классические строки DOMAIN-SUFFIX,example.com — behavior: classical.' },
}

const DROPPED_LABEL: Record<string, string> = { domains: 'домены', ip: 'IP-сети' }

/** "DOMAIN-KEYWORD 3, IP-сети 9" — what a behavior or an MRS file left out. */
export function droppedText(dropped?: Record<string, number>): string {
  if (!dropped) return ''
  return Object.entries(dropped)
    .sort((a, b) => b[1] - a[1])
    .map(([k, n]) => `${DROPPED_LABEL[k] || k} ${fmtNum(n)}`)
    .join(', ')
}

/** behavior/format pair mihomo needs to read an output file. */
export function providerFields(f: OutputFormat, b: Behavior): { behavior: string; format: string } {
  if (f === 'mrs') return { behavior: b, format: 'mrs' }
  if (f === 'yaml') return { behavior: b, format: 'yaml' }
  if (f === 'list') return { behavior: 'classical', format: 'text' }
  return { behavior: b, format: 'text' }
}

export function publicBase(me: Me | null): string {
  return (me?.publicUrl || window.location.origin).replace(/\/$/, '')
}

export function rulesetLink(me: Me | null, rs: Ruleset, f: OutputFormat): string {
  const token = rs.private && rs.token ? `?token=${rs.token}` : ''
  return `${publicBase(me)}/r/${rs.slug}.${f}${token}`
}

export function fileLink(me: Me | null, bucket: string, key: string): string {
  return `${publicBase(me)}/f/${bucket}/${key.split('/').map(encodeURIComponent).join('/')}`
}

export function providerSnippet(me: Me | null, rs: Ruleset, f: OutputFormat): string {
  const b = rs.state.outputs?.[f]?.behavior || rs.state.behavior || (rs.behavior === 'auto' ? 'domain' : rs.behavior)
  const p = providerFields(f, b)
  const name = rs.slug.replace(/[^a-z0-9_-]/gi, '-')
  const interval = rs.intervalMin ? rs.intervalMin * 60 : 86400
  return [
    'rule-providers:',
    `  ${name}:`,
    '    type: http',
    `    behavior: ${p.behavior}`,
    `    format: ${p.format}`,
    `    url: ${rulesetLink(me, rs, f)}`,
    `    interval: ${interval}`,
  ].join('\n')
}

export function isImage(contentType: string) {
  return contentType.startsWith('image/')
}

export function isText(contentType: string) {
  return (
    contentType.startsWith('text/') ||
    contentType.startsWith('application/json') ||
    contentType.startsWith('application/xml')
  )
}

export function isRuleFile(key: string) {
  return /\.(mrs|ya?ml|txt|list|conf)$/i.test(key)
}

/** Network speed from bytes per second, in bits as providers count it. */
export function fmtBits(bytesPerSec: number): string {
  const b = bytesPerSec * 8
  if (b < 1000) return `${Math.round(b)} бит/с`
  if (b < 1e6) return `${fixed(b / 1e3, b < 1e4 ? 1 : 0)} Кбит/с`
  if (b < 1e9) return `${fixed(b / 1e6, b < 1e7 ? 1 : 0)} Мбит/с`
  return `${fixed(b / 1e9, 2)} Гбит/с`
}

/** A compact count: 950, 1,2K, 34K, 1,5M. */
export function fmtCompact(n: number): string {
  if (n < 1000) return n < 10 && n % 1 ? fixed(n, 1) : String(Math.round(n))
  if (n < 1e6) return `${fixed(n / 1e3, n < 1e4 ? 1 : 0)}K`
  return `${fixed(n / 1e6, n < 1e7 ? 1 : 0)}M`
}

export function fmtPercent(part: number, whole: number): string {
  if (!whole) return '—'
  return fmtShare((part / whole) * 100)
}

/** Percents: "0%", "4,2%", "37%". */
export const fmtShare = (p: number) => `${p > 0 && p < 10 ? fixed(p, 1) : Math.round(p)}%`

/** The flag of a country by its ISO code. */
export function flagOf(iso?: string): string {
  return iso && /^[A-Za-z]{2}$/.test(iso) ? String.fromCodePoint(...[...iso.toUpperCase()].map((c) => 0x1f1a5 + c.charCodeAt(0))) : ''
}

/** A short time: "18:40" today, "18 дек. 18:40" before. */
export function fmtClock(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  const time = d.toLocaleTimeString('ru', { hour: '2-digit', minute: '2-digit' })
  if (d.toDateString() === new Date().toDateString()) return time
  return `${d.toLocaleDateString('ru', { day: 'numeric', month: 'short' })} ${time}`
}

/** The time of a day: "18:40", "18:40:07". */
export function dayTime(iso: string, seconds = false): string {
  return new Date(iso).toLocaleTimeString('ru', { hour: '2-digit', minute: '2-digit', ...(seconds ? { second: '2-digit' } : {}) })
}

/** The day itself: "Сегодня", "Вчера", "24 декабря, четверг". */
export function dayTitle(iso: string): string {
  const d = new Date(iso)
  const back = new Date()
  if (d.toDateString() === back.toDateString()) return 'Сегодня'
  back.setDate(back.getDate() - 1)
  if (d.toDateString() === back.toDateString()) return 'Вчера'
  return `${d.toLocaleDateString('ru', { day: 'numeric', month: 'long' })}, ${d.toLocaleDateString('ru', { weekday: 'long' })}`
}

/** How long since a moment: "3 д 4 ч", "5 ч 12 мин". */
export function fmtSince(iso?: string): string {
  if (!iso) return '—'
  return fmtDuration(Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000))
}

export function fmtDuration(s: number): string {
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return `${d} д ${h} ч`
  if (h > 0) return `${h} ч ${m} мин`
  return `${m} мин`
}
