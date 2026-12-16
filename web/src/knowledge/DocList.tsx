import {
  type CSSProperties,
  type MouseEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import type { Doc } from '../api'
import { useFormat, useLocale, useT } from '../i18n'
import { fold } from '../palette/fold'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Skeleton } from '../ui/Skeleton'
import { Tooltip } from '../ui/Tooltip'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { type AgentPrivate, PrivateLock, PrivateMenuItem } from './agentPrivate'
import { docIcon, docName, isWhiteboard } from './docs'
import type { FolderDrop } from './dropUpload'
import { useLoadingStatus } from './loading'

export type Folder = { name: string; path: string; folders: Folder[]; files: Doc[]; count: number }

export function buildTree(
  docs: Doc[],
  collator = new Intl.Collator(undefined, { numeric: true }),
  hideWhiteboards = false,
): Folder {
  const root: Folder = { name: '', path: '', folders: [], files: [], count: 0 }
  const folders = new Map<string, Folder>([['', root]])
  for (const doc of docs) {
    const listed = !(hideWhiteboards && isWhiteboard(doc.path))
    const parts = doc.path.split('/')
    let at = root
    if (listed) at.count++
    for (const name of parts.slice(0, -1)) {
      const path = at.path ? `${at.path}/${name}` : name
      let next = folders.get(path)
      if (!next) {
        next = { name, path, folders: [], files: [], count: 0 }
        folders.set(path, next)
        at.folders.push(next)
      }
      if (listed) next.count++
      at = next
    }
    if (listed) at.files.push(doc)
  }
  const name = (d: Doc) => d.path.split('/').pop() ?? d.path
  for (const f of folders.values()) {
    f.folders.sort((a, b) => collator.compare(a.name, b.name))
    f.files.sort((a, b) => collator.compare(name(a), name(b)))
  }
  return root
}

const hasRows = (tree: Folder) => tree.folders.length > 0 || tree.files.length > 0

const foldersOf = (path: string) =>
  path
    .split('/')
    .slice(0, -1)
    .map((_, i, parts) => parts.slice(0, i + 1).join('/'))

const withFoldersOf = (path: string) => (was: ReadonlySet<string>) => {
  const missing = foldersOf(path).filter((f) => !was.has(f))
  return missing.length === 0 ? was : new Set([...was, ...missing])
}

export type Reveal = { path: string }

const MAX_INDENT = 6

type TreeActions = {
  extraFile?: (path: string) => ReactNode
  extraFolder?: (path: string) => ReactNode
  drop: FolderDrop
  folder: (path: string) => ReactNode
  file: (doc: Doc) => ReactNode
}

