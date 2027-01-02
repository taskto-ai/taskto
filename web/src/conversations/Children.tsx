import { useEffect, useEffectEvent, useRef, useState } from 'react'
import {
  ApiError,
  api,
  CLI_PRODUCTS,
  type CliName,
  type ConversationListItem,
  cliAccountTitle,
  cliOfProvider,
  errorText,
  isCliName,
  ws,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Button, ButtonLink } from '../ui/Button'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { AgentName } from '../ui/providerMarks/ProviderMark'
import { Spinner } from '../ui/Spinner'
import { waitingChanged } from '../waiting/useWaiting'
import { CliQuestions, useCliQuestions } from './CliPermissions'

export type Child = {
  id: number
  round: number
  title: string
  delegation: number
  conversation?: number
  answer_entry?: number
  state:
    | 'queued'
    | 'starting'
    | 'running'
    | 'stopping'
    | 'stopped'
    | 'failed'
    | 'done'
    | 'needs_you'
    | 'needs_permission'
  joined: boolean
  reply?: string
  cli?: string
  account?: string
  result?: string
  folder?: string
  files?: string[]
  question?: { text: string; options?: string[] }
}

const FAILURES = [
  'login_required',
  'limit',
  'budget',
  'unavailable',
  'stopped',
  'approval_expired',
  'effects_unknown',
  'space_lost',
  'worker_outdated',
  'not_allowed',
] as const

function failureOf(job: Child) {
  if (job.state !== 'failed' && job.state !== 'stopped') return undefined
  const reason = FAILURES.find((known) => known === job.result)
  return job.state === 'stopped' && reason === 'stopped' ? undefined : reason
}

function Failure({ job }: { job: Child }) {
  const t = useT()
  const reason = failureOf(job)
  return reason ? <p>{t(`conversations.children.failure.${reason}`)}</p> : null
}

export function groupChildren(jobs: Child[], key: (job: Child) => number) {
  const groups = new Map<number, Child[]>()
  for (const job of jobs) {
    const k = key(job)
    const list = groups.get(k) ?? []
    list.push(job)
    groups.set(k, list)
  }
  return groups
}

export type ChildAccount = { account: string; cli: string; label: string; number: number }

export type ChildAccountList = { accounts: ChildAccount[] }

export type AllowedAccount = { delegation: number; account: string; message: string; chosen_at: string }

export type Family = { parent?: number; children: Child[] | null; accounts?: AllowedAccount[] | null }

export function childAccountTitle(a: ChildAccount) {
  return cliAccountTitle({ name: isCliName(a.cli) ? CLI_PRODUCTS[a.cli] : a.cli, label: a.label, slot: a.number })
}

export function useChildAccounts(workspace: number, enabled: boolean) {
  const list = useLoad(
    () =>
      enabled
        ? api<ChildAccountList>(`${ws(workspace)}/conversations/child-accounts`).then((r) => r.accounts)
        : Promise.resolve([]),
    [workspace, enabled],
  )
  const { reload } = list
  useEffect(() => {
    if (!enabled) return
    window.addEventListener('focus', reload)
    return () => window.removeEventListener('focus', reload)
  }, [enabled, reload])
  return { accounts: enabled && !list.error ? (list.data ?? []) : [], reload }
}

const READ_MS = 15_000

export function useFamily(base: string, enabled: boolean, running: boolean, onChanged: () => void) {
  const family = useLoad(async () => {
    if (!enabled) return undefined
    const signal = AbortSignal.timeout(READ_MS)
    const data = await api<Family>(`${base}/children`, { signal }).catch(() => undefined)
    return data ? { ...data, base } : undefined
  }, [base, enabled, running])
  const data = enabled && !family.error && family.data?.base === base ? family.data : undefined
  const jobs = data?.children ?? []
  const accounts = data?.accounts ?? []
  const { reload, loading } = family
  const active = running || accounts.length > 0 || jobs.some((c) => !c.joined)
  useEffect(() => {
    if (!enabled || loading) return
    const timer = window.setTimeout(reload, active ? 2500 : 30000)
    window.addEventListener('focus', reload)
    return () => {
      window.clearTimeout(timer)
      window.removeEventListener('focus', reload)
    }
  }, [enabled, active, loading, reload])
  const stamp = jobs.map((c) => [c.id, c.conversation, c.state, c.title].join('/')).join(',')
  const previous = useRef('')
  const changed = useEffectEvent(onChanged)
  useEffect(() => {
    if (stamp !== previous.current && (stamp || previous.current)) changed()
    previous.current = stamp
  }, [stamp])
  return { jobs, accounts, parent: data?.parent, known: data !== undefined, reload }
}

