import { useEffect, useEffectEvent, useId, useRef, useState } from 'react'
import { createPortal, flushSync } from 'react-dom'
import { ApiError, api, errorText, type SendReply } from '../api'
import type { ConversationSuggestion } from '../api.gen'
import { useT } from '../i18n'
import { LOW, useMediaQuery } from '../media'
import type { MentionPerson } from '../mentions'
import { sameLogin } from '../session'
import { Avatar } from '../ui/Avatar'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { noteText } from './agentMention'
import { excerpt, type SuggestionList, showHidden, tooLong } from './suggestions'
import './Suggestions.css'

type Failure = { item: ConversationSuggestion; name: string; error: string; gone: boolean; after: number }

export function SuggestionTray({
  base,
  list,
  people,
  archived,
  ready,
  slot,
  onSent,
  onUnknown,
  onEmptied,
}: {
  base: string
  list: SuggestionList
  people: MentionPerson[]
  archived: boolean
  ready: boolean
  slot: HTMLElement | null
  onSent: (reply: SendReply) => void
  onUnknown: () => void
  onEmptied: () => void
}) {
  const t = useT()
  const [answered, setAnswered] = useState<number[]>([])
  const [failure, setFailure] = useState<Failure | null>(null)
  const low = useMediaQuery(LOW)
  const [open, setOpen] = useState(!low)
  const body = useId()
  const heading = useRef<HTMLButtonElement>(null)
  const items = list.items.filter((item) => !answered.includes(item.id))
  const nameOf = (id: number) => people.find((p) => p.id === id)?.name
  const unknown = items
    .filter((item) => nameOf(item.author) === undefined)
    .map((item) => item.id)
    .join()
  const askNames = useEffectEvent(onUnknown)
  useEffect(() => {
    if (unknown) askNames()
  }, [unknown])

  const act = async (
    item: ConversationSuggestion,
    name: string,
    action: 'send' | 'dismiss',
    content?: string,
  ): Promise<boolean> => {
    const same = sameLogin()
    const url = `${base}/suggestions/${item.id}`
    setFailure(null)
    try {
      const reply =
        action === 'send'
          ? await api<SendReply>(`${url}/send`, { method: 'POST', body: content === undefined ? {} : { content } })
          : await api<void>(url, { method: 'DELETE' })
      if (!same()) return true
      flushSync(() => setAnswered((all) => [...all, item.id]))
      if (items.some((other) => other.id !== item.id)) heading.current?.focus()
      else onEmptied()
      if (reply) onSent(reply)
      else toast(t('conversations.suggest.dismissed'))
      list.reload()
      return true
    } catch (e) {
      if (!same()) return true
      const gone = e instanceof ApiError && e.code === 'conversation_not_found'
      const kept = action === 'send' && content !== undefined ? { ...item, content } : item
      setFailure({ item: kept, name, error: errorText(e), gone, after: list.reads() })
      list.reload()
      return false
    }
  }

  const usedUp =
    failure !== null &&
    !failure.gone &&
    list.read > failure.after &&
    !list.items.some((item) => item.id === failure.item.id)

  const fold = items.length > 0 && (
    <h2 className="ui-chat-suggest-title">
      <Button
        ref={heading}
        size="sm"
        variant="ghost"
        icon={open ? 'chevron-down' : 'chevron-end'}
        aria-expanded={open}
        aria-controls={body}
        onClick={() => setOpen(!open)}
      >
        {t('conversations.suggest.titleCount', { count: items.length })}
      </Button>
    </h2>
  )

  return (
    <>
      <VisuallyHidden status>
        {items.length > 0 ? t('conversations.suggest.waiting', { count: items.length }) : ''}
      </VisuallyHidden>
      {low && slot && createPortal(fold, slot)}
      {(items.length > 0 || failure || list.error) && (
        <section
          className="ui-chat-suggest-tray"
          hidden={low && !open && !failure && !list.error}
          aria-label={t('conversations.suggest.title')}
        >
          {!low && fold}
          {list.error && <Notice tone="danger">{list.error}</Notice>}
          {failure && (
            <Notice
              tone="danger"
              action={
                <Button
                  size="sm"
                  onClick={() => {
                    setFailure(null)
                    if (items.length > 0) heading.current?.focus()
                    else onEmptied()
                  }}
                >
                  {t('conversations.suggest.close')}
                </Button>
              }
            >
              <p>{failure.gone ? t('conversations.suggest.gone', { name: failure.name }) : failure.error}</p>
              {usedUp && (
                <>
                  <p>{t('conversations.suggest.uncertain', { name: failure.name })}</p>
                  <p className="ui-chat-suggest-text" dir="auto">
                    {showHidden(failure.item.content)}
                  </p>
                </>
              )}
            </Notice>
          )}
          {items.length > 0 && (
            <div id={body} hidden={!open} className="ui-chat-suggest-body">
              {!ready && (
                <Notice
                  tone="warning"
                  action={
                    <Button size="sm" onClick={onUnknown}>
                      {t('app.tryAgain')}
                    </Button>
                  }
                >
                  {t('conversations.suggest.unsure')}
                </Notice>
              )}
              <p className="ui-chat-suggest-note">
                {t(archived ? 'conversations.suggest.archived' : 'conversations.suggest.lead')}
              </p>
              <ul className="ui-chat-suggest-list">
                {items.map((item, i) => (
                  <Suggested
                    key={item.id}
                    item={item}
                    number={i + 1}
                    name={nameOf(item.author)}
                    archived={archived}
                    ready={ready}
                    act={act}
                  />
                ))}
              </ul>
            </div>
          )}
        </section>
      )}
    </>
  )
}