export function DocList({
  docs,
  loading,
  current,
  reveal = null,
  marks,
  hideWhiteboards = false,
  onOpen,
  actions,
  onFolderAction,
  onDeleteFolder,
}: {
  docs: Doc[] | undefined
  loading: boolean
  current: string | undefined
  reveal?: Reveal | null
  marks?: AgentPrivate
  hideWhiteboards?: boolean
  onOpen: (path: string) => void
  actions: TreeActions
  onFolderAction?: (path: string, mode: 'rename' | 'move') => void
  onDeleteFolder?: (path: string) => void
}) {
  const t = useT()
  const locale = useLocale()
  useLoadingStatus(loading)
  const [filter, setFilter] = useState('')
  const [collapsed, setCollapsed] = useState<ReadonlySet<string>>(new Set())
  const query = fold(filter).trim()
  const tree = useMemo(() => {
    if (!docs) return null
    const terms = query.split(/\s+/)
    const matches = query
      ? docs.filter((doc) => {
          if (hideWhiteboards && isWhiteboard(doc.path)) return false
          const path = fold(doc.path)
          return terms.every((term) => path.includes(term))
        })
      : docs
    return buildTree(matches, new Intl.Collator(locale, { numeric: true }), hideWhiteboards)
  }, [docs, locale, hideWhiteboards, query])
  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set(current ? foldersOf(current) : []))
  useEffect(() => {
    if (current) setOpen(withFoldersOf(current))
  }, [current])
  useEffect(() => {
    if (reveal) {
      setOpen(withFoldersOf(reveal.path))
      setFilter('')
    }
  }, [reveal])
  const toggle = (path: string) =>
    (query ? setCollapsed : setOpen)((was) => {
      const next = new Set(was)
      if (!next.delete(path)) next.add(path)
      return next
    })

  const list = useRef<HTMLUListElement>(null)
  const [cut, setCut] = useState<ReadonlySet<string>>(new Set())
  const measure = useCallback(() => {
    const el = list.current
    if (!el) return
    const now = new Set<string>()
    for (const name of el.querySelectorAll<HTMLElement>('[data-name-of]')) {
      if (name.scrollWidth > name.clientWidth) now.add(name.dataset.nameOf ?? '')
    }
    setCut((was) => (was.size === now.size && [...now].every((k) => was.has(k)) ? was : now))
  }, [])
  useLayoutEffect(measure)
  const shown = !loading && tree !== null && hasRows(tree)
  useLayoutEffect(() => {
    const el = list.current
    if (!shown || !el || typeof ResizeObserver === 'undefined') return
    const watch = new ResizeObserver(measure)
    watch.observe(el)
    return () => watch.disconnect()
  }, [shown, measure])

  if (loading) {
    return (
      <div className="kb-tree-loading">
        {['60%', '45%', '75%', '55%', '40%', '65%'].map((width) => (
          <Skeleton key={width} width={width} />
        ))}
      </div>
    )
  }
  if (!tree || (!query && !hasRows(tree))) return null
  return (
    <>
      <Input
        type="search"
        size="sm"
        aria-label={t('knowledge.tree.filter')}
        placeholder={t('knowledge.tree.filter')}
        value={filter}
        onChange={(e) => {
          setFilter(e.target.value)
          setCollapsed(new Set())
        }}
      />
      {!hasRows(tree) ? (
        <p role="status">{t('knowledge.tree.noMatches')}</p>
      ) : (
        <ul className="kb-tree" aria-label={t('knowledge.documents')} ref={list}>
          <Level
            folder={tree}
            depth={0}
            actions={actions}
            expanded={query ? (path) => !collapsed.has(path) : (path) => open.has(path)}
            toggle={toggle}
            current={current}
            onOpen={onOpen}
            cut={cut}
            marks={marks}
            onFolderAction={onFolderAction}
            onDeleteFolder={onDeleteFolder}
          />
        </ul>
      )}
    </>
  )
}

function showActions(event: MouseEvent<HTMLElement>) {
  const button = event.currentTarget.closest('.kb-tree-row')?.querySelector<HTMLButtonElement>('[aria-haspopup="menu"]')
  if (!button) return
  event.preventDefault()
  button.click()
}