const SPINS: Child['state'][] = ['starting', 'running']

function agentOf(job: Child, accounts: ChildAccount[]) {
  const known = accounts.find((a) => a.account === job.account)
  if (known) return childAccountTitle(known)
  return job.cli && isCliName(job.cli) ? CLI_PRODUCTS[job.cli] : undefined
}

function ChildHead({ job, workspace, accounts }: { job: Child; workspace: number; accounts: ChildAccount[] }) {
  const t = useT()
  const agent = agentOf(job, accounts)
  const cli = accounts.find((a) => a.account === job.account)?.cli ?? job.cli
  return (
    <div className="ui-chat-child-heading">
      <span className="ui-chat-child-name">
        {job.conversation ? (
          <Link href={link(workspace, job.conversation)}>
            <bdi>{job.title}</bdi>
          </Link>
        ) : (
          <bdi>{job.title}</bdi>
        )}
        {agent && (
          <AgentName cli={cli ?? ''} className="ui-chat-child-agent">
            {agent}
          </AgentName>
        )}
      </span>
      <span className="ui-chat-child-state" data-state={job.state}>
        {SPINS.includes(job.state) && <Spinner size="sm" />}
        {t(`conversations.children.${job.state}`)}
      </span>
    </div>
  )
}

function link(workspace: number, id: number) {
  return routePath({ workspace, section: 'conversations', item: String(id) })
}

export function ParentBanner({ workspace, parent }: { workspace: number; parent: number }) {
  const t = useT()
  return (
    <div className="ui-chat-parent">
      <ButtonLink href={link(workspace, parent)} icon="back" size="sm" variant="ghost" edge="start">
        {t('conversations.origin.child')}
      </ButtonLink>
    </div>
  )
}

const NO_ACCOUNTS: ChildAccount[] = []

