import { useEffect, useRef, useState } from 'react'
import { ApiError, api, errorText, type Routine, ws } from '../api'
import { scheduleWhen } from '../apps/scheduleLines'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { sameSession } from '../session'
import { Button, buttonClass } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import './RoutineProposal.css'

type Problem = { kind: 'changed' } | { kind: 'error'; text: string }

export function RoutineProposal({ workspace, routine }: { workspace: number; routine: number }) {
  const t = useT()
  const f = useFormat()
  const path = `${ws(workspace)}/routines/${routine}`
  const state = useLoad(
    () =>
      api<Routine>(path).catch((e: unknown) => {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      }),
    [path],
  )
  const [session] = useState(sameSession)
  const [turned, setTurned] = useState<Routine | null>(null)
  const [problem, setProblem] = useState<Problem | null>(null)
  const [busy, setBusy] = useState(false)
  const alive = useRef(true)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
    }
  }, [])

  const turnOn = async (seen: Routine) => {
    if (!session()) return
    setBusy(true)
    setProblem(null)
    const same = sameSession()
    try {
      const updated = await api<Routine>(path, {
        method: 'PATCH',
        body: { paused: false, if_updated_at: seen.updated_at },
      })
      if (same() && alive.current) setTurned(updated)
    } catch (e) {
      if (!same() || !alive.current) return
      if (e instanceof ApiError && e.code === 'routine_changed') {
        setProblem({ kind: 'changed' })
        state.reload()
      } else if (e instanceof ApiError && e.status === 404) {
        setTurned(null)
        state.reload()
      } else {
        setProblem({ kind: 'error', text: errorText(e) })
      }
    } finally {
      if (same() && alive.current) setBusy(false)
    }
  }

  const shown = turned ?? state.data
  if (shown === undefined && !state.error) {
    return (
      <div className="ui-routine" aria-busy="true">
        <Skeleton shape="block" height="6rem" />
      </div>
    )
  }
  if (shown === null) {
    return (
      <div className="ui-routine">
        <Notice tone="neutral">{t('routines.proposal.gone')}</Notice>
      </div>
    )
  }
  if (shown === undefined) {
    return (
      <div className="ui-routine">
        <Notice tone="danger">{state.error}</Notice>
      </div>
    )
  }
  const on = shown.paused_at === null
  const model = shown.model.provider === '' ? t('routines.proposal.modelDefault') : shown.model.model_id
  return (
    <section className="ui-routine" aria-label={t('routines.proposal.label', { name: shown.title })}>
      <h4 className="ui-routine-title">{shown.title}</h4>
      <dl className="ui-routine-facts">
        <dt>{t('routines.proposal.when')}</dt>
        <dd>{scheduleWhen(shown.calendar, f)}</dd>
        <dt>{t('routines.proposal.model')}</dt>
        <dd>{model}</dd>
        <dt>{t('routines.proposal.notify')}</dt>
        <dd>{t(`routines.proposal.notifyMode.${shown.notify}` as Key)}</dd>
      </dl>
      <details className="ui-routine-prompt">
        <summary>{t('routines.proposal.prompt')}</summary>
        <pre className="ui-chat-output">{shown.prompt}</pre>
      </details>
      {problem?.kind === 'changed' && <Notice tone="warning">{t('routines.proposal.changed')}</Notice>}
      {problem?.kind === 'error' && <Notice tone="danger">{problem.text}</Notice>}
      <div className="ui-routine-actions">
        {on ? (
          <p className="ui-routine-state" role="status">
            {shown.next_run_at
              ? t('routines.proposal.onNext', { when: f.dateTime(shown.next_run_at) })
              : t('routines.proposal.on')}
          </p>
        ) : (
          <>
            <Button
              variant="primary"
              disabled={busy}
              aria-label={t('common.labelFor', { label: t('routines.proposal.turnOn'), name: shown.title })}
              onClick={() => turnOn(shown)}
            >
              {t('routines.proposal.turnOn')}
            </Button>
            <p className="ui-routine-state">{t('routines.proposal.paused')}</p>
          </>
        )}
        <Link
          className={buttonClass({ variant: 'ghost' })}
          href={routePath({ workspace, section: 'conversations', item: `routines:${shown.id}` })}
        >
          {t('routines.proposal.edit')}
        </Link>
      </div>
    </section>
  )
}
