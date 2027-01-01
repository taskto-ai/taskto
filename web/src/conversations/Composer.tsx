import {
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
  useEffect,
  useEffectEvent,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { ApiError, api, type LinkSkip, type Member, ws } from '../api'
import { useRequestError } from '../connection'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import type { MentionPerson } from '../mentions'
import { usePlacePath } from '../router'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { IconButton } from '../ui/IconButton'
import { keyboardHint } from '../ui/keyboardHint'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import { Tooltip } from '../ui/Tooltip'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, readDraftJson, writeDraft } from '../uiState'
import { AttachButton, AttachChips, type Attachments } from './Attach'
import { type AgentChoice, agentHead, headLength, leadingAgent, noteText } from './agentMention'
import { type ChildAccount, childAccountTitle } from './Children'
import { ChipMirror } from './ChipMirror'
import { type Chip, chipView, editThroughChips, withoutChip } from './chips'
import { takeCitation } from './citation'
import { useCredentialPaste } from './credentialPaste'
import { useDictation } from './Dictation'
import { DictationAnnouncer, DictationKeys, DictationPanel } from './DictationPanel'
import { MentionMenu, optionId } from './MentionMenu'
import {
  activeMention,
  currentConversation,
  MENTION_KINDS,
  type MentionItem,
  mentionItems,
  withAt,
  withMention,
} from './mentionSearch'
import { NotNotifiedNotice } from './NotNotifiedNotice'
import { requestId, sendMessage, type WhenBusy } from './sendMessage'
import { useCardPicker } from './useCardPicker'
import { useMentionSearch } from './useMentionSearch'
import { useRecentFiles } from './useRecentFiles'
import { type SkillContext, useSkillPicker } from './useSkillPicker'
import { VoiceLevel } from './voiceLevel'

type Mode = 'message' | 'note'

type PendingNote = { draft: string; id: string }

