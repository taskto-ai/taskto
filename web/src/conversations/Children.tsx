import { useEffect, useEffectEvent, useRef, useState } from 'react'
import {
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
import { Spinner } from '../ui/Spinner'
import { CliQuestions, useCliQuestions } from './CliPermissions'

export type Child = {
  id: number
  round: number
  title: string
  delegation: number
  conversation?: number
  answer_entry?: number
  state: 'queued' | 'starting' | 'running' | 'stopping' | 'stopped' | 'failed' | 'done' | 'needs_you'
  joined: boolean
  reply?: string
  cli?: string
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

export function useFamily(base: string, enabled: boolean, running: boolean, onChanged: () => void) {
  const family = useLoad(async () => {
    if (!enabled) return undefined
    const data = await api<Family>(`${base}/children`).catch(() => undefined)
    return data ? { ...data, base } : undefined
  }, [base, enabled, running])
  const data = enabled && !family.error && family.data?.base === base ? family.data : undefined
  const jobs = data?.children ?? []
  const accounts = data?.accounts ?? []
  const reload = family.reload
  const active = running || accounts.length > 0 || jobs.some((c) => !c.joined)
  useEffect(() => {
    if (!enabled) return
    const timer = window.setInterval(reload, active ? 2500 : 30000)
    window.addEventListener('focus', reload)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', reload)
    }
  }, [enabled, active, reload])
  const stamp = jobs.map((c) => [c.id, c.conversation, c.state, c.title].join('/')).join(',')
  const previous = useRef('')
  const changed = useEffectEvent(onChanged)
  useEffect(() => {
    if (stamp !== previous.current && (stamp || previous.current)) changed()
    previous.current = stamp
  }, [stamp])
  return { jobs, accounts, parent: data?.parent, reload }
}

function link(workspace: number, id: number) {
  return routePath({ workspace, section: 'conversations', item: String(id) })
}

export function ParentBanner({ workspace, parent }: { workspace: number; parent: number }) {
  const t = useT()
  return (
    <div className="ui-chat-parent">
      <ButtonLink href={link(workspace, parent)} icon="back" size="sm" variant="ghost">
        {t('conversations.origin.child')}
      </ButtonLink>
    </div>
  )
}

export function ChildResults({ jobs, workspace }: { jobs: Child[]; workspace: number }) {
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
          <div className="ui-chat-child-heading">
            {c.conversation ? (
              <Link href={link(workspace, c.conversation)}>
                <bdi>{c.title}</bdi>
              </Link>
            ) : (
              <bdi>{c.title}</bdi>
            )}
            <span className="ui-chat-child-state" data-state={c.state}>
              {(c.state === 'starting' || c.state === 'running') && <Spinner size="sm" />}
              {t(`conversations.children.${c.state}`)}
            </span>
          </div>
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

function Question({
  job,
  base,
  workspace,
  reload,
}: {
  job: Child
  base: string
  workspace: number
  reload: () => void
}) {
  const t = useT()
  const [later, setLater] = useState(false)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const respond = async (value: string | null) => {
    if (busy || (value !== null && !value.trim())) return
    setBusy(true)
    setError('')
    try {
      const action = value === null ? 'stop' : 'answer'
      const body = { id: job.id, round: job.round, ...(value === null ? {} : { text: value }) }
      await api(`${base}/children/${action}`, { method: 'POST', body })
      reload()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
    }
  }
  if (later)
    return (
      <Button size="sm" onClick={() => setLater(false)}>
        {t('conversations.children.show', { title: job.title })}
      </Button>
    )
  return (
    <section className="ui-chat-question">
      <Notice tone="warning" title={job.title}>
        <p dir="auto">{job.question?.text}</p>
        <div className="ui-chat-question-actions">
          {job.question?.options?.map((option) => (
            <Button key={option} size="sm" disabled={busy} onClick={() => respond(option)}>
              {option}
            </Button>
          ))}
        </div>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            void respond(text)
          }}
        >
          <Input
            aria-label={t('conversations.children.answer')}
            value={text}
            onChange={(e) => setText(e.target.value)}
            disabled={busy}
          />
          <div className="ui-chat-question-actions">
            <Button type="submit" size="sm" disabled={busy || !text.trim()}>
              {t('conversations.children.reply')}
            </Button>
            {job.conversation && (
              <ButtonLink size="sm" href={link(workspace, job.conversation)}>
                {t('conversations.children.view')}
              </ButtonLink>
            )}
            <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => respond(null)}>
              {t('conversations.children.stopOne')}
            </Button>
            <Button type="button" size="sm" variant="ghost" onClick={() => setLater(true)}>
              {t('conversations.children.later')}
            </Button>
          </div>
        </form>
        {error && <Notice tone="danger">{error}</Notice>}
      </Notice>
    </section>
  )
}

function Permission({ url, cli, title }: { url: string; cli: CliName; title: string }) {
  const questions = useCliQuestions(url, '', true, true)
  if (!questions.data?.requests.length) return null
  return (
    <section>
      <bdi>{title}</bdi>
      <CliQuestions url={url} cli={cli} questions={questions} />
    </section>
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

export function ChildStrip({
  base,
  workspace,
  jobs,
  reload,
  rows = [],
  allowed = [],
  accounts = [],
}: {
  base: string
  workspace: number
  jobs: Child[]
  reload: () => void
  rows?: ConversationListItem[]
  allowed?: AllowedAccount[]
  accounts?: ChildAccount[]
}) {
  const t = useT()
  const waiting = jobs.filter((c) => c.question)
  const permissions = rows.flatMap((row) => {
    const cli = cliOfProvider(row.model?.provider)
    if (!cli || row.role !== 'owner' || !row.pending_questions || !jobs.some((c) => c.conversation === row.id))
      return []
    return <Permission key={row.id} title={row.title} cli={cli} url={`${ws(workspace)}/conversations/${row.id}`} />
  })
  const [error, setError] = useState('')
  const active = jobs.some((c) => !c.joined)
  const stop = async () => {
    try {
      await api(`${base}/stop`, { method: 'POST', body: {} })
      reload()
    } catch (e) {
      setError(errorText(e))
    }
  }
  if (!active && !permissions.length && !allowed.length) return null
  return (
    <div className="ui-chat-ask">
      {permissions}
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
      {active && (
        <div className="ui-chat-child-heading">
          <strong>
            {waiting.length
              ? t('conversations.children.needed', { count: waiting.length })
              : t('conversations.children.working')}
          </strong>
          <Button size="sm" variant="ghost" onClick={stop}>
            {t('conversations.children.stop')}
          </Button>
        </div>
      )}
      {error && <Notice tone="danger">{error}</Notice>}
      {waiting.map((job) => (
        <Question key={`${job.id}-${job.round}`} job={job} base={base} workspace={workspace} reload={reload} />
      ))}
    </div>
  )
}
