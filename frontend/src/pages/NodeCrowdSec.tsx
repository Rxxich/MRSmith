import { type ReactNode, useEffect, useState } from 'react'
import { IconAdjustments, IconExternalLink, IconShieldCheck } from '@tabler/icons-react'
import { count, fmtNum } from '../lib/format'
import type { CrowdSecStatus, NodeView } from '../lib/types'
import { Button, Field, Input, Notice, Segmented } from '../ui/core'
import { Modal } from '../ui/overlay'
import { JobCard, type NodeJobs } from './NodeRemnanode'

const ADDRS: [string, string, string] = ['адрес', 'адреса', 'адресов']
const SCOPE = { ssh: 'только SSH', all: 'все порты' }

const isInstalled = (cs?: CrowdSecStatus) => !!cs && (!!cs.installed || cs.ready)

/** CrowdSec on a node in a few words. */
export function crowdsecLine(cs?: CrowdSecStatus): { tone: 'ok' | 'warn' | 'error' | 'muted'; text: string } {
  if (!isInstalled(cs)) return { tone: 'muted', text: 'не установлен' }
  if (cs!.settling) return { tone: 'muted', text: 'запускается' }
  if (cs!.installed && !cs!.bouncer) return { tone: 'error', text: 'баны не применяются' }
  if (!cs!.ready) return { tone: 'warn', text: 'работает, агент его не читает' }
  return { tone: 'ok', text: cs!.scope ? SCOPE[cs!.scope] : 'работает' }
}

/** What CrowdSec does on this node, and its settings. */
export function CrowdSecCard({ node, jobs }: { node: NodeView; jobs: NodeJobs }) {
  const [open, setOpen] = useState(false)
  const cs = node.info.crowdsec
  const there = isInstalled(cs)
  const shown = jobs.shown('protect')
  const manage = node.info.mode === 'manage'
  const line = crowdsecLine(cs)
  return (
    <section className="panel">
      <div className="panel-head">
        <div>
          <h2>CrowdSec</h2>
          <p>
            {there
              ? 'Разбирает логи, банит атакующих и получает списки адресов от сообщества'
              : 'Не установлен. Разбирает логи sshd и nginx, банит атакующих и получает общий список вредоносных адресов'}
          </p>
        </div>
        <Button
          size="sm"
          variant={there ? undefined : 'primary'}
          icon={there ? <IconAdjustments size={15} /> : <IconShieldCheck size={15} />}
          disabled={!manage || !node.online || jobs.busy}
          title={manage ? undefined : 'Агент в режиме «только наблюдать»'}
          onClick={() => setOpen(true)}
        >
          {there ? 'Настроить' : 'Установить'}
        </Button>
      </div>
      {(there || shown) && (
        <div className="panel-body stack">
          {shown && <JobCard job={shown} onHide={() => jobs.hide(shown.id)} />}
          {there && cs && <Facts cs={cs} tone={line.tone} text={line.text} />}
        </div>
      )}
      <SetupDialog open={open} onClose={() => setOpen(false)} node={node} jobs={jobs} />
    </section>
  )
}

