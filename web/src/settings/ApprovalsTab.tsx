import { useCallback, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  type DataSourceApprovalList,
  errorText,
  type Integration,
  type IntegrationApproval,
  type IntegrationApprovalList,
  type Space,
  ws,
} from '../api'
import { ApprovalBadge } from '../apps/AppIntegrations'
import { ContractSummary } from '../apps/ContractSummary'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Select } from '../ui/Select'
import { FILTERS, type Filter, readFirstPage, type Seed, useApprovalList } from './approvalList'
import { DataSourceApprovals } from './DataSourceApprovals'
import { Loading, SettingsTab } from './parts'
import './Approvals.css'

const STALE = ['app_integration_not_pending', 'app_integration_not_approved']

type Queue = 'integrations' | 'sources'

type Slot<T> = Seed<T> | null | undefined

type Initial = { integrations: Slot<IntegrationApprovalList>; sources: Slot<DataSourceApprovalList> }

const PENDING: Initial = { integrations: undefined, sources: undefined }

export function ApprovalsTab({ workspace }: { workspace: number }) {
  const t = useT()
  const [queue, setQueue] = useState<Queue>('integrations')
  const [initial, setInitial] = useState<Initial>(PENDING)
  const [seen, setSeen] = useState(workspace)
  if (seen !== workspace) {
    setSeen(workspace)
    setInitial(PENDING)
  }
  const chosenQueue = useRef(false)
  useEffect(() => {
    chosenQueue.current = false
    setQueue('integrations')
    let current = true
    const services = readFirstPage<IntegrationApprovalList>(workspace, 'integration-approvals')
    const sources = readFirstPage<DataSourceApprovalList>(workspace, 'data-source-approvals')
    services.then((result) => current && setInitial((i) => ({ ...i, integrations: { result } })))
    sources.then((result) => current && setInitial((i) => ({ ...i, sources: { result } })))
    Promise.all([services, sources]).then(([first, second]) => {
      if (!current || chosenQueue.current) return
      if (first.ok && second.ok && first.value.approvals.length === 0 && second.value.approvals.length > 0)
        setQueue('sources')
    })
    return () => {
      current = false
    }
  }, [workspace])
  return (
    <SettingsTab
      title={t('settings.approvals.title')}
      help={t(queue === 'sources' ? 'settings.approvals.dataSources.intro' : 'settings.approvals.intro')}
    >
      <div className="approvals-filters">
        <SegmentedControl<Queue>
          label={t('settings.approvals.queue')}
          value={queue}
          onChange={(value) => {
            chosenQueue.current = true
            setQueue(value)
            setInitial((i) => ({
              integrations: i.integrations === undefined ? undefined : null,
              sources: i.sources === undefined ? undefined : null,
            }))
          }}
          options={[
            { value: 'integrations', label: t('settings.approvals.queues.integrations') },
            { value: 'sources', label: t('settings.approvals.queues.sources') },
          ]}
        />
      </div>
      {queue === 'sources' ? (
        <DataSourceApprovals
          workspace={workspace}
          seed={initial.sources ?? null}
          waiting={initial.sources === undefined}
        />
      ) : (
        <IntegrationApprovals
          workspace={workspace}
          seed={initial.integrations ?? null}
          waiting={initial.integrations === undefined}
        />
      )}
    </SettingsTab>
  )
}

