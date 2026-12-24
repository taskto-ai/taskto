import { type KeyboardEvent, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api, errorText, type Me, type Space, type Workspace, ws } from '../api'
import type {
  SearchCardResult,
  SearchConversationResult,
  SearchPalette,
  SearchPlaceApp,
  SearchPlaceBoard,
  SearchPlaceSpace,
  SearchRecordResult,
  SearchResult,
} from '../api.gen'
import { appPath } from '../apps/route'
import { type Key, useT } from '../i18n'
import { docIcon, documentTitle } from '../knowledge/docs'
import { useLoad } from '../load'
import { boardItem, documentItem, routePath, type Section, useNavigate, useOpenBeside } from '../router'
import { Snippet } from '../search/Search'
import { spaceLabel } from '../spaces'
import type { Theme } from '../theme'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Icon, type IconName } from '../ui/Icon'
import { Input } from '../ui/Input'
import { keyboardHint } from '../ui/keyboardHint'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { actionMatches, actionTitle, type PaletteAction, paletteActions } from './actions'
import { fold } from './fold'
import { PALETTE_GROUPS, type PaletteGroup, type RecentItem, readRecent, rememberRecent } from './recent'
import { usePaletteSearch } from './usePaletteSearch'
import './palette.css'

const GROUP_LABEL: Record<PaletteGroup | 'actions' | 'recent', Key> = {
  actions: 'palette.groups.actions',
  recent: 'palette.recent',
  apps: 'palette.groups.apps',
  boards: 'palette.groups.boards',
  spaces: 'palette.groups.spaces',
  documents: 'palette.groups.documents',
  cards: 'palette.groups.cards',
  records: 'palette.groups.records',
  conversations: 'palette.groups.conversations',
}

const GROUP_ICON: Record<PaletteGroup, IconName> = {
  apps: 'apps',
  boards: 'boards',
  spaces: 'folder',
  documents: 'file',
  cards: 'boards',
  records: 'apps',
  conversations: 'conversations',
}

const ACTION_ICON: Record<string, IconName> = {
  goHome: 'home',
  goConversations: 'conversations',
  goKnowledge: 'knowledge',
  goFiles: 'folder',
  goBoards: 'boards',
  goApps: 'apps',
  goInbox: 'bell',
  goSettings: 'settings',
  newConversation: 'plus',
  buildApp: 'apps',
  browseTemplates: 'apps',
  themeLight: 'sun',
  themeDark: 'moon',
  themeSystem: 'contrast',
  settingsTokens: 'settings',
  settingsSessions: 'settings',
  settingsMembers: 'settings',
  settingsSpaces: 'folder',
}

type Entry = {
  id: string
  group: PaletteGroup | 'actions' | 'recent'
  title: string
  detail: string
  path: string
  icon: IconName
  snippet?: SearchResult['snippet']
  snippetPath?: string
  action?: PaletteAction
  recent?: RecentItem
}

function actionIcon(id: string): IconName {
  if (id.startsWith('switchWorkspace')) return 'folder'
  if (id.startsWith('settings:')) return 'settings'
  return ACTION_ICON[id] ?? 'search'
}

function named(spaces: Space[], id: number, name: string, kind?: string): string {
  const known = spaces.find((s) => s.id === id)
  if (known) return spaceLabel(known)
  if (kind === 'private') return spaceLabel({ kind: 'private', name })
  return name
}

function listedSpaces(
  results: SearchPalette | null,
  spaces: Space[],
  query: string,
  label: string,
): SearchPlaceSpace[] {
  const found = results?.places.spaces ?? []
  const needle = fold(query.trim())
  if (needle.length < 2 || !fold(label).includes(needle)) return found
  const have = new Set(found.map((s) => s.id))
  const extra = spaces
    .filter((s) => s.kind === 'private' && !have.has(s.id))
    .map((s) => ({ id: s.id, name: s.name, kind: s.kind }))
  return [...extra, ...found]
}