function Facts({ cs, tone, text }: { cs: CrowdSecStatus; tone: string; text: string }) {
  if (!cs.installed)
    return <p className="small muted">CrowdSec работает. Подробности покажет агент новой версии: обновите его кнопкой вверху страницы.</p>
  return (
    <>
      {!cs.bouncer && !cs.settling && (
        <Notice tone="error">Служба crowdsec-firewall-bouncer не работает: баны записываются, но не применяются. Нажмите «Настроить» и примените заново.</Notice>
      )}
      {cs.note && !cs.ready && !cs.settling && <Notice tone="warn">Агент не читает CrowdSec: {cs.note}</Notice>}
      <dl className="facts facts-left csec-facts">
        <dt>Блокирует</dt>
        <dd className={`pt-${tone}`}>
          {text}
          {cs.scope === 'ssh' && tone === 'ok' && <span className="muted">, HTTP-флуд и ручные баны на всех портах</span>}
        </dd>
        <dt>Читает логи</dt>
        <dd>{cs.nginx ? 'sshd и nginx ноды' : 'sshd'}</dd>
        <dt>Список сообщества</dt>
        <dd>{cs.community ? count(cs.community, ADDRS) : <span className="muted">ещё не пришёл: обычно до двух часов после установки</span>}</dd>
        <dt>Списки консоли</dt>
        <dd>
          {cs.lists?.length ? (
            cs.lists.map((l) => (
              <span key={l.name} className="line">
                {l.name} <span className="muted">{fmtNum(l.count)}</span>
              </span>
            ))
          ) : cs.enrollPending ? (
            <span className="pt-warn">
              ждёт вас: откройте <ConsoleLink /> и нажмите Accept у этого сервера. Перезапустит CrowdSec агент сам
            </span>
          ) : cs.enrolled ? (
            <span className="muted">
              сервер подключён, списки не выбраны: <ConsoleLink path="/blocklists">каталог</ConsoleLink>
            </span>
          ) : (
            <span className="muted">сервер не подключён, это необязательно</span>
          )}
        </dd>
        {cs.collections && cs.collections.length > 0 && (
          <>
            <dt>Наборы правил</dt>
            <dd className="muted">{cs.collections.map((c) => c.replace(/^crowdsecurity\//, '')).join(', ')}</dd>
          </>
        )}
        {cs.version && (
          <>
            <dt>Версия</dt>
            <dd className="mono">{cs.version}</dd>
          </>
        )}
      </dl>
    </>
  )
}

function ConsoleLink({ path = '/security-engines', children }: { path?: string; children?: ReactNode }) {
  return (
    <a href={`https://app.crowdsec.net${path}`} target="_blank" rel="noopener noreferrer">
      {children || 'консоль CrowdSec'}
    </a>
  )
}

/** Free lists of the console that suit a proxy node (catalogue of December 2026). */
const GOOD: { name: string; what: string; size: string }[] = [
  { name: 'Firehol greensnow.co', what: 'перебор SSH и сканеры портов', size: '2 тыс.' },
  { name: 'Firehol cruzit.com', what: 'взломанные серверы, которые ищут уязвимости', size: '13 тыс.' },
  { name: 'CrowdSec Top Attackers Lite', what: 'самые активные атакующие, обновляется часто', size: '1 тыс.' },
]

function SetupDialog({ open, onClose, node, jobs }: { open: boolean; onClose: () => void; node: NodeView; jobs: NodeJobs }) {
  const cs = node.info.crowdsec
  const there = isInstalled(cs)
  const now = there ? cs?.scope : undefined
  const [scope, setScope] = useState<'ssh' | 'all'>(now || 'ssh')
  const [key, setKey] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (open) {
      setScope(now || 'ssh')
      setKey('')
    }
  }, [open]) // eslint-disable-line react-hooks/exhaustive-deps
  const submit = async () => {
    setBusy(true)
    const ok = await jobs.start({ kind: 'crowdsec', crowdsec: { scope, enroll: key.trim() || undefined } })
    setBusy(false)
    if (ok) onClose()
  }
  const same = there && !!cs?.bouncer && scope === now && !key.trim()
  return (
    <Modal
      open={open}
      onClose={onClose}
      wide
      title={there ? `Настройка CrowdSec на ${node.name}` : `CrowdSec на ${node.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Отмена
          </Button>
          <Button variant="primary" icon={<IconShieldCheck size={16} />} busy={busy} disabled={same} onClick={submit}>
            {there ? 'Применить' : 'Установить'}
          </Button>
        </>
      }
    >
      <div className="stack">
        <div className="stack-s">
          <h3 className="csec-title">Где блокировать</h3>
          <Segmented
            label="Где блокировать"
            value={scope}
            onChange={setScope}
            options={[
              { value: 'ssh', label: 'Только SSH' },
              { value: 'all', label: 'Все порты' },
            ]}
          />
          <p className="small muted">
            {scope === 'ssh'
              ? 'Советуем для ноды с клиентами: мобильные операторы держат тысячи людей за одним адресом, и бан на всех портах отключил бы их всех. HTTP-флуд и баны, поставленные вручную, всё равно закрывают все порты.'
              : 'Строже: адрес из бана или списка не откроет ничего, но под бан могут попасть клиенты за общим адресом оператора.'}
            {now && scope !== now && ` Сейчас: ${SCOPE[now]}.`}
          </p>
        </div>
        <div className="stack-s">
          <h3 className="csec-title">Списки адресов</h3>
          <p className="small">
            <b>Список сообщества</b> приходит сам, без регистрации: 3 тыс. адресов, а если сервер регулярно присылает свои срабатывания, 15 тыс. Для ноды
            этого достаточно, блок-листы панели работают отдельно.
          </p>
          <p className="small">
            <b>Списки консоли</b> по желанию. Бесплатно можно выбрать три, для ноды подойдут эти:
          </p>
          <ul className="csec-lists">
            {GOOD.map((g) => (
              <li key={g.name}>
                <span>{g.name}</span>
                <span className="muted">{g.what}</span>
                <span className="muted">{g.size}</span>
              </li>
            ))}
          </ul>
          <p className="small muted">
            Не берите TOR и списки прокси (Free proxies, SSL proxies, xroxy): там могут оказаться адреса ваших клиентов. BotScout и voipbl не про ноды:
            спам на форумах и телефония.
          </p>
          {cs?.enrolled ? (
            <p className="small">
              Сервер уже подключён к консоли. Списки выбираются в <ConsoleLink path="/blocklists">каталоге</ConsoleLink>.
            </p>
          ) : (
            <Field
              label="Ключ подключения к консоли, необязательно"
              hint="Зарегистрируйтесь на app.crowdsec.net, скопируйте ключ из команды cscli console enroll. После задания подтвердите там сервер кнопкой Accept."
            >
              {(id) => <Input id={id} mono value={key} onChange={(e) => setKey(e.target.value)} autoComplete="off" spellCheck={false} />}
            </Field>
          )}
          <a className="small csec-out" href="https://app.crowdsec.net" target="_blank" rel="noopener noreferrer">
            <IconExternalLink size={14} /> Консоль CrowdSec
          </a>
        </div>
      </div>
    </Modal>
  )
}
