import { useCallback, useContext, useEffect, useRef, useState } from 'react'
import { ApiError, api, type Conversation, type ConversationListItem, errorText, forAccount, ws } from '../api'
import { builderPath } from '../apps/route'
import { usePoll } from '../boards/poll'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { PlaceContext, routePath, useNavigate, useOpenInTab, usePlaceTitle } from '../router'
import { isRoutinesItem, RoutinesPage, routinesItem } from '../routines/RoutinesPage'
import { onSessionChange, SessionEnded, sameLogin, sameSession, sessionUser, steps } from '../session'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Heading } from '../ui/Heading'
import { IconButton } from '../ui/IconButton'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { ConversationView } from './ConversationView'
import './Conversations.css'
import { ListResizer, useListPane } from './ListPane'
import { isUnread, useSeen } from './seen'
import { conversationTitle } from './title'
import type { EventSourceFactory } from './useConversationStream'

type Props = {
  workspace: number
  open?: string
  streams?: EventSourceFactory
}

export function ConversationsPage(props: Props) {
  if (isRoutinesItem(props.open)) return <RoutinesPage workspace={props.workspace} item={props.open} />
  return <Conversations {...props} />
}

function listPath(workspace: number, archived: boolean, shared: boolean): string {
  const query = new URLSearchParams()
  if (archived) query.set('archived', 'true')
  if (shared) query.set('shared', 'true')
  const q = query.toString()
  return `${ws(workspace)}/conversations${q ? `?${q}` : ''}`
}

type Listed = { view: string; rows: ConversationListItem[] }

const scratch = new Map<string, Conversation>()
const creatingScratch = new Map<string, Promise<Conversation>>()
const transfers = new Map<string, { pane: string; owner: string }>()
onSessionChange(() => {
  scratch.clear()
  creatingScratch.clear()
  transfers.clear()
})

function retireScratch(workspace: number, id: number) {
  for (const [key, value] of scratch) {
    if (key.startsWith(`${workspace}:`) && value.id === id) scratch.delete(key)
  }
}

const viewOf = (workspace: number, archived: boolean, shared: boolean) => `${workspace}:${archived}:${shared}`

function fetchList(workspace: number, archived: boolean, shared: boolean): Promise<Listed> {
  const mine = sameLogin()
  const user = sessionUser()
  const headers = user === null ? {} : forAccount(user)
  return api<{ conversations: ConversationListItem[] }>(listPath(workspace, archived, shared), { headers }).then(
    (r) => {
      if (!mine()) throw new SessionEnded()
      return { view: viewOf(workspace, archived, shared), rows: r.conversations }
    },
  )
}

function needsAttention(rows: ConversationListItem[] | undefined): boolean {
  return rows?.some((c) => c.running || c.pending_questions > 0 || c.state_unknown) ?? false
}

function RowMark({ c, unread }: { c: ConversationListItem; unread: boolean }) {
  const t = useT()
  const state = c.running ? 'running' : unread ? 'unread' : 'none'
  return (
    <span className="ui-chat-dot" data-state={state}>
      {state !== 'none' && <VisuallyHidden>{t(`conversations.row.${state}`)}</VisuallyHidden>}
    </span>
  )
}