function IntegrationApprovals({
  workspace,
  seed,
  waiting,
}: {
  workspace: number
  seed: Seed<IntegrationApprovalList> | null
  waiting: boolean
}) {
  const t = useT()
  const f = useFormat()
  const [filter, setFilter] = useState<Filter>('requested')
  const [more, setMore] = useState(false)
  const [reviewing, setReviewing] = useState<IntegrationApproval | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const {
    list: page,
    setList: setPage,
    error,
    setError,
    latest,
    reread,
  } = useApprovalList<IntegrationApprovalList>(workspace, 'integration-approvals', filter, seed, waiting)

  const older = useCallback(async () => {
    if (!page?.next_cursor) return
    const mine = latest.current
    setMore(true)
    try {
      const r = await api<IntegrationApprovalList>(
        `${ws(workspace)}/integration-approvals?status=${filter}&cursor=${encodeURIComponent(page.next_cursor)}`,
      )
      if (latest.current === mine)
        setPage({ approvals: [...page.approvals, ...r.approvals], next_cursor: r.next_cursor })
    } catch (e) {
      if (latest.current === mine) setError(errorText(e))
    } finally {
      setMore(false)
    }
  }, [page, workspace, filter, latest, setPage, setError])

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
      {!page && !error && <Loading lines={3} />}
      {page && page.approvals.length === 0 && (
        <Panel>
          <EmptyState title={t(`settings.approvals.empty.${filter}` as Key)} />
        </Panel>
      )}
      {page && page.approvals.length > 0 && (
        <Panel>
          <Rows label={t('settings.approvals.list')}>
            {page.approvals.map((a) => (
              <Row
                key={a.id}
                title={a.app_name}
                onOpen={() => setReviewing(a)}
                detail={
                  <Details
                    items={[
                      t(`settings.integrations.kind.${a.kind}` as Key),
                      a.space_kind === 'private' ? t('knowledge.spaces.private') : a.space_name,
                      t('settings.approvals.askedBy', {
                        who: a.requested_by?.name ?? t('settings.approvals.unknownPerson'),
                        when: f.dateTime(a.requested_at),
                      }),
                    ]}
                  />
                }
                status={<ApprovalBadge status={a.status} usable={a.integration?.usable ?? true} />}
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
      {page?.next_cursor && (
        <div className="approvals-more">
          <Button loading={more} onClick={older}>
            {t('settings.approvals.older')}
          </Button>
        </div>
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
  approval: IntegrationApproval
  onClose: () => void
  onDecided: (message: string) => void
  onStale: (message: string) => void
}) {
  const t = useT()
  const f = useFormat()
  const waiting = a.status === 'requested'
  const approved = a.status === 'approved'
  const integrations = useLoad(
    () => (waiting ? api<{ integrations: Integration[] }>(`${ws(workspace)}/integrations`) : Promise.resolve(null)),
    [workspace, waiting],
  )
  const spaces = useLoad(
    () =>
      waiting || approved
        ? api<{ spaces: Space[] }>(`${ws(workspace)}/spaces?all=true`).then((r) => r.spaces)
        : Promise.resolve(null),
    [workspace, waiting, approved],
  )
  const [chosen, setChosen] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [confirmDialog, confirm] = useConfirm()

  const options = (integrations.data?.integrations ?? []).filter((i) => i.kind === a.kind && !i.disabled)
  const picked = options.find((i) => String(i.id) === (chosen || (options.length === 1 ? String(options[0].id) : '')))
  const allowing = picked !== undefined && !picked.spaces.includes(a.space_id)
  const space = a.space_kind === 'private' ? t('knowledge.spaces.private') : a.space_name
  const keepable = spaces.data == null ? undefined : spaces.data.some((s) => s.id === a.space_id)

  const madeGrantOf = (row: Pick<IntegrationApproval, 'status' | 'space_grant'>) =>
    row.status === 'approved' && row.space_grant === 'approval'

  const decide = async (verb: 'approve' | 'reject' | 'revoke', message: string) => {
    setBusy(true)
    setError(null)
    try {
      await api(`${ws(workspace)}/integration-approvals/${a.id}/${verb}`, {
        method: 'POST',
        body: verb === 'approve' ? { integration_id: picked?.id, allow_space: allowing } : {},
      })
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

  const refreshed = async (): Promise<IntegrationApproval> => {
    let cursor: string | null = null
    do {
      const r: IntegrationApprovalList = await api(
        `${ws(workspace)}/integration-approvals?status=approved${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`,
      )
      const found = r.approvals.find((x) => x.id === a.id)
      if (found) return found
      cursor = r.next_cursor
    } while (cursor)
    return a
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
    let row: IntegrationApproval = a
    setBusy(true)
    try {
      row = await refreshed()
    } catch {
    } finally {
      setBusy(false)
    }
    const yes = await confirm({
      title: t('settings.approvals.revokeQuestion', { app: a.app_name }),
      body: [
        t(row.live ? 'settings.approvals.revokeLive' : 'settings.approvals.revokeBody'),
        madeGrantOf(row)
          ? t(keepable === false ? 'settings.approvals.revokeSpaceTemporary' : 'settings.approvals.revokeSpace', {
              space,
            })
          : '',
      ]
        .filter(Boolean)
        .join(' '),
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
        description={t('settings.approvals.dialogDetail', {
          kind: t(`settings.integrations.kind.${a.kind}` as Key),
          space,
          who: a.requested_by?.name ?? t('settings.approvals.unknownPerson'),
          when: f.dateTime(a.requested_at),
        })}
        actions={
          <>
            <Button disabled={busy} onClick={onClose}>
              {t('common.close')}
            </Button>
            {waiting && (
              <Button variant="danger" disabled={busy} onClick={reject}>
                {t('settings.approvals.reject')}
              </Button>
            )}
            {waiting && (
              <Button
                variant="primary"
                loading={busy}
                disabled={!picked}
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
            <ApprovalBadge status={a.status} usable={a.integration?.usable ?? true} />
            {a.live && <span className="approvals-note">{t('settings.approvals.isLive')}</span>}
          </div>
          <p className="approvals-note">{t('settings.approvals.seen')}</p>
          <ContractSummary contract={a.contract} />
          <details>
            <summary>{t('settings.approvals.exactDetails')}</summary>
            <pre>{JSON.stringify(a.contract, null, 2)}</pre>
          </details>
          {a.integration && a.status === 'approved' && (
            <p className="approvals-note">
              {t(a.integration.usable ? 'apps.integrations.connectedTo' : 'apps.integrations.connectedUnusable', {
                name: a.integration.display_name,
              })}
            </p>
          )}
          {a.decided_by && a.decided_at && (
            <p className="approvals-note">
              {t('settings.approvals.decidedBy', { who: a.decided_by.name, when: f.dateTime(a.decided_at) })}
            </p>
          )}
          {waiting && (
            <>
              <Field label={t('apps.integrations.approve.connect')} hint={t('settings.approvals.connectHint')} required>
                <Select
                  value={picked ? String(picked.id) : ''}
                  disabled={busy || options.length === 0}
                  onChange={(e) => setChosen(e.target.value)}
                >
                  <option value="">{t('apps.integrations.approve.choose')}</option>
                  {options.map((i) => (
                    <option key={i.id} value={i.id}>
                      {t('apps.integrations.approve.option', {
                        name: i.display_name,
                        mode: t(`settings.integrations.mode.${i.mode}` as Key),
                      })}
                    </option>
                  ))}
                </Select>
              </Field>
              {!picked && <p className="approvals-note">{t('settings.approvals.chooseHint')}</p>}
              {integrations.error && <Notice tone="danger">{integrations.error}</Notice>}
              {integrations.data && options.length === 0 && (
                <Notice
                  tone="warning"
                  action={
                    <Link href={routePath({ workspace, section: 'admin', item: 'integrations' })}>
                      {t('apps.integrations.approve.openSettings')}
                    </Link>
                  }
                >
                  {t('apps.integrations.approve.none', { kind: t(`settings.integrations.kind.${a.kind}` as Key) })}
                </Notice>
              )}
              {picked && keepable === true && allowing && (
                <p className="approvals-note">
                  {t('settings.approvals.allowSpace', { space })}{' '}
                  <Link href={routePath({ workspace, section: 'admin', item: 'integrations' })}>
                    {t('settings.approvals.keepLink')}
                  </Link>
                </p>
              )}
              {picked && keepable === false && (
                <p className="approvals-note">{t('settings.approvals.allowSpaceTemporary')}</p>
              )}
            </>
          )}
          {spaces.error && <Notice tone="danger">{spaces.error}</Notice>}
          {error && <Notice tone="danger">{error}</Notice>}
        </div>
      </Dialog>
      {confirmDialog}
    </>
  )
}
