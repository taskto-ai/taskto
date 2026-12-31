import { type FormEvent, type KeyboardEvent, useEffect, useRef, useState } from 'react'
import { ApiError, api } from '../api'
import type { ConversationSuggestion } from '../api.gen'
import { useRequestError } from '../connection'
import { useT } from '../i18n'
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

const MAX_ANSWERED = 3

type Kept = ConversationSuggestion & { after: number }

export function SuggestBox({
  base,
  owner,
  list,
  messages,
}: {
  base: string
  owner: string
  list: SuggestionList
  messages: readonly ChatMessage[]
}) {
  const t = useT()
  const key = draftKey('message', base, 'suggestion')
  const [text, setText] = useState(() => readDraft(key) ?? '')
  const [open, setOpen] = useState(() => text.trim() !== '')
  const [kept, setKept] = useState<Kept[]>([])
  const [busy, setBusy] = useState(false)
  const [said, setSaid] = useState(false)
  const [error, setError, clearError] = useRequestError()
  const sending = useRef(false)
  const box = useRef<HTMLTextAreaElement>(null)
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
  const shown = [...states.filter((k) => k.state !== 'waiting').slice(-MAX_ANSWERED), ...waiting]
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

  return (
    <div className="ui-chat-suggest">
      <div className="ui-chat-suggest-column">
        {shown.length > 0 && (
          <ul className="ui-chat-suggest-list" aria-label={t('conversations.suggest.yours')}>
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
        )}
        <VisuallyHidden status>{said ? t('conversations.suggest.submitted', { owner }) : ''}</VisuallyHidden>
        {(error ?? list.error) && <Notice tone="danger">{error ?? list.error}</Notice>}
        {open ? (
          <form className="ui-chat-suggest-form" onSubmit={submit} aria-busy={busy || undefined}>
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
              <Button
                type="submit"
                variant="primary"
                icon="send"
                loading={busy}
                disabled={busy || full || !text.trim()}
              >
                {t('conversations.suggest.submit')}
              </Button>
            </div>
          </form>
        ) : (
          <Button ref={opener} onClick={() => setOpen(true)}>
            {t('conversations.suggest.to', { owner })}
          </Button>
        )}
      </div>
    </div>
  )
}