function Suggested({
  item,
  number,
  name,
  archived,
  ready,
  act,
}: {
  item: ConversationSuggestion
  number: number
  name: string | undefined
  archived: boolean
  ready: boolean
  act: (item: ConversationSuggestion, name: string, action: 'send' | 'dismiss', content?: string) => Promise<boolean>
}) {
  const t = useT()
  const [draft, setDraft] = useState<string | null>(null)
  const [busy, setBusy] = useState<'send' | 'dismiss' | null>(null)
  const [refusal, setRefusal] = useState<string | null>(null)
  const working = useRef(false)
  const box = useRef<HTMLTextAreaElement>(null)
  const editButton = useRef<HTMLButtonElement>(null)
  const editing = draft !== null
  const wasEditing = useRef(false)
  useEffect(() => {
    if (editing) box.current?.focus()
    else if (wasEditing.current) editButton.current?.focus()
    wasEditing.current = editing
  }, [editing])
  const shownName = name ?? t('conversations.share.unknownAuthor')
  const shown = showHidden(item.content)
  const run = async (action: 'send' | 'dismiss') => {
    if (working.current || !ready) return
    if (action === 'send') {
      const content = draft ?? item.content
      if (noteText(content) !== null) return setRefusal(t('conversations.suggest.note'))
      if (tooLong(content)) return setRefusal(t('conversations.suggest.tooLong'))
    }
    working.current = true
    setBusy(action)
    setRefusal(null)
    await act(item, shownName, action, action === 'send' && draft !== null ? draft : undefined)
    working.current = false
    setBusy(null)
  }
  const cancel = () => {
    setDraft(null)
    setRefusal(null)
  }
  const mayUse = ready && !archived && name !== undefined
  const label = { number, name: shownName, text: excerpt(item.content) }
  return (
    <li className="ui-chat-suggest-item">
      <div className="ui-chat-author">
        <Avatar size="sm" name={shownName} decorative />
        <span>{t('conversations.suggest.by', { name: shownName })}</span>
      </div>
      {editing ? (
        <Field label={t('conversations.suggest.editing', { name: shownName })} error={refusal}>
          <Textarea
            ref={box}
            rows={3}
            className="ui-chat-suggest-input"
            dir="auto"
            value={draft}
            onChange={(e) => {
              setDraft(e.target.value)
              setRefusal(null)
            }}
            onKeyDown={(e) => {
              if (e.key !== 'Escape' || e.nativeEvent.isComposing) return
              e.stopPropagation()
              cancel()
            }}
          />
        </Field>
      ) : (
        <>
          <p className="ui-chat-suggest-text" dir="auto">
            {shown}
          </p>
          {shown !== item.content && <p className="ui-chat-suggest-note">{t('conversations.suggest.hidden')}</p>}
          {refusal && <Notice tone="danger">{refusal}</Notice>}
        </>
      )}
      <div className="ui-chat-suggest-actions">
        {!archived && (
          <Button
            size="sm"
            variant="primary"
            icon="send"
            loading={busy === 'send'}
            disabled={busy === 'dismiss' || !mayUse || (editing && !draft.trim())}
            aria-label={t('conversations.suggest.sendOf', label)}
            onClick={() => run('send')}
          >
            {t('conversations.suggest.send')}
          </Button>
        )}
        {editing ? (
          <Button size="sm" disabled={busy !== null} onClick={cancel}>
            {t('common.cancel')}
          </Button>
        ) : (
          <>
            {!archived && (
              <Button
                ref={editButton}
                size="sm"
                disabled={busy !== null || !mayUse}
                aria-label={t('conversations.suggest.editOf', label)}
                onClick={() => {
                  setRefusal(null)
                  setDraft(shown)
                }}
              >
                {t('conversations.suggest.edit')}
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              loading={busy === 'dismiss'}
              disabled={busy === 'send' || !ready}
              aria-label={t('conversations.suggest.dismissOf', label)}
              onClick={() => run('dismiss')}
            >
              {t('conversations.suggest.dismiss')}
            </Button>
          </>
        )}
      </div>
    </li>
  )
}
