import {
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
  useEffect,
  useEffectEvent,
  useId,
  useRef,
  useState,
} from 'react'
import { api, errorText, type LinkSkip, type SendReply } from '../api'
import { browserLocale, useT } from '../i18n'
import { type MentionPerson, mentionOf } from '../mentions'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { Tooltip } from '../ui/Tooltip'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, writeDraft } from '../uiState'
import { AttachButton, AttachChips, type Attachments } from './Attach'
import { type AgentChoice, agentToken, leadingAgent, matchingAgents, mentionQuery } from './agentMention'
import { useDictation } from './Dictation'

function requestId(): string {
  return globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
}

type WhenBusy = 'steer' | 'follow_up'

type Mode = 'message' | 'note'

export function Composer({
  workspace,
  base,
  archived,
  unreadable = false,
  running,
  onSent,
  agents = [],
  people = [],
  canNote = true,
  onSwitching,
  attachments,
  children,
}: {
  workspace: number
  base: string
  archived: boolean
  unreadable?: boolean
  running: boolean
  onSent: () => void
  agents?: AgentChoice[]
  people?: MentionPerson[]
  canNote?: boolean
  onSwitching?: () => () => void
  attachments?: Attachments
  children?: ReactNode
}) {
  const t = useT()
  const id = useId()
  const off = archived || unreadable
  const messageKey = draftKey('message', base)
  const noteKey = draftKey('note', base)
  const [drafts, setDrafts] = useState<Record<Mode, string>>(() => ({
    message: readDraft(messageKey) ?? '',
    note: readDraft(noteKey) ?? '',
  }))
  const [mode, setMode] = useState<Mode>(() =>
    canNote && readDraft(noteKey)?.trim() && !readDraft(messageKey)?.trim() ? 'note' : 'message',
  )
  const noting = mode === 'note'
  const text = drafts[mode]
  const setText = (next: string | ((current: string) => string)) =>
    setDrafts((all) => ({
      ...all,
      [mode]: typeof next === 'function' ? next(all[mode]) : next,
    }))
  const keepDrafts = useEffectEvent((all: Record<Mode, string>) => {
    writeDraft(messageKey, all.message.trim() ? all.message : null)
    writeDraft(noteKey, all.note.trim() ? all.note : null)
  })
  useEffect(() => keepDrafts(drafts), [drafts])
  const [busy, setBusy] = useState(false)
  const [stopping, setStopping] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [skipped, setSkipped] = useState<{
    base: string
    items: LinkSkip[]
  } | null>(null)
  const [notNotified, setNotNotified] = useState<{
    base: string
    count: number
  } | null>(null)
  const pendingId = useRef<string | null>(null)
  const box = useRef<HTMLTextAreaElement>(null)
  const [dismissed, setDismissed] = useState<string | null>(null)
  const [active, setActive] = useState(0)
  const query = mentionQuery(text)
  const matches = query === null || dismissed === text || off ? [] : matchingAgents(agents, query)
  const menuOpen = matches.length > 0
  const current = Math.min(active, Math.max(matches.length - 1, 0))
  const optionId = (n: number) => `${id}-agent-${n}`
  useEffect(() => {
    if (menuOpen) document.getElementById(`${id}-agent-${current}`)?.scrollIntoView?.({ block: 'nearest' })
  }, [menuOpen, current, id])
  const chooseAgent = (choice: AgentChoice) => {
    setText(`${agentToken(choice)} `)
    setActive(0)
    pendingId.current = null
    box.current?.focus()
  }

  const insert = (spoken: string) => {
    const el = box.current
    setText((current) => {
      const start = el ? Math.min(el.selectionStart, current.length) : current.length
      const end = el ? Math.min(el.selectionEnd, current.length) : current.length
      const before = current.slice(0, start)
      const after = current.slice(end)
      const pad = (s: string, re: RegExp) => (s && !re.test(s) ? ' ' : '')
      return before + pad(before, /\s$/) + spoken + pad(after, /^\s/) + after
    })
    pendingId.current = null
    el?.focus()
  }
  const dictation = useDictation({ workspace, disabled: off, onText: insert })

  const sentFiles = noting ? [] : (attachments?.refs ?? [])
  const waiting = !noting && Boolean(attachments?.blocking)
  const attachmentVersion = attachments?.version
  useEffect(() => {
    if (attachmentVersion !== undefined) pendingId.current = null
  }, [attachmentVersion])

  const send = async (whenBusy?: WhenBusy) => {
    const content = text.trim()
    const files = sentFiles
    if ((!content && files.length === 0) || busy || waiting) return
    const draft = text
    const sentAs = mode
    pendingId.current ??= requestId()
    const readBack = !noting && leadingAgent(content) ? onSwitching?.() : undefined
    setBusy(true)
    attachments?.freeze(true)
    setError(null)
    setSkipped(null)
    setNotNotified(null)
    try {
      if (noting) {
        await api(`${base}/notes`, {
          method: 'POST',
          body: { content, request_id: pendingId.current },
        })
      } else {
        const body = {
          content,
          request_id: pendingId.current,
          browser_locale: browserLocale(),
          ...(files.length > 0 ? { attachments: files } : {}),
          ...(whenBusy ? { when_busy: whenBusy } : {}),
        }
        const reply = await api<SendReply>(`${base}/messages`, {
          method: 'POST',
          body,
        })
        if (reply?.not_notified?.length) setNotNotified({ base, count: reply.not_notified.length })
        if (reply?.model) (readBack ?? onSwitching?.())?.()
        if (reply?.skipped?.length) setSkipped({ base, items: reply.skipped })
      }
      pendingId.current = null
      setDrafts((all) => (all[sentAs] === draft ? { ...all, [sentAs]: '' } : all))
      if (sentAs === 'message') attachments?.clear(files)
      onSent()
    } catch (err) {
      readBack?.()
      setError(errorText(err))
    } finally {
      setBusy(false)
      attachments?.freeze(false)
    }
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    send(running && !noting ? 'steer' : undefined)
  }
  const keyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (menuOpen && !e.nativeEvent.isComposing) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault()
        setActive((current + (e.key === 'ArrowDown' ? 1 : matches.length - 1)) % matches.length)
        return
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault()
        chooseAgent(matches[current])
        return
      }
      if (e.key === 'Escape') {
        e.preventDefault()
        setDismissed(text)
        return
      }
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      send(running && !noting ? 'steer' : undefined)
    }
  }
  const stop = async () => {
    setStopping(true)
    setError(null)
    try {
      await api(`${base}/stop`, { method: 'POST', body: {} })
    } catch (err) {
      setError(errorText(err))
    } finally {
      setStopping(false)
    }
  }
  const empty = !text.trim() && sentFiles.length === 0
  const steering = running && !noting
  const hint = unreadable
    ? t('conversations.composer.unreadable')
    : archived
      ? t('conversations.composer.archived')
      : noting
        ? t('conversations.note.hint')
        : running
          ? t('conversations.composer.workingHint')
          : null
  const sendLabel = noting
    ? t('conversations.note.send')
    : running
      ? t('conversations.composer.steer')
      : t('conversations.composer.send')

  return (
    <form className="ui-chat-composer" onSubmit={submit}>
      <div className="ui-chat-composer-column">
        {hint && (
          <p className="ui-chat-composer-hint" id={`${id}-hint`}>
            {hint}
          </p>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
        {skipped?.base === base && <SkippedLinks items={skipped.items} />}
        {notNotified?.base === base && (
          <Notice tone="warning">{t('conversations.notNotified', { count: notNotified.count })}</Notice>
        )}
        {dictation.message}
        <div
          className="ui-chat-box"
          data-disabled={off || undefined}
          data-mode={mode}
          {...(attachments && !noting && !off ? attachments.dropProps : {})}
        >
          <VisuallyHidden>
            <label htmlFor={id}>{t('conversations.composer.message')}</label>
          </VisuallyHidden>
          <Textarea
            id={id}
            ref={box}
            rows={2}
            className="ui-chat-input"
            value={text}
            placeholder={
              noting
                ? t('conversations.note.placeholder')
                : running
                  ? t('conversations.composer.steerPlaceholder')
                  : t('conversations.composer.placeholder')
            }
            onChange={(e) => {
              setText(e.target.value)
              setDismissed(null)
              setActive(0)
              pendingId.current = null
            }}
            onKeyDown={keyDown}
            {...(attachments && !noting ? attachments.pasteProps : {})}
            disabled={off}
            aria-describedby={hint ? `${id}-hint` : undefined}
            {...(agents.length > 0
              ? {
                  role: 'combobox',
                  'aria-autocomplete': 'list' as const,
                  'aria-expanded': menuOpen,
                  'aria-controls': menuOpen ? `${id}-agents` : undefined,
                  'aria-activedescendant': menuOpen ? optionId(current) : undefined,
                }
              : {})}
          />
          {menuOpen && (
            <div
              className="ui-chat-agents"
              id={`${id}-agents`}
              role="listbox"
              aria-label={t('conversations.mentionAgent')}
            >
              {matches.map((choice, n) => (
                <div
                  key={`${choice.ref.provider} ${choice.ref.model_id}`}
                  id={optionId(n)}
                  role="option"
                  tabIndex={-1}
                  aria-selected={n === current}
                  className="ui-chat-agent"
                  data-active={n === current || undefined}
                  onMouseDown={(e) => e.preventDefault()}
                  onPointerUp={() => chooseAgent(choice)}
                >
                  {choice.menu}
                </div>
              ))}
            </div>
          )}
          {attachments && !noting && <AttachChips attachments={attachments} />}
          <div className="ui-chat-toolbar">
            {!off && canNote && (
              <IconButton
                size="sm"
                icon="sticky"
                label={t('conversations.note.modeNote')}
                aria-pressed={noting}
                onClick={() => {
                  setMode(noting ? 'message' : 'note')
                  pendingId.current = null
                }}
              />
            )}
            {!noting && people.length > 0 && (
              <Menu align="start">
                <MenuButton size="sm" icon="at" label={t('boards.mention')} disabled={off || busy} />
                <MenuList>
                  {people.map((person) => (
                    <MenuItem
                      key={person.id}
                      onSelect={() => {
                        const el = box.current
                        const start = el?.selectionStart ?? text.length
                        const end = el?.selectionEnd ?? start
                        const before = text.slice(0, start)
                        const token = `${before && !/\s$/.test(before) ? ' ' : ''}${mentionOf(person)} `
                        setText(before + token + text.slice(end))
                        pendingId.current = null
                        requestAnimationFrame(() => {
                          el?.focus()
                          el?.setSelectionRange(before.length + token.length, before.length + token.length)
                        })
                      }}
                    >
                      {person.name}
                    </MenuItem>
                  ))}
                </MenuList>
              </Menu>
            )}
            {attachments && !noting && <AttachButton attachments={attachments} off={off || busy} />}
            {children}
            <div className="ui-chat-toolbar-end">
              {steering && !off && (
                <Tooltip content={t('conversations.composer.queueTitle')}>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={busy || empty || waiting}
                    onClick={() => send('follow_up')}
                  >
                    {t('conversations.composer.queue')}
                  </Button>
                </Tooltip>
              )}
              {running && (
                <IconButton icon="stop" label={t('conversations.composer.stop')} onClick={stop} disabled={stopping} />
              )}
              {dictation.controls}
              <Tooltip content={steering ? t('conversations.composer.steerTitle') : sendLabel} describes={steering}>
                <Button
                  type="submit"
                  variant="primary"
                  icon="send"
                  className="ui-chat-send"
                  disabled={off || busy || empty || waiting}
                  aria-label={sendLabel}
                />
              </Tooltip>
            </div>
          </div>
        </div>
      </div>
    </form>
  )
}

const SKIP_REASONS = ['unavailable', 'too_large'] as const

const reasonOf = (reason: string) => (reason === 'too_large' ? 'too_large' : 'unavailable')

function SkippedLinks({ items }: { items: LinkSkip[] }) {
  const t = useT()
  return (
    <>
      {SKIP_REASONS.map((reason) => {
        const ids = items.filter((item) => reasonOf(item.reason) === reason).map((item) => `#${item.conversation}`)
        return ids.length > 0 ? (
          <Notice key={reason} tone="warning">
            {t(`conversations.linkSkipped.${reason}`, { ids: ids.join(', ') })}
          </Notice>
        ) : null
      })}
    </>
  )
}
