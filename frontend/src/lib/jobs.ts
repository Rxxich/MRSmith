import type { JobKind, NodeJob } from './types'

/** The tabs of a server. */
export type NodeTab = 'charts' | 'docker' | 'protect' | 'server' | 'updates' | 'check' | 'certs'

/** What a job is called, and the tab of the server that shows it. */
export const JOB_NAMES: Record<JobKind, { title: string; tab: NodeTab }> = {
  install: { title: 'Установка Remnanode', tab: 'docker' },
  restart: { title: 'Перезапуск ноды', tab: 'docker' },
  update: { title: 'Обновление ноды', tab: 'docker' },
  logs: { title: 'Логи контейнеров', tab: 'docker' },
  crowdsec: { title: 'Настройка CrowdSec', tab: 'protect' },
  optimize: { title: 'Оптимизация сервера', tab: 'server' },
  probe: { title: 'Проверка ноды', tab: 'check' },
  ssh: { title: 'Настройка SSH', tab: 'server' },
  updates: { title: 'Автообновления безопасности', tab: 'server' },
  cleanup: { title: 'Очистка сервера', tab: 'server' },
  ipv6: { title: 'Включение IPv6', tab: 'server' },
  packages: { title: 'Проверка обновлений', tab: 'updates' },
  agent: { title: 'Обновление агента', tab: 'server' },
}

/** The title of a job, with what it was asked to do. */
export function jobTitle(j: Pick<NodeJob, 'kind' | 'optimize' | 'ssh' | 'updates' | 'ipv6' | 'packages'>): string {
  if (j.kind === 'optimize' && j.optimize?.rollback) return 'Откат оптимизации'
  if (j.kind === 'ssh' && j.ssh?.rollback) return 'Откат настроек SSH'
  if (j.kind === 'updates' && j.updates?.off) return 'Выключение автообновлений'
  if (j.kind === 'ipv6' && j.ipv6?.off) return 'Выключение IPv6'
  if (j.kind === 'packages' && j.packages?.names?.length) return `Обновление пакетов: ${j.packages.names.length}`
  return JOB_NAMES[j.kind]?.title || j.kind
}

/** Which block of the server shows a job. */
export type JobGroup = 'remnanode' | 'protect' | 'system' | 'check' | 'packages' | 'agent'
export const jobGroup = (k: JobKind): JobGroup => {
  if (k === 'agent' || k === 'packages') return k
  const tab = JOB_NAMES[k]?.tab
  return tab === 'protect' || tab === 'check' ? tab : tab === 'server' ? 'system' : 'remnanode'
}
