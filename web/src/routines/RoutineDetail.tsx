import { useEffect, useRef, useState } from 'react'
import {
  api,
  codeText,
  errorText,
  forAccount,
  forLogin,
  type Routine,
  type RoutineCheck,
  type RoutineFix,
  type RoutineRun,
  type RoutineRuns,
  ws,
} from '../api'
import { modelRefName, providerRefName } from '../conversations/modelNames'
import { requestId, sendMessage } from '../conversations/sendMessage'
import { createConversation } from '../conversations/startConversation'
import { type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { browserLogin } from '../offline/pendingSignOut'
import { Link, routePath, useNavigate } from '../router'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Heading } from '../ui/Heading'
import { MenuItem, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { PageHeader } from '../ui/PageHeader'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { fieldsFrom, routineWhen } from './fields'
import { fixMessage } from './fixMessage'
import { RoutineForm } from './RoutineForm'

type Props = {
  workspace: number
  id: number
  backHref: string
  onChanged: () => void
}

export function RoutineDetail({ workspace, id, backHref, onChanged }: Props) {
  const t = useT()
  const f = useFormat()
  const routine = useLoad(() => api<Routine>(`${ws(workspace)}/routines/${id}`), [workspace, id])
  const [dirty, setDirty] = useState(false)
  const [saved, setSaved] = useState(false)
  const [editing, setEditing] = useState(false)
  const editButton = useRef<HTMLButtonElement>(null)
  const editArea = useRef<HTMLDivElement>(null)
  const wasEditing = useRef(false)
  useEffect(() => {
    if (editing) editArea.current?.querySelector<HTMLElement>('input, textarea, select')?.focus()
    else if (wasEditing.current) editButton.current?.focus()
    wasEditing.current = editing
  }, [editing])
  const [runQueued, setRunQueued] = useState(false)
  const [testedCheck, setTestedCheck] = useState<RoutineCheck | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const mounted = useMounted()
  const go = useNavigate()
  const [dialog, confirm] = useConfirm()
  const path = `${ws(workspace)}/routines/${id}`
  const runs = useLoad(() => api<RoutineRuns>(`${path}/runs`), [path])
  const hasOpenRuns = runs.data?.runs.some((run) => run.state === 'starting' || run.state === 'running')
  useEffect(() => {
    if (!hasOpenRuns || runs.loading || runs.error) return
    const mine = sameLogin()
    const timer = setInterval(() => {
      if (mine() && document.visibilityState === 'visible') runs.reload()
    }, 3_000)
    return () => clearInterval(timer)
  }, [hasOpenRuns, runs.loading, runs.error, runs.reload])

  const act = async (kind: 'accept' | 'pause' | 'resume' | 'run' | 'delete' | 'check' | 'fix') => {
    if (pending.current || !routine.data) return
    pending.current = true
    const mine = sameLogin()
    if (kind === 'delete') {
      const yes = await confirm({
        title: t('routines.deleteConfirm'),
        body: t('routines.deleteHelp'),
        confirmLabel: t('routines.delete'),
        tone: 'danger',
      })
      if (!yes || !mine() || !mounted.current) {
        pending.current = false
        return
      }
    }
    setBusy(true)
    setError(null)
    if (kind === 'run') setRunQueued(false)
    try {
      if (kind === 'delete') await api(path, { method: 'DELETE' })
      else if (kind === 'accept') {
        const login = browserLogin()
        if (!login || dirty || editing || routine.loading || routine.error) return
        await api(`${path}/accept-coding-agent`, {
          method: 'POST',
          headers: { ...forAccount(login.user), ...forLogin(login.session) },
          body: { if_version: routine.data.version, model: routine.data.model },
        })
      } else if (kind === 'check') {
        const result = await api<RoutineCheck>(`${path}/check`, { method: 'POST', body: {} })
        if (!mine() || !mounted.current) return
        setTestedCheck(result)
        routine.reload()
        return
      } else if (kind === 'fix') {
        const login = browserLogin()
        if (!login) return
        const headers = { ...forAccount(login.user), ...forLogin(login.session) }
        const fix = await api<RoutineFix>(`${path}/fix`, { headers })
        if (!mine() || !mounted.current) return
        const conversation = await createConversation(workspace, { defaults: 'model' }, headers)
        if (!mine() || !mounted.current) return
        await sendMessage(`${ws(workspace)}/conversations/${conversation.id}`, fixMessage(t, fix), requestId(), {
          headers,
          isPrivate: true,
          plain: true,
        })
        if (!mine() || !mounted.current) return
        go(routePath({ workspace, section: 'conversations', item: String(conversation.id) }))
        return
      } else if (kind === 'run') await api(`${path}/run`, { method: 'POST', body: {} })
      else await api(path, { method: 'PATCH', body: { paused: kind === 'pause' } })
      if (!mine() || !mounted.current) return
      if (kind === 'delete') {
        onChanged()
        go(backHref)
        return
      }
      if (kind === 'run') setRunQueued(true)
      routine.reload()
      runs.reload()
      onChanged()
    } catch (e) {
      if (mine() && mounted.current) setError(errorText(e))
    } finally {
      pending.current = false
      if (mine() && mounted.current) setBusy(false)
    }
  }

  if (!routine.data) {
    return (
      <section className="ui-routine-detail" aria-busy={!routine.error}>
        <PageHeader title={t('routines.title')} path={<BackLink href={backHref} />} />
        {routine.error ? <Retry message={routine.error} onRetry={routine.reload} /> : <Skeleton width="60%" />}
      </section>
    )
  }

  const r = routine.data
  const lastRun = runs.data?.runs[0] ?? r.last_run

  return (
    <section className="ui-routine-detail" aria-label={r.title}>
      <PageHeader
        title={r.title}
        path={<BackLink href={backHref} />}
        actions={
          r.paused_at !== null && <Badge tone="neutral">{t(r.ended ? 'routines.ended' : 'routines.paused')}</Badge>
        }
      />
      {dialog}
      <p className="ui-routine-when">
        <Details
          items={[
            routineWhen(r, f),
            r.paused_at === null &&
              r.next_run_at &&
              t('routines.next', { when: f.dateTimeIn(r.next_run_at, r.calendar.time_zone) }),
          ]}
        />
      </p>
      {r.paused_at !== null && (!r.model.account || r.accepted_at) && (
        <p className="ui-routine-help">
          {r.paused_reason
            ? t(`routines.pausedReason.${r.paused_reason}` as Key)
            : t(r.ended ? 'routines.endedHelp' : 'routines.pausedHelp')}
        </p>
      )}
      <div className="ui-routine-form-actions">
        {!editing && (
          <Button
            ref={editButton}
            icon="edit"
            disabled={busy || routine.loading || !!routine.error}
            onClick={() => {
              setSaved(false)
              setEditing(true)
            }}
          >
            {t('routines.settings')}
          </Button>
        )}
        {(!r.model.account || r.accepted_at || r.paused_at === null) && (
          <>
            <Button
              disabled={busy || r.ended || (r.paused_at !== null && r.paused_reason === 'admin')}
              onClick={() => void act(r.paused_at === null ? 'pause' : 'resume')}
            >
              {t(r.paused_at === null ? 'routines.pause' : 'routines.resume')}
            </Button>
            {(!r.model.account || r.accepted_at) && (
              <Button disabled={busy || r.paused_reason === 'admin'} onClick={() => void act('run')}>
                {t('routines.runNow')}
              </Button>
            )}
          </>
        )}
        {r.precheck && (
          <Button disabled={busy} onClick={() => void act('check')}>
            {t('routines.check.test')}
          </Button>
        )}
        <Button disabled={busy} onClick={() => void act('fix')}>
          {t('routines.check.fix')}
        </Button>
        <MoreMenu>
          <MenuItem icon="trash" tone="danger" disabled={busy || dirty} onSelect={() => void act('delete')}>
            {t('routines.delete')}
          </MenuItem>
        </MoreMenu>
      </div>
      {runQueued && <Notice tone="success">{t('routines.runQueued')}</Notice>}
      {dirty && <p className="ui-routine-help">{t('routines.saveBeforeDelete')}</p>}
      {error && <Notice tone="danger">{error}</Notice>}
      {saved && !editing && <Notice tone="success">{t('routines.saved')}</Notice>}
      {editing ? (
        <>
          <Heading level={2} size="section">
            {t('routines.settings')}
          </Heading>
          <div ref={editArea}>
            <RoutineForm
              workspace={workspace}
              onDirtyChange={setDirty}
              routineId={id}
              initial={fieldsFrom(r)}
              submitLabel={t('routines.form.save')}
              onCancel={() => {
                setDirty(false)
                setEditing(false)
              }}
              onSaved={() => {
                setSaved(true)
                setDirty(false)
                setEditing(false)
                routine.reload()
                onChanged()
              }}
            />
          </div>
        </>
      ) : (
        <>
          <dl className="ui-routine-summary-facts">
            <dt>{t('routines.summary.prompt')}</dt>
            <dd>{r.prompt}</dd>
            <dt>{t('routines.form.model')}</dt>
            <dd>
              {r.model.provider
                ? t('routines.summary.modelOn', {
                    model: modelRefName(t, r.model),
                    provider: providerRefName(r.model.provider),
                  })
                : t('routines.form.modelDefault')}
            </dd>
            {r.model.account && (
              <>
                <dt>{t('routines.codingAccount')}</dt>
                <dd>
                  <code>{r.model.account}</code>
                </dd>
              </>
            )}
            <dt>{t('routines.form.notify')}</dt>
            <dd>{t(`routines.notify.${r.notify}` as Key)}</dd>
            {r.precheck && (
              <>
                <dt>{t('routines.summary.precheck')}</dt>
                <dd>
                  <code>{r.precheck}</code>
                </dd>
                <dt>{t('routines.check.last')}</dt>
                <dd>
                  <CheckResult check={testedCheck ?? r.last_check} />
                </dd>
              </>
            )}
            <dt>{t('routines.summary.lastRun')}</dt>
            <dd>
              {lastRun ? (
                <>
                  {f.relative(lastRun.started_at)}{' '}
                  <Badge tone={lastRun.state === 'failed' ? 'danger' : lastRun.state === 'done' ? 'success' : 'info'}>
                    {t(`routines.runs.state.${lastRun.state}` as Key)}
                  </Badge>
                </>
              ) : (
                t('routines.neverRan')
              )}
            </dd>
          </dl>
          {r.model.account && (
            <>
              <p className="ui-routine-help">{t('routines.codingRules')}</p>
              {r.accepted_at ? (
                <Notice tone="success">{t('routines.codingAccepted')}</Notice>
              ) : (
                <>
                  <p>{t('routines.codingReview')}</p>
                  <Button
                    disabled={busy || dirty || routine.loading || !!routine.error}
                    onClick={() => void act('accept')}
                  >
                    {t('routines.codingAccept')}
                  </Button>
                </>
              )}
            </>
          )}
          <Heading level={2} size="section">
            {t('routines.runs.title')}
          </Heading>
          {runs.error && <Retry message={runs.error} onRetry={runs.reload} />}
          {!runs.data && !runs.error && <Skeleton width="60%" />}
          {runs.data?.runs.length === 0 && <p>{t('routines.runs.empty')}</p>}
          {runs.data && runs.data.runs.length > 0 && (
            <Rows label={t('routines.runs.title')}>
              {runs.data.runs.map((run) => (
                <Row
                  key={run.id}
                  title={f.dateTime(run.started_at)}
                  detail={
                    <>
                      {(run.state === 'failed' && codeText(run.error_code, refusedParams(run, t), '')) || run.note}
                      {run.refused_class && run.error_code !== 'agent_approval_unavailable' && (
                        <> {codeText('agent_approval_unavailable', refusedParams(run, t), '')}</>
                      )}
                      {run.conversation_id && (
                        <>
                          {' '}
                          <Link
                            href={routePath({ workspace, section: 'conversations', item: String(run.conversation_id) })}
                          >
                            {t('routines.runs.conversation')}
                          </Link>
                        </>
                      )}
                    </>
                  }
                  status={
                    <Badge tone={run.state === 'failed' ? 'danger' : run.state === 'done' ? 'success' : 'info'}>
                      {t(`routines.runs.state.${run.state}` as Key)}
                    </Badge>
                  }
                />
              ))}
            </Rows>
          )}
        </>
      )}
      {routine.error && <Retry message={routine.error} onRetry={routine.reload} />}
    </section>
  )
}

const CHECK_TONES = {
  news: 'info',
  nothing_new: 'success',
  failed: 'danger',
  timed_out: 'danger',
  unavailable: 'warning',
} as const

function CheckResult({ check }: { check: RoutineCheck | null }) {
  const t = useT()
  const f = useFormat()
  if (!check) return <>{t('routines.neverRan')}</>
  return (
    <>
      {f.relative(check.at)}{' '}
      <Badge tone={CHECK_TONES[check.state]}>{t(`routines.check.state.${check.state}` as Key)}</Badge>{' '}
      {check.exit !== null && <>{t('routines.check.exit', { code: check.exit })} </>}
      {check.error_code && codeText(check.error_code, undefined, '')}
      {check.log ? <pre className="ui-routine-check-log">{check.log}</pre> : null}
    </>
  )
}

export function BackLink({ href }: { href: string }) {
  const t = useT()
  return (
    <ButtonLink href={href} icon="back" variant="ghost" size="sm" className="ui-routine-back">
      {t('routines.title')}
    </ButtonLink>
  )
}

export function Retry({ message, onRetry }: { message: string; onRetry: () => void }) {
  const t = useT()
  return (
    <Notice
      tone="danger"
      action={
        <Button size="sm" onClick={onRetry}>
          {t('routines.retry')}
        </Button>
      }
    >
      {message}
    </Notice>
  )
}

function refusedParams(run: RoutineRun, t: T): Parameters<typeof codeText>[1] {
  if (run.error_code === 'agent_policy_model_denied')
    return { reason: t(`errors.agent_policy_model_denied_reason.${run.error_reason || 'unknown'}` as Key) }
  return run.refused_class
    ? { class: t(`settings.agentActivity.approvals.classes.${run.refused_class}` as Key) }
    : undefined
}