export function Composer({
  workspace,
  base,
  archived,
  archivedBy,
  archivedAction,
  unreadable = false,
  running,
  asking,
  onSent,
  sendFirstMessage,
  held = false,
  local,
  agents = [],
  skillContext,
  people = [],
  sharingOwner,
  canNote = true,
  canDelegate = false,
  restoreDelegate = false,
  childAccounts = [],
  reloadChildAccounts,
  onSendFailed,
  onSwitching,
  meter,
  attachments,
  autoFocus = false,
  fill,
  voice,
  children,
}: {
  workspace: number
  base: string
  archived?: boolean
  archivedBy?: string
  archivedAction?: ReactNode
  unreadable?: boolean
  running?: boolean
  asking?: boolean
  onSent: (noted?: boolean) => void
  held?: boolean
  local?: { count: number; chips?: (busy: boolean) => ReactNode }
  sendFirstMessage?: (content: string, id: string, delegate?: boolean) => ReturnType<typeof sendMessage>
  agents?: AgentChoice[]
  skillContext?: SkillContext
  people?: MentionPerson[]
  sharingOwner?: number
  canNote?: boolean
  canDelegate?: boolean
  restoreDelegate?: boolean
  childAccounts?: ChildAccount[]
  reloadChildAccounts?: () => void
  onSendFailed?: () => void
  onSwitching?: () => () => void
  meter?: ReactNode
  attachments?: Attachments
  autoFocus?: boolean
  fill?: { text: string; n: number }
  voice?: ReactNode
  children?: ReactNode
}) {
  const t = useT()
  const format = useFormat()
  const id = useId()
  const off = archived || unreadable
  const messageKey = local ? null : draftKey('message', base)
  const noteKey = local ? null : draftKey('note', base)
  const shortcutKey = local ? null : draftKey('note', base, 'shortcut')
  const messageDraft = () => readDraft(shortcutKey) ?? readDraft(messageKey) ?? ''
  const [drafts, setDrafts] = useState<Record<Mode, string>>(() => ({
    message: messageDraft(),
    note: readDraft(noteKey) ?? '',
  }))
  const [mode, setMode] = useState<Mode>(() =>
    canNote && readDraft(noteKey)?.trim() && !messageDraft().trim() ? 'note' : 'message',
  )
  const [allowChildren, setAllowChildren] = useState(restoreDelegate)
  const delegate = canDelegate && allowChildren && !running
  const [pickedAccount, setPickedAccount] = useState('')
  const codingAccount = delegate && childAccounts.some((a) => a.account === pickedAccount) ? pickedAccount : undefined
  const text = drafts[mode]
  const shortcut = mode === 'message' ? noteText(text) : null
  const noting = mode === 'note' || shortcut !== null
  const noteBlocked = noting && (!canNote || Boolean(sendFirstMessage))
  const content = shortcut ?? text.trim()
  const setText = (next: string | ((current: string) => string)) =>
    setDrafts((all) => ({
      ...all,
      [mode]: typeof next === 'function' ? next(all[mode]) : next,
    }))
  const keepDrafts = useEffectEvent((all: Record<Mode, string>) => {
    const prefixed = noteText(all.message) !== null
    writeDraft(shortcutKey, prefixed ? all.message : null)
    writeDraft(messageKey, !prefixed && all.message.trim() ? all.message : null)
    writeDraft(noteKey, all.note.trim() ? all.note : null)
  })
  useEffect(() => keepDrafts(drafts), [drafts])
  const [busy, setBusy] = useState(false)
  const readOnly = Boolean(sendFirstMessage && busy)
  const paste = useCredentialPaste(workspace, base, mode, text, Boolean(off || readOnly))
  const sending = useRef(false)
  const [stopping, setStopping] = useState(false)
  const [error, setError, clearError] = useRequestError()
  const [skipped, setSkipped] = useState<{
    base: string
    items: LinkSkip[]
  } | null>(null)
  const [notNotified, setNotNotified] = useState<{
    base: string
    ids: number[]
  } | null>(null)
  const pendingId = useRef<string | null>(null)
  const notePendingKey = local ? null : draftKey('note', base, 'pending', mode)
  const pendingNotes = useRef<Partial<Record<Mode, PendingNote>>>({})
  useEffect(() => {
    const pending = pendingNotes.current[mode] ?? readDraftJson<PendingNote>(notePendingKey)
    if (pending && pending.draft !== text) {
      delete pendingNotes.current[mode]
      if (readDraftJson<PendingNote>(notePendingKey)?.id === pending.id) writeDraft(notePendingKey, null)
    }
  }, [mode, notePendingKey, text])
  const box = useRef<HTMLTextAreaElement>(null)
  const lead = mode === 'note' ? null : agentHead(text)
  const shift = mode === 'note' ? 0 : headLength(text)
  const shown = text.slice(shift)
  const chips = chipView(shown, noting ? null : workspace)
  const mirror = useRef<HTMLDivElement>(null)
  const [removed, setRemoved] = useState<Chip | null>(null)
  const chipName = (chip: Chip) =>
    t(chip.kind === 'card' ? 'conversations.composer.chipCard' : 'conversations.composer.chipDocument', {
      title: chip.label,
    })
  const [dismissed, setDismissed] = useState<string | null>(null)
  const [active, setActive] = useState<number | null>(null)
  const [caret, setCaret] = useState<number | null>(null)
  const cursor = noting || off || caret === null || dismissed === text ? null : Math.min(caret, text.length)
  const mention = cursor === null ? null : activeMention(text, cursor)
  const picker = useSkillPicker(workspace, base, text, cursor, skillContext)
  const cards = useCardPicker(workspace, text, cursor)
  const recent = useRecentFiles(workspace, mention?.query === '')
  const found = useMentionSearch(workspace, mention?.query ?? '', mention !== null)
  const invite = sharingOwner !== undefined && !!mention?.query && !text.trimStart().startsWith('//')
  const directory = useLoad(async () => {
    if (!invite) return
    const same = sameLogin()
    const { members } = await api<{ members: Member[] }>(`${ws(workspace)}/members`)
    return { base, same, members }
  }, [invite, base, workspace])
  const candidates =
    invite && directory.data?.base === base && directory.data.same()
      ? directory.data.members.filter((m) => !m.disabled && m.id !== sharingOwner && !people.some((p) => p.id === m.id))
      : []
  const matches = mention
    ? [
        ...mentionItems({
          workspace,
          mention,
          agents,
          people: [...people, ...candidates],
          documents: found.documents,
          conversations: found.conversations,
          exclude: currentConversation(base),
          untitled: t('conversations.mentionUntitled'),
        }),
        ...recent,
      ].sort((a, b) => MENTION_KINDS.indexOf(a.kind) - MENTION_KINDS.indexOf(b.kind))
    : picker.active
      ? picker.items
      : cards.items
  const picking = picker.active ?? cards.active
  const note = picker.failed
    ? t('conversations.composer.skillsFailed')
    : picker.none
      ? t('conversations.composer.noSkills')
      : cards.state === 'failed'
        ? t('conversations.composer.cardsFailed')
        : cards.state === 'prompt'
          ? t('conversations.composer.cardPrompt')
          : cards.state === 'none'
            ? t('conversations.composer.noCards')
            : null
  const menuLabel = picker.active
    ? t('conversations.mentionGroup.skill')
    : cards.active
      ? t('conversations.mentionGroup.card')
      : t('conversations.mentionMenu')
  for (const match of matches) {
    if (match.kind === 'person' && candidates.some((m) => match.key === `person:${m.id}`)) {
      match.detail = t('conversations.share.inviteHint')
    }
  }
  const listed = matches.length > 0
  const menuOpen = listed || note !== null
  const current = Math.min(active ?? 0, Math.max(matches.length - 1, 0))
  useEffect(() => {
    if (listed) document.getElementById(optionId(id, current))?.scrollIntoView?.({ block: 'nearest' })
  }, [listed, current, id])
  const selection = useRef<{ at: number; next: string } | null>(null)
  const placeCaret = (at: number, next: string) => {
    selection.current = { at, next }
    setCaret(at)
  }
  useLayoutEffect(() => {
    const pending = selection.current
    selection.current = null
    if (!pending || pending.next !== text) return
    const local = chips.toDisplay(Math.max(pending.at - shift, 0))
    box.current?.setSelectionRange(local, local)
    box.current?.focus()
  })
  const settle = (el: HTMLTextAreaElement) => {
    const [start, end] = chips.snap(el.selectionStart, el.selectionEnd)
    if (start !== el.selectionStart || end !== el.selectionEnd) el.setSelectionRange(start, end, el.selectionDirection)
    return start
  }
  const beforeEdit = useRef<[number, number] | null>(null)
  useEffect(() => {
    const el = box.current
    if (!el) return
    const remember = () => {
      beforeEdit.current = [el.selectionStart, el.selectionEnd]
    }
    el.addEventListener('beforeinput', remember)
    return () => el.removeEventListener('beforeinput', remember)
  }, [])
  useLayoutEffect(() => {
    if (mirror.current && box.current) mirror.current.scrollTop = box.current.scrollTop
  })
  const dropAgent = () => {
    setText((current) => current.slice(noting ? 0 : headLength(current)))
    pendingId.current = null
    placeCaret(0, shown)
  }
  const chooseMention = async (item: MentionItem) => {
    const range = mention ?? picker.active ?? cards.active
    if (!range) return
    if (item.kind === 'skill') {
      const valid = await picker.verify(item)
      if (valid === undefined) return
      if (!valid) {
        setDismissed(text)
        toast({ message: t('conversations.composer.skillUnavailable'), tone: 'danger' })
        return
      }
    }
    const next = withMention(text, range, item.token)
    setText(next.text)
    setActive(null)
    pendingId.current = null
    placeCaret(next.caret, next.text)
  }
  const openMentions = () => {
    const el = box.current
    const start = el ? Math.min(chips.toRaw(el.selectionStart) + shift, text.length) : text.length
    const end = el ? Math.min(chips.toRaw(el.selectionEnd) + shift, text.length) : text.length
    const next = withAt(text, start, end)
    setText(next.text)
    setDismissed(null)
    setActive(null)
    pendingId.current = null
    placeCaret(next.caret, next.text)
  }

  useEffect(() => {
    const resting = !document.activeElement || document.activeElement === document.body
    if (autoFocus && resting) box.current?.focus()
  }, [autoFocus])
  const applyFill = useEffectEvent((next: string) => {
    setMode('message')
    setDrafts((all) => ({ ...all, message: next }))
    pendingId.current = null
    placeCaret(next.length, next)
  })
  useEffect(() => {
    if (fill) applyFill(fill.text)
  }, [fill])

  const path = usePlacePath()
  const appendCitation = useEffectEvent((citation: string) => {
    const current = drafts.message
    applyFill(`${current}${current && !/\s$/.test(current) ? ' ' : ''}${citation} `)
  })
  const attachCited = useEffectEvent((file: { path: string; version: string }) =>
    attachments?.addExisting(file.path, file.version),
  )
  const canAttach = Boolean(attachments?.enabled)
  useEffect(() => {
    if (off || busy) return
    const citation = takeCitation(base, path, canAttach)
    if (!citation) return
    if ('file' in citation) attachCited(citation.file)
    else appendCitation(citation.text)
  }, [base, path, off, busy, canAttach])

  const insert = (spoken: string) => {
    const el = box.current
    setText((current) => {
      const offset = mode === 'note' ? 0 : headLength(current)
      const start = el ? Math.min(chips.toRaw(el.selectionStart) + offset, current.length) : current.length
      const end = el ? Math.min(chips.toRaw(el.selectionEnd) + offset, current.length) : current.length
      const before = current.slice(0, start)
      const after = current.slice(end)
      const pad = (s: string, re: RegExp) => (s && !re.test(s) ? ' ' : '')
      return before + pad(before, /\s$/) + spoken + pad(after, /^\s/) + after
    })
    pendingId.current = null
    setCaret(null)
  }
  const insertNow = useRef(insert)
  insertNow.current = insert
  const [level] = useState(() => new VoiceLevel())
  const dictation = useDictation({
    workspace,
    disabled: off || Boolean(sendFirstMessage && busy),
    onText: (spoken) => insertNow.current(spoken),
    onFrame: level.push,
  })
  const dictating = dictation.state !== undefined && dictation.state.phase !== 'idle'
  const wasDictating = useRef(false)
  useLayoutEffect(() => {
    const ended = wasDictating.current && !dictating
    wasDictating.current = dictating
    const resting = !document.activeElement || document.activeElement === document.body
    if (ended && resting) box.current?.focus()
  }, [dictating])

  const sentFiles = noting ? [] : (attachments?.refs ?? [])
  const waiting = held || (!noting && Boolean(attachments?.blocking))
  const attachmentVersion = local?.count ?? attachments?.version
  useEffect(() => {
    if (attachmentVersion !== undefined) pendingId.current = null
  }, [attachmentVersion])

  const send = async (whenBusy?: WhenBusy) => {
    if (noteBlocked || dictating) return
    const files = sentFiles
    if (paste.blocked() || off || (!content && files.length === 0 && !local?.chips) || sending.current || waiting)
      return
    const same = sameLogin()
    const draft = text
    const sentAs = mode
    const readBack = !noting && leadingAgent(content) ? onSwitching?.() : undefined
    sending.current = true
    setBusy(true)
    attachments?.freeze(true)
    clearError()
    setSkipped(null)
    setNotNotified(null)
    try {
      if (noting) {
        const pending = pendingNotes.current[mode] ?? readDraftJson<PendingNote>(notePendingKey)
        const id = pending?.draft === draft ? pending.id : requestId()
        pendingNotes.current[mode] = { draft, id }
        writeDraft(notePendingKey, JSON.stringify({ draft, id }))
        await api(`${base}/notes`, {
          method: 'POST',
          body: { content, request_id: id },
        })
        if (!same()) return
        delete pendingNotes.current[mode]
        if (readDraftJson<PendingNote>(notePendingKey)?.id === id) writeDraft(notePendingKey, null)
      } else {
        pendingId.current ??= requestId()
        const reply = await (sendFirstMessage
          ? sendFirstMessage(content, pendingId.current, delegate)
          : sendMessage(base, content, pendingId.current, { whenBusy, attachments: files, delegate, codingAccount }))
        if (!same()) return
        if (reply?.not_notified?.length) setNotNotified({ base, ids: reply.not_notified })
        if (reply?.model) (readBack ?? onSwitching?.())?.()
        if (reply?.skipped?.length) setSkipped({ base, items: reply.skipped })
      }
      if (!same()) return
      const sentKey = shortcut !== null ? shortcutKey : sentAs === 'message' ? messageKey : noteKey
      if ((sendFirstMessage || noting) && readDraft(sentKey) === draft) writeDraft(sentKey, null)
      pendingId.current = null
      setDrafts((all) => (all[sentAs] === draft ? { ...all, [sentAs]: '' } : all))
      if (!noting) {
        attachments?.clear(files)
        setAllowChildren(false)
        setPickedAccount('')
      }
      onSent(noting)
    } catch (err) {
      if (same()) {
        readBack?.()
        setError(err)
        if (err instanceof ApiError && err.code === 'child_account_unavailable') reloadChildAccounts?.()
        onSendFailed?.()
      }
    } finally {
      sending.current = false
      setBusy(false)
      attachments?.freeze(false)
    }
  }
  const submit = (e: FormEvent) => {
    if (e.target !== e.currentTarget) return
    e.preventDefault()
    send(running && !noting ? 'steer' : undefined)
  }
  const keyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (sendFirstMessage && sending.current) return
    if (menuOpen && !e.nativeEvent.isComposing && !(picking && e.shiftKey)) {
      if (listed && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
        e.preventDefault()
        setActive((current + (e.key === 'ArrowDown' ? 1 : matches.length - 1)) % matches.length)
        return
      }
      if (listed && (e.key === 'Tab' || (e.key === 'Enter' && (!picking || active !== null)))) {
        e.preventDefault()
        chooseMention(matches[current])
        return
      }
      if (e.key === 'Escape') {
        e.preventDefault()
        setDismissed(text)
        return
      }
    }
    const el = e.currentTarget
    if (!noting && chips.chips.length > 0 && el.selectionStart === el.selectionEnd && !e.nativeEvent.isComposing) {
      const at = el.selectionStart
      if (e.key === 'Backspace' || e.key === 'Delete') {
        const chip = e.key === 'Backspace' ? chips.chipEndingAt(at) : chips.chipStartingAt(at)
        if (chip) {
          e.preventDefault()
          const edit = withoutChip(shown, chip)
          const next = text.slice(0, shift) + edit.body
          setText(next)
          setRemoved(chip)
          setActive(null)
          pendingId.current = null
          placeCaret(edit.caret + shift, next)
          return
        }
      }
      if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && !(e.shiftKey || e.altKey || e.ctrlKey || e.metaKey)) {
        const forward = (e.key === 'ArrowRight') !== (getComputedStyle(el).direction === 'rtl')
        const chip = forward ? chips.chipStartingAt(at) : chips.chipEndingAt(at)
        if (chip) {
          e.preventDefault()
          const to = forward ? chip.end : chip.start
          el.setSelectionRange(to, to)
          setCaret(chips.toRaw(to) + shift)
          return
        }
      }
    }
    if (
      e.key === 'Backspace' &&
      !noting &&
      lead &&
      e.currentTarget.selectionStart === 0 &&
      e.currentTarget.selectionEnd === 0 &&
      !e.nativeEvent.isComposing
    ) {
      e.preventDefault()
      dropAgent()
      return
    }
    if (
      e.key === 'Backspace' &&
      !noting &&
      lead &&
      e.currentTarget.selectionStart === 0 &&
      e.currentTarget.selectionEnd === chips.display.length &&
      !e.nativeEvent.isComposing
    ) {
      e.preventDefault()
      setText('')
      pendingId.current = null
      return
    }
    if (!local && e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault()
      if (!e.repeat) send(running && !noting ? 'steer' : undefined)
    }
  }
  const stop = async () => {
    setStopping(true)
    clearError()
    try {
      await api(`${base}/stop`, { method: 'POST', body: {} })
    } catch (err) {
      setError(err)
    } finally {
      setStopping(false)
    }
  }
  const empty = !content && sentFiles.length === 0 && !local?.chips
  const steering = running && !noting
  const hint = unreadable
    ? t('conversations.composer.unreadable')
    : archived
      ? archivedBy
        ? t('conversations.composer.archivedBy', { owner: archivedBy })
        : t('conversations.composer.archived')
      : noteBlocked
        ? t('conversations.note.unavailable')
        : noting
          ? t('conversations.note.hint')
          : asking
            ? t('conversations.composer.answerFirst')
            : null
  const workingNote = running && !hint && !off ? t('conversations.composer.workingHint') : null
  const sendLabel = noting
    ? t('conversations.note.send')
    : running
      ? t('conversations.composer.steer')
      : t('conversations.composer.send')

  return (
    <form className="ui-chat-composer" onSubmit={submit} aria-busy={busy || undefined}>
      <div className="ui-chat-composer-column">
        {hint && (
          <p className="ui-chat-composer-hint" id={`${id}-hint`}>
            {hint}
          </p>
        )}
        {workingNote && (
          <VisuallyHidden>
            <p id={`${id}-working`}>{workingNote}</p>
          </VisuallyHidden>
        )}
        {archived && !unreadable && archivedAction}
        {error && <Notice tone="danger">{error}</Notice>}
        {skipped?.base === base && <SkippedLinks items={skipped.items} />}
        {notNotified?.base === base && (
          <NotNotifiedNotice
            workspace={workspace}
            url={base}
            ids={notNotified.ids}
            people={people}
            owner={sharingOwner}
          />
        )}
        {!local && !off && !noting && (
          <p className={keyboardHint('ui-chat-composer-hint')} data-dictating={dictating || undefined}>
            <span>
              {t('conversations.composer.keyboard')} {canNote && t('conversations.note.shortcut')}
            </span>
            {dictating && dictation.state && <DictationKeys phase={dictation.state.phase} />}
          </p>
        )}
        {paste.dialog((value, start, end) => {
          const before = (lead?.head ?? '') + shown.slice(0, chips.toRaw(start))
          const next = before + value + shown.slice(chips.toRaw(end))
          setText(next)
          setDismissed(null)
          setActive(0)
          pendingId.current = null
          placeCaret(before.length + value.length, next)
        })}
        {dictation.message}
        {voice}
        {dictation.state && <DictationAnnouncer state={dictation.state} />}
        <div className="ui-chat-box-stack">
          <div
            className="ui-chat-box"
            inert={dictating}
            data-disabled={off || undefined}
            data-mode={noting ? 'note' : 'message'}
            {...(attachments && !noting && !off ? attachments.dropProps : {})}
          >
            <VisuallyHidden>
              <label htmlFor={id}>{t('conversations.composer.message')}</label>
            </VisuallyHidden>
            <div className="ui-chat-input-wrap">
              {lead && !noting && (
                <span className="ui-chat-input-agent">
                  <span
                    className="ui-chat-agent-chip ui-chat-input-agent-name"
                    id={`${id}-agent`}
                    dir="auto"
                    title={t('conversations.composer.agentTo', { agent: lead.label })}
                  >
                    {`@${lead.label}`}
                    <VisuallyHidden>{t('conversations.composer.agentTo', { agent: lead.label })}</VisuallyHidden>
                  </span>
                  <IconButton
                    size="sm"
                    icon="close"
                    className="ui-chat-input-agent-remove"
                    label={t('conversations.composer.removeAgent', { agent: lead.label })}
                    disabled={off || busy}
                    onClick={dropAgent}
                  />
                </span>
              )}
              <div className="ui-chat-input-stack">
                {chips.chips.length > 0 && <ChipMirror view={chips} mirror={mirror} />}
                <Textarea
                  id={id}
                  ref={box}
                  rows={2}
                  className="ui-chat-input"
                  value={chips.display}
                  placeholder={t(noting ? 'conversations.note.placeholder' : 'conversations.composer.placeholder')}
                  onChange={(e) => {
                    const el = e.target
                    const replaced = beforeEdit.current
                    beforeEdit.current = null
                    const edit =
                      chips.chips.length > 0
                        ? editThroughChips(shown, chips, el.value, el.selectionStart, replaced)
                        : null
                    const body = edit ? edit.body : el.value
                    const raw = (edit ? edit.caret : el.selectionStart) + shift
                    const next = text.slice(0, shift) + body
                    setText(next)
                    setCaret(raw)
                    setRemoved(null)
                    setDismissed(null)
                    setActive(null)
                    pendingId.current = null
                    if (chipView(body, noting ? null : workspace).display !== el.value) placeCaret(raw, next)
                  }}
                  onFocus={(e) => setCaret(chips.toRaw(settle(e.currentTarget)) + shift)}
                  onBlur={() => setCaret(null)}
                  onSelect={(e) => setCaret(chips.toRaw(settle(e.currentTarget)) + shift)}
                  onScroll={(e) => {
                    if (mirror.current) mirror.current.scrollTop = e.currentTarget.scrollTop
                  }}
                  onKeyDown={keyDown}
                  onPaste={(e) => {
                    if (!paste.intercept(e) && !noting) attachments?.pasteProps.onPaste(e)
                  }}
                  disabled={off}
                  readOnly={readOnly}
                  aria-describedby={
                    [
                      hint ? `${id}-hint` : '',
                      workingNote ? `${id}-working` : '',
                      lead && !noting ? `${id}-agent` : '',
                      chips.chips.length > 0 ? `${id}-chips` : '',
                    ]
                      .filter(Boolean)
                      .join(' ') || undefined
                  }
                  {...(noting
                    ? {}
                    : {
                        role: 'combobox',
                        'aria-autocomplete': 'list' as const,
                        'aria-expanded': listed,
                        'aria-controls': listed ? `${id}-menu` : undefined,
                        'aria-activedescendant': listed ? optionId(id, current) : undefined,
                      })}
                />
              </div>
            </div>
            {chips.chips.length > 0 && (
              <VisuallyHidden>
                <span id={`${id}-chips`}>
                  {t('conversations.composer.chipsIn', { chips: format.list(chips.chips.map(chipName)) })}
                </span>
              </VisuallyHidden>
            )}
            {removed && (
              <VisuallyHidden status>
                {t('conversations.composer.chipRemoved', { chip: chipName(removed) })}
              </VisuallyHidden>
            )}
            {menuOpen && (
              <MentionMenu
                id={id}
                label={menuLabel}
                note={note}
                items={matches}
                current={current}
                onChoose={chooseMention}
                onDismiss={() => setDismissed(text)}
              />
            )}
            {local?.chips?.(busy)}
            {attachments && !noting && <AttachChips attachments={attachments} />}
            {delegate && !noting && <div role="status">{t('conversations.children.enabled')}</div>}
            {delegate && !noting && childAccounts.length > 0 && (
              <Field
                label={t('conversations.children.account')}
                hint={codingAccount && t('conversations.children.accountChosen')}
              >
                <Select
                  size="sm"
                  value={codingAccount ?? ''}
                  disabled={busy}
                  onChange={(e) => {
                    setPickedAccount(e.target.value)
                    pendingId.current = null
                  }}
                >
                  <option value="">{t('conversations.children.noAccount')}</option>
                  {childAccounts.map((a) => (
                    <option key={a.account} value={a.account}>
                      {childAccountTitle(a)}
                    </option>
                  ))}
                </Select>
              </Field>
            )}
            <div className="ui-chat-toolbar">
              <div className="ui-chat-toolbar-chips">{children}</div>
              <div className="ui-chat-toolbar-end">
                <div className="ui-chat-toolbar-tools">
                  {canDelegate && !off && !noting && !running && (
                    <IconButton
                      size="sm"
                      icon="split"
                      label={t('conversations.children.delegate')}
                      disabled={busy}
                      aria-pressed={delegate}
                      onClick={() => {
                        setAllowChildren(!delegate)
                        setPickedAccount('')
                        pendingId.current = null
                      }}
                    />
                  )}
                  {!off && (canNote || mode === 'note') && shortcut === null && (
                    <IconButton
                      size="sm"
                      icon="sticky"
                      label={t('conversations.note.modeNote')}
                      aria-pressed={noting}
                      onClick={() => {
                        setMode(noting ? 'message' : 'note')
                        setCaret(null)
                        pendingId.current = null
                      }}
                    />
                  )}
                  {!noting && (
                    <IconButton
                      size="sm"
                      icon="at"
                      label={t('conversations.composer.mention')}
                      disabled={off || busy}
                      aria-haspopup="listbox"
                      aria-expanded={listed && !!mention}
                      onClick={openMentions}
                    />
                  )}
                  {attachments && !noting && <AttachButton attachments={attachments} off={off || busy} />}
                </div>
                {meter}
                {dictation.controls}
                {running && (
                  <IconButton
                    size="sm"
                    icon="stop"
                    className="ui-chat-stop"
                    label={t('conversations.composer.stop')}
                    onClick={stop}
                    disabled={stopping}
                  />
                )}
                {steering && !off ? (
                  <Menu>
                    <MenuButton
                      variant="primary"
                      icon="arrow-up"
                      indicator={null}
                      className="ui-chat-send"
                      label={t('conversations.composer.send')}
                      disabled={busy || empty || waiting}
                    />
                    <MenuList label={t('conversations.composer.send')}>
                      <MenuItem
                        icon="arrow-up"
                        description={t('conversations.composer.steerDescription')}
                        onSelect={() => send('steer')}
                      >
                        {t('conversations.composer.steer')}
                      </MenuItem>
                      <MenuItem
                        icon="clock"
                        description={t('conversations.composer.queueDescription')}
                        onSelect={() => send('follow_up')}
                      >
                        {t('conversations.composer.queue')}
                      </MenuItem>
                    </MenuList>
                  </Menu>
                ) : (
                  <Tooltip content={sendLabel} describes={false}>
                    <Button
                      type="submit"
                      variant="primary"
                      icon="arrow-up"
                      className="ui-chat-send"
                      loading={Boolean(sendFirstMessage && busy)}
                      disabled={off || noteBlocked || busy || empty || waiting}
                      aria-label={sendLabel}
                    />
                  </Tooltip>
                )}
              </div>
            </div>
          </div>
          {dictating && dictation.state && <DictationPanel state={dictation.state} level={level} />}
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
