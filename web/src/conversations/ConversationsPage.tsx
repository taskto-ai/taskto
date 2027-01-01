import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { ApiError, api, type Conversation, type ConversationListItem, errorText, forAccount, ws } from '../api'
import { builderPath } from '../apps/route'
import { usePoll } from '../boards/poll'
import { onChatPreferencesSaved } from '../chatPreferences'
import { useT } from '../i18n'
import { focusLost } from '../knowledge/focus'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { PlaceContext, routePath, useNavigate, useOpenInTab, usePlaceTitle } from '../router'
import { isRoutinesItem, RoutinesPage, routinesItem } from '../routines/RoutinesPage'
import { onSessionChange, SessionEnded, sameLogin, sameSession, sessionUser, steps } from '../session'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { GroupLabel } from '../ui/GroupLabel'
import { IconButton } from '../ui/IconButton'
import { Input } from '../ui/Input'
import { MenuItem } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PaneHead, PaneLink, PaneMore } from '../ui/PaneHead'
import { PaperPlane } from '../ui/PaperPlane'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, writeDraft } from '../uiState'
import { isAgentDraft } from './agentDraft'
import { ConversationSearch, listShortcut } from './ConversationSearch'
import { type TrashAction, TrashDialog } from './ConversationTrash'
import { ConversationView } from './ConversationView'
import { conversationListTitle } from './title'
import './Conversations.css'
import { ConversationRows } from './ConversationRows'
import { FirstConversation, hasUnsentFirstMessage } from './FirstConversation'
import { ListResizer, useListPane } from './ListPane'
import { useSeen } from './seen'
import { createConversation } from './startConversation'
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

onChatPreferencesSaved((workspace) => {
  for (const key of scratch.keys()) if (key.startsWith(`${workspace}:`)) scratch.delete(key)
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

function Conversations({ workspace, open, streams, deskNavigation }: Props) {
  const t = useT()
  const go = useNavigate()
  const openInTab = useOpenInTab()
  const place = useContext(PlaceContext)
  const scratchKey = `${workspace}:${place?.desk ?? 'main'}:${place?.id ?? 'whole'}`
  const paneKey = `${workspace}:${place?.pane ?? 'whole'}`
  const [scope, setScope] = useState(() => readScope(workspace))
  const { archived, shared } = scope
  const [selection, setSelection] = useState<ReadonlySet<number> | null>(null)
  const chooseScope = (next: Scope) => {
    setSelection(null)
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
  const fresh = isAgentDraft(open) ? open : undefined
  const showFirst =
    !!fresh ||
    (rows !== undefined &&
      !shared &&
      !archived &&
      openId === null &&
      (!pane.compact || rows.length === 0 || hasUnsentFirstMessage(workspace)))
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
  const [searching, setSearching] = useState(false)
  const closeSearch = useCallback(() => setSearching(false), [])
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

  const selecting = selection !== null
  const wasSelecting = useRef(false)
  useEffect(() => {
    if (wasSelecting.current && !selecting && focusLost())
      layout.current?.querySelector<HTMLElement>('.ui-pane-actions [aria-haspopup="menu"]')?.focus()
    wasSelecting.current = selecting
  }, [selecting])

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
        pending = createConversation(workspace, { defaults: 'all' }).then((c) => {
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
      data-open={openId || fresh ? 'conversation' : 'list'}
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
          onKeyDown={(e) =>
            listShortcut(e, {
              workspace,
              rows,
              current: openId,
              create,
              search: () => setSearching(true),
              open: (id) => openConversation(link(id)),
            })
          }
        >
          <PaneHead
            title={t('shell.sections.conversations')}
            actions={
              <>
                <IconButton
                  size="sm"
                  icon="search"
                  label={t(shared ? 'conversations.find.sharedTitle' : 'conversations.find.title')}
                  aria-keyshortcuts="Alt+Shift+F"
                  onClick={() => setSearching(true)}
                />
                <Button
                  size="sm"
                  aria-keyshortcuts="Alt+Shift+N"
                  variant={openId ? 'secondary' : 'primary'}
                  onClick={create}
                  loading={creating}
                >
                  {t('conversations.new')}
                </Button>
                <PaneMore label={t('conversations.moreNamed', { name: t('shell.sections.conversations') })}>
                  {!archived && !shared && !!rows?.length && (
                    <MenuItem icon="check" onSelect={() => setSelection(new Set())}>
                      {t('conversations.list.selectMany')}
                    </MenuItem>
                  )}
                  <MenuItem icon="trash" onSelect={() => showTrash()}>
                    {t('conversations.trash')}
                  </MenuItem>
                </PaneMore>
                {!pane.compact && (
                  <IconButton
                    ref={collapse}
                    size="sm"
                    icon="chevron-start"
                    label={t('conversations.pane.collapseShort')}
                    aria-expanded
                    onClick={() => toggle(true)}
                  />
                )}
              </>
            }
          >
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
            <PaneLink icon="clock" href={routePath({ workspace, section: 'conversations', item: routinesItem() })}>
              {t('routines.title')}
            </PaneLink>
          </PaneHead>
          {(shared || archived) && (
            <div className="ui-chat-list-scope">
              <GroupLabel as="h2">{title}</GroupLabel>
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
              {listEmpty && <EmptyState icon={pane.compact ? <PaperPlane landing /> : undefined} title={emptyTitle} />}
            </div>
          )}
          {rows && rows.length > 0 && (
            <ConversationRows
              key={view}
              changed={onChanged}
              workspace={workspace}
              rows={rows}
              title={title}
              mine={!archived && !shared}
              seen={seen}
              openId={openId}
              link={link}
              openConversation={openConversation}
              trash={showTrash}
              selection={selection}
              setSelection={setSelection}
              rename={(c) => {
                setDraft(c.title)
                setRenameError(null)
                setRenaming(c)
              }}
            />
          )}
        </section>
      )}
      {showList && searching && (
        <ConversationSearch
          key={view}
          shared={shared}
          workspace={workspace}
          close={closeSearch}
          open={openConversation}
        />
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
            rows={rows}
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
          {fresh && (
            <ButtonLink size="sm" icon="back" href={link()}>
              {t('conversations.allConversations')}
            </ButtonLink>
          )}
          <FirstConversation
            key={fresh ?? 'first'}
            draft={fresh}
            workspace={workspace}
            autoFocus={!pane.compact && (Boolean(fresh) || rows?.length === 0)}
            onStarted={onChanged}
          />
        </section>
      ) : (
        !pane.compact && (
          <Page layout="form">
            <div role="status">{detailStatus && <EmptyState icon={<PaperPlane landing />} title={detailStatus} />}</div>
          </Page>
        )
      )}
    </div>
  )
}
