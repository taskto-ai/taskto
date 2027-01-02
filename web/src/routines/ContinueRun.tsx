import { useRef, useState } from 'react'
import {
  ApiError,
  api,
  codeText,
  errorText,
  forAccount,
  forLogin,
  type Routine,
  type RoutineRun,
  type RoutineRunReview,
  ws,
} from '../api'
import { byPlace } from '../byPlace'
import { CliWork } from '../conversations/CliWork'
import { CLI_TOOL, type ConversationView, transcript } from '../conversations/transcript'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { browserLogin } from '../offline/pendingSignOut'
import { routePath, useNavigate } from '../router'
import { sameLogin } from '../session'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { waitingChanged } from '../waiting/useWaiting'
import { RunState } from './RunState'
import './ContinueRun.css'

type Props = { workspace: number; routine: Routine; run: RoutineRun; onContinued: () => void }

export function ContinueRun(props: Props) {
  const t = useT()
  const f = useFormat()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button
        size="sm"
        aria-label={t('routines.continueRun.openFor', { when: f.dateTime(props.run.started_at) })}
        onClick={() => setOpen(true)}
      >
        {t('routines.continueRun.open')}
      </Button>
      {open && <Review {...props} onClose={() => setOpen(false)} />}
    </>
  )
}

function Review({ workspace, routine, run, onContinued, onClose }: Props & { onClose: () => void }) {
  const t = useT()
  const f = useFormat()
  const go = useNavigate()
  const mounted = useMounted()
  const path = `${ws(workspace)}/routines/${routine.id}/runs/${run.id}`
  const review = useLoad(() => api<RoutineRunReview>(`${path}/review`), [path])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const pending = useRef(false)
  const chat = routePath({ workspace, section: 'conversations', item: String(run.conversation_id) })
  const seen = review.data
  const refusal = seen?.refusal
  const problem =
    error ??
    review.error ??
    (seen?.viewers ? t('routines.continueRun.viewers') : refusal && errorText(new ApiError(409, refusal.code, refusal)))

  const proceed = async () => {
    const login = browserLogin()
    if (!seen || seen.viewers || refusal || !login || pending.current) return
    const mine = sameLogin()
    pending.current = true
    setBusy(true)
    setError(null)
    try {
      await api(`${path}/continue`, {
        method: 'POST',
        headers: { ...forAccount(login.user), ...forLogin(login.session) },
        body: { if_attempt: seen.attempt },
      })
      if (!mine() || !mounted.current) return
      waitingChanged()
      onContinued()
      go(chat)
    } catch (e) {
      if (!mine() || !mounted.current) return
      setError(errorText(e))
      setBusy(false)
      review.reload()
    } finally {
      pending.current = false
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={t('routines.continueRun.open')}
      actions={
        <>
          <ButtonLink variant="ghost" href={chat}>
            {t('routines.continueRun.chat')}
          </ButtonLink>
          <Button disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          {seen && !seen.viewers && !refusal && (
            <Button variant="primary" disabled={busy} onClick={() => void proceed()}>
              {t('routines.continueRun.go')}
            </Button>
          )}
        </>
      }
    >
      <div className="ui-continue-run" aria-busy={!seen && !review.error}>
        <div className="ui-continue-run-part">
          <p>
            {f.dateTime(run.started_at)} <RunState run={run} />
          </p>
          <p>{codeText(run.error_code, undefined, '')}</p>
        </div>
        {!seen && !review.error && <Skeleton width="60%" />}
        {seen && (
          <>
            <Asked review={seen} />
            <Done workspace={workspace} run={run} />
            {!seen.viewers && !refusal && (
              <>
                <Notice tone="info" live={false}>
                  {t('routines.continueRun.newAttempt')}
                </Notice>
                <p className="ui-continue-run-help">
                  {seen.run.continue_until &&
                    t('routines.continueRun.until', { when: f.dateTime(seen.run.continue_until) })}{' '}
                  {routine.paused_at !== null && t('routines.continueRun.paused')}
                </p>
              </>
            )}
          </>
        )}
        {problem && <Notice tone="danger">{problem}</Notice>}
      </div>
    </Dialog>
  )
}

function Asked({ review: { asked, run, unanswered, refusal } }: { review: RoutineRunReview }) {
  const t = useT()
  if (asked.length === 0 && (refusal || run.error_code !== 'routine_approval_expired')) return null
  return (
    <section className="ui-continue-run-part">
      <Heading level={3} size="subsection">
        {t('routines.continueRun.asked')}
      </Heading>
      {asked.length === 0 && <p>{t('routines.continueRun.askedNothing')}</p>}
      {asked.length > 0 && !unanswered && <p>{t('routines.continueRun.askedMaybe')}</p>}
      {byPlace(asked).map(({ key, item: question }) => (
        <div key={key} className="ui-continue-run-asked">
          <p>
            <bdi>{question.tool}</bdi>
          </p>
          {question.input && (
            <pre className="ui-continue-run-input" dir="ltr">
              {question.input}
            </pre>
          )}
          {question.input_cut && <p className="ui-continue-run-help">{t('routines.continueRun.askedCut')}</p>}
        </div>
      ))}
    </section>
  )
}

function Done({ workspace, run }: { workspace: number; run: RoutineRun }) {
  const t = useT()
  const chat = useLoad(
    () => api<ConversationView>(`${ws(workspace)}/conversations/${run.conversation_id}/entries`),
    [workspace, run.conversation_id],
  )
  const output = transcript(chat.data)
    .messages.flatMap((message) => message.tools)
    .findLast((tool) => tool.name === CLI_TOOL)?.output
  return (
    <section className="ui-continue-run-part">
      <Heading level={3} size="subsection">
        {t('routines.continueRun.done')}
      </Heading>
      {run.error_code === 'routine_effects_unknown' && <p>{t('routines.continueRun.doneUnknown')}</p>}
      {chat.error && <p>{chat.error}</p>}
      {!chat.data && !chat.error && <Skeleton width="60%" />}
      {output && <CliWork output={output} workspace={workspace} />}
      {chat.data && !output && <p>{t('routines.continueRun.doneNothing')}</p>}
    </section>
  )
}

export function ContinuedRun({ run }: { run: RoutineRun }) {
  const t = useT()
  const f = useFormat()
  return run.continued.map(({ at, after, refused }) => (
    <span key={at} className="ui-continued-run">
      {t(refused ? 'routines.continueRun.notTaken' : 'routines.continueRun.history', {
        when: f.dateTime(at),
        after: t(
          after === 'routine_effects_unknown' ? 'routines.runs.effectsUnknown' : 'routines.runs.approvalExpired',
        ),
      })}
    </span>
  ))
}