export function Palette({
  me,
  workspace,
  section,
  onClose,
  setTheme,
}: {
  me: Me
  workspace: Workspace
  section: Section
  onClose: () => void
  setTheme: (theme: Theme) => void
}) {
  const t = useT()
  const navigate = useNavigate()
  const { beside, available } = useOpenBeside()
  const listId = useId()
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const [actionError, setActionError] = useState<string | null>(null)
  const open = useRef(true)
  const actionPending = useRef(false)
  useLayoutEffect(() => {
    open.current = true
    return () => {
      open.current = false
    }
  }, [])
  const spaces = useLoad(
    () => api<{ spaces: Space[] }>(`${ws(workspace.id)}/spaces`).then((r) => r.spaces),
    [workspace.id],
  )
  const search = usePaletteSearch(workspace.id, query)
  const known = spaces.data ?? []
  const actions = paletteActions(me, workspace, section).filter((action) => actionMatches(action, query, t))
  const recent = query.trim() ? [] : readRecent(me.user.id, workspace.id)
  const entries = useMemo(
    () => buildEntries(t, workspace.id, known, query, search.results, actions, recent),
    [t, workspace.id, known, query, search.results, actions, recent],
  )
  const signature = entries.map((e) => e.id).join('\n')
  const seen = useRef(signature)
  const activeIndex = entries.length === 0 ? 0 : Math.min(active, entries.length - 1)
  const current = entries[activeIndex]
  const activeId = current ? `${listId}-opt-${activeIndex}` : undefined
  useLayoutEffect(() => {
    const list = document.getElementById(listId)
    if (seen.current !== signature) {
      seen.current = signature
      setActive(0)
      if (list) list.scrollTop = 0
      return
    }
    if (!activeId || !list) return
    const option = document.getElementById(activeId)
    if (!option) return
    const row = option.getBoundingClientRect()
    const view = list.getBoundingClientRect()
    if (row.top < view.top || row.height > view.height) list.scrollTop += row.top - view.top
    else if (row.bottom > view.bottom) list.scrollTop += row.bottom - view.bottom
  }, [activeId, listId, signature])

  const close = () => {
    open.current = false
    onClose()
  }

  const choose = async (index: number, shift: boolean) => {
    const entry = entries[index]
    if (!entry || actionPending.current || !open.current) return
    const openPath = (path: string) => {
      if (!open.current) return
      close()
      if (shift && available) beside(path)
      else navigate(path)
    }
    setActionError(null)
    if (entry.action) {
      actionPending.current = true
      try {
        await entry.action.run({ workspace: workspace.id, section, open: openPath, close, setTheme })
      } catch (error) {
        if (open.current) setActionError(errorText(error))
      } finally {
        actionPending.current = false
      }
      return
    }
    if (entry.recent) rememberRecent(me.user.id, workspace.id, entry.recent)
    else
      rememberRecent(me.user.id, workspace.id, {
        id: entry.id,
        group: entry.group as PaletteGroup,
        title: entry.title,
        detail: entry.detail,
        path: entry.path,
      })
    openPath(entry.path)
  }

  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      if (entries.length === 0) return
      setActive((i) => {
        const at = Math.min(i, entries.length - 1)
        return e.key === 'ArrowDown' ? (at + 1) % entries.length : (at - 1 + entries.length) % entries.length
      })
    } else if (e.key === 'Home') {
      e.preventDefault()
      setActive(0)
    } else if (e.key === 'End') {
      e.preventDefault()
      setActive(Math.max(entries.length - 1, 0))
    } else if (e.key === 'Enter') {
      e.preventDefault()
      choose(activeIndex, e.shiftKey)
    }
  }

  const groups = groupEntries(entries)
  const shownError = actionError ?? search.error

  return (
    <Dialog open bare onClose={close} size="md" title={<VisuallyHidden>{t('palette.title')}</VisuallyHidden>}>
      <div className="palette">
        <Input
          role="combobox"
          aria-expanded={entries.length > 0}
          aria-controls={listId}
          aria-activedescendant={activeId}
          aria-autocomplete="list"
          aria-label={t('palette.title')}
          placeholder={t('palette.placeholder')}
          value={query}
          maxLength={500}
          className="palette-input"
          data-autofocus
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={onKey}
        />
        {shownError && (
          <p className="palette-error" role="alert">
            {shownError}
          </p>
        )}
        {search.searching && (
          <p className="palette-status" role="status">
            {t('palette.searching')}
          </p>
        )}
        {!search.searching && !shownError && query.trim().length >= 2 && entries.length === 0 && (
          <div role="status">
            <EmptyState title={t('palette.noResults')} />
          </div>
        )}
        {query.trim().length === 1 && <p className="palette-status">{t('palette.shortQuery')}</p>}
        <div className="palette-list" id={listId} role="listbox" aria-label={t('palette.title')}>
          {groups.map((group) => (
            <fieldset key={group.key} className="palette-group" aria-label={t(GROUP_LABEL[group.key])}>
              <div className="palette-group-label">{t(GROUP_LABEL[group.key])}</div>
              {group.entries.map((entry) => {
                const index = entries.indexOf(entry)
                const selected = entry === current
                return (
                  <div
                    key={entry.id}
                    id={`${listId}-opt-${index}`}
                    role="option"
                    tabIndex={-1}
                    aria-selected={selected}
                    className="palette-option"
                    onMouseMove={() => setActive(index)}
                    onClick={() => choose(index, false)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault()
                        choose(index, e.shiftKey)
                      }
                    }}
                  >
                    <Icon name={entry.icon} size={18} />
                    <span className="palette-option-text">
                      <span className="palette-option-title" dir="auto">
                        {entry.title}
                      </span>
                      {entry.detail && (
                        <span className="palette-option-detail" dir="auto">
                          {entry.detail}
                        </span>
                      )}
                      {entry.snippet && entry.snippet.length > 0 && (
                        <Snippet pieces={entry.snippet} path={entry.snippetPath} />
                      )}
                    </span>
                  </div>
                )
              })}
            </fieldset>
          ))}
        </div>
        <p className={keyboardHint('palette-hint')}>{t(available ? 'palette.hint' : 'palette.hintInPlace')}</p>
      </div>
    </Dialog>
  )
}

