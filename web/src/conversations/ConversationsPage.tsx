import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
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
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Heading } from '../ui/Heading'
import { IconButton } from '../ui/IconButton'
import { Input } from '../ui/Input'
import { MenuItem, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { Row, Rows } from '../ui/Rows'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, writeDraft } from '../uiState'
import { type TrashAction, TrashDialog } from './ConversationTrash'
import { ConversationView } from './ConversationView'
import './Conversations.css'
import { FirstConversation, hasUnsentFirstMessage } from './FirstConversation'
import { ListResizer, useListPane } from './ListPane'
import { isUnread, useSeen } from './seen'
import { createConversation } from './startConversation'
import { conversationListTitle } from './title'
import type { EventSourceFactory } from './useConversationStream'

type Props = {
  workspace: number
  open?: string
  streams?: EventSourceFactory
  deskNavigation?: DeskConversationNavigation
}

export type DeskConversationNavigation = {
  showList: boolean
  openIds: readonly number[]
  changes: EventTarget
}

export function conversationId(open: string | undefined): number | null {
  return open && /^\d+$/.test(open) ? Number(open) || null : null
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

type Scope = { archived: boolean; shared: boolean }
type ScopeChoice = 'mine' | 'shared' | 'archived'

const SCOPES: Record<string, Scope> = {
  mine: { archived: false, shared: false },
  shared: { archived: false, shared: true },
  archived: { archived: true, shared: false },
  'shared-archived': { archived: true, shared: true },
}

const scopeKey = (workspace: number) => draftKey('conversation-list', workspace)

function readScope(workspace: number): Scope {
  return SCOPES[readDraft(scopeKey(workspace)) ?? 'mine'] ?? SCOPES.mine
}

function writeScope(workspace: number, scope: Scope) {
  const name = Object.keys(SCOPES).find(
    (k) => SCOPES[k].archived === scope.archived && SCOPES[k].shared === scope.shared,
  )
  writeDraft(scopeKey(workspace), name && name !== 'mine' ? name : null)
}

function scopeChoice({ archived, shared }: Scope): ScopeChoice {
  return shared ? 'shared' : archived ? 'archived' : 'mine'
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

function Conversations({ workspace, open, streams, deskNavigation }: Props) {
  const t = useT()
  const go = useNavigate()
  const openInTab = useOpenInTab()
  const place = useContext(PlaceContext)
  const scratchKey = `${workspace}:${place?.desk ?? 'main'}:${place?.id ?? 'whole'}`
  const paneKey = `${workspace}:${place?.pane ?? 'whole'}`
  const f = useFormat()
  const [scope, setScope] = useState(() => readScope(workspace))
  const { archived, shared } = scope
  const chooseScope = (next: Scope) => {
    setScope(next)
    writeScope(workspace, next)
  }
  const showList = deskNavigation?.showList ?? true
  const list = useLoad(
    () => (showList ? fetchList(workspace, archived, shared) : Promise.resolve(undefined)),
    [workspace, archived, shared, showList],
  )
  const reload = list.reload
  const changes = deskNavigation?.changes
  useEffect(() => {
    if (!showList || !changes) return
    changes.addEventListener('change', reload)
    return () => changes.removeEventListener('change', reload)
  }, [changes, reload, showList])
  const onChanged = () => {
    if (changes) changes.dispatchEvent(new Event('change'))
    else reload()
  }
  const view = viewOf(workspace, archived, shared)
  const [polled, setPolled] = useState<(Listed & { settled: number | undefined }) | null>(null)
  const current = polled && polled.settled === list.settled && polled.view === view ? polled : list.data
  const rows = showList && current?.view === view ? current.rows : undefined
  usePoll(
    needsAttention(rows) ? () => fetchList(workspace, archived, shared) : null,
    (next) => setPolled({ ...next, settled: list.settled }),
    [workspace, archived, shared, list.settled, needsAttention(rows)],
  )
  const openId = conversationId(open)
  const openIds = useMemo(() => (openId ? [openId] : []), [openId])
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
  const layout = useRef<HTMLDivElement>(null)
  const pane = useListPane(layout)
  const showFirst =
    rows !== undefined &&
    !shared &&
    !archived &&
    openId === null &&
    (!pane.compact || rows.length === 0 || hasUnsentFirstMessage(workspace))
  const seen = useSeen(workspace, rows, deskNavigation?.openIds ?? openIds, !archived && !shared)
  const title =
    shared && archived
      ? t('conversations.sharedArchived')
      : shared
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
  const [trash, setTrash] = useState<TrashAction | null>(null)
  const showTrash = (c?: ConversationListItem) => {
    const user = sessionUser()
    if (user !== null) setTrash({ workspace, user, target: c && { id: c.id, name: conversationListTitle(c) } })
  }
  const [renaming, setRenaming] = useState<ConversationListItem | null>(null)
  const [draft, setDraft] = useState('')
  const [renameBusy, setRenameBusy] = useState(false)
  const [renamed, setRenamed] = useState(0)
  const [renameError, setRenameError] = useState<string | null>(null)
  const renameSaving = useRef(false)
  const rename = async () => {
    if (!renaming || renameSaving.current) return
    if (!draft.trim() || draft === renaming.title) {
      setRenaming(null)
      return
    }
    renameSaving.current = true
    setRenameBusy(true)
    setRenameError(null)
    const s = steps(mounted)
    try {
      await api(`${ws(workspace)}/conversations/${renaming.id}`, { method: 'PATCH', body: { title: draft } })
      if (!s.ok()) return
      setRenaming(null)
      setRenamed((n) => n + 1)
      onChanged()
    } catch (e) {
      if (s.ok()) setRenameError(errorText(e))
    } finally {
      renameSaving.current = false
      if (mounted.current) setRenameBusy(false)
    }
  }
  const link = (id?: number) => routePath({ workspace, section: 'conversations', item: id ? String(id) : undefined })
  const openConversation = (href: string) => (openId ? openInTab(href) : go(href))
  const emptyTitle =
    rows?.length === 0 && !showFirst
      ? shared
        ? t(archived ? 'conversations.nothingSharedArchived' : 'conversations.nothingShared')
        : t(archived ? 'conversations.nothingArchived' : 'conversations.none')
      : null
  const listEmpty = emptyTitle && (pane.compact || openId !== null)
  const detailStatus =
    emptyTitle ?? (rows?.length ? t(pane.collapsed ? 'conversations.pickCollapsed' : 'conversations.pick') : null)
  const collapse = useRef<HTMLButtonElement>(null)
  const expand = useRef<HTMLButtonElement>(null)
  const moveFocus = useRef(false)
  useEffect(() => {
    if (!moveFocus.current) return
    moveFocus.current = false
    if (pane.collapsed) expand.current?.focus()
    else collapse.current?.focus()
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
        if (!s.ok()) return
        if (scratch.get(scratchKey) === existing) {
          if (current?.role === 'owner' && !current.archived_at && current.updated_at === existing.updated_at) {
            if (openId !== existing.id) openConversation(link(existing.id))
            return
          }
          retireScratch(workspace, existing.id)
        }
      }
      let pending = creatingScratch.get(scratchKey)
      if (!pending) {
        const same = sameSession()
        pending = createConversation(workspace).then((c) => {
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
      onChanged()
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
      className="ui-chat-layout"
      data-open={openId ? 'conversation' : 'list'}
      data-compact={pane.compact || undefined}
      data-first={showFirst || undefined}
      data-collapsed={(showList && pane.collapsed) || undefined}
      data-transcript-only={!showList || undefined}
      style={showList ? pane.style : undefined}
    >
      {showList && pane.collapsed && (
        <section className="ui-chat-list ui-chat-pane-rail" aria-label={t('shell.sections.conversations')}>
          <Button ref={expand} icon="chevron-end" aria-expanded={false} onClick={() => toggle(false)} size="sm">
            {t('conversations.pane.expandShort')}
          </Button>
        </section>
      )}
      {showList && (
        <section
          className="ui-chat-list"
          aria-label={t('shell.sections.conversations')}
          hidden={pane.collapsed || undefined}
        >
          <div className="ui-chat-list-head">
            <div className="ui-chat-list-bar">
              <Heading level={1} size="title" className="ui-chat-list-title">
                {t('shell.sections.conversations')}
              </Heading>
              <Button variant={openId ? 'secondary' : 'primary'} icon="plus" onClick={create} loading={creating}>
                {t('conversations.new')}
              </Button>
              <IconButton icon="trash" label={t('conversations.trash')} onClick={() => showTrash()} />
              {!pane.compact && (
                <IconButton
                  ref={collapse}
                  icon="chevron-start"
                  label={t('conversations.pane.collapseShort')}
                  aria-expanded
                  onClick={() => toggle(true)}
                />
              )}
            </div>
            <div className="ui-chat-list-views">
              <SegmentedControl
                className="ui-chat-switch"
                size="sm"
                label={t('conversations.list.label')}
                value={scopeChoice(scope)}
                onChange={(choice) => chooseScope(SCOPES[choice])}
                options={[
                  { value: 'mine', label: t('conversations.list.mine') },
                  {
                    value: 'shared',
                    label: t('conversations.list.shared'),
                    accessibleName: t('conversations.sharedWithMe'),
                  },
                  { value: 'archived', label: t('conversations.archived') },
                ]}
              />
              <ButtonLink
                variant="ghost"
                className="ui-chat-routines"
                size="sm"
                icon="clock"
                href={routePath({ workspace, section: 'conversations', item: routinesItem() })}
              >
                {t('routines.title')}
              </ButtonLink>
            </div>
          </div>
          {(shared || archived) && (
            <div className="ui-chat-list-scope">
              <Heading level={2} size="title">
                {title}
              </Heading>
              {shared && (
                <Button
                  variant="secondary"
                  className="ui-chat-filter"
                  size="sm"
                  icon="archive"
                  aria-pressed={archived}
                  onClick={() => chooseScope({ shared: true, archived: !archived })}
                >
                  {t('conversations.sharedArchive')}
                </Button>
              )}
            </div>
          )}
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
          {(pane.compact || openId !== null) && (
            <div aria-live="polite" className={listEmpty ? undefined : 'ui-visually-hidden'}>
              {listEmpty && <EmptyState title={emptyTitle} />}
            </div>
          )}
          {rows && rows.length > 0 && (
            <div className="ui-chat-rows">
              <Rows label={title}>
                {rows.map((c) => (
                  <Row
                    key={c.id}
                    href={link(c.id)}
                    open={openConversation}
                    current={c.id === openId}
                    title={<bdi>{conversationListTitle(c)}</bdi>}
                    leading={<RowMark c={c} unread={isUnread(seen, c)} />}
                    actions={
                      c.role === 'owner' ? (
                        <MoreMenu label={t('conversations.moreNamed', { name: conversationListTitle(c) })}>
                          <MenuItem
                            icon="edit"
                            label={t('conversations.renameNamed', { name: conversationListTitle(c) })}
                            onSelect={() => {
                              setDraft(c.title)
                              setRenameError(null)
                              setRenaming(c)
                            }}
                          >
                            {t('conversations.rename')}
                          </MenuItem>
                          <MenuItem
                            icon="trash"
                            tone="danger"
                            disabled={c.running || c.pending_questions > 0 || c.state_unknown}
                            onSelect={() => showTrash(c)}
                          >
                            {t('conversations.moveToTrash')}
                          </MenuItem>
                        </MoreMenu>
                      ) : undefined
                    }
                    detail={
                      <>
                        {c.pending_questions > 0 && (
                          <Badge tone="warning">
                            {c.pending_questions > 1
                              ? t('conversations.row.needsYouMany', { count: c.pending_questions })
                              : t('conversations.row.needsYou')}
                          </Badge>
                        )}
                        {c.model && (
                          <bdi className="ui-chat-row-model" title={`${c.model.provider} / ${c.model.model_id}`}>
                            {c.model.model_id}
                          </bdi>
                        )}
                        {c.origin && (
                          <span className="ui-chat-origin">{t(`conversations.origin.${c.origin.kind}`)}</span>
                        )}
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
        </section>
      )}
      {trash && trash.workspace === workspace && trash.user === sessionUser() && (
        <TrashDialog
          action={trash}
          close={() => setTrash(null)}
          changed={(removed) => {
            if (removed) {
              retireScratch(workspace, removed)
              if (removed === openId) go(link())
            }
            onChanged()
          }}
        />
      )}
      <Dialog
        open={renaming !== null}
        onClose={() => setRenaming(null)}
        title={t('conversations.rename')}
        size="sm"
        actions={
          <>
            <Button variant="ghost" onClick={() => setRenaming(null)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" form="conversation-rename" loading={renameBusy}>
              {t('conversations.save')}
            </Button>
          </>
        }
      >
        <form
          id="conversation-rename"
          onSubmit={(e) => {
            e.preventDefault()
            void rename()
          }}
        >
          <Input
            aria-label={t('conversations.titleField')}
            dir="auto"
            value={draft}
            maxLength={200}
            onChange={(e) => setDraft(e.target.value)}
          />
          {renameError && <Notice tone="danger">{renameError}</Notice>}
        </form>
      </Dialog>
      {showList && !pane.compact && !pane.collapsed && (
        <ListResizer width={pane.width} container={layout} onResize={pane.setWidth} />
      )}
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
              onChanged()
            }}
            refresh={renamed}
            streams={streams}
            buildHref={builderPath(workspace, { kind: 'conversation', conversation: openId })}
            onTitle={onTitle}
          />
        </div>
      ) : showFirst ? (
        <section className="ui-chat ui-chat-none">
          <FirstConversation
            workspace={workspace}
            autoFocus={!pane.compact && rows.length === 0}
            onStarted={onChanged}
          />
        </section>
      ) : (
        !pane.compact && (
          <Page layout="form">
            <div role="status">{detailStatus && <EmptyState title={detailStatus} />}</div>
          </Page>
        )
      )}
    </div>
  )
}
