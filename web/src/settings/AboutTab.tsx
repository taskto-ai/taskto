import { type ReactNode, useEffect, useState } from 'react'
import {
  ApiError,
  api,
  type BackupStatus,
  backupPath,
  type CLIWorkerStatus,
  type Credit,
  cliWorkerPath,
  type DictationStatus,
  dictationPath,
  type UpdateAvailable,
  type UpdateRequested,
  type UpdateRun,
  type UpdateStatus,
  updateRequestPath,
  updatesPath,
  ws,
} from '../api'
import type { HostChecklist } from '../api.gen'
import { useFormat, useLocale, useT } from '../i18n'
import { installGuide, useRunningVersion } from '../installGuide'
import { type Loaded, useLoad } from '../load'
import { useSharedUpdates } from '../shell/updateAvailable'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { useConfirm } from '../ui/ConfirmDialog'
import { Icon } from '../ui/Icon'
import { Notice, type NoticeTone } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { PaperPlane } from '../ui/PaperPlane'
import {
  Alert,
  CopyButton,
  CopyField,
  Facts,
  Fold,
  FormActions,
  Loading,
  Section,
  SettingsTab,
  useAction,
} from './parts'

import { ReleaseHistory } from './ReleaseHistory'
import './ServerHealth.css'

export function AboutTab({ workspace }: { workspace: number }) {
  const dictation = useLoad(
    () =>
      api<DictationStatus>(dictationPath(workspace)).catch((e) => {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      }),
    [workspace],
  )
  const credits = dictation.data?.credits ?? []
  const locale = useLocale()
  const t = useT()
  return (
    <SettingsTab title={t('settings.about.title')} help={t('settings.about.licence')}>
      <p>{t('settings.server.branding.poweredBy')}</p>
      <Section title={t('settings.about.resources')}>
        <ul className="settings-list">
          <li>
            <a
              href={locale === 'pt-BR' ? 'https://taskto.ai/docs/pt-br/' : 'https://taskto.ai/docs/'}
              target="_blank"
              rel="noreferrer noopener"
            >
              {t('settings.about.documentation')}
            </a>
          </li>
          <li>
            <a href="https://github.com/taskto-ai/taskto" target="_blank" rel="noreferrer noopener">
              {t('settings.about.source')}
            </a>
          </li>
          <li>
            <a href="https://github.com/taskto-ai/taskto/blob/main/LICENSE" target="_blank" rel="noreferrer noopener">
              {t('settings.about.licenceLink')}
            </a>
          </li>
        </ul>
      </Section>
      <ReleaseHistory key={workspace} workspace={workspace} />
      <Section title={t('settings.about.credits')}>
        <Alert error={dictation.error} />
        {dictation.data === undefined && !dictation.error && <Loading lines={2} />}
        {dictation.data !== undefined && credits.length === 0 && (
          <p className="settings-muted">{t('settings.about.noCredits')}</p>
        )}
        {credits.length > 0 && (
          <ul className="settings-list">
            {credits.map((c) => (
              <CreditItem key={`${c.name} ${c.by}`} credit={c} />
            ))}
          </ul>
        )}
      </Section>
    </SettingsTab>
  )
}

