import { useEffect } from 'react'
import { api, forAccount, type NodeJob, type NodeJobList } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Alert, useAction } from './parts'

const POLL_MS = 10_000
const ACTIVE = ['starting', 'running']

const TONES: Record<string, BadgeTone> = {
  starting: 'info',
  running: 'info',
  exited: 'success',
  stopped: 'neutral',
  timed_out: 'warning',
  lost: 'warning',
  failed: 'danger',
}

const KNOWN = ['starting', 'running', 'exited', 'stopped', 'timed_out', 'lost', 'failed'] as const

const isActive = (job: NodeJob) => ACTIVE.includes(job.state)

function StateBadge({ job }: { job: NodeJob }) {
  const t = useT()
  if (isActive(job) && job.stopping) return <Badge tone="warning">{t('settings.computers.jobs.state.stopping')}</Badge>
  const state = KNOWN.find((k) => k === job.state)
  const tone = job.state === 'exited' && job.exit !== 0 ? 'danger' : (TONES[job.state] ?? 'neutral')
  return <Badge tone={tone}>{state ? t(`settings.computers.jobs.state.${state}`) : job.state}</Badge>
}

export function ComputerJobs({ user }: { user: number }) {
  const t = useT()
  const f = useFormat()
  const jobs = useLoad(() => api<NodeJobList>('/api/me/jobs', { headers: forAccount(user) }), [user])
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const rows = jobs.data?.jobs
  const running = rows?.some((job) => isActive(job)) ?? false

  useEffect(() => {
    if (!running) return
    const mine = sameLogin()
    const timer = window.setInterval(() => {
      if (mine()) jobs.reload()
    }, POLL_MS)
    return () => window.clearInterval(timer)
  }, [running, jobs.reload])

  const stop = async (job: NodeJob) => {
    const mine = sameLogin()
    const yes = await confirm({
      title: t('settings.computers.jobs.stopQuestion'),
      body: t('settings.computers.jobs.stopHelp', { name: job.node_name }),
      confirmLabel: t('settings.computers.jobs.stop'),
      tone: 'danger',
    })
    if (!yes || !mine()) return
    const done = await action.run(() =>
      api(`/api/me/jobs/${job.id}/stop`, { method: 'POST', headers: forAccount(user) }),
    )
    if (done && mine()) jobs.reload()
  }

  const stopWaiting = async (job: NodeJob) => {
    const mine = sameLogin()
    const done = await action.run(() =>
      api(`/api/me/jobs/${job.id}/wait`, { method: 'DELETE', headers: forAccount(user) }),
    )
    if (done && mine()) jobs.reload()
  }

  return (
    <section className="computers-jobs" aria-labelledby="computers-jobs-title">
      <h3 id="computers-jobs-title" className="computers-jobs-title">
        {t('settings.computers.jobs.title')}
      </h3>
      <p className="settings-muted">{t('settings.computers.jobs.help')}</p>
      <Alert error={jobs.error ?? action.error} />
      {rows?.length === 0 && <p className="settings-muted">{t('settings.computers.jobs.none')}</p>}
      {rows && rows.length > 0 && (
        <Panel>
          <Rows label={t('settings.computers.jobs.title')}>
            {rows.map((job) => (
              <Row
                key={job.id}
                actionsBelow
                title={
                  <code className="computers-job-command" translate="no">
                    {job.command}
                  </code>
                }
                detail={
                  <Details
                    className="computers-detail"
                    items={[
                      job.node_name,
                      t('settings.computers.jobs.started', { time: f.dateTime(job.created_at) }),
                      job.ended_at && t('settings.computers.jobs.ended', { time: f.dateTime(job.ended_at) }),
                      job.exit !== null && t('settings.computers.jobs.exit', { code: String(job.exit) }),
                      job.waiting && t('settings.computers.jobs.waiting'),
                    ]}
                  />
                }
                status={<StateBadge job={job} />}
                actions={
                  <>
                    {isActive(job) && !job.stopping && (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={action.busy}
                        aria-label={t('common.labelFor', {
                          label: t('settings.computers.jobs.stop'),
                          name: job.command,
                        })}
                        onClick={() => stop(job)}
                      >
                        {t('settings.computers.jobs.stop')}
                      </Button>
                    )}
                    {job.waiting && (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={action.busy}
                        aria-label={t('common.labelFor', {
                          label: t('settings.computers.jobs.stopWaiting'),
                          name: job.command,
                        })}
                        onClick={() => stopWaiting(job)}
                      >
                        {t('settings.computers.jobs.stopWaiting')}
                      </Button>
                    )}
                  </>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {confirmDialog}
    </section>
  )
}
