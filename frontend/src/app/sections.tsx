import {
  IconArrowsExchange,
  IconBox,
  IconCertificate,
  IconDownload,
  IconFileSearch,
  IconInbox,
  IconListDetails,
  IconMagnet,
  IconServer2,
  IconSettings,
  IconShieldCheck,
  IconShieldLock,
  IconStethoscope,
  IconVersions,
  IconWorld,
} from '@tabler/icons-react'

export interface Section {
  to: string
  label: string
  icon: typeof IconInbox
  /** Other words people look for it by. */
  words?: string
}

export const HOME: Section = { to: '/', label: 'Внимание', icon: IconInbox, words: 'главная обзор проблемы требует внимания сводка события' }

export const SERVERS: Section[] = [
  { to: '/infra/nodes', label: 'Ноды', icon: IconServer2, words: 'серверы графики мониторинг агент remnanode' },
  { to: '/infra/map', label: 'Карта', icon: IconWorld, words: 'глобус атаки' },
  { to: '/infra/protect', label: 'Защита', icon: IconShieldCheck, words: 'nftables флуд блок-листы ddos' },
  { to: '/infra/security', label: 'Безопасность', icon: IconShieldLock, words: 'crowdsec баны срабатывания разбан' },
  { to: '/infra/xray', label: 'Логи Xray', icon: IconFileSearch, words: 'клиенты подключения куда ходили россия' },
  { to: '/infra/torrents', label: 'Торренты', icon: IconMagnet, words: 'torrent bittorrent раздачи кто качает отчёт' },
  { to: '/infra/certs', label: 'Сертификаты', icon: IconCertificate, words: 'ssl tls let’s encrypt dns cloudflare' },
]

export const RULES: Section[] = [
  { to: '/rulesets', label: 'Наборы правил', icon: IconListDetails, words: 'правила mihomo mrs yaml' },
  { to: '/audit', label: 'Аудит', icon: IconStethoscope, words: 'проверить домен ip пересечения' },
  { to: '/convert', label: 'Конвертер', icon: IconArrowsExchange, words: 'преобразовать файл формат' },
  { to: '/storage', label: 'Хранилище', icon: IconBox, words: 'файлы бакеты загрузить' },
  { to: '/mirror', label: 'Зеркала', icon: IconVersions, words: 'программы релизы github' },
  { to: '/downloads', label: 'Загрузки', icon: IconDownload, words: 'журнал кто скачивал ссылки' },
]

export const SETTINGS: Section = { to: '/settings', label: 'Настройки', icon: IconSettings, words: 'пароль логин telegram сессии 2fa totp базы ip secret_key' }

export const REPO = 'https://github.com/Rxxich/MRSmith'
