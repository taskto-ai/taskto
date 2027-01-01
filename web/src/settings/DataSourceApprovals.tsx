import { useState } from 'react'
import { ApiError, api, type DataSourceApproval, type DataSourceApprovalList, errorText, ws } from '../api'
import { ApprovalBadge } from '../apps/AppIntegrations'
import { DataSourceSummary, kindName } from '../apps/DataSourceSummary'
import { type Key, useFormat, useT } from '../i18n'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Disclosure } from '../ui/Disclosure'
import { EmptyState } from '../ui/EmptyState'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { SegmentedControl } from '../ui/SegmentedControl'
import { FILTERS, type Filter, type Seed, useApprovalList } from './approvalList'
import { Loading } from './parts'
import './Approvals.css'

const STALE = ['app_integration_not_pending', 'app_integration_not_approved']

export function DataSourceApprovals({
  workspace,
  seed,
  waiting,
}: {
  workspace: number
  seed: Seed<DataSourceApprovalList> | null
  waiting: boolean
}) {
  const t = useT()
  const f = useFormat()
  const [filter, setFilter] = useState<Filter>('requested')
  const [reviewing, setReviewing] = useState<DataSourceApproval | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const { list, error, reread } = useApprovalList<DataSourceApprovalList>(
    workspace,
    'data-source-approvals',
    filter,
    seed,
    waiting,
  )
  const items = list?.approvals ?? null

  const decided = (message: string) => {
    setReviewing(null)
    setProblem(null)
    setNotice(message)
    reread()
  }
  const stale = (message: string) => {
    setReviewing(null)
    setNotice(null)
    setProblem(message)
    reread()
  }

  return (
    <>
      <div className="approvals-filters">
        <SegmentedControl<Filter>
          label={t('settings.approvals.filter')}
          value={filter}
          onChange={(v) => {
            setNotice(null)
            setProblem(null)
            setFilter(v)
          }}
          options={FILTERS.map((v) => ({ value: v, label: t(`settings.approvals.filters.${v}` as Key) }))}
        />
      </div>
      {notice && <Notice tone="success">{notice}</Notice>}
      {problem && <Notice tone="danger">{problem}</Notice>}
      {error && <Notice tone="danger">{error}</Notice>}
      {!items && !error && <Loading lines={3} />}
      {items && items.length === 0 && (
        <Panel>
          <EmptyState title={t(`settings.approvals.empty.${filter}` as Key)} />
        </Panel>
      )}
      {items && items.length > 0 && (
        <Panel>
          <Rows label={t('settings.approvals.list')}>
            {items.map((a) => (
              <Row
                key={a.id}
                title={a.app_name}
                onOpen={() => setReviewing(a)}
                detail={
                  <Details
                    items={[
                      kindName(t, a.kind),
                      a.space_kind === 'private' ? t('knowledge.spaces.private') : a.space_name,
                      t('settings.approvals.askedBy', {
                        who: a.requested_by?.name ?? t('settings.approvals.unknownPerson'),
                        when: f.dateTime(a.requested_at),
                      }),
                    ]}
                  />
                }
                status={<ApprovalBadge status={a.status} />}
                actions={
                  <Button
                    size="sm"
                    onClick={() => setReviewing(a)}
                    aria-label={t('settings.approvals.reviewNamed', { app: a.app_name })}
                  >
                    {t(a.status === 'requested' ? 'settings.approvals.review' : 'settings.approvals.view')}
                  </Button>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {reviewing && (
        <ReviewDialog
          workspace={workspace}
          approval={reviewing}
          onClose={() => setReviewing(null)}
          onDecided={decided}
          onStale={stale}
        />
      )}
    </>
  )
}

function ReviewDialog({
  workspace,
  approval: a,
  onClose,
  onDecided,
  onStale,
}: {
  workspace: number
  approval: DataSourceApproval
  onClose: () => void
  onDecided: (message: string) => void
  onStale: (message: string) => void
}) {
  const t = useT()
  const f = useFormat()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [confirmDialog, confirm] = useConfirm()
  const space = a.space_kind === 'private' ? t('knowledge.spaces.private') : a.space_name

  const decide = async (verb: 'approve' | 'reject' | 'revoke', message: string) => {
    setBusy(true)
    setError(null)
    try {
      await api(`${ws(workspace)}/data-source-approvals/${a.id}/${verb}`, { method: 'POST', body: {} })
      window.dispatchEvent(new Event('taskto:approvals-changed'))
      onDecided(message)
    } catch (e) {
      if (e instanceof ApiError && STALE.includes(e.code ?? '')) onStale(errorText(e))
      else {
        setError(errorText(e))
        setBusy(false)
      }
    }
  }

  const reject = async () => {
    const yes = await confirm({
      title: t('settings.approvals.rejectQuestion', { app: a.app_name }),
      body: t('settings.approvals.rejectBody'),
      confirmLabel: t('settings.approvals.reject'),
      tone: 'danger',
    })
    if (yes) await decide('reject', t('settings.approvals.rejected', { app: a.app_name }))
  }

  const revoke = async () => {
    const yes = await confirm({
      title: t('settings.approvals.revokeQuestion', { app: a.app_name }),
      body: t('settings.approvals.dataSources.revokeBody'),
      confirmLabel: t('settings.approvals.revoke'),
      tone: 'danger',
    })
    if (yes) await decide('revoke', t('settings.approvals.revoked', { app: a.app_name }))
  }

  return (
    <>
      <Dialog
        open
        onClose={onClose}
        dismissible={!busy}
        size="lg"
        title={t('settings.approvals.dialogTitle', { app: a.app_name })}
        description={t('settings.approvals.dataSources.dialogDetail', {
          kind: kindName(t, a.kind),
          space,
          who: a.requested_by?.name ?? t('settings.approvals.unknownPerson'),
          when: f.dateTime(a.requested_at),
        })}
        actions={
          <>
            <Button disabled={busy} onClick={onClose}>
              {t('common.close')}
            </Button>
            {a.status === 'requested' && (
              <Button variant="danger" disabled={busy} onClick={reject}>
                {t('settings.approvals.reject')}
              </Button>
            )}
            {a.status === 'requested' && (
              <Button
                variant="primary"
                loading={busy}
                onClick={() => decide('approve', t('settings.approvals.approved', { app: a.app_name }))}
              >
                {t('settings.approvals.approve')}
              </Button>
            )}
            {a.status === 'approved' && (
              <Button variant="danger" disabled={busy} onClick={revoke}>
                {t('settings.approvals.revoke')}
              </Button>
            )}
          </>
        }
      >
        <div className="approvals-review">
          <div className="approvals-status">
            <ApprovalBadge status={a.status} />
          </div>
          <p className="approvals-note">{t('settings.approvals.seen')}</p>
          <DataSourceSummary contract={a.contract} />
          <p className="approvals-note">{t('settings.approvals.dataSources.ownValues')}</p>
          <p className="approvals-note">{t('settings.approvals.contractScope')}</p>
          <Disclosure look="text" summary={t('settings.approvals.exactDetails')}>
            <pre>{JSON.stringify(a.contract, null, 2)}</pre>
          </Disclosure>
          {a.decided_by && a.decided_at && (
            <p className="approvals-note">
              {t('settings.approvals.decidedBy', { who: a.decided_by.name, when: f.dateTime(a.decided_at) })}
            </p>
          )}
          {error && <Notice tone="danger">{error}</Notice>}
        </div>
      </Dialog>
      {confirmDialog}
    </>
  )
}