export function ServerStatusTab({ workspace }: { workspace: number }) {
  const t = useT()
  const version = useRunningVersion()
  const shared = useSharedUpdates(workspace)
  const own = useLoad(
    () => (shared ? Promise.resolve(undefined) : api<UpdateStatus>(updatesPath(workspace))),
    [workspace, !!shared],
  )
  const updates = shared ?? (own as Loaded<UpdateStatus>)
  const backups = useLoad(() => api<BackupStatus>(backupPath(workspace)), [workspace])
  const worker = useLoad(
    () =>
      api<CLIWorkerStatus>(cliWorkerPath(workspace)).catch((error) => {
        if (error instanceof ApiError && error.status === 404) return null
        throw error
      }),
    [workspace],
  )
  const checklist = useLoad(
    () =>
      api<HostChecklist>(`${ws(workspace)}/host-checklist`).catch((error) => {
        if (error instanceof ApiError && error.status === 404) return null
        throw error
      }),
    [workspace],
  )
  const refresh = () => {
    checklist.reload()
    updates.reload()
    backups.reload()
    worker.reload()
  }
  return (
    <SettingsTab
      title={t('settings.tabs.serverHealth')}
      actions={
        <Button
          className="health-refresh"
          onClick={refresh}
          loading={updates.loading || backups.loading || worker.loading}
        >
          {t('settings.status.refresh')}
        </Button>
      }
    >
      <div className="server-health" key={workspace}>
        <div className="ui-page-split health-reports">
          <UpdatesPanel workspace={workspace} version={version} updates={updates} />
          <BackupsPanel version={version} backups={backups} />
        </div>
        <HostSetup workspace={workspace} checklist={checklist} />
        <CLIWorkerPanel status={worker} version={version} />
        <HealthDetails title={t('settings.status.retention')} summary={t('settings.status.retentionHint')}>
          <p className="settings-text">{t('settings.about.backups.retention')}</p>
          <p className="settings-muted">{installGuide(version, 'restore')(t('settings.status.restore'))}</p>
          <h3>{t('settings.about.keeps.title')}</h3>
          <p className="settings-text">{t('settings.about.keeps.updates')}</p>
          <p className="settings-text">{t('settings.about.keeps.images')}</p>
        </HealthDetails>
      </div>
    </SettingsTab>
  )
}

const hostSteps = ['twoFactor', 'console', 'ssh', 'watch', 'backup'] as const

function HostSetup({ workspace, checklist }: { workspace: number; checklist: Loaded<HostChecklist | null> }) {
  const t = useT()
  const f = useFormat()
  const action = useAction()
  const done = checklist.data?.done
  if (checklist.data === null) return null
  const pending = action.busy || checklist.loading
  async function mark(step: (typeof hostSteps)[number], checked: boolean) {
    if (pending) return
    const saved = await action.run(() =>
      api(`${ws(workspace)}/host-checklist/${step}`, { method: checked ? 'PUT' : 'DELETE', body: {} }),
    )
    if (saved) checklist.reload()
  }
  return (
    <HealthDetails
      title={t('settings.about.host.title')}
      summary={
        done && (
          <span aria-live="polite">
            {t('settings.about.host.progress', { done: f.number(done.length), total: f.number(hostSteps.length) })}
          </span>
        )
      }
    >
      <p className="settings-muted">{t('settings.about.host.hint')}</p>
      <Alert error={action.error ?? checklist.error} />
      {!done && checklist.loading && <Loading lines={2} />}
      {done &&
        hostSteps.map((step) => (
          <Checkbox
            key={step}
            label={t(`settings.about.host.${step}`)}
            checked={done.includes(step)}
            aria-busy={pending}
            aria-disabled={pending}
            onChange={(e) => void mark(step, e.target.checked)}
          />
        ))}
    </HealthDetails>
  )
}

function HealthDetails({
  title,
  summary,
  tone,
  children,
}: {
  title: string
  summary?: ReactNode
  tone?: NoticeTone
  children: ReactNode
}) {
  return (
    <details className="health-details">
      <summary>
        {tone && (
          <span className="health-mark" data-tone={tone}>
            <Icon
              name={tone === 'success' ? 'check' : tone === 'info' || tone === 'neutral' ? 'info' : 'alert'}
              size={20}
            />
          </span>
        )}
        <span className="health-description">
          <strong>{title}</strong>
          {summary}
        </span>
        <Icon name="chevron-down" size={14} />
      </summary>
      <div className="health-body">{children}</div>
    </details>
  )
}

const RESULTS = [
  'updated',
  'up-to-date',
  'skipped',
  'failed',
  'rolled-back',
  'rollback-failed',
  'stopped',
  'stop-failed',
  'blocked',
  'interrupted',
  'cleared',
  'ignored',
  'unknown',
] as const
const CHANNELS = ['release', 'main', 'off'] as const
const isCommit = (v: string) => /^[0-9a-f]{40}$/.test(v)
const versionLabel = (v: string) => (isCommit(v) ? v.slice(0, 8) : v)
const sameRun = (a: UpdateRun | null | undefined, b: UpdateRun | null | undefined) =>
  !!a && !!b && a.result === b.result && a.at === b.at && a.finished === b.finished
