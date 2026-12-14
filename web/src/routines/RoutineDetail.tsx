import { useEffect, useRef, useState } from 'react'
import { api, codeText, errorText, type Routine, type RoutineRuns, ws } from '../api'
import { scheduleWhen } from '../apps/scheduleLines'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Link, routePath, useNavigate } from '../router'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Heading } from '../ui/Heading'
import { MenuItem, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { fieldsFrom } from './fields'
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

  const act = async (kind: 'pause' | 'resume' | 'run' | 'delete') => {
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
      else if (kind === 'run') await api(`${path}/run`, { method: 'POST', body: {} })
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
        <BackLink href={backHref} visible={!!routine.error} />
        {routine.error ? <Retry message={routine.error} onRetry={routine.reload} /> : <Skeleton width="60%" />}
      </section>
    )
  }

  const r = routine.data
  const lastRun = runs.data?.runs[0] ?? r.last_run

  return (
    <section className="ui-routine-detail" aria-labelledby={`routine-${id}-title`}>
      {dialog}
      <BackLink href={backHref} />
      <header className="ui-routine-head">
        <Heading level={2} size="title" id={`routine-${id}-title`}>
          {r.title}
        </Heading>
        {r.paused_at !== null && <Badge tone="neutral">{t('routines.paused')}</Badge>}
      </header>
      <p className="ui-routine-when">
        <Details
          items={[
            scheduleWhen(r.calendar, f),
            r.paused_at === null &&
              r.next_run_at &&
              t('routines.next', { when: f.dateTimeIn(r.next_run_at, r.calendar.time_zone) }),
          ]}
        />
      </p>
      {r.paused_at !== null && <p className="ui-routine-help">{t('routines.pausedHelp')}</p>}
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
        <Button disabled={busy} onClick={() => void act(r.paused_at === null ? 'pause' : 'resume')}>
          {t(r.paused_at === null ? 'routines.pause' : 'routines.resume')}
        </Button>
        <Button disabled={busy} onClick={() => void act('run')}>
          {t('routines.runNow')}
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
          <Heading level={3} size="section">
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
                ? t('routines.summary.modelOn', { model: r.model.model_id, provider: r.model.provider })
                : t('routines.form.modelDefault')}
            </dd>
            <dt>{t('routines.form.notify')}</dt>
            <dd>{t(`routines.notify.${r.notify}` as Key)}</dd>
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
          <Heading level={3} size="section">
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
                      {(run.state === 'failed' && codeText(run.error_code, undefined, '')) || run.note}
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

export function BackLink({ href, visible = false }: { href: string; visible?: boolean }) {
  const t = useT()
  return (
    <ButtonLink
      href={href}
      icon="back"
      variant="ghost"
      size="sm"
      className={visible ? 'ui-routine-back ui-routine-back-shown' : 'ui-routine-back'}
    >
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
