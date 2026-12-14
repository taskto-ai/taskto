import { useEffect, useEffectEvent, useState } from 'react'
import { type App, api, type DataSourceSlotStatus, type DataSourceStatus, errorText } from '../api'
import { type Key, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Loading } from '../settings/parts'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { ApprovalBadge } from './AppIntegrations'
import { DataSourceSummary } from './DataSourceSummary'
import { requestApproval } from './dataSourceApproval'
import { requestName } from './requestNames'
import './Integrations.css'

export function useDataSources(base: string, app: App) {
  const declares = Object.keys(app.draft?.data_sources ?? {}).length > 0
  const sources = useLoad(
    () => (declares ? api<DataSourceStatus>(`${base}/data-sources`) : Promise.resolve(null)),
    [base, declares, app.version],
  )
  const { reload } = sources
  const waiting = sources.data?.slots.some((s) => s.status === 'requested') ?? false
  const onReturn = useEffectEvent(() => {
    const reread = sources.loading === true || sources.error !== null || waiting
    if (document.visibilityState === 'hidden' || !reread) return
    reload()
  })
  useEffect(() => {
    if (!declares) return
    window.addEventListener('focus', onReturn)
    document.addEventListener('visibilitychange', onReturn)
    return () => {
      window.removeEventListener('focus', onReturn)
      document.removeEventListener('visibilitychange', onReturn)
    }
  }, [declares])
  return sources
}

export const approved = (s: DataSourceSlotStatus) => s.status === 'approved'

export function DataSourcesSection({
  workspace,
  slots,
  base,
  error,
  mayRequest,
  admin,
  reload,
}: {
  workspace: number
  base: string
  slots: DataSourceStatus | null | undefined
  error: string | null | undefined
  mayRequest: boolean
  admin: boolean
  reload: () => void
}) {
  const t = useT()
  const [busy, setBusy] = useState<string | null>(null)
  const [failed, setFailed] = useState<string | null>(null)
  const [sent, setSent] = useState<string | null>(null)

  const request = async (s: DataSourceSlotStatus) => {
    setBusy(s.slot)
    setFailed(null)
    setSent(null)
    try {
      const result = await requestApproval(base, s)
      if (result.status === 'requested' && result.admins_notified) setSent(s.slot)
      window.dispatchEvent(new Event('taskto:approvals-changed'))
    } catch (e) {
      setFailed(errorText(e))
    } finally {
      setBusy(null)
      reload()
    }
  }

  if (error) return <Notice tone="danger">{error}</Notice>
  if (!slots) return <Loading lines={2} />
  const queue = routePath({ workspace, section: 'admin', item: 'integration-approvals' })
  return (
    <div className="apps-slots">
      <p>{t('apps.dataSources.intro')}</p>
      <ul className="apps-list apps-note">
        <li>{t('apps.dataSources.rules.approve')}</li>
        <li>{t('apps.dataSources.rules.change')}</li>
      </ul>
      {slots.slots.map((s) => (
        <section key={s.slot} className="apps-slot" aria-label={requestName(t, s, slots.slots, true)}>
          <div className="apps-slot-head">
            <Heading level={4} size="subsection">
              {requestName(t, s, slots.slots, true)}
            </Heading>
            <ApprovalBadge status={s.status} />
          </div>
          <DataSourceSummary contract={s.contract} />
          {sent === s.slot && <Notice tone="neutral">{t('apps.integrations.adminsTold')}</Notice>}
          {s.status === 'requested' && (
            <p className="apps-note">
              {admin ? <Link href={queue}>{t('apps.dataSources.openQueue')}</Link> : t('apps.dataSources.waiting')}
            </p>
          )}
          {(s.status === 'rejected' || s.status === 'revoked') && (
            <p className="apps-note">{t(`apps.integrations.was.${s.status}` as Key)}</p>
          )}
          {mayRequest && (s.status === 'none' || s.status === 'rejected' || s.status === 'revoked') && (
            <div className="apps-actions">
              <Button loading={busy === s.slot} disabled={busy !== null} onClick={() => request(s)}>
                {t(s.status === 'none' ? 'apps.integrations.request' : 'apps.integrations.requestAgain')}
              </Button>
            </div>
          )}
        </section>
      ))}
      {failed && <Notice tone="danger">{failed}</Notice>}
    </div>
  )
}