const REASONS = [
  'other',
  'off',
  'hold',
  'manual-upgrade',
  'github',
  'not-published',
  'not-newer',
  'version-mismatch',
  'server-down',
  'unsafe-settings',
  'disk',
  'registry',
  'backup',
  'bad-setting',
  'firewall',
  'settings',
  'blocked',
  'stopped',
  'stop-failed',
  'rollback-failed',
  'interrupted',
  'rolled-back',
  'unrecorded-failure',
  'rate-limited',
  'bad-request',
] as const
const isReason = (c: string): c is (typeof REASONS)[number] => (REASONS as readonly string[]).includes(c)
const FAILURES = ['failed', 'rolled-back', 'rollback-failed', 'stopped', 'stop-failed', 'interrupted']
const isResult = (r: string): r is (typeof RESULTS)[number] => (RESULTS as readonly string[]).includes(r)
const isChannel = (c: string): c is (typeof CHANNELS)[number] => (CHANNELS as readonly string[]).includes(c)

type UpdateHealth = 'reported' | 'hold' | 'off' | 'stale' | 'failed' | 'blocked' | 'manualUpgrade'

const UPDATE_TONE: Record<UpdateHealth, NoticeTone> = {
  reported: 'neutral',
  hold: 'warning',
  off: 'neutral',
  stale: 'warning',
  failed: 'warning',
  blocked: 'danger',
  manualUpgrade: 'warning',
}