export function ChildResults({
  jobs,
  workspace,
  accounts = NO_ACCOUNTS,
}: {
  jobs: Child[]
  workspace: number
  accounts?: ChildAccount[]
}) {
  const t = useT()
  const groups = groupChildren(jobs, (c) => c.delegation)
  return Array.from(groups, ([id, items]) => (
    <section key={id} className="ui-chat-children">
      <strong>
        {t(items[0].joined ? 'conversations.children.joined' : 'conversations.children.progress', {
          count: items.length,
        })}
      </strong>
      {items.map((c) => (
        <div key={c.id} className="ui-chat-child">
          <ChildHead job={c} workspace={workspace} accounts={accounts} />
          <Failure job={c} />
          {c.reply && <p dir="auto">{c.reply}</p>}
          {c.folder && <code>{c.folder}</code>}
          {!!c.files?.length && (
            <details>
              <summary>{t('conversations.children.files', { count: c.files.length })}</summary>
              <ul>
                {c.files.map((path) => (
                  <li key={path}>
                    <bdi>{path}</bdi>
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      ))}
    </section>
  ))
}

type Draft = { title: string; kind: 'question' | 'permission'; text: string; gone?: boolean }

function isGone(e: unknown) {
  return e instanceof ApiError && [403, 404, 409, 410].includes(e.status)
}

function Question({
  job,
  base,
  workspace,
  accounts,
  draft,
  onDraft,
  onDone,
  onShown,
}: {
  job: Child
  base: string
  workspace: number
  accounts: ChildAccount[]
  draft?: Draft
  onDraft: (draft: Draft) => void
  onDone: () => void
  onShown: () => void
}) {
  const t = useT()
  const [later, setLater] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const text = draft?.text ?? ''
  useEffect(onShown)
  const named = (control: string) => t('conversations.children.controlOf', { control, title: job.title })
  const write = (value: string, gone?: boolean) => onDraft({ title: job.title, kind: 'question', text: value, gone })
  const respond = async (value: string | null) => {
    if (busy || (value !== null && !value.trim())) return
    setBusy(true)
    setError('')
    try {
      const action = value === null ? 'stop' : 'answer'
      const body = { id: job.id, round: job.round, ...(value === null ? {} : { text: value }) }
      await api(`${base}/children/${action}`, { method: 'POST', body })
      onDone()
      waitingChanged()
    } catch (e) {
      setBusy(false)
      if (isGone(e)) write(text.trim() ? text : (value ?? ''), true)
      else setError(errorText(e))
    }
  }
  if (later)
    return (
      <Button size="sm" onClick={() => setLater(false)}>
        {t('conversations.children.show', { title: job.title })}
      </Button>
    )
  return (
    <section className="ui-chat-question" aria-label={t('conversations.children.questionOf', { title: job.title })}>
      <Notice tone="info" live={false} title={t('conversations.children.asks')}>
        <ChildHead job={job} workspace={workspace} accounts={accounts} />
        <p dir="auto">{job.question?.text}</p>
        {!!job.question?.options?.length && (
          <div className="ui-chat-question-actions">
            {job.question.options.map((option) => (
              <Button key={option} size="sm" disabled={busy} aria-label={named(option)} onClick={() => respond(option)}>
                {option}
              </Button>
            ))}
          </div>
        )}
        <form
          onSubmit={(e) => {
            e.preventDefault()
            void respond(text)
          }}
        >
          <Input
            aria-label={named(t('conversations.children.answer'))}
            value={text}
            onChange={(e) => write(e.target.value)}
            disabled={busy}
          />
          <div className="ui-chat-question-actions">
            <Button
              type="submit"
              size="sm"
              disabled={busy || !text.trim()}
              aria-label={named(t('conversations.children.reply'))}
            >
              {t('conversations.children.reply')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={busy}
              aria-label={named(t('conversations.children.stopOne'))}
              onClick={() => respond(null)}
            >
              {t('conversations.children.stopOne')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              aria-label={named(t('conversations.children.later'))}
              onClick={() => setLater(true)}
            >
              {t('conversations.children.later')}
            </Button>
          </div>
        </form>
        {error && <Notice tone="danger">{error}</Notice>}
      </Notice>
    </section>
  )
}

function Permission({
  job,
  workspace,
  cli,
  accounts,
  onGone,
  onDone,
  onShown,
}: {
  job: Child
  workspace: number
  cli: CliName
  accounts: ChildAccount[]
  onGone: () => void
  onDone: () => void
  onShown: () => void
}) {
  const t = useT()
  const url = `${ws(workspace)}/conversations/${job.conversation}`
  const questions = useCliQuestions(url, '', true, true)
  useEffect(onShown)
  const head = (
    <ChildHead
      job={{ ...job, cli: job.cli ?? cli, state: 'needs_permission' }}
      workspace={workspace}
      accounts={accounts}
    />
  )
  return (
    <section
      className="ui-chat-question"
      aria-label={t('conversations.children.permissionOf', { title: job.title, cli: CLI_PRODUCTS[cli] })}
    >
      {!questions.data?.requests.length && head}
      <CliQuestions
        url={url}
        cli={cli}
        questions={questions}
        child={{ title: job.title, head }}
        onGone={onGone}
        onAnswered={onDone}
      />
    </section>
  )
}

function Gone({ draft, onClose }: { draft: Draft; onClose: () => void }) {
  const t = useT()
  return (
    <Notice
      tone="warning"
      title={<bdi>{draft.title}</bdi>}
      action={
        <Button
          size="sm"
          variant="ghost"
          aria-label={t('conversations.children.controlOf', {
            control: t('conversations.children.close'),
            title: draft.title,
          })}
          onClick={onClose}
        >
          {t('conversations.children.close')}
        </Button>
      }
    >
      <p>{t(`conversations.children.gone.${draft.kind}`)}</p>
      {draft.text.trim() && (
        <>
          <p>{t('conversations.children.gone.notSent')}</p>
          <p dir="auto">{draft.text}</p>
        </>
      )}
    </Notice>
  )
}

function Allowed({
  base,
  allowed,
  title,
  reload,
}: {
  base: string
  allowed: AllowedAccount
  title: string
  reload: () => void
}) {
  const t = useT()
  const f = useFormat()
  const choice = { account: title, message: allowed.message, time: f.dateTime(allowed.chosen_at) }
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const takeBack = async () => {
    setBusy(true)
    setError('')
    try {
      await api(`${base}/children/withdraw-account`, { method: 'POST', body: { delegation: allowed.delegation } })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
      reload()
    }
  }
  return (
    <div>
      <div className="ui-chat-child-heading">
        <span dir="auto">
          {t('conversations.children.accountAllowed', choice)} {t('conversations.children.takeBackHelp')}
        </span>
        <Button
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={takeBack}
          aria-label={t('conversations.children.takeBackFor', choice)}
        >
          {t('conversations.children.takeBack')}
        </Button>
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
    </div>
  )
}

const questionKey = (job: Child) => `${job.id}-${job.round}`

export function ChildStrip({
  base,
  workspace,
  jobs,
  known = true,
  reload,
  rows = [],
  allowed = [],
  accounts = NO_ACCOUNTS,
}: {
  base: string
  workspace: number
  jobs: Child[]
  known?: boolean
  reload: () => void
  rows?: ConversationListItem[]
  allowed?: AllowedAccount[]
  accounts?: ChildAccount[]
}) {
  const t = useT()
  const heading = useRef<HTMLElement>(null)
  const strip = useRef<HTMLDivElement>(null)
  const focused = useRef<HTMLElement | null>(null)
  const [drafts, setDrafts] = useState<Record<string, Draft>>({})
  const [error, setError] = useState('')
  const asking = jobs.filter((c) => c.question)
  const permissions = jobs.flatMap((job) => {
    const row = rows.find((r) => r.id === job.conversation)
    const pending = job.state === 'running' && row?.role === 'owner' && row.pending_questions > 0
    const cli = job.cli && isCliName(job.cli) ? job.cli : cliOfProvider(row?.model?.provider)
    return job.conversation && cli && (job.state === 'needs_permission' || pending) ? [{ job, cli }] : []
  })
  const waiting = new Set([...asking, ...permissions.map((p) => p.job)])
  const working = jobs.filter((c) => !c.joined && !waiting.has(c) && [...SPINS, 'stopping'].includes(c.state))
  const open = new Set(asking.map(questionKey))
  const gone = Object.entries(drafts).filter(([key, d]) => d.gone || (known && !open.has(key) && d.text.trim() !== ''))
  const active = jobs.some((c) => !c.joined)
  const keepFocus = () => {
    if (!focused.current || focused.current.isConnected) return
    focused.current = null
    if (document.activeElement === document.body) (heading.current ?? strip.current)?.focus()
  }
  useEffect(keepFocus)
  useEffect(() => {
    const enter = ({ target }: FocusEvent) => {
      const el = target instanceof HTMLElement ? target : null
      focused.current = strip.current?.contains(el) ? el : null
    }
    const leave = () => {
      const el = focused.current
      queueMicrotask(() => {
        const moved = el?.isConnected && !el.matches(':disabled') && document.activeElement !== el
        if (moved && focused.current === el) focused.current = null
      })
    }
    document.addEventListener('focusin', enter)
    document.addEventListener('focusout', leave)
    return () => {
      document.removeEventListener('focusin', enter)
      document.removeEventListener('focusout', leave)
    }
  }, [])
  const drop = (key: string) => setDrafts(({ [key]: _, ...rest }) => rest)
  const done = (key: string) => {
    drop(key)
    reload()
  }
  const stop = async () => {
    try {
      await api(`${base}/stop`, { method: 'POST', body: {} })
      reload()
    } catch (e) {
      setError(errorText(e))
    }
  }
  if (!active && !permissions.length && !allowed.length && !gone.length) return null
  return (
    <div className="ui-chat-ask" ref={strip} tabIndex={-1}>
      {(active || permissions.length > 0) && (
        <div className="ui-chat-child-heading">
          <strong ref={heading} tabIndex={-1} role="status">
            {waiting.size
              ? t('conversations.children.needed', { count: waiting.size })
              : t('conversations.children.working')}
          </strong>
          {active && (
            <Button size="sm" variant="ghost" onClick={stop}>
              {t('conversations.children.stop')}
            </Button>
          )}
        </div>
      )}
      {error && <Notice tone="danger">{error}</Notice>}
      {gone.map(([key, draft]) => (
        <Gone key={key} draft={draft} onClose={() => drop(key)} />
      ))}
      {permissions.map(({ job, cli }) => {
        const key = `permission-${job.id}`
        return (
          <Permission
            key={key}
            job={job}
            cli={cli}
            workspace={workspace}
            accounts={accounts}
            onGone={() =>
              setDrafts((all) => ({ ...all, [key]: { title: job.title, kind: 'permission', text: '', gone: true } }))
            }
            onDone={() => done(key)}
            onShown={keepFocus}
          />
        )
      })}
      {asking
        .filter((job) => !drafts[questionKey(job)]?.gone)
        .map((job) => {
          const key = questionKey(job)
          return (
            <Question
              key={key}
              job={job}
              base={base}
              workspace={workspace}
              accounts={accounts}
              draft={drafts[key]}
              onDraft={(draft) => {
                setDrafts((all) => ({ ...all, [key]: draft }))
                if (draft.gone) reload()
              }}
              onDone={() => done(key)}
              onShown={keepFocus}
            />
          )
        })}
      {working.length > 0 && (
        <ul className="ui-chat-child-list">
          {working.map((job) => (
            <li key={job.id}>
              <ChildHead job={job} workspace={workspace} accounts={accounts} />
            </li>
          ))}
        </ul>
      )}
      {allowed.map((a) => {
        const known = accounts.find((c) => c.account === a.account)
        return (
          <Allowed
            key={a.delegation}
            base={base}
            allowed={a}
            title={known ? childAccountTitle(known) : a.account}
            reload={reload}
          />
        )
      })}
    </div>
  )
}
