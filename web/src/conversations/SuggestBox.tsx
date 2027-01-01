import { type FormEvent, type KeyboardEvent, useEffect, useRef, useState } from 'react'
import { ApiError, api } from '../api'
import type { ConversationSuggestion } from '../api.gen'
import { useRequestError } from '../connection'
import { useT } from '../i18n'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { draftKey, readDraft, writeDraft } from '../uiState'
import { noteText } from './agentMention'
import { MAX_WAITING, type SuggestionList, tooLong, useLineFocus } from './suggestions'
import type { ChatMessage } from './transcript'
import './Suggestions.css'

const MAX_ANSWERED = 20

type Kept = ConversationSuggestion & { after: number }

export function SuggestBox({
  base,
  owner,
  list,
  messages,
  archived,
  onGone,
}: {
  base: string
  owner: string
  list: SuggestionList
  messages: readonly ChatMessage[]
  archived: boolean
  onGone: () => void
}) {
  const t = useT()
  const key = draftKey('message', base, 'suggestion')
  const [text, setText] = useState(() => readDraft(key) ?? '')
  const [open, setOpen] = useState(false)
  const [kept, setKept] = useState<Kept[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError, clearError] = useRequestError()
  const sending = useRef(false)
  const box = useRef<HTMLTextAreaElement>(null)
  const form = useRef<HTMLFormElement>(null)
  const region = useRef<HTMLDivElement>(null)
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
  useEffect(() => {
    if (open && document.activeElement === document.body) region.current?.focus()
  })

  const sent = new Set(messages.flatMap((m) => m.suggested?.id ?? []))
  const stateOf = (k: Kept) =>
    sent.has(k.id) ? 'sent' : items.some((i) => i.id === k.id) || read <= k.after ? 'waiting' : 'closed'
  const states = kept.map((k) => ({ ...k, state: stateOf(k) }) as const).sort((a, b) => a.id - b.id)
  const waiting = states.filter((k) => k.state === 'waiting')
  const answered = states.filter((k) => k.state !== 'waiting').slice(-MAX_ANSWERED)
  const shown = states.filter((k) => k.state === 'waiting' || answered.includes(k))
  const full = waiting.length >= MAX_WAITING
  const line = !archived || shown.length > 0
  const button = useLineFocus(open, onGone)

  const submit = async (e?: FormEvent) => {
    e?.preventDefault()
    if (sending.current || full || !text.trim()) return
    if (noteText(text) !== null) return setError(t('conversations.suggest.note'))
    if (tooLong(text)) return setError(t('conversations.suggest.tooLong'))
    const same = sameLogin()
    sending.current = true
    setBusy(true)
    clearError()
    try {
      const made = await api<ConversationSuggestion>(`${base}/suggestions`, { method: 'POST', body: { content: text } })
      if (!same()) return
      const after = reads()
      setKept((all) => [...all.filter((k) => k.id !== made.id), { ...made, after }])
      if (form.current?.contains(document.activeElement)) box.current?.focus()
      if (latest.current === text) setText('')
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
  const problem = error ?? list.error
  const title = archived ? t('conversations.suggest.yours') : t('conversations.suggest.to', { owner })
  const count = (
    <p className="ui-chat-suggest-note" role="status">
      {shown.length > 0 ? t('conversations.suggest.count', { waiting: waiting.length, answered: answered.length }) : ''}
    </p>
  )

  return (
    <div hidden={!line && !open}>
      <div className="ui-chat-suggest-line">
        {line && (
          <Button ref={button} size="sm" onClick={() => setOpen(true)}>
            {title}
          </Button>
        )}
        {count}
      </div>
      <Dialog
        open={open}
        onClose={() => setOpen(false)}
        title={title}
        actions={<Button onClick={() => setOpen(false)}>{t('conversations.suggest.close')}</Button>}
      >
        <div ref={region} tabIndex={-1} className="ui-chat-suggest-region">
          {problem && <Notice tone="danger">{problem}</Notice>}
          {archived && (
            <Notice tone="info">
              {t(text.trim() ? 'conversations.suggest.archivedDraft' : 'conversations.suggest.archivedReader')}
            </Notice>
          )}
          {!archived && (
            <form ref={form} className="ui-chat-suggest-form" onSubmit={submit} aria-busy={busy || undefined}>
              <Field
                label={t('conversations.suggest.message')}
                hint={
                  full
                    ? t('conversations.suggest.limit', { max: MAX_WAITING, owner })
                    : t('conversations.suggest.hint', { owner })
                }
              >
                <Textarea
                  ref={box}
                  data-autofocus
                  rows={3}
                  className="ui-chat-suggest-input"
                  dir="auto"
                  value={text}
                  onChange={(e) => setText(e.target.value)}
                  onKeyDown={keyDown}
                />
              </Field>
              <div className="ui-chat-suggest-actions">
                <Button type="submit" variant="primary" icon="arrow-up" loading={busy} disabled={full || !text.trim()}>
                  {t('conversations.suggest.submit')}
                </Button>
              </div>
            </form>
          )}
          {count}
          {shown.length > 0 && (
            <ul className="ui-chat-suggest-list" aria-label={t('conversations.suggest.yours')}>
              {shown.map((k) => (
                <li key={k.id} className="ui-chat-suggest-mine">
                  <p className="ui-chat-suggest-text" dir="auto">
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
          )}
        </div>
      </Dialog>
    </div>
  )
}