function groupEntries(entries: Entry[]): { key: Entry['group']; entries: Entry[] }[] {
  const order: Entry['group'][] = ['actions', 'recent', ...PALETTE_GROUPS]
  return order
    .map((key) => ({ key, entries: entries.filter((e) => e.group === key) }))
    .filter((g) => g.entries.length > 0)
}

function buildEntries(
  t: ReturnType<typeof useT>,
  workspace: number,
  spaces: Space[],
  query: string,
  results: SearchPalette | null,
  actions: PaletteAction[],
  recent: RecentItem[],
): Entry[] {
  const entries: Entry[] = actions.map((action) => ({
    id: action.id,
    group: 'actions',
    title: actionTitle(action, t),
    detail: '',
    path: '',
    icon: actionIcon(action.id),
    action,
  }))
  for (const item of recent) {
    entries.push({
      id: `recent:${item.id}`,
      group: 'recent',
      title: item.title,
      detail: item.detail,
      path: item.path,
      icon: GROUP_ICON[item.group],
      recent: item,
    })
  }
  const label = (id: number, name: string, kind?: string) => named(spaces, id, name, kind)
  const privateLabel = t('knowledge.spaces.private')
  if (!results) {
    for (const space of listedSpaces(null, spaces, query, privateLabel)) entries.push(spaceEntry(workspace, space))
    return entries
  }
  for (const app of results.places.apps ?? []) entries.push(appEntry(workspace, app, label))
  for (const board of results.places.boards ?? []) entries.push(boardEntry(workspace, board, label))
  for (const space of listedSpaces(results, spaces, query, privateLabel)) entries.push(spaceEntry(workspace, space))
  for (const doc of results.docs ?? []) entries.push(docEntry(t, workspace, doc, label))
  for (const card of results.cards ?? []) entries.push(cardEntry(workspace, card, label))
  for (const record of results.records ?? []) entries.push(recordEntry(workspace, record, label))
  for (const conversation of results.conversations ?? []) entries.push(conversationEntry(t, workspace, conversation))
  return entries
}

function appEntry(workspace: number, app: SearchPlaceApp, label: (id: number, name: string) => string): Entry {
  return {
    id: `app:${app.space_id}:${app.app_id}`,
    group: 'apps',
    title: app.name,
    detail: label(app.space_id, app.space_name),
    path: appPath(workspace, app.space_id, app.app_id),
    icon: 'apps',
  }
}

function boardEntry(workspace: number, board: SearchPlaceBoard, label: (id: number, name: string) => string): Entry {
  return {
    id: `board:${board.board_id}`,
    group: 'boards',
    title: board.name,
    detail: label(board.space_id, board.space_name),
    path: routePath({ workspace, section: 'boards', item: boardItem(board.space_id, board.board_id) }),
    icon: 'boards',
  }
}

function spaceEntry(workspace: number, space: SearchPlaceSpace): Entry {
  const title = space.kind === 'private' ? spaceLabel({ kind: 'private', name: space.name }) : space.name
  return {
    id: `space:${space.id}`,
    group: 'spaces',
    title,
    detail: '',
    path: routePath({ workspace, section: 'knowledge', item: String(space.id) }),
    icon: 'folder',
  }
}

function docEntry(
  t: ReturnType<typeof useT>,
  workspace: number,
  doc: SearchResult,
  label: (id: number, name: string) => string,
): Entry {
  const title = documentTitle(doc)
  const space = label(doc.space_id, doc.space_name)
  return {
    id: `doc:${doc.space_id}:${doc.path}`,
    group: 'documents',
    title,
    detail: title === doc.path ? space : t('palette.documentDetail', { space, path: doc.path }),
    path: routePath({ workspace, section: 'knowledge', item: documentItem(doc.space_id, doc.path) }),
    icon: docIcon(doc.path),
    snippet: doc.snippet,
    snippetPath: doc.path,
  }
}

function cardEntry(workspace: number, card: SearchCardResult, label: (id: number, name: string) => string): Entry {
  return {
    id: `card:${card.card_id}`,
    group: 'cards',
    title: card.title,
    detail: label(card.space_id, card.space_name),
    path: routePath({
      workspace,
      section: 'boards',
      item: boardItem(card.space_id, card.board_id, card.card_id),
    }),
    icon: 'boards',
    snippet: card.snippet,
  }
}

function recordEntry(
  workspace: number,
  record: SearchRecordResult,
  label: (id: number, name: string) => string,
): Entry {
  return {
    id: `record:${record.app_id}:${record.record_id}`,
    group: 'records',
    title: record.app_name,
    detail: label(record.space_id, record.space_name),
    path: appPath(workspace, record.space_id, record.app_id),
    icon: 'apps',
    snippet: record.snippet,
  }
}

function conversationEntry(
  t: ReturnType<typeof useT>,
  workspace: number,
  conversation: SearchConversationResult,
): Entry {
  return {
    id: `conversation:${conversation.conversation_id}`,
    group: 'conversations',
    title: conversation.title || t('search.conversations.untitled'),
    detail: '',
    path: routePath({ workspace, section: 'conversations', item: String(conversation.conversation_id) }),
    icon: 'conversations',
    snippet: conversation.snippet,
  }
}