function UpdatesPanel({
  workspace,
  version,
  updates,
}: {
  workspace: number
  version?: string
  updates: Loaded<UpdateStatus>
}) {
  const t = useT()
  const f = useFormat()
  const u = updates.data
  const st = u?.status ?? null
  const needs = st?.needs_person ?? null
  const mismatch = !!st?.recorded_version && !!u && st.recorded_version !== u.running_version
  const failed = st?.last_run && FAILURES.includes(st.last_run.result)
  const issues: UpdateHealth[] = []
  if (st) {
    if (needs?.kind === 'blocked') issues.push('blocked')
    if (needs?.kind === 'manual-upgrade') issues.push('manualUpgrade')
    if (u?.stale) issues.push('stale')
    if (failed && !needs) issues.push('failed')
    if (st.channel === 'off') issues.push('off')
    if (st.hold) issues.push('hold')
    if (!issues.length && (!st.checked || !st.looked)) issues.push('reported')
  }
  const label = (r: string) => t(`settings.about.updates.result.${isResult(r) ? r : 'unknown'}`)
  const reasonText = (c: string) => t(`settings.about.updates.reasons.${isReason(c) ? c : 'other'}`)
  const run = (r: UpdateRun | null | undefined) => {
    if (!r) return t('settings.about.updates.noRun')
    const when = r.finished ?? r.at
    return (
      <>
        {t('settings.about.updates.runLine', {
          result: label(r.result),
          time: when ? `${f.dateTime(when)} (${f.relative(when)})` : '',
        })}
        {r.to && (
          <>
            <br />
            {t('settings.about.updates.versions', { from: r.from || '?', to: r.to })}
          </>
        )}
        {r.code && (
          <>
            <br />
            {t('settings.about.updates.why', { reason: reasonText(r.code) })}
          </>
        )}
        {r.backed_up && (
          <>
            <br />
            {t('settings.about.updates.backedUp')}
          </>
        )}
      </>
    )
  }
  const request = useUpdateNow({ workspace, version, updates, label, reasonText })
  const exceptionalRun = st?.last_run && !['updated', 'up-to-date'].includes(st.last_run.result)
  const current =
    !exceptionalRun &&
    !!st?.looked &&
    !issues.length &&
    !st.available &&
    !mismatch &&
    !request.busy &&
    !request.gaveUp &&
    !updates.error
  let tone: NoticeTone = st ? 'info' : 'neutral'
  if (current) tone = 'success'
  if (mismatch || updates.error || st?.available?.manual_upgrade) tone = 'warning'
  if (issues[0]) tone = UPDATE_TONE[issues[0]]
  return (
    <section className="health-report" aria-label={t('settings.about.updates.title')}>
      {!u && <h2>{t('settings.about.updates.title')}</h2>}
      {u && (
        <HealthDetails
          title={t(current ? 'settings.status.current' : 'settings.about.updates.title')}
          tone={tone}
          summary={
            <>
              {st?.looked && (
                <span>
                  {current
                    ? t('settings.about.updates.available.upToDate', { time: f.dateTime(st.looked) })
                    : t('settings.status.lastCheck', { time: f.dateTime(st.looked) })}
                </span>
              )}
              {st?.checked && (u.stale || st.checked !== st.looked) && (
                <span>
                  {t('settings.status.report', { time: f.dateTime(st.checked), age: f.relative(st.checked) })}
                </span>
              )}
            </>
          }
        >
          {!st?.available && request.button}
          {request.history}
          <Facts
            items={[
              {
                key: 'running',
                term: t('settings.about.updates.running'),
                value: (
                  <div className="health-version">
                    <code dir="ltr">{u.running_version}</code>
                    <CopyButton text={u.running_version} name={t('settings.about.updates.running')} />
                  </div>
                ),
              },
              ...(st?.recorded_version && mismatch
                ? [
                    {
                      key: 'recorded',
                      term: t('settings.about.updates.recorded'),
                      value: (
                        <>
                          <code>{st.recorded_version}</code>{' '}
                          <Badge tone="warning">{t('settings.about.updates.mismatchBadge')}</Badge>
                        </>
                      ),
                    },
                  ]
                : []),
              ...(st
                ? [
                    {
                      key: 'channel',
                      term: t('settings.about.updates.channel'),
                      value: (
                        <>
                          {t(st.hold ? 'settings.about.updates.channelHold' : 'settings.about.updates.channelName', {
                            channel: isChannel(st.channel)
                              ? t(`settings.about.updates.channelValue.${st.channel}`)
                              : st.channel || '?',
                          })}
                          <br />
                          <span className="settings-muted">{t('settings.about.updates.channelWhere')}</span>
                        </>
                      ),
                    },
                    ...(st.looked
                      ? [
                          {
                            key: 'looked',
                            term: t('settings.about.updates.available.looked'),
                            value: `${f.dateTime(st.looked)} (${f.relative(st.looked)})`,
                          },
                        ]
                      : []),
                    { key: 'lastChange', term: t('settings.about.updates.lastChange'), value: run(st.last_change) },
                    ...(!exceptionalRun && st.last_run && !sameRun(st.last_run, st.last_change)
                      ? [{ key: 'lastRun', term: t('settings.about.updates.lastRun'), value: run(st.last_run) }]
                      : []),
                    ...(st.checked && u.stale
                      ? [
                          {
                            key: 'checked',
                            term: t('settings.about.updates.checked'),
                            value: `${f.dateTime(st.checked)} (${f.relative(st.checked)})`,
                          },
                        ]
                      : []),
                  ]
                : []),
            ]}
          />
          <p className="settings-muted">
            {t.rich('settings.about.updates.intro', { link: installGuide(version, 'automatic-updates') })}
          </p>
        </HealthDetails>
      )}
      {!request.busy && <Alert error={updates.error} />}
      {!u && !updates.error && <Loading lines={3} />}
      {u && !u.configured && (
        <Notice tone="neutral">
          {t.rich('settings.about.updates.notConfigured', { link: installGuide(version, 'automatic-updates') })}
        </Notice>
      )}
      {u?.configured && !st && !u.expects_status && (
        <Notice tone="neutral">{t('settings.about.updates.noStatus')}</Notice>
      )}
      {u?.configured && !st && u.expects_status && (
        <Notice tone="warning">
          {t.rich('settings.about.updates.tooOld', { link: installGuide(version, 'automatic-updates') })}
          <HostCommand command="taskto-update --publish-status" />
        </Notice>
      )}
      {issues.map((health) => (
        <Notice key={health} tone={UPDATE_TONE[health]}>
          {health === 'failed'
            ? t.rich('settings.about.updates.health.failed', { link: installGuide(version, 'when-an-update-fails') })
            : t(`settings.about.updates.health.${health}`)}
          {health === 'stale' && <HostCommand command="systemctl status taskto-update.timer" />}
        </Notice>
      ))}
      {needs && (
        <Panel plain className="settings-panel-body">
          <p className="settings-text">
            {needs.kind === 'blocked'
              ? t.rich('settings.about.updates.needs.blocked', { link: installGuide(version, 'when-an-update-fails') })
              : t('settings.about.updates.needs.manualUpgrade')}
          </p>
          {needs.code && (
            <p className="settings-text">{t('settings.about.updates.why', { reason: reasonText(needs.code) })}</p>
          )}
          <p className="settings-muted">{t('settings.about.updates.needs.where')}</p>
          <HostCommand command="journalctl -u taskto-update" />
        </Panel>
      )}
      {!updates.error && st?.available && (
        <AvailableUpdate
          key={st.available.version}
          available={st.available}
          notesUrl={u?.notes_url}
          showLanding={!request.busy && !request.gaveUp && !issues.length && !mismatch}
        />
      )}
      {mismatch && <Notice tone="warning">{t('settings.about.updates.mismatch')}</Notice>}
      {exceptionalRun && <div className="settings-text">{run(st?.last_run)}</div>}
      {st?.available && request.button}
      {request.feedback}
    </section>
  )
}

