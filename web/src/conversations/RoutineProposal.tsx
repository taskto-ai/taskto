import { useEffect, useRef, useState } from 'react'
import { ApiError, api, errorText, type Routine, ws } from '../api'
import { type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { routePath } from '../router'
import { needsAcceptance } from '../routines/coding'
import { routineWhen } from '../routines/fields'
import { sameLogin } from '../session'
import { Button, ButtonLink } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import type { ModelProvider } from './ModelPicker'
import { modelName, providerRefName } from './modelNames'
import './RoutineProposal.css'

type Problem = { kind: 'changed' } | { kind: 'error'; text: string }

function modelLine(model: Routine['model'], providers: ModelProvider[], t: T): string {
  if (model.provider === '') return t('routines.proposal.modelDefault')
  const account = providers.find((p) => p.provider === model.provider)
  const id = model.model_id
  const name = modelName(t, model, { id, name: account?.models.find((m) => m.id === id)?.name || id })
  return t('routines.proposal.modelOn', { model: name, provider: account?.name || providerRefName(model.provider) })
}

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
  const providers = useLoad(
    () =>
      api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`)
        .then((r) => r.providers)
        .catch(() => [] as ModelProvider[]),
    [workspace],
  )
  const [login] = useState(sameLogin)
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
    if (!login()) return
    setBusy(true)
    setProblem(null)
    const same = login
    try {
      const updated = await api<Routine>(path, {
        method: 'PATCH',
        body: { paused: false, if_version: seen.version },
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
        <Button variant="ghost" onClick={state.reload}>
          {t('conversations.tryAgain')}
        </Button>
      </div>
    )
  }
  const on = shown.paused_at === null
  const review = needsAcceptance(shown)
  const model = modelLine(shown.model, providers.data ?? [], t)
  return (
    <section className="ui-routine" aria-label={t('routines.proposal.label', { name: shown.title })}>
      <h4 className="ui-routine-title">{shown.title}</h4>
      <dl className="ui-routine-facts">
        <dt>{t('routines.proposal.when')}</dt>
        <dd>{routineWhen(shown, f, (zone) => zone)}</dd>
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
        <ButtonLink
          href={routePath({ workspace, section: 'conversations', item: `routines:${routine}` })}
          variant={review ? 'primary' : undefined}
          aria-label={
            review ? t('common.labelFor', { label: t('routines.coding.review'), name: shown.title }) : undefined
          }
        >
          {t(review ? 'routines.coding.review' : 'routines.proposal.edit')}
        </ButtonLink>
        {review ? (
          <p className="ui-routine-state">{t('routines.proposal.review')}</p>
        ) : shown.ended ? (
          <p className="ui-routine-state">{t('routines.endedHelp')}</p>
        ) : on ? (
          <p className="ui-routine-state" role="status">
            {shown.next_run_at
              ? t('routines.proposal.onNext', {
                  when: f.dateTimeIn(shown.next_run_at, shown.calendar.time_zone),
                  zone: shown.calendar.time_zone,
                })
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
      </div>
    </section>
  )
}
