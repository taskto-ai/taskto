import { Fragment, type ReactNode, type RefObject, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { type ActivityDisplay, api, type Space, ws } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import type { MentionPerson } from '../mentions'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { type Child, type ChildAccount, ChildResults, groupChildren } from './Children'
import { turnChanges } from './changes'
import { turnFiles } from './cliFiles'
import { follow, identityOf, NO_IDENTITIES } from './identities'
import { Message } from './Message'
import { TurnFooter } from './TurnFooter'
import type { ChatMessage, ToolUse, TurnMetrics } from './transcript'
import { entryOf, HELD_TURN, placeTurns, type TurnGroup } from './turnGroups'
import { filesOfTurns } from './turnPictures'
import { WorkingLine } from './WorkingLine'

const FOLLOW_PX = 48
const FIRST = ''

export function ChatTranscript({
  jobs = [],
  childAccounts,
  workspace,
  messages,
  people,
  peopleKnown,
  started,
  running,
  truncated,
  apps,
  onLoadEarlier,
  loadingEarlier,
  earlierError,
  footer,
  notice,
  empty,
  turns = [],
  base,
  canRetry = false,
  onSent,
  sends = 0,
  showToolInput = false,
  showProviderText = false,
  activity,
  startNotes,
}: {
  workspace: number
  jobs?: Child[]
  childAccounts?: ChildAccount[]
  messages: ChatMessage[]
  people: MentionPerson[]
  peopleKnown?: boolean
  started: boolean
  running: boolean
  truncated: boolean
  apps: Set<ToolUse>
  onLoadEarlier: () => void
  loadingEarlier: boolean
  earlierError: string | null
  footer?: ReactNode
  notice?: ReactNode
  empty?: ReactNode
  turns?: TurnMetrics[]
  base: string
  canRetry?: boolean
  onSent: () => void
  sends?: number
  showToolInput?: boolean
  showProviderText?: boolean
  activity?: ActivityDisplay
  startNotes?: ReactNode
}) {
  const t = useT()
  const f = useFormat()
  const [followed, setFollowed] = useState(NO_IDENTITIES)
  const identities = follow(followed, messages)
  if (identities !== followed) setFollowed(identities)
  const groups = groupChildren(jobs, (j) => j.answer_entry ?? 0)
  const placed = placeTurns(messages, turns, running)
  const scroller = useRef<HTMLDivElement>(null)
  const column = useRef<HTMLDivElement>(null)
  const atBottom = useRef(true)
  const [unseen, setUnseen] = useState(false)
  useStickToBottom(scroller, column, atBottom, setUnseen)
  useLayoutEffect(() => {
    if (sends === 0) return
    atBottom.current = true
    setUnseen(false)
    const el = scroller.current
    if (el) el.scrollTop = el.scrollHeight
  }, [sends])
  const followEnd = () => {
    const el = scroller.current
    atBottom.current = true
    setUnseen(false)
    if (el) {
      el.focus({ preventScroll: true })
      el.scrollTop = el.scrollHeight
    }
  }
  const last = messages.at(-1)
  const noticed = started && Boolean(notice)
  const [noticeAfter, setNoticeAfter] = useState<string | null>(null)
  if (noticed !== (noticeAfter !== null))
    setNoticeAfter(noticed ? (messages.findLast((m) => !m.pending)?.key ?? FIRST) : null)
  const told = noticed && <div className="ui-chat-told">{notice}</div>
  const toldInPlace = noticeAfter === FIRST || messages.some((m) => m.key === noticeAfter)
  const changes = turnChanges(messages)
  const files = turnFiles(messages)
  const saved = filesOfTurns(messages, files)
  const spaces = useLoad(
    () =>
      files.size > 0
        ? api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => new Map(r.spaces.map((s) => [s.id, s])))
        : Promise.resolve(undefined),
    [workspace, files.size > 0],
  )

  const before = useRef<{
    first: string | undefined
    fromBottom: number
  } | null>(null)
  const firstKey = messages[0]?.key
  const loadEarlier = () => {
    const el = scroller.current
    if (el)
      before.current = {
        first: firstKey,
        fromBottom: el.scrollHeight - el.scrollTop,
      }
    onLoadEarlier()
  }
  useLayoutEffect(() => {
    const kept = before.current
    if (!kept || kept.first === firstKey) return
    before.current = null
    const el = scroller.current
    if (el) el.scrollTop = el.scrollHeight - kept.fromBottom
  }, [firstKey])

  return (
    <div
      className="ui-chat-transcript"
      ref={scroller}
      tabIndex={-1}
      onScroll={(e) => {
        const el = e.currentTarget
        atBottom.current = distanceFromEnd(el) < FOLLOW_PX
        if (atBottom.current) setUnseen(false)
      }}
    >
      <div className="ui-chat-column" ref={column}>
        {truncated && (
          <div className="ui-chat-earlier">
            <Button size="sm" onClick={loadEarlier} disabled={loadingEarlier}>
              {loadingEarlier ? t('app.loading') : t('conversations.loadEarlier')}
            </Button>
            {earlierError && <Notice tone="danger">{earlierError}</Notice>}
          </div>
        )}
        {started && !truncated && startNotes}
        {noticeAfter === FIRST && told}
        {started && messages.length === 0 && empty}
        {messages.map((m) => {
          const place = placed.get(m.key)
          return (
            <Fragment key={identityOf(identities, m.key)}>
              {place?.day && (
                <p className="ui-chat-day">
                  <time dateTime={place.day}>{f.date(place.day)}</time>
                </p>
              )}
              <Message
                message={m}
                people={people}
                peopleKnown={peopleKnown}
                workspace={workspace}
                apps={apps}
                changes={changes.get(m.key)}
                files={files.get(m.key)}
                saved={saved.get(m.key)}
                spaces={spaces.data}
                showToolInput={showToolInput}
                showProviderText={showProviderText}
                activity={activity}
                retrying={
                  running && m.failed === true && (m === last || (last?.pending === true && m === messages.at(-2)))
                }
              />
              {groups.has(entryOf(m.key) ?? -1) && m.role === 'assistant' && (
                <ChildResults
                  jobs={groups.get(entryOf(m.key) ?? -1) ?? []}
                  workspace={workspace}
                  accounts={childAccounts}
                />
              )}
              {place?.footer && <TurnFooter group={place.footer} base={base} canRetry={canRetry} onSent={onSent} />}
              {m.key === noticeAfter && told}
            </Fragment>
          )
        })}
        <ChildResults jobs={groups.get(0) ?? []} workspace={workspace} accounts={childAccounts} />
        {!toldInPlace && told}
        {footer}
        <FollowNewest
          key={JSON.stringify([
            last?.key ?? null,
            last?.text ?? null,
            Boolean(footer),
            [...placed]
              .map(([key, p]) => `${key}${p.day ? 'd' : ''}${p.footer ? (p.footer.turn ? 't' : 'f') : ''}`)
              .join(),
            (last && changes.get(last.key)?.length) ?? 0,
          ])}
          scroller={scroller}
          atBottom={atBottom}
        />
        {running && (
          <div className="ui-chat-hold">
            <p className="ui-chat-working">{!last?.pending && !last?.failed && <WorkingLine />}</p>
            <div className="ui-chat-hold-shape" inert aria-hidden="true">
              <TurnFooter group={heldFooter(messages)} base={base} canRetry={canRetry} onSent={onSent} />
            </div>
          </div>
        )}
      </div>
      {unseen && <NewBelow onJump={followEnd} />}
    </div>
  )
}