function Level({
  folder,
  depth,
  expanded,
  toggle,
  current,
  onOpen,
  cut,
  marks,
  actions,
  onFolderAction,
  onDeleteFolder,
}: {
  folder: Folder
  depth: number
  expanded: (path: string) => boolean
  toggle: (path: string) => void
  current: string | undefined
  onOpen: (path: string) => void
  cut: ReadonlySet<string>
  marks?: AgentPrivate
  actions: TreeActions
  onFolderAction?: (path: string, mode: 'rename' | 'move') => void
  onDeleteFolder?: (path: string) => void
}) {
  const t = useT()
  const f = useFormat()
  const indent = { '--kb-depth': Math.min(depth, MAX_INDENT) } as CSSProperties
  return (
    <>
      {folder.folders.map((sub) => {
        const isOpen = expanded(sub.path)
        const key = `folder:${sub.path}`
        return (
          <li key={key}>
            <div className="kb-tree-row" {...actions.drop(sub.path)}>
              <Tooltip content={cut.has(key) ? sub.path : null} describes={false}>
                <Button
                  variant="ghost"
                  size="sm"
                  className="kb-tree-item"
                  onContextMenu={showActions}
                  style={indent}
                  aria-expanded={isOpen}
                  onClick={() => toggle(sub.path)}
                >
                  <Icon name={isOpen ? 'chevron-down' : 'chevron-end'} size={16} />
                  <Icon name="folder" size={16} />
                  <span className="kb-tree-name" data-name-of={key}>
                    {sub.name}
                  </span>
                  {marks && <PrivateLock state={marks.state(sub.path)} shared={marks.shared} />}
                  {!isOpen && (
                    <span className="kb-tree-count">
                      <span aria-hidden="true">{f.number(sub.count)}</span>
                      <VisuallyHidden>{t('knowledge.tree.count', { count: sub.count })}</VisuallyHidden>
                    </span>
                  )}
                </Button>
              </Tooltip>
              {(marks || onFolderAction || onDeleteFolder) && (
                <RowMenu
                  marks={marks}
                  name={sub.name}
                  path={sub.path}
                  folder
                  items={
                    <>
                      {actions.folder(sub.path)}
                      {actions.extraFolder?.(sub.path)}
                    </>
                  }
                  onFolderAction={onFolderAction}
                  onDeleteFolder={onDeleteFolder}
                />
              )}
            </div>
            {isOpen && (
              <ul>
                <Level
                  folder={sub}
                  depth={depth + 1}
                  actions={actions}
                  expanded={expanded}
                  toggle={toggle}
                  current={current}
                  onOpen={onOpen}
                  cut={cut}
                  marks={marks}
                  onFolderAction={onFolderAction}
                  onDeleteFolder={onDeleteFolder}
                />
              </ul>
            )}
          </li>
        )
      })}
      {folder.files.map((d) => {
        const key = `doc:${d.path}`
        return (
          <li key={key}>
            <div className="kb-tree-row">
              <Tooltip
                content={
                  d.versioned === false ? (
                    <>
                      {cut.has(key) && (
                        <>
                          {d.path}
                          <br />
                        </>
                      )}
                      {t('knowledge.notVersioned')}
                    </>
                  ) : cut.has(key) ? (
                    d.path
                  ) : null
                }
                describes={d.versioned === false}
              >
                <Button
                  variant="ghost"
                  size="sm"
                  className="kb-tree-item"
                  onContextMenu={showActions}
                  style={indent}
                  data-path={d.path}
                  aria-current={d.path === current || undefined}
                  onClick={() => onOpen(d.path)}
                >
                  <span className="kb-tree-spacer" />
                  <Icon name={docIcon(d.path)} size={16} />
                  <span className="kb-tree-name" data-name-of={key}>
                    {docName(d.path)}
                  </span>
                  {marks && <PrivateLock state={marks.state(d.path)} shared={marks.shared} />}
                  <span className="kb-tree-size">
                    {d.versioned === false && <Icon name="clock" size={14} />}
                    <Details items={[f.bytes(d.size), d.versioned === false && t('knowledge.noHistory')]} />
                  </span>
                </Button>
              </Tooltip>
              {marks && (
                <RowMenu
                  marks={marks}
                  name={docName(d.path)}
                  path={d.path}
                  folder={false}
                  items={
                    <>
                      {actions.file(d)}
                      {actions.extraFile?.(d.path)}
                    </>
                  }
                />
              )}
            </div>
          </li>
        )
      })}
    </>
  )
}

function RowMenu({
  items,
  marks,
  name,
  path,
  folder,
  onFolderAction,
  onDeleteFolder,
}: {
  marks?: AgentPrivate
  name: string
  path: string
  folder: boolean
  items: ReactNode
  onFolderAction?: (path: string, mode: 'rename' | 'move') => void
  onDeleteFolder?: (path: string) => void
}) {
  const t = useT()
  return (
    <Menu>
      <MenuButton label={t('knowledge.private.actions', { name })} size="sm" indicator={null} />
      <MenuList>
        {items}
        {folder && onFolderAction && (
          <>
            <MenuItem onSelect={() => onFolderAction(path, 'rename')}>{t('knowledge.folderMove.rename')}</MenuItem>
            <MenuItem onSelect={() => onFolderAction(path, 'move')}>{t('knowledge.folderMove.move')}</MenuItem>
          </>
        )}
        {marks && <PrivateMenuItem marks={marks} path={path} folder={folder} />}
        {folder && onDeleteFolder && (
          <MenuItem icon="trash" tone="danger" onSelect={() => onDeleteFolder(path)}>
            {t('knowledge.folderDelete.menu')}
          </MenuItem>
        )}
      </MenuList>
    </Menu>
  )
}
