import { useEffect, useState } from 'react'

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
} from '../api'
import { useFormat, useT } from '../i18n'
import { installGuide, useRunningVersion } from '../installGuide'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice, type NoticeTone } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Alert, CopyField, Facts, FormActions, Loading, Section, SettingsTab, useAction } from './parts'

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
  const t = useT()
  return (
    <SettingsTab title={t('settings.about.title')} help={t('settings.about.licence')}>
      <Section title={t('settings.about.resources')}>
        <ul className="settings-list">
          <li>
            <a href="https://github.com/taskto-ai/taskto#documentation" target="_blank" rel="noreferrer noopener">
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
  return (
    <SettingsTab title={t('settings.tabs.status')} help={t('settings.status.intro')}>
      <UpdatesPanel workspace={workspace} version={version} />
      <BackupsPanel workspace={workspace} version={version} />
      <Section title={t('settings.about.keeps.title')}>
        <p className="settings-text">{t('settings.about.keeps.updates')}</p>
        <p className="settings-text">{t('settings.about.keeps.images')}</p>
      </Section>
      <CLIWorkerPanel workspace={workspace} />
    </SettingsTab>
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

type UpdateHealth = 'reported' | 'ok' | 'hold' | 'off' | 'stale' | 'failed' | 'blocked' | 'manualUpgrade'

const UPDATE_TONE: Record<UpdateHealth, NoticeTone> = {
  reported: 'neutral',
  ok: 'success',
  hold: 'warning',
  off: 'neutral',
  stale: 'warning',
  failed: 'warning',
  blocked: 'danger',
  manualUpgrade: 'warning',
}

function UpdatesPanel({ workspace, version }: { workspace: number; version?: string }) {
  const t = useT()
  const f = useFormat()
  const updates = useLoad(() => api<UpdateStatus>(updatesPath(workspace)), [workspace])
  const u = updates.data
  const st = u?.status ?? null
  const needs = st?.needs_person ?? null
  let health: UpdateHealth | null = null
  if (st) {
    if (needs?.kind === 'blocked') health = 'blocked'
    else if (needs?.kind === 'manual-upgrade') health = 'manualUpgrade'
    else if (u?.stale) health = 'stale'
    else if (st.last_run && FAILURES.includes(st.last_run.result)) health = 'failed'
    else if (st.channel === 'off') health = 'off'
    else if (st.hold) health = 'hold'
    else if (!st.checked || !st.looked) health = 'reported'
    else health = 'ok'
  }
  const mismatch = !!st?.recorded_version && !!u && st.recorded_version !== u.running_version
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
  return (
    <Section
      title={t('settings.about.updates.title')}
      help={t.rich('settings.about.updates.intro', { link: installGuide(version, 'automatic-updates') })}
      actions={
        health && (
          <Badge tone={UPDATE_TONE[health]} dot={health === 'ok'}>
            {t(`settings.about.updates.badge.${health}`)}
          </Badge>
        )
      }
    >
      {!(st?.running || (st && u?.request.reason === 'pending')) && <Alert error={updates.error} />}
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
      {health && (
        <Notice tone={UPDATE_TONE[health]}>
          {health === 'failed'
            ? t.rich('settings.about.updates.health.failed', { link: installGuide(version, 'when-an-update-fails') })
            : t(`settings.about.updates.health.${health}`)}
          {health === 'stale' && <HostCommand command="systemctl status taskto-update.timer" />}
        </Notice>
      )}
      {needs && (
        <Panel padded className="settings-panel-body">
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
      {st?.available && <AvailableUpdate available={st.available} notesUrl={u?.notes_url} />}
      {st && !st.available && st.looked && health === 'ok' && (
        <p className="settings-muted">
          {t('settings.about.updates.available.upToDate', { time: f.dateTime(st.looked) })}
        </p>
      )}
      {u?.configured && st && (
        <UpdateNow
          workspace={workspace}
          version={version}
          report={u}
          reload={updates.reload}
          settled={updates.settled ?? 0}
          loading={updates.loading ?? false}
          loadError={updates.error}
          label={label}
          reasonText={reasonText}
        />
      )}
      {mismatch && <Notice tone="warning">{t('settings.about.updates.mismatch')}</Notice>}
      {u && (
        <Panel padded>
          <Facts
            items={[
              { key: 'running', term: t('settings.about.updates.running'), value: <code>{u.running_version}</code> },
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
                    ...(st.last_run && !sameRun(st.last_run, st.last_change)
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
        </Panel>
      )}
    </Section>
  )
}

function AvailableUpdate({ available: a, notesUrl }: { available: UpdateAvailable; notesUrl?: string }) {
  const t = useT()
  const f = useFormat()
  const commit = isCommit(a.version)
  const version = <code title={a.version}>{versionLabel(a.version)}</code>
  return (
    <Notice tone={a.manual_upgrade ? 'warning' : 'info'}>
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

function UpdateNow({
  workspace,
  report,
  version,
  reload,
  settled,
  loading,
  loadError,
  label,
  reasonText,
}: {
  workspace: number
  report: UpdateStatus
  version?: string
  reload: () => void
  settled: number
  loading: boolean
  loadError: string | null
  label: (result: string) => string
  reasonText: (code: string) => string
}) {
  const t = useT()
  const action = useAction()
  const f = useFormat()
  const [confirmDialog, confirm] = useConfirm()
  const [requestedAt, setRequestedAt] = useState<string | null>(null)
  const [now, setNow] = useState(() => Date.now())
  const st = report.status
  const req = report.request
  const reason = req.reason ?? ''
  const running = !!st?.running
  const pending = reason === 'pending'
  const since = requestedAt === null ? null : Math.floor(Date.parse(requestedAt) / 1000) * 1000
  const last = st?.requests?.last ?? null
  const answered = since !== null && !!last?.at && Date.parse(last.at) >= since
  const askedAt = since ?? (pending && req.pending_since ? Date.parse(req.pending_since) : null)
  const waiting = since !== null && !answered
  const gaveUp = !answered && !running && askedAt !== null && now - askedAt > GIVE_UP_MS
  const busy = running || ((pending || waiting) && !gaveUp)
  const needs = st?.needs_person ?? null
  const cannot =
    reason === 'not_configured' || reason === 'unsupported' || reason === 'off'
      ? reason
      : reason === 'stale' || report.stale
        ? 'stale'
        : needs?.kind === 'blocked'
          ? 'blocked'
          : needs?.kind === 'manual-upgrade' || st?.available?.manual_upgrade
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
  return (
    <>
      {busy && (
        <Notice tone="info">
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
      {outcome && (
        <Notice tone={outcome.result === 'updated' ? 'success' : 'neutral'}>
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
      )}
      {!busy && req.available && !cannot && (
        <FormActions>
          <Button disabled={action.busy} onClick={press}>
            {t('settings.about.updates.now.button')}
          </Button>
        </FormActions>
      )}
      {!busy && cannot && (
        <p className="settings-muted">
          {cannot === 'not_configured' || cannot === 'unsupported'
            ? t.rich(`settings.about.updates.now.unavailable.${cannot}`, { link: installGuide(version, 'update-now') })
            : t(`settings.about.updates.now.unavailable.${cannot}`)}
        </p>
      )}
      <Alert error={action.error} />
      {confirmDialog}
    </>
  )
}

const BACKUP_TONE: Record<BackupStatus['health'], NoticeTone> = {
  none: 'neutral',
  pending: 'info',
  ok: 'success',
  failing: 'warning',
  late: 'danger',
}

function CLIWorkerPanel({ workspace }: { workspace: number }) {
  const t = useT()
  const status = useLoad(() => api<CLIWorkerStatus>(cliWorkerPath(workspace)), [workspace])
  const s = status.data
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
      <p className="settings-text">{t('settings.about.cliWorker.handOver')}</p>
      <HostCommand command={command} worker />
    </Section>
  )
}

function BackupsPanel({ workspace, version }: { workspace: number; version?: string }) {
  const t = useT()
  const f = useFormat()
  const backups = useLoad(() => api<BackupStatus>(backupPath(workspace)), [workspace])
  const b = backups.data
  const attempt = b?.last_attempt
  const unresolved =
    attempt && [b.last_success, b.last_error_at].every((x) => !x || Date.parse(x) < Date.parse(attempt))
  const awaiting = unresolved && b.attempt_deadline && Date.now() <= Date.parse(b.attempt_deadline)
  const failedSince =
    b?.last_error && b.last_error_at && (!b.last_success || Date.parse(b.last_error_at) > Date.parse(b.last_success))
  return (
    <Section
      title={t('settings.about.backups.title')}
      actions={
        b && (
          <Badge tone={BACKUP_TONE[b.health]} dot={b.health === 'ok'}>
            {t(`settings.about.backups.badge.${b.health}`)}
          </Badge>
        )
      }
    >
      <Alert error={backups.error} />
      {!b && !backups.error && <Loading lines={3} />}
      {b && (
        <Notice tone={BACKUP_TONE[b.health]}>
          {b.health === 'none'
            ? t.rich('settings.about.backups.health.none', { link: installGuide(version, 'backups') })
            : t(`settings.about.backups.health.${b.health}`)}
        </Notice>
      )}
      <p className="settings-text">{t('settings.about.backups.retention')}</p>
      {unresolved && (
        <p className="settings-text">
          {t(awaiting ? 'settings.about.backups.awaiting' : 'settings.about.backups.noResult', {
            time: f.dateTime(attempt),
          })}
        </p>
      )}
      {b && (
        <p className="settings-muted">
          {b.reported_at
            ? t('settings.about.backups.reported', { time: f.dateTime(b.reported_at), age: f.relative(b.reported_at) })
            : t('settings.about.backups.reportUnknown')}
        </p>
      )}
      <FormActions>
        <Button disabled={backups.loading} onClick={backups.reload}>
          {t('settings.about.backups.refresh')}
        </Button>
      </FormActions>
      {b && b.health !== 'none' && (
        <Panel padded>
          <Facts
            items={[
              {
                key: 'lastSuccess',
                term: t('settings.about.backups.lastSuccess'),
                value: b.last_success
                  ? `${f.dateTime(b.last_success)} (${f.relative(b.last_success)})`
                  : t('settings.about.backups.never'),
              },
              ...(b.last_snapshot
                ? [
                    {
                      key: 'snapshot',
                      term: t('settings.about.backups.snapshot'),
                      value: <code>{b.last_snapshot.slice(0, 8)}</code>,
                    },
                  ]
                : []),
              ...(failedSince && b.last_error_at
                ? [
                    {
                      key: 'lastError',
                      term: t('settings.about.backups.lastError'),
                      value: (
                        <>
                          {f.dateTime(b.last_error_at)}
                          <details>
                            <summary>{t('settings.about.backups.errorDetails')}</summary>
                            <p className="settings-muted">{t('settings.about.backups.errorIntro')}</p>
                            <code>{b.last_error}</code>
                          </details>
                        </>
                      ),
                    },
                  ]
                : []),
              ...(b.next_attempt
                ? [
                    {
                      key: 'nextAttempt',
                      term: t('settings.about.backups.nextAttempt'),
                      value: f.dateTime(b.next_attempt),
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
                          {t('settings.about.backups.scheduleAt', { at: b.at })}{' '}
                          {b.retries
                            ? t('settings.about.backups.retries', {
                                count: b.retries,
                                every: f.number(Math.round((b.retry_every_seconds ?? 0) / 60), {
                                  style: 'unit',
                                  unit: 'minute',
                                  unitDisplay: 'long',
                                }),
                              })
                            : t('settings.about.backups.noRetries')}
                        </>
                      ),
                    },
                  ]
                : []),
            ]}
          />
        </Panel>
      )}
      {b && b.health !== 'none' && (
        <p className="settings-muted">
          {t.rich('settings.about.backups.restoring', { link: installGuide(version, 'restore') })}
        </p>
      )}
    </Section>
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
