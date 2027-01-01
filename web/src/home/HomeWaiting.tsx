import { type ReactNode, useEffect, useRef, useState } from 'react'
import { api, type ConversationListItem, ws } from '../api'
import { useRecheck } from '../apps/builderSession'
import { useOnline } from '../connection'
import { conversationTitle } from '../conversations/title'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { routePath } from '../router'
import { Button } from '../ui/Button'
import { Icon, type IconName } from '../ui/Icon'
import { Row, Rows } from '../ui/Rows'
import type { WaitingItem, WaitingKind, WaitingTarget, WaitingUnread } from '../waiting/api'
import { useWaitingHere } from '../waiting/useWaiting'
import { HomeCard } from './HomeCard'

const SHOWN = 5

const KIND_ICON: Record<WaitingKind, IconName> = {
  permission: 'shield',
  child_question: 'conversations',
  assistant_request: 'agent',
  routine_acceptance: 'clock',
  routine_permission: 'shield',
  routine_continue: 'clock',
  memory: 'sticky',
  suggestion: 'edit',
  browser: 'browser',
}

const LIVE: WaitingKind[] = ['permission', 'routine_permission', 'child_question']

const titleOf = ({ title = '', created_at }: Pick<WaitingUnread, 'title' | 'created_at'>) =>
  title.trim() || (created_at ? conversationTitle({ title, created_at }) : '')

function ShortRows<T>({ items, row }: { items: T[]; row: (item: T) => ReactNode }) {
  const t = useT()
  const [all, setAll] = useState(false)
  return (
    <>
      <Rows>{(all ? items : items.slice(0, SHOWN)).map(row)}</Rows>
      {items.length > SHOWN && (
        <Button size="sm" variant="ghost" aria-expanded={all} onClick={() => setAll((was) => !was)}>
          {all ? t('home.waiting.fewer') : t('home.waiting.all', { count: items.length })}
        </Button>
      )}
    </>
  )
}

function Unchecked({ text, loading, onRetry }: { text: string; loading?: boolean; onRetry?: () => void }) {
  const t = useT()
  return (
    <div className="ui-home-retry">
      <p className="ui-home-quiet" role="status">
        {text}
      </p>
      {onRetry && (
        <Button size="sm" variant="ghost" edge="end" loading={loading} onClick={onRetry}>
          {t('home.resume.retry')}
        </Button>
      )}
    </div>
  )
}

function WaitingRow({ workspace, item }: { workspace: number; item: WaitingItem }) {
  const t = useT()
  const f = useFormat()
  return (
    <Row
      title={<bdi>{titleOf(item) || t('home.waiting.assistant')}</bdi>}
      detail={t(`home.waiting.kinds.${item.kind}`, { count: item.count })}
      leading={<Icon name={KIND_ICON[item.kind]} size={18} />}
      status={
        item.until
          ? t('home.waiting.expires', { when: f.relative(item.until) })
          : item.since
            ? f.relative(item.since)
            : undefined
      }
      href={routePath({ workspace, ...item.target })}
    />
  )
}

function UnreadRow({ workspace, entry }: { workspace: number; entry: WaitingUnread & { target: WaitingTarget } }) {
  const t = useT()
  return (
    <Row
      title={<bdi>{titleOf(entry)}</bdi>}
      detail={
        entry.computer ? t('home.waiting.computer', { computer: entry.computer }) : t('home.waiting.chatNotChecked')
      }
      leading={<Icon name="alert" size={18} />}
      href={routePath({ workspace, ...entry.target })}
    />
  )
}

const inOneChat = (entry: WaitingUnread): entry is WaitingUnread & { target: WaitingTarget } =>
  entry.target !== undefined

export function NeedsYou({ workspace }: { workspace: number }) {
  const t = useT()
  const online = useOnline()
  const waiting = useWaitingHere(workspace)
  const heading = useRef<HTMLHeadingElement>(null)
  const { reload } = waiting
  useEffect(reload, [reload])
  const items = waiting.list?.items ?? []
  const unread = waiting.list?.unread ?? []
  const chats = unread.filter(inOneChat)
  const problem = !online
    ? t('home.waiting.offline')
    : waiting.failed
      ? t('home.waiting.failed')
      : unread.length > 0
        ? t('home.waiting.partly')
        : null
  if (items.length === 0 && problem === null) return null
  const retry = () => {
    heading.current?.focus()
    reload()
  }
  return (
    <HomeCard
      title={items.length > 0 ? t('home.waiting.titleCount', { count: items.length }) : t('home.waiting.title')}
      titleRef={heading}
      className="ui-home-card-wide"
      busy={waiting.loading}
    >
      {items.length > 0 && (
        <ShortRows items={items} row={(item) => <WaitingRow key={item.id} workspace={workspace} item={item} />} />
      )}
      {chats.length > 0 && (
        <ShortRows
          items={chats}
          row={(entry) => <UnreadRow key={`${entry.kind}:${entry.target.item}`} workspace={workspace} entry={entry} />}
        />
      )}
      {problem !== null && <Unchecked text={problem} loading={waiting.loading} onRetry={online ? retry : undefined} />}
    </HomeCard>
  )
}

function waitingFirst(items: ConversationListItem[]) {
  return [
    ...items.filter((item) => item.pending_questions > 0),
    ...items.filter((item) => !(item.pending_questions > 0)),
  ]
}

export function WorkingNow({ workspace, agents }: { workspace: number; agents: boolean }) {
  const t = useT()
  const online = useOnline()
  const waiting = useWaitingHere(workspace)
  const heading = useRef<HTMLHeadingElement>(null)
  const work = useLoad(
    () => api<{ conversations: ConversationListItem[] }>(`${ws(workspace)}/conversations`).then((r) => r.conversations),
    [workspace],
  )
  useRecheck(work.reload, true)
  const { reload } = work
  const seen = useRef(waiting.list)
  useEffect(() => {
    if (seen.current === waiting.list) return
    const first = seen.current === null
    seen.current = waiting.list
    if (!first) reload()
  }, [waiting.list, reload])
  if (!online || (waiting.loading && !waiting.settled)) return null
  const asks = new Set(
    waiting.list?.items.filter((item) => LIVE.includes(item.kind)).map((item) => item.target.item) ?? [],
  )
  const owned = (work.data ?? []).filter(
    (item) => item.workspace_id === workspace && item.role === 'owner' && !item.archived_at,
  )
  const running = waitingFirst(owned.filter((item) => item.running && !asks.has(String(item.id))))
  const unknown = agents && (work.error !== null || owned.some((item) => item.state_unknown))
  if (running.length === 0 && !unknown) return null
  return (
    <HomeCard
      title={running.length > 0 ? t('home.working.titleCount', { count: running.length }) : t('home.working.title')}
      titleRef={heading}
      className="ui-home-recent"
      busy={work.loading}
    >
      {running.length > 0 && (
        <ShortRows
          items={running}
          row={(item) => (
            <Row
              key={item.id}
              title={<bdi>{conversationTitle(item)}</bdi>}
              status={t(item.pending_questions ? 'home.resume.waiting' : 'home.resume.running')}
              leading={<Icon name="conversations" size={18} />}
              href={routePath({ workspace, section: 'conversations', item: String(item.id) })}
            />
          )}
        />
      )}
      {unknown && (
        <Unchecked
          text={t('home.resume.unavailable')}
          loading={work.loading}
          onRetry={() => {
            heading.current?.focus()
            reload()
          }}
        />
      )}
    </HomeCard>
  )
}
