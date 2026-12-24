import type { NodeAttack } from './types'

export const ATTACK_KIND: Record<string, { name: string; what: string }> = {
  syn: { name: 'SYN-флуд', what: 'лавина начатых и брошенных подключений; ядро отвечает на них через SYN cookies, клиенты продолжают подключаться' },
  udp: { name: 'UDP-флуд', what: 'пакеты UDP, которых никто не ждал' },
  junk: { name: 'мусорные пакеты', what: 'пакеты вне соединений' },
  icmp: { name: 'ICMP-флуд', what: 'лавина пинга' },
  conns: { name: 'флуд соединениями', what: 'настоящих подключений намного больше обычного' },
  http: { name: 'HTTP-флуд', what: 'запросов к nginx ноды намного больше обычного' },
  blocked: { name: 'поток с заблокированных адресов', what: 'адреса из бана и блок-листов шлют намного больше обычного' },
  traffic: { name: 'необычно много входящего', what: 'нода получает намного больше, чем отдаёт; так выглядит и большая загрузка на сам сервер' },
}

export const attackKinds = (a: NodeAttack) => a.kinds.map((k) => ATTACK_KIND[k]?.name || k).join(', ')