function AvailableUpdate({
  available: a,
  notesUrl,
  showLanding,
}: {
  available: UpdateAvailable
  notesUrl?: string
  showLanding: boolean
}) {
  const t = useT()
  const f = useFormat()
  const commit = isCommit(a.version)
  const version = (
    <code dir="ltr" title={a.version}>
      {versionLabel(a.version)}
    </code>
  )
  return (
    <Notice
      tone={a.manual_upgrade ? 'warning' : 'info'}
      icon={showLanding && !a.manual_upgrade ? <PaperPlane landing compact /> : undefined}
    >
      <p className="settings-text">
        {a.published
          ? t.rich(commit ? 'settings.about.updates.available.lineMerged' : 'settings.about.updates.available.line', {
              version,
              date: f.date(a.published),
            })
          : t.rich('settings.about.updates.available.lineUndated', { version })}
        {a.manual_upgrade && (
          <>
            {' '}
            <Badge tone="warning">{t('settings.about.updates.available.needsPerson')}</Badge>
          </>
        )}
      </p>
      {notesUrl && (
        <p className="settings-text">
          <a href={notesUrl} target="_blank" rel="noreferrer noopener">
            {t(commit ? 'settings.about.updates.available.compare' : 'settings.about.updates.available.notes')}
          </a>
        </p>
      )}
      {a.manual_upgrade && (
        <div>
          <p className="settings-muted">{t('settings.about.updates.available.manual')}</p>
          <HostCommand command={`taskto-update --to ${a.version}`} />
        </div>
      )}
    </Notice>
  )
}

const POLL_MS = 3000
const GIVE_UP_MS = 15 * 60_000

