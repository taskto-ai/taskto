import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { createPortal, flushSync } from 'react-dom'
import { ApiError, api, errorText } from '../api'
import type { ConversationSuggestion } from '../api.gen'
import { useT } from '../i18n'
import { LOW, useMediaQuery } from '../media'
import type { MentionPerson } from '../mentions'
import { sameLogin } from '../session'
import { Avatar } from '../ui/Avatar'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { noteText } from './agentMention'
import { excerpt, type SuggestionList, showHidden, tooLong, useLineFocus } from './suggestions'
import './Suggestions.css'
import { waitingChanged } from '../waiting/useWaiting'

type Failure = { item: ConversationSuggestion; name: string; error: string; gone: boolean; after: number }

type Act = (item: ConversationSuggestion, name: string, action: 'send' | 'dismiss', content?: string) => Promise<void>

export function SuggestionTray({
  base,
  list,
  people,
  archived,
  ready,
  slot,
  onSent,
  onUnknown,
  onGone,
}: {
  base: string
  list: SuggestionList
  people: MentionPerson[]
  archived: boolean
  ready: boolean
  slot: HTMLElement | null
  onSent: () => void
  onUnknown: () => void
  onGone: () => void
}) {
  const t = useT()
  const low = useMediaQuery(LOW)
  const [open, setOpen] = useState(false)
  const [drafts, setDrafts] = useState<Record<number, string | undefined>>({})
  const [answered, setAnswered] = useState<number[]>([])
  const [failure, setFailure] = useState<Failure | null>(null)
  const region = useRef<HTMLDivElement>(null)
  const items = list.items.filter((item) => !answered.includes(item.id))
  const left = useRef(0)
  left.current = items.length
  const nameOf = (id: number) => people.find((p) => p.id === id)?.name
  const unknown = items
    .filter((item) => nameOf(item.author) === undefined)
    .map((item) => item.id)
    .join()
  const askNames = useEffectEvent(onUnknown)
  useEffect(() => {
    if (unknown) askNames()
  }, [unknown])
  useEffect(() => {
    if (open && document.activeElement === document.body) region.current?.focus()
  })
  const line = items.length > 0 || failure !== null || list.error !== null
  const button = useLineFocus(open, onGone)

  const act: Act = async (item, name, action, content) => {
    const same = sameLogin()
    const url = `${base}/suggestions/${item.id}`
    setFailure(null)
    try {
      if (action === 'send')
        await api(`${url}/send`, { method: 'POST', body: content === undefined ? {} : { content } })
      else await api<void>(url, { method: 'DELETE' })
      if (!same()) return
      flushSync(() => setAnswered((all) => [...all, item.id]))
      if (left.current > 0) region.current?.focus()
      else setOpen(false)
      if (action === 'send') onSent()
      else toast(t('conversations.suggest.dismissed'))
    } catch (e) {
      if (!same()) return
      const gone = e instanceof ApiError && e.code === 'conversation_not_found'
      const kept = content === undefined ? item : { ...item, content }
      setFailure({ item: kept, name, error: errorText(e), gone, after: list.reads() })
    }
    list.reload()
    waitingChanged()
  }

  const usedUp =
    failure !== null &&
    !failure.gone &&
    list.read > failure.after &&
    !list.items.some((item) => item.id === failure.item.id)
  const again = (reload: () => void) => (
    <Button size="sm" onClick={reload}>
      {t('app.tryAgain')}
    </Button>
  )
  const row = line && (
    <div className="ui-chat-suggest-line">
      <span className="ui-chat-suggest-note">
        {items.length > 0
          ? t('conversations.suggest.waiting', { count: items.length })
          : t('conversations.suggest.problem')}
      </span>
      <Button ref={button} size="sm" onClick={() => setOpen(true)}>
        {t('conversations.suggest.review')}
      </Button>
    </div>
  )

  return (
    <>
      <VisuallyHidden status>
        {items.length > 0 ? t('conversations.suggest.waiting', { count: items.length }) : ''}
      </VisuallyHidden>
      {low && slot ? createPortal(row, slot) : row}
      <Dialog
        open={open}
        onClose={() => setOpen(false)}
        title={t('conversations.suggest.title')}
        description={t(archived ? 'conversations.suggest.archived' : 'conversations.suggest.lead')}
        actions={<Button onClick={() => setOpen(false)}>{t('conversations.suggest.close')}</Button>}
      >
        <div ref={region} tabIndex={-1} data-autofocus className="ui-chat-suggest-region">
          {!archived && <p className="ui-chat-suggest-note">{t('conversations.suggest.mentions')}</p>}
          {!ready && (
            <Notice tone="warning" action={again(onUnknown)}>
              {t('conversations.suggest.unsure')}
            </Notice>
          )}
          {list.error && (
            <Notice tone="danger" action={again(list.reload)}>
              {list.error}
            </Notice>
          )}
          {failure && (
            <Notice
              tone="danger"
              action={
                <Button size="sm" onClick={() => setFailure(null)}>
                  {t('conversations.suggest.clear')}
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
          {items.length > 0 ? (
            <ul className="ui-chat-suggest-list">
              {items.map((item, i) => (
                <Suggested
                  key={item.id}
                  item={item}
                  number={i + 1}
                  name={nameOf(item.author)}
                  archived={archived}
                  ready={ready}
                  draft={drafts[item.id]}
                  setDraft={(text) => setDrafts((all) => ({ ...all, [item.id]: text }))}
                  act={act}
                />
              ))}
            </ul>
          ) : (
            <p className="ui-chat-suggest-note">{t('conversations.suggest.none')}</p>
          )}
        </div>
      </Dialog>
    </>
  )
}

function Suggested({
  item,
  number,
  name,
  archived,
  ready,
  draft,
  setDraft,
  act,
}: {
  item: ConversationSuggestion
  number: number
  name: string | undefined
  archived: boolean
  ready: boolean
  draft: string | undefined
  setDraft: (text: string | undefined) => void
  act: Act
}) {
  const t = useT()
  const [busy, setBusy] = useState<'send' | 'dismiss' | null>(null)
  const [refusal, setRefusal] = useState<string | null>(null)
  const working = useRef(false)
  const box = useRef<HTMLTextAreaElement>(null)
  const editButton = useRef<HTMLButtonElement>(null)
  const dismissButton = useRef<HTMLButtonElement>(null)
  const editing = draft !== undefined
  const wasEditing = useRef(editing)
  useEffect(() => {
    if (editing && !wasEditing.current) box.current?.focus()
    if (!editing && wasEditing.current) (editButton.current ?? dismissButton.current)?.focus()
    wasEditing.current = editing
  }, [editing])
  const shownName = name ?? t('conversations.share.unknownAuthor')
  const content = draft ?? item.content
  const shown = showHidden(content)
  const run = async (action: 'send' | 'dismiss') => {
    if (working.current || !ready) return
    if (action === 'send') {
      if (noteText(content) !== null) return setRefusal(t('conversations.suggest.note'))
      if (tooLong(content)) return setRefusal(t('conversations.suggest.tooLong'))
    }
    working.current = true
    setBusy(action)
    setRefusal(null)
    await act(item, shownName, action, action === 'send' ? draft : undefined)
    working.current = false
    setBusy(null)
  }
  const mayUse = ready && !archived && name !== undefined
  const label = { number, name: shownName, text: excerpt(content) }
  return (
    <li className="ui-chat-suggest-item">
      <div className="ui-chat-author">
        <Avatar size="sm" name={shownName} decorative />
        <span>{t('conversations.suggest.by', { name: shownName })}</span>
      </div>
      {editing && (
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
          />
        </Field>
      )}
      {(!editing || shown !== content) && (
        <p className="ui-chat-suggest-text" dir="auto">
          {shown}
        </p>
      )}
      {shown !== content && <p className="ui-chat-suggest-note">{t('conversations.suggest.hidden')}</p>}
      {!editing && refusal && <Notice tone="danger">{refusal}</Notice>}
      <div className="ui-chat-suggest-actions">
        {!archived && (
          <Button
            size="sm"
            variant="primary"
            icon="arrow-up"
            loading={busy === 'send'}
            disabled={busy === 'dismiss' || !mayUse || !content.trim()}
            aria-label={t('conversations.suggest.sendOf', label)}
            onClick={() => run('send')}
          >
            {t('conversations.suggest.send')}
          </Button>
        )}
        {!archived && !editing && (
          <Button
            ref={editButton}
            size="sm"
            disabled={busy !== null || !mayUse}
            aria-label={t('conversations.suggest.editOf', label)}
            onClick={() => {
              setRefusal(null)
              setDraft(item.content)
            }}
          >
            {t('conversations.suggest.edit')}
          </Button>
        )}
        {editing ? (
          <Button
            size="sm"
            disabled={busy !== null}
            onClick={() => {
              setDraft(undefined)
              setRefusal(null)
            }}
          >
            {t('common.cancel')}
          </Button>
        ) : (
          <Button
            ref={dismissButton}
            size="sm"
            variant="ghost"
            loading={busy === 'dismiss'}
            disabled={busy === 'send' || !ready}
            aria-label={t('conversations.suggest.dismissOf', label)}
            onClick={() => run('dismiss')}
          >
            {t('conversations.suggest.dismiss')}
          </Button>
        )}
      </div>
    </li>
  )
}
