import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { IconDownload, IconPencil, IconRefresh, IconTrash } from '@tabler/icons-react'
import { api, errorText, saveBlob } from '../lib/api'
import { dateTime, relTime } from '../lib/format'
import { useAsync, useInterval, useNow, useTitle } from '../lib/hooks'
import type { Cert, CertsPage, NodeList } from '../lib/types'
import { Button, Loading, Notice } from '../ui/core'
import { useOverlay } from '../ui/overlay'
import { CertForm, CertState } from './Certs'

const STATE_TEXT = { ok: 'на месте', waiting: 'ждёт агента', error: 'ошибка', none: 'ждёт выпуска' }

export function CertDetail() {
  const { id = '' } = useParams()
  const nav = useNavigate()
  const { toast, confirm } = useOverlay()
  useNow()
  const cert = useAsync(() => api.get<Cert>(`certs/${id}`), [id])
  const page = useAsync(() => api.get<CertsPage>('certs'), [])
  const nodes = useAsync(() => api.get<NodeList>('nodes'), [])
  const busyIssue = cert.data?.status === 'issuing' || cert.data?.status === 'pending'
  const waiting = !!cert.data?.deploy.some((d) => d.state === 'waiting')
  useInterval(() => void cert.reload(), busyIssue ? 1500 : waiting ? 5000 : 30_000)
  const [editing, setEditing] = useState(false)
  const [renewing, setRenewing] = useState(false)
  useTitle(cert.data?.name || 'Сертификат')

  if (cert.error) {
    return (
      <div className="stack">
        <div className="crumbs">
          <Link to="/infra/certs">Сертификаты</Link>
        </div>
        <Notice tone="error">{cert.error.message}</Notice>
      </div>
    )
  }
  if (!cert.data) return <Loading />
  const c = cert.data
  const nodeName = (nid: string) => nodes.data?.nodes.find((n) => n.id === nid)?.name || 'нода удалена'
  const targetTitle = (nid: string, t: string) => nodes.data?.nodes.find((n) => n.id === nid)?.info.targets?.find((x) => x.name === t)?.title || t
  const account = page.data?.accounts.find((a) => a.id === c.account)

  const renew = async () => {
    setRenewing(true)
    try {
      cert.setData(await api.post<Cert>(`certs/${c.id}/renew`))
    } catch (e) {
      toast(errorText(e), 'error')
    } finally {
      setRenewing(false)
    }
  }
  const remove = async () => {
    const ok = await confirm({
      title: `Удалить сертификат ${c.name}?`,
      body: 'Панель перестанет его продлевать. Файлы, уже лежащие на нодах, останутся там до конца срока.',
      confirm: 'Удалить',
      danger: true,
    })
    if (!ok) return
    try {
      await api.del(`certs/${c.id}`)
      nav('/infra/certs')
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }
  const download = async (file: string) => {
    try {
      saveBlob(await api.get<Blob>(`certs/${c.id}/files/${file}`), `${c.name}-${file}`)
    } catch (e) {
      toast(errorText(e), 'error')
    }
  }

  return (
    <div className="stack">
      <div className="page-head">
        <div>
          <div className="crumbs">
            <Link to="/infra/certs">Сертификаты</Link>
          </div>
          <h1>{c.name}</h1>
          <p>
            <CertState c={c} />
          </p>
        </div>
        <div className="row-flex">
          <Button icon={<IconRefresh size={16} />} busy={renewing} disabled={c.status === 'issuing'} onClick={renew}>
            {c.issued ? 'Перевыпустить сейчас' : 'Выпустить сейчас'}
          </Button>
          <Button icon={<IconPencil size={16} />} onClick={() => setEditing(true)} disabled={!page.data}>
            Изменить
          </Button>
          <Button variant="ghost" iconOnly icon={<IconTrash size={16} />} title="Удалить" aria-label="Удалить сертификат" onClick={remove} />
        </div>
      </div>

      {c.status === 'issuing' && (
        <div className="mirror-progress" aria-live="polite">
          <div className="progress">
            <i className="progress-wave" />
          </div>
          <span className="small muted">{c.step || 'Выпускается'}… Обычно это 1–3 минуты.</span>
        </div>
      )}
      {c.error && (
        <Notice tone="error">
          {c.error}
          {c.nextAttempt && ` Следующая попытка ${relTime(c.nextAttempt)}.`}
          {c.issued && ' Пока на нодах остаётся действующий сертификат.'}
        </Notice>
      )}
      {c.issued?.outdated && c.status !== 'error' && <Notice>Домены изменились: панель выпускает новый сертификат, старый пока действует.</Notice>}

      <div className="grid-2">
        <section className="panel">
          <div className="panel-head">
            <h2>Сертификат</h2>
          </div>
          <div className="panel-body">
            <dl className="facts">
              <dt>Домены</dt>
              <dd className="mono">{c.domains.join(', ')}</dd>
              <dt>DNS-доступ</dt>
              <dd>{account ? `${account.name} (${account.providerName})` : '—'}</dd>
              <dt>Ключ</dt>
              <dd>{c.keyType === 'rsa2048' ? 'RSA 2048' : 'EC P-256'}</dd>
              {c.issued && (
                <>
                  <dt>Выдал</dt>
                  <dd>
                    {c.issued.issuer}
                    {c.issued.staging && ' (тестовый)'}
                  </dd>
                  <dt>Действует</dt>
                  <dd>
                    {dateTime(c.issued.notBefore)} — {dateTime(c.issued.notAfter)}
                  </dd>
                  <dt>Продление</dt>
                  <dd>{c.renewAt ? `${dateTime(c.renewAt)} (${relTime(c.renewAt)})` : '—'}</dd>
                  <dt>Отпечаток SHA-256</dt>
                  <dd className="mono cert-fp">{c.issued.fingerprint.slice(0, 32)}…</dd>
                </>
              )}
            </dl>
          </div>
          {c.issued && (
            <div className="panel-foot">
              <Button size="sm" icon={<IconDownload size={15} />} onClick={() => void download('fullchain.pem')}>
                fullchain.pem
              </Button>
              <Button size="sm" icon={<IconDownload size={15} />} onClick={() => void download('privkey.pem')}>
                privkey.pem
              </Button>
            </div>
          )}
        </section>

        <section className="panel">
          <div className="panel-head">
            <div>
              <h2>На нодах</h2>
              <p>Агент забирает новый сертификат при следующей связи, в течение 30 секунд</p>
            </div>
          </div>
          {c.deploy.length === 0 ? (
            <div className="panel-body small muted">Не раздаётся. Отметьте ноды в «Изменить».</div>
          ) : (
            <div className="dns-list">
              {c.deploy.map((d) => (
                <div key={d.node + d.target} className="dns-row">
                  <span className={`dot ${d.state === 'ok' ? 'dot-ok' : d.state === 'error' ? 'dot-error' : 'dot-pending'}`} aria-hidden />
                  <div className="grow">
                    <div>
                      <Link to={`/infra/nodes/${d.node}`}>
                        <b>{nodeName(d.node)}</b>
                      </Link>{' '}
                      <span className="small muted">{targetTitle(d.node, d.target)}</span>
                    </div>
                    <div className={`small ${d.state === 'error' ? 'text-error' : 'muted'}`}>
                      {d.state === 'error' ? d.error : STATE_TEXT[d.state]}
                      {d.at && ` · ${relTime(d.at)}`}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>
      {page.data && (
        <CertForm
          open={editing}
          cert={c}
          onClose={() => setEditing(false)}
          accounts={page.data.accounts}
          nodes={nodes.data?.nodes || []}
          staging={page.data.settings.staging}
          onSaved={(saved) => {
            setEditing(false)
            cert.setData(saved)
          }}
        />
      )}
    </div>
  )
}
