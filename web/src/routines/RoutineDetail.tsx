import { useEffect, useRef, useState } from 'react'
import {
  api,
  cliOfProvider,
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
import type { ModelProvider } from '../conversations/ModelPicker'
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
import { AgentName } from '../ui/providerMarks/ProviderMark'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { waitingChanged } from '../waiting/useWaiting'
import { CodingStates } from './CodingFields'
import { CodingRules } from './CodingRules'
import { ContinuedRun, ContinueRun } from './ContinueRun'
import {
  accountOptions,
  agentOf,
  asksOutOfReach,
  blockage,
  codingCli,
  needsAcceptance,
  useCodingAgents,
  waitsForOwner,
} from './coding'
import { fieldsFrom, modelKey, routineWhen } from './fields'
import { fixMessage } from './fixMessage'
import { LimitWait } from './LimitWait'
import { RoutineAcceptance } from './RoutineAcceptance'
import { RoutineForm } from './RoutineForm'
import { RunState } from './RunState'
import { isOpen, useRunRefresh } from './runRefresh'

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
  useRunRefresh(runs, runs.data?.runs.some(isOpen) ?? false)

  const cli = routine.data ? codingCli(routine.data.model.provider) : null
  const coding = cli !== null
  const agents = useCodingAgents(workspace, coding)
  const names = useLoad(
    () =>
      coding
        ? api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`)
            .then((r) => r.providers)
            .catch(() => [] as ModelProvider[])
        : Promise.resolve([] as ModelProvider[]),
    [workspace, coding],
  )
  const [sent, setSent] = useState<{ version: number; model: string } | null>(null)
  const [acceptError, setAcceptError] = useState<string | null>(null)
  const nextStep = useRef<HTMLButtonElement>(null)
  const runButton = useRef<HTMLButtonElement>(null)
  const acceptedNotice = useRef<HTMLDivElement>(null)
  const justAccepted =
    sent !== null &&
    Boolean(routine.data?.accepted_at) &&
    routine.data?.version === sent.version + 1 &&
    choiceKey(routine.data.model) === sent.model
  useEffect(() => {
    if (!justAccepted) return
    const next = [nextStep.current, runButton.current].find((button) => button && !button.disabled)
    const target = next ?? acceptedNotice.current
    target?.focus()
  }, [justAccepted])

  const accept = async (model: Routine['model']) => {
    const login = browserLogin()
    if (pending.current || !routine.data || !login || dirty || editing || routine.loading || routine.error) return
    pending.current = true
    const mine = sameLogin()
    const headers = { ...forAccount(login.user), ...forLogin(login.session) }
    setBusy(true)
    setError(null)
    setAcceptError(null)
    setSent(null)
    try {
      let seen = routine.data
      if (choiceKey(model) !== choiceKey(seen.model)) {
        seen = await api<Routine>(path, { method: 'PATCH', headers, body: { model, if_version: seen.version } })
      }
      if (!mine()) return
      if (mounted.current) setSent({ version: seen.version, model: choiceKey(model) })
      await api(`${path}/accept-coding-agent`, {
        method: 'POST',
        headers,
        body: { if_version: seen.version, model },
      })
    } catch (e) {
      if (mine() && mounted.current) setAcceptError(errorText(e))
    } finally {
      pending.current = false
      if (mine() && mounted.current) {
        setBusy(false)
        routine.reload()
        agents.reload()
        waitingChanged()
        onChanged()
      }
    }
  }

  const act = async (kind: 'pause' | 'resume' | 'run' | 'delete' | 'check' | 'fix') => {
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
    setAcceptError(null)
    if (kind === 'run') setRunQueued(false)
    try {
      if (kind === 'delete') await api(path, { method: 'DELETE' })
      else if (kind === 'check') {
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
  const reviewing = needsAcceptance(r)
  const agent = agentOf(agents.data, cli)
  const blocked = r.model.account && !reviewing ? blockage(r.model, agent) : null
  const problem = error ?? (justAccepted ? null : acceptError)
  const account =
    (agent && accountOptions(t, agent).find((a) => a.value === r.model.account)?.label) ??
    (blocked === 'account' ? t('routines.coding.lostAccount') : t('routines.coding.ownAccount'))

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
      {waitsForOwner(lastRun) && (
        <Notice
          tone="warning"
          title={t('routines.runs.askTitle')}
          action={
            <ButtonLink
              size="sm"
              href={routePath({ workspace, section: 'conversations', item: String(lastRun.conversation_id) })}
            >
              {t('routines.runs.answer')}
            </ButtonLink>
          }
        >
          {lastRun.waiting_until
            ? t('routines.runs.askUntil', { when: f.dateTime(lastRun.waiting_until) })
            : t('routines.runs.askHelp')}
        </Notice>
      )}
      {asksOutOfReach(lastRun) && (
        <Notice
          tone="warning"
          title={t('routines.runs.askTitle')}
          action={
            <ButtonLink size="sm" href={routePath({ workspace, section: 'conversations' })}>
              {t('routines.runs.openChats')}
            </ButtonLink>
          }
        >
          {t('routines.runs.askGone')}
        </Notice>
      )}
      {blocked && agent && (
        <Notice tone="warning" live={false}>
          {blocked === 'state' ? (
            <CodingStates workspace={workspace} agents={[agent]} />
          ) : blocked === 'account' ? (
            t('routines.coding.accountGone')
          ) : (
            t('routines.coding.modelRefused', { model: modelRefName(t, r.model) })
          )}
        </Notice>
      )}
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
      {r.paused_at !== null && !reviewing && (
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
        {(!reviewing || r.paused_at === null) && (
          <>
            <Button
              ref={nextStep}
              disabled={busy || r.ended || (r.paused_at !== null && (r.paused_reason === 'admin' || blocked !== null))}
              onClick={() => void act(r.paused_at === null ? 'pause' : 'resume')}
            >
              {t(r.paused_at === null ? 'routines.pause' : 'routines.resume')}
            </Button>
            {!reviewing && (
              <Button
                ref={runButton}
                disabled={busy || r.paused_reason === 'admin' || blocked !== null}
                onClick={() => void act('run')}
              >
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
      {problem && (!reviewing || editing) && <Notice tone="danger">{problem}</Notice>}
      {justAccepted && !runQueued && r.paused_at !== null && (
        <div ref={acceptedNotice} tabIndex={-1}>
          <Notice tone="success">{t(r.ended ? 'routines.coding.acceptedEnded' : 'routines.coding.accepted')}</Notice>
        </div>
      )}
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
          {reviewing ? (
            <RoutineAcceptance
              workspace={workspace}
              routine={r}
              agents={agents.data}
              names={names.data ?? []}
              disabled={dirty || routine.loading || !!routine.error}
              busy={busy}
              failure={
                <>
                  {agents.error && <Retry message={agents.error} onRetry={agents.reload} />}
                  {problem && <Notice tone="danger">{problem}</Notice>}
                </>
              }
              onAccept={(model) => void accept(model)}
            />
          ) : (
            <dl className="ui-routine-summary-facts">
              <dt>{t('routines.summary.prompt')}</dt>
              <dd>{r.prompt}</dd>
              <dt>{t('routines.form.model')}</dt>
              <dd>
                <RoutineModel model={r.model} />
              </dd>
              {r.model.account && (
                <>
                  <dt>{t('routines.codingAccount')}</dt>
                  <dd>{account}</dd>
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
                    {f.relative(lastRun.started_at)} <RunState run={lastRun} />
                  </>
                ) : (
                  t('routines.neverRan')
                )}
              </dd>
            </dl>
          )}
          {cli && !reviewing && <CodingRules cli={cli} precheck={r.precheck} />}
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
                      <LimitWait
                        workspace={workspace}
                        run={run}
                        onStopped={() => {
                          runs.reload()
                          routine.reload()
                          onChanged()
                        }}
                      />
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
                      <ContinuedRun run={run} />
                    </>
                  }
                  status={<RunState run={run} />}
                  actions={
                    run.continue_until && (
                      <ContinueRun workspace={workspace} routine={r} run={run} onContinued={onChanged} />
                    )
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

const choiceKey = (m: Routine['model']) => modelKey(m.provider, m.model_id, m.account)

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
    <ButtonLink href={href} icon="back" variant="ghost" size="sm" edge="start" className="ui-routine-back">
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

function RoutineModel({ model }: { model: Routine['model'] }) {
  const t = useT()
  if (!model.provider) return t('routines.form.modelDefault')
  const named = t('routines.summary.modelOn', {
    model: modelRefName(t, model),
    provider: providerRefName(model.provider),
  })
  const cli = cliOfProvider(model.provider)
  return cli ? <AgentName cli={cli}>{named}</AgentName> : named
}