function useUpdateNow({
  workspace,
  updates,
  version,
  label,
  reasonText,
}: {
  workspace: number
  updates: Loaded<UpdateStatus>
  version?: string
  label: (result: string) => string
  reasonText: (code: string) => string
}) {
  const { data: report, reload, settled, loading, error: loadError } = updates
  const t = useT()
  const action = useAction()
  const f = useFormat()
  const [confirmDialog, confirm] = useConfirm()
  const [requestedAt, setRequestedAt] = useState<string | null>(null)
  const [now, setNow] = useState(() => Date.now())
  const st = report?.status
  const req = report?.request
  const reason = req?.reason ?? ''
  const running = !!st?.running
  const pending = reason === 'pending'
  const since = requestedAt === null ? null : Math.floor(Date.parse(requestedAt) / 1000) * 1000
  const last = st?.requests?.last ?? null
  const answered = since !== null && !!last?.at && Date.parse(last.at) >= since
  const askedAt = since ?? (pending && req?.pending_since ? Date.parse(req.pending_since) : null)
  const waiting = since !== null && !answered
  const gaveUp = !answered && !running && askedAt !== null && now - askedAt > GIVE_UP_MS
  const busy = running || ((pending || waiting) && !gaveUp)
  const needs = st?.needs_person ?? null
  const cannot =
    reason === 'not_configured' || reason === 'unsupported' || reason === 'off'
      ? reason
      : report?.stale
        ? 'stale'
        : needs?.kind === 'blocked'
          ? 'blocked'
          : st?.available?.manual_upgrade
            ? 'manualUpgrade'
            : st?.hold
              ? 'hold'
              : null
  useEffect(() => {
    if (!busy || loading || settled === 0) return
    const timer = setTimeout(() => {
      setNow(Date.now())
      reload()
    }, POLL_MS)
    return () => clearTimeout(timer)
  }, [busy, loading, settled, reload])
  const press = async () => {
    const yes = await confirm({
      title: t('settings.about.updates.now.title'),
      body: (
        <>
          <p>{t('settings.about.updates.now.installs')}</p>
          <p>{t('settings.about.updates.now.backup')}</p>
          <p>{t('settings.about.updates.now.restart')}</p>
          {st?.available && (
            <p>{t('settings.about.updates.now.lastCheck', { version: versionLabel(st.available.version) })}</p>
          )}
        </>
      ),
      confirmLabel: t('settings.about.updates.now.confirm'),
    })
    if (!yes) return false
    const ok = await action.run(async () => {
      const r = await api<UpdateRequested>(updateRequestPath(workspace), { method: 'POST', body: {} })
      setRequestedAt(r.requested_at)
      setNow(Date.now())
    })
    reload()
    return ok
  }
  const outcome = !busy && last && (answered || requestedAt === null) ? last : null
  const outcomeTime = outcome?.finished || outcome?.at
  const routine = !answered && (outcome?.result === 'updated' || outcome?.result === 'up-to-date') && !outcome.code
  const result = outcome && (
    <Notice tone={outcome.result === 'updated' ? 'success' : outcome.result === 'up-to-date' ? 'neutral' : 'warning'}>
      <p className="settings-text">
        {answered
          ? t('settings.about.updates.now.outcome', { result: label(outcome.result) })
          : t('settings.about.updates.now.lastOutcome', {
              result: label(outcome.result),
              time: outcomeTime ? f.dateTime(outcomeTime) : t('settings.about.updates.now.unknownDate'),
            })}
      </p>
      {outcome.code && (
        <p className="settings-text">{t('settings.about.updates.why', { reason: reasonText(outcome.code) })}</p>
      )}
      {(outcome.result === 'skipped' || outcome.result === 'failed') && (
        <p className="settings-muted">{t('settings.about.updates.now.hint')}</p>
      )}
    </Notice>
  )
  return {
    busy,
    gaveUp,
    history: routine && result,
    button: !busy && report?.configured && st && req?.available && !loadError && !cannot && (
      <FormActions>
        <Button loading={action.busy} onClick={press}>
          {t('settings.about.updates.now.button')}
        </Button>
      </FormActions>
    ),
    feedback: report?.configured && st && (
      <>
        {busy && (
          <Notice tone="info" icon={<PaperPlane compact />}>
            {t(running ? 'settings.about.updates.now.updating' : 'settings.about.updates.now.requested')}
          </Notice>
        )}
        {busy && loadError && <p className="settings-muted">{t('settings.about.updates.now.reconnecting')}</p>}
        {gaveUp && (
          <Notice tone="warning">
            {t('settings.about.updates.now.gaveUp')}
            <HostCommand command="systemctl status taskto-update-request.path" />
          </Notice>
        )}
        {!routine && result}
        {!busy && cannot && (
          <p className="settings-muted">
            {cannot === 'not_configured' || cannot === 'unsupported'
              ? t.rich(`settings.about.updates.now.unavailable.${cannot}`, {
                  link: installGuide(version, 'update-now'),
                })
              : t(`settings.about.updates.now.unavailable.${cannot}`)}
          </p>
        )}
        <Alert error={action.error} />
        {confirmDialog}
      </>
    ),
  }
}

const BACKUP_TONE: Record<BackupStatus['health'], NoticeTone> = {
  none: 'neutral',
  pending: 'info',
  ok: 'success',
  incomplete: 'warning',
  failing: 'warning',
  late: 'danger',
}

function CLIWorkerPanel({ status, version }: { status: Loaded<CLIWorkerStatus | null>; version?: string }) {
  const t = useT()
  const s = status.data
  if (status.error || (s && s.mode !== 'off' && s.reachable === false)) {
    return <Notice tone="warning">{t('settings.status.workerUnavailable')}</Notice>
  }
  if (!s?.authority_lost && !s?.other_installation) {
    return null
  }
  const command = `taskto cli-worker trust-server -homes /homes -boot ${s.boot ?? ''} -installation ${s.installation ?? ''}`
  return (
    <Section title={t('settings.about.cliWorker.title')}>
      <Notice tone="danger">
        {t(
          s.other_installation
            ? 'settings.about.cliWorker.otherInstallation'
            : 'settings.about.cliWorker.authorityLost',
        )}
      </Notice>
      <p className="settings-text">
        {t.rich('settings.about.cliWorker.handOver', {
          link: installGuide(version, 'one-installation-per-cli-worker'),
        })}
      </p>
      <HostCommand command={command} worker />
    </Section>
  )
}

