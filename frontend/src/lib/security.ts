import type { AlertDetail, MapKind } from './types'
import { count } from './format'

/** Guard bans, as the panel names their scenario. */
export const GUARD_SCENARIO = 'nftables/scan-or-ssh'

/** "crowdsecurity/ssh-bf" → "ssh-bf"; manual and guard bans read as such. */
export function scenarioText(s: string) {
  if (s === GUARD_SCENARIO) return 'nftables: скан или перебор SSH'
  if (s.startsWith('manual ')) return 'вручную (cscli)'
  if (s === 'mrsmith/http-flood') return 'HTTP-флуд: nginx отбивал запросы'
  return s.replace(/^crowdsecurity\//, '')
}

/** Block lists of remnanode-tools by id. */
const LIST_NAMES: Record<string, string> = {
  gov: 'Госсети РФ',
  skipa: 'СКИПА',
  cyberok: 'СКИПА CyberOK',
  antiscan: 'Сканеры',
  spamhaus: 'Spamhaus DROP',
  firehol: 'FireHOL Level 1',
  c24: 'AS blacklist (C24)',
  local: 'Свой список',
}

/** The lists remnanode-tools treats as the important group. */
export const KEY_LISTS = new Set(['gov', 'skipa', 'cyberok'])

export function listName(id: string) {
  return LIST_NAMES[id] || id
}

const COUNTERS: Record<string, string> = {
  c_scan: 'Скан портов',
  c_ssh: 'Перебор SSH',
  c_synflood: 'SYN-флуд',
  c_icmp: 'ICMP-флуд',
  c_badflags: 'Мусорные флаги TCP',
  c_invalid: 'Invalid-пакеты',
  c_ban: 'От забаненных',
  c_connlimit: 'Лимит соединений',
}

export function counterName(c: string) {
  if (COUNTERS[c]) return COUNTERS[c]
  const m = /^c_bl_(.+)$/.exec(c)
  return m ? `Блок-лист «${listName(m[1])}»` : c
}

const DETAIL_KEYS: Record<string, string> = {
  service: 'Служба',
  log_type: 'Журнал',
  target_user: 'Логины',
  user: 'Логины',
  http_verb: 'Метод',
  method: 'Метод',
  http_path: 'Пути',
  target_uri: 'Пути',
  http_status: 'Ответ',
  status: 'Ответ',
  target_fqdn: 'Домен',
  target_host: 'Домен',
  http_user_agent: 'Клиент',
  user_agent: 'Клиент',
}

/** Groups the event facts of an alert: "Логины: root ×5, admin". */
export function detailGroups(details?: AlertDetail[]) {
  const groups = new Map<string, string[]>()
  for (const d of details || []) {
    const name = DETAIL_KEYS[d.k] || d.k
    if (name === 'Журнал') continue
    const list = groups.get(name) || []
    list.push(d.n > 1 ? `${d.v} ×${d.n}` : d.v)
    groups.set(name, list)
  }
  return [...groups].map(([name, values]) => ({ name, values }))
}

/** "4 ч", "30 мин", "7 д". */
export function fmtLength(sec?: number) {
  if (!sec) return ''
  const m = Math.round(sec / 60)
  if (m < 60) return `${m} мин`
  if (m < 48 * 60) return m % 60 ? `${Math.floor(m / 60)} ч ${m % 60} мин` : `${m / 60} ч`
  return `${Math.round(m / 1440)} д`
}

export function decisionText(type?: string, sec?: number) {
  if (!type) return ''
  const what = type === 'ban' ? 'бан' : type === 'captcha' ? 'капча' : type
  const len = fmtLength(sec)
  return len ? `${what} на ${len}` : what
}

/** Map layers. Colours mean the kind of traffic (checked for colour-blind
 * separation on the dark surface); the shape tells the source, so CrowdSec
 * and nftables share the attack colour as circle and square. */
export const MAP_KINDS: { kind: MapKind; label: string; color: string; unit: [string, string, string] }[] = [
  { kind: 'crowdsec', label: 'CrowdSec', color: 'var(--map-attack)', unit: ['алерт', 'алерта', 'алертов'] },
  { kind: 'guard', label: 'nftables: баны', color: 'var(--map-attack)', unit: ['бан', 'бана', 'банов'] },
  { kind: 'list', label: 'Блок-листы: стучались', color: 'var(--map-list)', unit: ['адрес', 'адреса', 'адресов'] },
  { kind: 'client', label: 'Клиенты Xray', color: 'var(--map-client)', unit: ['подключение', 'подключения', 'подключений'] },
]

export function kindCount(kind: MapKind, n: number) {
  const k = MAP_KINDS.find((m) => m.kind === kind)!
  return count(n, k.unit)
}
