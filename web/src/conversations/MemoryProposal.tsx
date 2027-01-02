import { useEffect, useRef, useState } from 'react'
import { ApiError, api, errorText, ws } from '../api'
import type { MemoryProposal as Proposal } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'
import { Textarea } from '../ui/Textarea'
import { waitingChanged } from '../waiting/useWaiting'
import './MemoryProposal.css'

const STALE = new Set(['memory_answered', 'memory_changed', 'memory_not_found', 'memory_off'])

export const noteDraft = (text: string, max: number) => [...text.replace(/[\t\n\r]+/g, ' ')].slice(0, max).join('')

export function MemoryProposal({ workspace, proposal }: { workspace: number; proposal: number }) {
  const t = useT()
  const path = `${ws(workspace)}/memory/proposals/${proposal}`
  const state = useLoad(
    () =>
      api<Proposal>(path).catch((e: unknown) => {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      }),
    [path],
  )
  const [login] = useState(sameLogin)
  const [answered, setAnswered] = useState<Proposal | null>(null)
  const [draft, setDraft] = useState<string | null>(null)
  const [agentOnly, setAgentOnly] = useState(true)
  const [problem, setProblem] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const alive = useRef(true)
  const outcome = useRef<HTMLParagraphElement>(null)
  const field = useRef<HTMLTextAreaElement>(null)
  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
    }
  }, [])
  useEffect(() => {
    if (answered) outcome.current?.focus()
  }, [answered])
  const editing = draft !== null
  useEffect(() => {
    if (editing) field.current?.focus()
  }, [editing])

  const send = async (action: 'approve' | 'refuse', body?: Record<string, unknown>) => {
    if (!login() || busy) return
    setBusy(true)
    setProblem(null)
    try {
      const done = await api<Proposal>(`${path}/${action}`, { method: 'POST', body: body ?? {} })
      waitingChanged()
      if (login() && alive.current) setAnswered(done)
    } catch (e) {
      if (!login() || !alive.current) return
      setProblem(errorText(e))
      if (e instanceof ApiError && e.code && STALE.has(e.code)) {
        setDraft(null)
        state.reload()
      }
    } finally {
      if (login() && alive.current) setBusy(false)
    }
  }

  const shown = answered ?? state.data
  if (shown === undefined && !state.error) {
    return (
      <div className="ui-memory" aria-busy="true">
        <Skeleton shape="block" height="5rem" />
      </div>
    )
  }
  if (shown === null) return problem && <Notice tone="neutral">{t('conversations.memory.gone')}</Notice>
  if (shown === undefined) {
    return (
      <div className="ui-memory">
        <Notice tone="danger">{state.error}</Notice>
        <Button variant="ghost" onClick={state.reload}>
          {t('conversations.tryAgain')}
        </Button>
      </div>
    )
  }
  const settings = (
    <Link href={routePath({ workspace, section: 'settings', item: 'memory' })}>
      {t('conversations.memory.openSettings')}
    </Link>
  )
  if (shown.state !== 'pending' || shown.text === null) {
    const refused = shown.state === 'refused'
    return (
      <section className="ui-memory" aria-label={t('conversations.memory.label')}>
        <p ref={outcome} tabIndex={-1} className="ui-memory-outcome" role="status">
          {refused
            ? t('conversations.memory.refused')
            : shown.note
              ? t('conversations.memory.remembered')
              : t('conversations.memory.deleted')}
        </p>
        {!refused && shown.note && (
          <blockquote className="ui-memory-text" dir="auto">
            {shown.note.text}
          </blockquote>
        )}
        {!refused && shown.note && <p className="ui-memory-help">{settings}</p>}
      </section>
    )
  }
  const proposed = shown.text
  const remember = (text: string) => send('approve', { proposed, text, agent_only: Boolean(shown.agent) && agentOnly })
  return (
    <section className="ui-memory" aria-label={t('conversations.memory.label')}>
      <h4 className="ui-memory-title">{t('conversations.memory.title')}</h4>
      <p className="ui-memory-help">{t('conversations.memory.source')}</p>
      {editing ? (
        <Field label={t('conversations.memory.note')}>
          <Textarea
            ref={field}
            dir="auto"
            rows={3}
            value={draft}
            onChange={(e) => setDraft(noteDraft(e.target.value, shown.max_text))}
          />
        </Field>
      ) : (
        <blockquote className="ui-memory-text" dir="auto">
          {proposed}
        </blockquote>
      )}
      {shown.agent && (
        <Checkbox
          label={t('conversations.memory.agentOnly', { agent: shown.agent.title })}
          checked={agentOnly}
          disabled={busy}
          onChange={(e) => setAgentOnly(e.target.checked)}
        />
      )}
      {problem && <Notice tone="danger">{problem}</Notice>}
      {!shown.enabled && <Notice tone="neutral">{t('conversations.memory.off')}</Notice>}
      <div className="ui-memory-actions">
        <Button
          variant="primary"
          disabled={busy || !shown.enabled || (editing && draft.trim() === '')}
          onClick={() => remember(draft ?? proposed)}
        >
          {t('conversations.memory.remember')}
        </Button>
        {editing ? (
          <Button disabled={busy} onClick={() => setDraft(null)}>
            {t('conversations.memory.discard')}
          </Button>
        ) : (
          <Button disabled={busy || !shown.enabled} onClick={() => setDraft(proposed)}>
            {t('conversations.memory.edit')}
          </Button>
        )}
        <Button variant="ghost" disabled={busy} onClick={() => send('refuse')}>
          {t('conversations.memory.no')}
        </Button>
      </div>
      <p className="ui-memory-help">
        {t('conversations.memory.help')} {t('conversations.memory.secrets')} {settings}
      </p>
    </section>
  )
}
