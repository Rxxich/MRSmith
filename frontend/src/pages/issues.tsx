import type { ReactNode } from 'react'
import {
  IconBolt,
  IconBox,
  IconBrandDocker,
  IconCertificate,
  IconCpu,
  IconDatabase,
  IconFileSearch,
  IconHistory,
  IconKey,
  IconListDetails,
  IconMemory,
  IconPackage,
  IconPlugConnectedX,
  IconPower,
  IconRefresh,
  IconShieldX,
  IconUserExclamation,
  IconVersions,
} from '@tabler/icons-react'
import { attackKinds } from '../lib/attacks'
import type { AttentionItem } from '../lib/attention'
import { count, fmtCompact, relTime } from '../lib/format'
import { JOB_NAMES, type NodeTab } from '../lib/jobs'
import type { JobKind } from '../lib/types'

export const ICON = { size: 19, stroke: 1.7, 'aria-hidden': true } as const
export const RU_CONNS: [string, string, string] = ['соединение', 'соединения', 'соединений']
const RU_USERS: [string, string, string] = ['клиента', 'клиентов', 'клиентов']
const CONTAINER: Record<string, string> = { restarting: 'перезапускается', exited: 'остановлен', created: 'не запущен', paused: 'на паузе', dead: 'сломан' }

/** An issue in the words of a person. */
export function words(it: AttentionItem): { icon: ReactNode; title: string; line: string } {
  const n = it.n || 0
  const again = it.next ? ` Следующая попытка ${relTime(it.next)}.` : ''
  if (it.kind.startsWith('job-')) {
    const j = JOB_NAMES[it.kind.slice(4) as JobKind]
    return { icon: <IconHistory {...ICON} />, title: `${j?.title || 'Задание'}: не удалось`, line: `${it.name}. ${it.error || ''}` }
  }
  switch (it.kind) {
    case 'attack':
      return {
        icon: <IconBolt {...ICON} />,
        title: `${it.name} под атакой`,
        line: it.attack ? `${attackKinds(it.attack)}, до ${fmtCompact(it.attack.rxPps)} пакетов/с` : '',
      }
    case 'offline':
      return { icon: <IconPlugConnectedX {...ICON} />, title: `${it.name} не отвечает`, line: it.since ? `Последняя связь ${relTime(it.since)}` : 'Агент ещё не выходил на связь' }
    case 'remnanode': {
      const [node = '', proxy = ''] = it.list || []
      const bad = node && node !== 'running' ? `Контейнер ${CONTAINER[node] || node}` : `nginx ${CONTAINER[proxy] || proxy}`
      return { icon: <IconBrandDocker {...ICON} />, title: `${it.name}: Remnanode не работает`, line: `${bad}${n ? `, перезапусков: ${n}` : ''}` }
    }
    case 'packages':
      return { icon: <IconPackage {...ICON} />, title: `${it.name}: обновления безопасности`, line: `${n} для безопасности, всего ${it.m}` }
    case 'reboot':
      return { icon: <IconPower {...ICON} />, title: `${it.name}: нужна перезагрузка`, line: 'Обновилось ядро или системные библиотеки' }
    case 'disk':
      return { icon: <IconDatabase {...ICON} />, title: `${it.name}: заканчивается место`, line: `Диск занят на ${n}%` }
    case 'memory':
      return { icon: <IconMemory {...ICON} />, title: `${it.name}: заканчивается память`, line: `Занято ${n}%` }
    case 'guard':
      return { icon: <IconShieldX {...ICON} />, title: `${it.name}: защита ${n ? 'действует не полностью' : 'не применилась'}`, line: it.error || '' }
    case 'crowdsec':
      return { icon: <IconShieldX {...ICON} />, title: `${it.name}: CrowdSec не отвечает`, line: it.error || 'Агент не может прочитать баны и срабатывания' }
    case 'clientban': {
      const bans = it.bans || []
      const b = bans[0]
      return {
        icon: <IconUserExclamation {...ICON} />,
        title: `${it.name}: ${n > 1 ? 'забанены адреса клиентов' : 'забанен адрес клиента'}`,
        line: `${b ? `${b.user ? `Клиент ${b.user}` : 'Клиент без ID'}, ${b.ip}` : ''}${n > 1 ? ` и ещё ${n - 1}` : ''}`,
      }
    }
    case 'clientlist': {
      const b = it.blocks?.[0]
      return {
        icon: <IconUserExclamation {...ICON} />,
        title: n > 1 ? 'Адреса клиентов в блок-листах' : 'Адрес клиента в блок-листе',
        line: `${b ? `${b.user ? `Клиент ${b.user}` : 'Клиент без ID'}, ${b.ip}` : ''}${n > 1 ? ` и ещё ${n - 1}` : ''}`,
      }
    }
    case 'tuning':
      return { icon: <IconCpu {...ICON} />, title: `${it.name}: оптимизация не полная`, line: `Не применилось ${count(it.list?.length || 0, ['параметр', 'параметра', 'параметров'])}` }
    case 'agent':
      return { icon: <IconRefresh {...ICON} />, title: `${it.name}: старый агент`, line: `На ноде ${it.list?.[0]}, в панели ${it.list?.[1]}` }
    case 'blocklist':
      return { icon: <IconShieldX {...ICON} />, title: `Блок-лист «${it.name}»`, line: `Не скачался. ${it.error || ''}` }
    case 'russian':
      return {
        icon: <IconFileSearch {...ICON} />,
        title: 'Клиенты ходили на российские адреса',
        line: `${count(n, RU_CONNS)} у ${count(it.m || 0, RU_USERS)}${it.list?.length ? `: ${it.list.join(', ')}` : ''}`,
      }
    case 'ruleset':
      return { icon: <IconListDetails {...ICON} />, title: `Набор «${it.name}»`, line: it.level === 'bad' ? 'Не собрался, раздавать нечего' : 'Не обновился, раздаётся прошлая сборка' }
    case 'mirror':
      return { icon: <IconVersions {...ICON} />, title: `Зеркало «${it.name}»`, line: `Не обновилось.${again}` }
    case 'cert': {
      const left = it.until ? new Date(it.until).getTime() - Date.now() : 0
      const days = left > 0 ? `осталось ${count(Math.floor(left / 86400e3), ['день', 'дня', 'дней'])}` : it.until ? 'срок вышел' : 'ещё не выпущен'
      return { icon: <IconCertificate {...ICON} />, title: `Сертификат ${it.name}`, line: `${it.error ? 'Не выпускается' : 'Скоро кончится'}, ${days}` }
    }
    case 'deploy':
      return { icon: <IconCertificate {...ICON} />, title: `Сертификат ${it.name}`, line: `Не лёг на ${count(it.list?.length || 0, ['ноду', 'ноды', 'нод'])}` }
    case 'backup':
      return { icon: <IconBox {...ICON} />, title: 'Резервная копия не сделана', line: it.error || '' }
    case 'backupsend':
      return { icon: <IconBox {...ICON} />, title: 'Бэкап не ушёл в Telegram', line: `Копия есть на сервере.${again}` }
    case 'paneldisk':
      return { icon: <IconDatabase {...ICON} />, title: 'На диске панели мало места', line: `Свободно ${n} МБ` }
    case 'password':
      return { icon: <IconKey {...ICON} />, title: 'Смените пароль', line: 'Вы вошли с паролем, созданным при установке' }
  }
  return { icon: <IconHistory {...ICON} />, title: it.name || it.kind, line: it.error || '' }
}

const NODE_KINDS = new Set(['attack', 'offline', 'remnanode', 'packages', 'reboot', 'disk', 'memory', 'guard', 'crowdsec', 'tuning', 'agent'])
export const isNode = (it: AttentionItem) => NODE_KINDS.has(it.kind) || it.kind.startsWith('job-')

/** The tab of a server where an issue is dealt with. */
export function issueTab(kind: string): NodeTab {
  if (kind.startsWith('job-')) return JOB_NAMES[kind.slice(4) as JobKind]?.tab || 'charts'
  switch (kind) {
    case 'remnanode':
      return 'docker'
    case 'packages':
      return 'updates'
    case 'guard':
    case 'crowdsec':
      return 'protect'
    case 'reboot':
    case 'disk':
    case 'memory':
    case 'tuning':
    case 'agent':
      return 'server'
  }
  return 'charts'
}