function Conversations({ workspace, open, streams }: Props) {
  const t = useT()
  const go = useNavigate()
  const openInTab = useOpenInTab()
  const place = useContext(PlaceContext)
  const scratchKey = `${workspace}:${place?.id ?? 'whole'}`
  const paneKey = `${workspace}:${place?.pane ?? 'whole'}`
  const f = useFormat()
  const [archived, setArchived] = useState(false)
  const [shared, setShared] = useState(false)
  const list = useLoad(() => fetchList(workspace, archived, shared), [workspace, archived, shared])
  const view = viewOf(workspace, archived, shared)
  const [polled, setPolled] = useState<(Listed & { settled: number | undefined }) | null>(null)
  const current = polled && polled.settled === list.settled && polled.view === view ? polled : list.data
  const rows = current?.view === view ? current.rows : undefined
  usePoll(
    needsAttention(rows) ? () => fetchList(workspace, archived, shared) : null,
    (next) => setPolled({ ...next, settled: list.settled }),
    [workspace, archived, shared, list.settled, needsAttention(rows)],
  )
  const openId = open && /^\d+$/.test(open) ? Number(open) : null
  useEffect(() => {
    const transferKey = `${workspace}:${openId}`
    const transfer = transfers.get(transferKey)
    if (openId === null || !transfer || transfer.pane !== paneKey) return
    const pending = scratch.get(transfer.owner)
    if (pending?.id === openId) {
      scratch.delete(transfer.owner)
      scratch.set(scratchKey, pending)
    }
    transfers.delete(transferKey)
  }, [openId, paneKey, scratchKey, workspace])
  const seen = useSeen(workspace, rows, openId, !archived && !shared)
  const title = shared
    ? t('conversations.sharedWithMe')
    : archived
      ? t('conversations.archived')
      : t('shell.sections.conversations')
  const [opened, setOpened] = useState<{ id: number; title: string } | null>(null)
  const onTitle = useCallback((id: number, next: string) => setOpened({ id, title: next }), [])
  useEffect(() => {
    if (openId === null) setOpened(null)
  }, [openId])
  usePlaceTitle(openId !== null && opened?.id === openId ? opened.title : title)
  const [creating, setCreating] = useState(false)
  const creatingRef = useRef(false)
  const mounted = useMounted()
  const [error, setError] = useState<string | null>(null)
  const link = (id?: number) => routePath({ workspace, section: 'conversations', item: id ? String(id) : undefined })
  const openConversation = (href: string) => (openId ? openInTab(href) : go(href))
  const buildHref = builderPath(workspace)
  const pane = useListPane()
  const layout = useRef<HTMLDivElement>(null)
  const collapse = useRef<HTMLButtonElement>(null)
  const expand = useRef<HTMLButtonElement>(null)
  const moveFocus = useRef(false)
  useEffect(() => {
    if (!moveFocus.current) return
    moveFocus.current = false
    ;(pane.collapsed ? expand : collapse).current?.focus()
  }, [pane.collapsed])
  const toggle = (collapsed: boolean) => {
    moveFocus.current = true
    pane.setCollapsed(collapsed)
  }

  const create = async () => {
    if (creatingRef.current) return
    creatingRef.current = true
    setCreating(true)
    setError(null)
    const s = steps(mounted)
    try {
      const existing = scratch.get(scratchKey)
      if (existing) {
        const current = await api<Conversation>(`${ws(workspace)}/conversations/${existing.id}`).catch((e: unknown) => {
          if (e instanceof ApiError && [403, 404, 410].includes(e.status)) return null
          throw e
        })
        if (!s.ok() || scratch.get(scratchKey) !== existing) return
        if (current?.role === 'owner' && !current.archived_at && current.updated_at === existing.updated_at) {
          if (openId !== existing.id) openConversation(link(existing.id))
          return
        }
        retireScratch(workspace, existing.id)
      }
      let pending = creatingScratch.get(scratchKey)
      if (!pending) {
        const same = sameSession()
        pending = api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: {} }).then((c) => {
          if (same()) {
            scratch.set(scratchKey, c)
            transfers.set(`${workspace}:${c.id}`, { pane: paneKey, owner: scratchKey })
          }
          return c
        })
        creatingScratch.set(scratchKey, pending)
        void pending
          .finally(() => {
            if (creatingScratch.get(scratchKey) === pending) creatingScratch.delete(scratchKey)
          })
          .catch(() => {})
      }
      const c = await pending
      if (!s.ok()) return
      list.reload()
      openConversation(link(c.id))
    } catch (e) {
      if (s.ok()) setError(errorText(e))
    } finally {
      creatingRef.current = false
      if (mounted.current) setCreating(false)
    }
  }

  return (
    <div
      ref={layout}
      className={pane.style ? 'ui-chat-layout ui-chat-pane-sized' : 'ui-chat-layout'}
      data-open={openId ? 'conversation' : 'list'}
      data-collapsed={pane.collapsed || undefined}
      style={pane.style}
    >
      {pane.collapsed && (
        <section className="ui-chat-list ui-chat-pane-rail" aria-label={t('shell.sections.conversations')}>
          <IconButton
            ref={expand}
            icon="chevron-end"
            label={t('conversations.pane.expand')}
            aria-expanded={false}
            onClick={() => toggle(false)}
          />
        </section>
      )}
      <section
        className="ui-chat-list"
        aria-label={t('shell.sections.conversations')}
        hidden={pane.collapsed || undefined}
      >
        <div className="ui-chat-list-head">
          <Heading level={1} size="title" className="ui-visually-hidden">
            {title}
          </Heading>
          <Button variant="ghost" size="sm" aria-pressed={shared} onClick={() => setShared((s) => !s)}>
            {t('conversations.sharedWithMe')}
          </Button>
          <IconButton
            icon="clock"
            label={t('routines.title')}
            onClick={() => go(routePath({ workspace, section: 'conversations', item: routinesItem() }))}
          />
          <IconButton
            icon="archive"
            label={t('conversations.showArchivedTitle')}
            aria-pressed={archived}
            onClick={() => setArchived((a) => !a)}
          />
          <Button variant="primary" size="sm" icon="plus" onClick={create} loading={creating}>
            {t('conversations.new')}
          </Button>
          {!pane.phone && (
            <IconButton
              ref={collapse}
              icon="chevron-start"
              label={t('conversations.pane.collapse')}
              aria-expanded={true}
              onClick={() => toggle(true)}
            />
          )}
        </div>
        {error && <Notice tone="danger">{error}</Notice>}
        {list.error && <Notice tone="danger">{list.error}</Notice>}
        {rows === undefined && !list.error && (
          <div className="ui-chat-list-loading" aria-busy="true">
            <VisuallyHidden>{t('app.loading')}</VisuallyHidden>
            <Skeleton width="70%" />
            <Skeleton width="40%" />
            <Skeleton width="80%" />
            <Skeleton width="35%" />
          </div>
        )}
        {rows?.length === 0 &&
          (shared ? (
            <EmptyState title={t('conversations.nothingShared')} />
          ) : archived ? (
            <EmptyState title={t('conversations.nothingArchived')} />
          ) : (
            <EmptyState
              title={t('conversations.none')}
              actions={
                <ButtonLink href={buildHref} icon="apps" size="sm">
                  {t('apps.builder.build')}
                </ButtonLink>
              }
            >
              {t('conversations.noneHelp')}
            </EmptyState>
          ))}
        {rows && rows.length > 0 && (
          <div className="ui-chat-rows">
            <Rows label={title}>
              {rows.map((c) => (
                <Row
                  key={c.id}
                  href={link(c.id)}
                  open={openConversation}
                  current={c.id === openId}
                  title={conversationTitle(c)}
                  leading={<RowMark c={c} unread={isUnread(seen, c)} />}
                  status={
                    c.pending_questions > 0 ? (
                      <Badge tone="warning">
                        {c.pending_questions > 1
                          ? t('conversations.row.needsYouMany', { count: c.pending_questions })
                          : t('conversations.row.needsYou')}
                      </Badge>
                    ) : undefined
                  }
                  detail={
                    <>
                      {c.model && (
                        <span className="ui-chat-row-model" title={`${c.model.provider} / ${c.model.model_id}`}>
                          {c.model.model_id}
                        </span>
                      )}
                      {c.origin && <span className="ui-chat-origin">{t(`conversations.origin.${c.origin.kind}`)}</span>}
                      {c.role !== 'owner' && <span>{t('conversations.sharedBy', { owner: c.owner.name })}</span>}
                      <time dateTime={c.updated_at} title={f.dateTime(c.updated_at)}>
                        {f.relative(c.updated_at)}
                      </time>
                    </>
                  }
                />
              ))}
            </Rows>
          </div>
        )}
        {rows && rows.length > 0 && !archived && !shared && (
          <div className="ui-chat-list-foot">
            <ButtonLink href={buildHref} icon="apps" variant="ghost" size="sm">
              {t('apps.builder.build')}
            </ButtonLink>
          </div>
        )}
      </section>
      {!pane.phone && !pane.collapsed && <ListResizer width={pane.width} container={layout} onResize={pane.setWidth} />}
      {openId ? (
        <div
          style={{ display: 'contents' }}
          onPointerDownCapture={() => retireScratch(workspace, openId)}
          onKeyDownCapture={() => retireScratch(workspace, openId)}
          onChangeCapture={() => retireScratch(workspace, openId)}
          onDropCapture={() => retireScratch(workspace, openId)}
          onPasteCapture={() => retireScratch(workspace, openId)}
        >
          <ConversationView
            key={openId}
            workspace={workspace}
            id={openId}
            backHref={link()}
            onChanged={() => {
              retireScratch(workspace, openId)
              list.reload()
            }}
            streams={streams}
            buildHref={builderPath(workspace, { kind: 'conversation', conversation: openId })}
            onTitle={onTitle}
          />
        </div>
      ) : (
        <section className="ui-chat ui-chat-none">
          <EmptyState title={t('conversations.pick')} />
        </section>
      )}
    </div>
  )
}