function BackupsPanel({ backups, version }: { backups: Loaded<BackupStatus>; version?: string }) {
  const t = useT()
  const f = useFormat()
  const b = backups.error ? undefined : backups.data
  const [, wake] = useState(0)
  const now = Date.now()
  const deadline = Math.min(
    ...[b?.next_attempt, b?.attempt_deadline, b?.due_by]
      .map((time) => (time ? Date.parse(time) : 0))
      .filter((time) => time >= now && time - now < 2_147_483_647),
  )
  useEffect(() => {
    if (!Number.isFinite(deadline)) return
    const timer = setTimeout(() => wake((n) => n + 1), deadline - Date.now() + 1)
    return () => clearTimeout(timer)
  }, [deadline])
  const minutes = (seconds = 0) =>
    f.number(Math.round(seconds / 60), { style: 'unit', unit: 'minute', unitDisplay: 'long' })
  const attempt = b?.last_attempt
  const unresolved =
    attempt && [b.last_success, b.last_error_at].every((x) => !x || Date.parse(x) < Date.parse(attempt))
  const awaiting = unresolved && b.attempt_deadline && now <= Date.parse(b.attempt_deadline)
  const failedSince = b?.last_error_at && (!b.last_success || Date.parse(b.last_error_at) > Date.parse(b.last_success))
  const scheduled = b && b.health !== 'none'
  const overdue = b?.next_attempt && Date.parse(b.next_attempt) < now
  const stale =
    scheduled &&
    !awaiting &&
    (overdue || (['ok', 'incomplete'].includes(b.health) && b.due_by && Date.parse(b.due_by) < now))
  const successful =
    scheduled &&
    b.health === 'ok' &&
    b.last_success &&
    b.reported_at &&
    b.next_attempt &&
    !stale &&
    !unresolved &&
    !failedSince
  const tone = b?.health === 'ok' && !successful ? (awaiting ? 'info' : 'warning') : b && BACKUP_TONE[b.health]
  return (
    <section className="health-report" aria-label={t('settings.about.backups.title')}>
      {scheduled ? (
        <HealthDetails
          title={t(successful ? 'settings.status.succeeded' : 'settings.about.backups.title')}
          tone={tone}
          summary={
            <>
              <span>
                {b.last_success
                  ? t('settings.status.lastSuccess', { time: f.dateTime(b.last_success) })
                  : t('settings.status.noSuccess')}
              </span>
              {b.next_attempt && (
                <span>
                  {t(overdue || awaiting ? 'settings.status.missed' : 'settings.status.next', {
                    time: f.dateTime(b.next_attempt),
                  })}
                </span>
              )}
              {b.reported_at && (
                <span>
                  {t('settings.about.backups.reported', {
                    time: f.dateTime(b.reported_at),
                    age: f.relative(b.reported_at),
                  })}
                </span>
              )}
            </>
          }
        >
          <Facts
            items={[
              {
                key: 'lastSuccess',
                term: t('settings.about.backups.lastSuccess'),
                value: b.last_success
                  ? `${f.dateTime(b.last_success)} (${f.relative(b.last_success)})`
                  : t('settings.about.backups.never'),
              },
              ...(b.last_success
                ? [
                    {
                      key: 'duration',
                      term: t('settings.about.backups.duration'),
                      value:
                        b.last_duration_seconds === undefined
                          ? t('settings.about.backups.unknown')
                          : f.duration(b.last_duration_seconds * 1000),
                    },
                    {
                      key: 'size',
                      term: t('settings.about.backups.size'),
                      value: b.last_bytes === undefined ? t('settings.about.backups.unknown') : f.bytes(b.last_bytes),
                    },
                    {
                      key: 'added',
                      term: t('settings.about.backups.added'),
                      value:
                        b.last_added_bytes === undefined
                          ? t('settings.about.backups.unknown')
                          : f.bytes(b.last_added_bytes),
                    },
                  ]
                : []),
              ...(b.last_snapshot
                ? [
                    {
                      key: 'snapshot',
                      term: t('settings.about.backups.snapshot'),
                      value: <code>{b.last_snapshot.slice(0, 8)}</code>,
                    },
                  ]
                : []),
              ...(b.at
                ? [
                    {
                      key: 'schedule',
                      term: t('settings.about.backups.schedule'),
                      value: (
                        <>
                          {b.every_seconds
                            ? t('settings.about.backups.scheduleEvery', { at: b.at, every: minutes(b.every_seconds) })
                            : t('settings.about.backups.scheduleAt', { at: b.at })}{' '}
                          {b.retries
                            ? t('settings.about.backups.retries', {
                                count: b.retries,
                                every: minutes(b.retry_every_seconds),
                              })
                            : t('settings.about.backups.noRetries')}
                        </>
                      ),
                    },
                  ]
                : []),
            ]}
          />
          <FormActions>
            <Button disabled={backups.loading} onClick={backups.reload}>
              {t('settings.about.backups.refresh')}
            </Button>
          </FormActions>
        </HealthDetails>
      ) : (
        <h2>{t('settings.about.backups.title')}</h2>
      )}
      <Alert error={backups.error} />
      {!b && !backups.error && <Loading lines={3} />}
      {b && b.health !== 'ok' && b.health !== 'incomplete' && (
        <Notice tone={BACKUP_TONE[b.health]}>
          {b.health === 'none'
            ? t.rich('settings.about.backups.health.none', { link: installGuide(version, 'backups') })
            : t(`settings.about.backups.health.${b.health}`)}
        </Notice>
      )}
      {unresolved && (
        <Notice tone={awaiting ? 'info' : 'warning'}>
          {t(awaiting ? 'settings.about.backups.awaiting' : 'settings.about.backups.noResult', {
            time: f.dateTime(attempt),
          })}
        </Notice>
      )}
      {scheduled && !b.reported_at && <Notice tone="warning">{t('settings.about.backups.reportUnknown')}</Notice>}
      {b?.damaged_repositories && b.damaged_repositories.length > 0 && (
        <Notice tone="warning">
          {t('settings.about.backups.damaged')} <code>{b.damaged_repositories.join(', ')}</code>
        </Notice>
      )}
      {b?.removals_log_problem && (
        <Notice tone="warning">
          {t.rich('settings.about.backups.removalsLog', { link: installGuide(version, 'the-removals-log') })}{' '}
          <code>{b.removals_log_problem}</code>
        </Notice>
      )}
      {stale && <Notice tone="warning">{t('settings.status.outdated')}</Notice>}
      {scheduled && !b.next_attempt && <p className="settings-muted">{t('settings.status.noNext')}</p>}
      {failedSince && b.last_error_at && (
        <div className="health-failure">
          <strong>{t('settings.about.backups.lastError')}</strong> {f.dateTime(b.last_error_at)}
          {b.last_error && (
            <Fold summary={t('settings.about.backups.errorDetails')}>
              <p className="settings-muted">{t('settings.about.backups.errorIntro')}</p>
              <code>{b.last_error}</code>
            </Fold>
          )}
        </div>
      )}
      {scheduled && !successful && (
        <p className="settings-muted">
          {t.rich('settings.about.backups.restoring', { link: installGuide(version, 'restore') })}
        </p>
      )}
    </section>
  )
}

function CreditItem({ credit: c }: { credit: Credit }) {
  const t = useT()
  return (
    <li>
      {t.rich('settings.about.credit', {
        name: c.name,
        by: c.by,
        licence: c.licence,
        work: (text) => (
          <a href={c.url} target="_blank" rel="noreferrer noopener">
            {text}
          </a>
        ),
        licenceLink: (text) => (
          <a href={c.licence_url} target="_blank" rel="noreferrer noopener">
            {text}
          </a>
        ),
      })}
      {c.note && <span className="settings-muted"> {c.note}</span>}
    </li>
  )
}

function HostCommand({ command, worker = false }: { command: string; worker?: boolean }) {
  const t = useT()
  const label = t(worker ? 'settings.about.workerCommand' : 'settings.about.hostCommand')
  return (
    <div>
      <p className="settings-text">{label}</p>
      <CopyField value={command} label={label} />
    </div>
  )
}