function NewBelow({ onJump }: { onJump: () => void }) {
  const t = useT()
  return (
    <div className="ui-chat-cue">
      <Button size="sm" icon="arrow-down" className="ui-chat-cue-button" onClick={onJump}>
        {t('conversations.newBelow')}
      </Button>
      <VisuallyHidden>
        <span role="status">{t('conversations.newBelow')}</span>
      </VisuallyHidden>
    </div>
  )
}

function heldFooter(messages: ChatMessage[]): TurnGroup {
  const user = messages.findLast((m) => m.role === 'user')
  const reply: ChatMessage = { key: 'held', role: 'assistant', text: '', tools: [] }
  const group: TurnGroup = { reply, speakable: [], markdown: 'held', turn: HELD_TURN, last: true }
  if (user) group.user = user
  return group
}

function distanceFromEnd(el: HTMLElement) {
  return el.scrollHeight - el.scrollTop - el.clientHeight
}

function FollowNewest({
  scroller,
  atBottom,
}: {
  scroller: RefObject<HTMLDivElement | null>
  atBottom: RefObject<boolean>
}) {
  useEffect(() => {
    const el = scroller.current
    if (el && atBottom.current) el.scrollTop = el.scrollHeight
  }, [scroller, atBottom])
  return null
}

function useStickToBottom(
  scroller: RefObject<HTMLDivElement | null>,
  column: RefObject<HTMLDivElement | null>,
  atBottom: RefObject<boolean>,
  onUnseen: (unseen: boolean) => void,
) {
  useEffect(() => {
    const el = scroller.current
    const inner = column.current
    if (!el || !inner || typeof ResizeObserver === 'undefined') return
    let away = distanceFromEnd(el)
    let height = inner.offsetHeight
    let width = inner.offsetWidth
    const observer = new ResizeObserver(() => {
      const reflowed = inner.offsetWidth !== width
      const grew = inner.offsetHeight > height
      height = inner.offsetHeight
      width = inner.offsetWidth
      const now = distanceFromEnd(el)
      if (atBottom.current || now < FOLLOW_PX) {
        atBottom.current = true
        onUnseen(false)
        el.scrollTop = el.scrollHeight
        away = distanceFromEnd(el)
        return
      }
      if (grew && !reflowed && now > away + 1) onUnseen(true)
      away = now
    })
    const remember = () => {
      away = distanceFromEnd(el)
    }
    el.addEventListener('scroll', remember, { passive: true })
    observer.observe(el)
    observer.observe(inner)
    return () => {
      observer.disconnect()
      el.removeEventListener('scroll', remember)
    }
  }, [scroller, column, atBottom, onUnseen])
}
