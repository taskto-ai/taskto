import { type FormEvent, type KeyboardEvent, useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ApiError, api } from '../api'
import type { ConversationSuggestion } from '../api.gen'
import { useRequestError } from '../connection'
import { useT } from '../i18n'
import { LOW, useMediaQuery } from '../media'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, writeDraft } from '../uiState'
import { noteText } from './agentMention'
import { MAX_WAITING, type SuggestionList, tooLong } from './suggestions'
import type { ChatMessage } from './transcript'
import './Suggestions.css'

const MAX_ANSWERED = MAX_WAITING

type Kept = ConversationSuggestion & { after: number }

export function SuggestBox({
  base,
  owner,
  list,
  messages,
  slot,
}: {
  base: string
  owner: string
  list: SuggestionList
  messages: readonly ChatMessage[]
  slot: HTMLElement | null
}) {
  const t = useT()
  const key = draftKey('message', base, 'suggestion')
  const [text, setText] = useState(() => readDraft(key) ?? '')
  const [open, setOpen] = useState(() => text.trim() !== '')
  const low = useMediaQuery(LOW)
  const listId = useId()
  const [listed, setListed] = useState(!low)
  const [decided, setDecided] = useState<number[]>([])
  const [kept, setKept] = useState<Kept[]>([])
  const [busy, setBusy] = useState(false)
  const [said, setSaid] = useState(false)
  const [error, setError, clearError] = useRequestError()
  const sending = useRef(false)
  const box = useRef<HTMLTextAreaElement>(null)
  const form = useRef<HTMLFormElement>(null)
  const opener = useRef<HTMLButtonElement>(null)
  const wasOpen = useRef(open)
  useEffect(() => {
    if (open !== wasOpen.current) (open ? box : opener).current?.focus()
    wasOpen.current = open
  }, [open])
  const latest = useRef(text)
  latest.current = text
  const { items, read, reads, reload } = list
  useEffect(() => writeDraft(key, text.trim() ? text : null), [key, text])
  useEffect(() => {
    setKept((all) => {
      const added = items.filter((item) => !all.some((k) => k.id === item.id))
      return added.length > 0 ? [...all, ...added.map((item) => ({ ...item, after: read }))] : all
    })
  }, [items, read])

  const sent = new Set(messages.flatMap((m) => m.suggested?.id ?? []))
  const stateOf = (k: Kept) =>
    sent.has(k.id) ? 'sent' : items.some((i) => i.id === k.id) || read <= k.after ? 'waiting' : 'closed'
  const states = kept.map((k) => ({ ...k, state: stateOf(k) }) as const)
  const waiting = states.filter((k) => k.state === 'waiting')
  const over = states.filter((k) => k.state !== 'waiting').map((k) => k.id)
  const order = [...decided.filter((id) => over.includes(id)), ...over.filter((id) => !decided.includes(id))]
  const keepOrder = useEffectEvent(() => setDecided(order))
  const overKey = over.join()
  useEffect(() => {
    if (overKey) keepOrder()
  }, [overKey])
  const answered = order.slice(-MAX_ANSWERED).flatMap((id) => states.filter((k) => k.id === id))
  const shown = [...answered, ...waiting]
  const full = waiting.length >= MAX_WAITING

  const submit = async (e?: FormEvent) => {
    e?.preventDefault()
    if (sending.current || full || !text.trim()) return
    if (noteText(text) !== null) return setError(t('conversations.suggest.note'))
    if (tooLong(text)) return setError(t('conversations.suggest.tooLong'))
    const same = sameLogin()
    sending.current = true
    setBusy(true)
    setSaid(false)
    clearError()
    try {
      const made = await api<ConversationSuggestion>(`${base}/suggestions`, { method: 'POST', body: { content: text } })
      if (!same()) return
      const after = reads()
      setKept((all) => [...all.filter((k) => k.id !== made.id), { ...made, after }])
      if (form.current?.contains(document.activeElement)) box.current?.focus()
      if (latest.current === text) setText('')
      setSaid(true)
      reload()
    } catch (err) {
      if (!same()) return
      const limited = err instanceof ApiError && err.code === 'conversation_rate_limited'
      setError(limited ? t('conversations.suggest.full') : err)
    } finally {
      sending.current = false
      setBusy(false)
    }
  }
  const keyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key !== 'Enter' || e.shiftKey || e.nativeEvent.isComposing) return
    e.preventDefault()
    submit()
  }

  const summary = (
    <>
      {shown.length > 0 && (
        <div className="ui-chat-suggest-fold">
          <Button
            size="sm"
            variant="ghost"
            icon={listed ? 'chevron-down' : 'chevron-end'}
            aria-expanded={listed}
            aria-controls={listId}
            onClick={() => setListed(!listed)}
          >
            {t('conversations.suggest.yoursCount', { count: shown.length })}
          </Button>
          <ul
            id={listId}
            hidden={!listed}
            className="ui-chat-suggest-list"
            aria-label={t('conversations.suggest.yours')}
          >
            {shown.map((k) => (
              <li key={k.id} className="ui-chat-suggest-mine">
                <p className="ui-chat-suggest-line" dir="auto">
                  {k.content}
                </p>
                <Badge tone={k.state === 'sent' ? 'success' : k.state === 'waiting' ? 'info' : 'neutral'}>
                  {t(`conversations.suggest.state.${k.state}`, { owner })}
                </Badge>
                {k.state === 'closed' && (
                  <p className="ui-chat-suggest-note">{t('conversations.suggest.closedHint', { owner })}</p>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
      {!open && (
        <Button ref={opener} className="ui-chat-suggest-open" onClick={() => setOpen(true)}>
          {t('conversations.suggest.to', { owner })}
        </Button>
      )}
    </>
  )
  const problem = error ?? list.error

  return (
    <>
      <VisuallyHidden status>{said ? t('conversations.suggest.submitted', { owner }) : ''}</VisuallyHidden>
      {low && slot && createPortal(summary, slot)}
      {(!low || open || problem) && (
        <div className="ui-chat-suggest">
          <div className="ui-chat-suggest-column">
            {!low && summary}
            {problem && <Notice tone="danger">{problem}</Notice>}
            {open && (
              <form ref={form} className="ui-chat-suggest-form" onSubmit={submit} aria-busy={busy || undefined}>
                <Field
                  label={t('conversations.suggest.to', { owner })}
                  hint={
                    full
                      ? t('conversations.suggest.limit', { max: MAX_WAITING, owner })
                      : t('conversations.suggest.hint', { owner })
                  }
                >
                  <Textarea
                    ref={box}
                    rows={2}
                    className="ui-chat-suggest-input"
                    dir="auto"
                    value={text}
                    onChange={(e) => {
                      setText(e.target.value)
                      setSaid(false)
                    }}
                    onKeyDown={keyDown}
                  />
                </Field>
                <div className="ui-chat-suggest-actions">
                  <Button variant="ghost" disabled={busy} onClick={() => setOpen(false)}>
                    {t('common.cancel')}
                  </Button>
                  <Button type="submit" variant="primary" icon="send" loading={busy} disabled={full || !text.trim()}>
                    {t('conversations.suggest.submit')}
                  </Button>
                </div>
              </form>
            )}
          </div>
        </div>
      )}
    </>
  )
}
