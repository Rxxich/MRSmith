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

/** Block lists of remnanode-tools by id; cyberok is gone since 1.2.0, its old hits are not. */
const LIST_NAMES: Record<string, string> = {
  gov: 'Госсети РФ',
  skipa: 'СКИПА',
  cyberok: 'СКИПА',
  antiscan: 'Сканеры',
  spamhaus: 'Spamhaus DROP',
  firehol: 'FireHOL Level 1',
  c24: 'AS blacklist (C24)',
  local: 'Свой список',
}

/** The lists remnanode-tools treats as the important group. */
export const KEY_LISTS = new Set(['gov', 'skipa'])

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
  c_udpflood: 'UDP-флуд',
  c_reflect: 'Отражённый UDP',
  c_stray: 'TCP вне соединений',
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

/** Map layers. The colour tells the kind, the shape tells it once more
 * (dot, square, diamond, ring, triangle), so no layer depends on colour alone. */
export const MAP_KINDS: { kind: MapKind; label: string; hint: string; unit: [string, string, string] }[] = [
  { kind: 'crowdsec', label: 'CrowdSec', hint: 'Атаки, которые заметил CrowdSec', unit: ['алерт', 'алерта', 'алертов'] },
  { kind: 'guard', label: 'nftables', hint: 'Кого забанила защита nftables', unit: ['бан', 'бана', 'банов'] },
  { kind: 'list', label: 'Блок-листы', hint: 'Адреса из блок-листов, которые стучались на ноды', unit: ['адрес', 'адреса', 'адресов'] },
  { kind: 'client', label: 'Клиенты', hint: 'Откуда подключаются клиенты Xray', unit: ['подключение', 'подключения', 'подключений'] },
  { kind: 'out', label: 'Исходящие', hint: 'Куда подключаются сами ноды, не дольше 5 минут', unit: ['соединение', 'соединения', 'соединений'] },
]

const colors = (crowdsec: string, guard: string, list: string, client: string, out: string): Record<MapKind, string> => ({ crowdsec, guard, list, client, out })

/** Ready colour sets, checked for contrast on the dark map. */
export const COLOR_PRESETS: { id: string; label: string; hint: string; colors: Record<MapKind, string> }[] = [
  { id: 'std', label: 'Обычные', hint: 'цвета панели', colors: colors('#e0645a', '#e8b04a', '#2f9f86', '#5b8fd9', '#d3b6f2') },
  { id: 'vivid', label: 'Контрастные', hint: 'различаются и при дальтонизме', colors: colors('#ff4d5e', '#ffe14d', '#00b894', '#3f7dff', '#ff9df0') },
  { id: 'calm', label: 'Спокойные', hint: 'приглушённые', colors: colors('#c4645c', '#dcc27e', '#3f8f7c', '#5a7cc4', '#cfc4ea') },
  { id: 'warm', label: 'Тревожные', hint: 'всё враждебное — тёплым, остальное — холодным', colors: colors('#ff4b3c', '#ff9a2e', '#ffe45c', '#4aa3ff', '#7be0d0') },
]

/** The colour of every layer with the owner's choice applied. */
export function layerColors(v: { colors?: Partial<Record<MapKind, string>> }): Record<MapKind, string> {
  return { ...COLOR_PRESETS[0].colors, ...Object.fromEntries(Object.entries(v.colors || {}).filter(([, c]) => c)) }
}

export function kindCount(kind: MapKind, n: number) {
  const k = MAP_KINDS.find((m) => m.kind === kind)!
  return count(n, k.unit)
}
