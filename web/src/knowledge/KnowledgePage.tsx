import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { api, type Doc, ws } from '../api'
import { SaveDeskFolder } from '../desk/DeskItems'
import { FilesPage } from '../files/FilesPage'
import { isPersonalPath, personalFilePath } from '../files/personalPaths'
import { useT } from '../i18n'
import { canPublishFile, PublishDialog } from '../publish/PublishDialog'
import { Published } from '../publish/Published'
import { documentItem, parseDocumentItem, routePath, useBeforeLeave, useNavigate, usePlaceTitle } from '../router'
import { SearchBox, type SearchQuery, SearchResults } from '../search/Search'
import { onSessionChange, sessionUser } from '../session'
import { spaceLabel, useSpaces } from '../spaces'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PaneHead, PaneLink, PaneMore } from '../ui/PaneHead'
import { PaperPlane } from '../ui/PaperPlane'
import { Select } from '../ui/Select'
import { PrivateNotes, useAgentPrivate } from './agentPrivate'
import { ConfirmDelete, ConfirmFolderDelete, Deleted } from './Delete'
import { DeletedDocuments } from './DeletedDocuments'
import { DocList, type Reveal } from './DocList'
import { DocView } from './DocView'
import { type Change, encodePath, isWhiteboard, useDocs, useLatest } from './docs'
import { useDropUpload } from './dropUpload'
import { useFileChat } from './FileChat'
import { FileLinks } from './FileLinks'
import { FolderMove } from './FolderMove'
import { focusLost } from './focus'
import { type Guard, GuardContext, useGuard } from './guard'
import { LoadingStatus } from './loading'
import { Move } from './Move'
import { matchNames } from './matchNames'
import { NewDoc } from './NewDoc'
import { PersonalPlaces } from './PersonalPlaces'
import { RecentFiles } from './RecentFiles'
import { SpaceLanding } from './SpaceLanding'
import { Upload } from './Upload'
import { rememberViewed } from './viewed'
import { boardMatches, Whiteboards, whiteboardsOf } from './Whiteboards'
import './knowledge.css'

type Deletion = { base: string; path: string; versioned: boolean; commit?: string }
const reminders = new Map<string, Deletion>()
onSessionChange(() => reminders.clear())

function keyOf(base: string | null): string | null {
  const user = sessionUser()
  return base && user !== null ? `${user}:${base}` : null
}

function savedReminder(key: string | null): Deletion | null {
  return (key && reminders.get(key)) || null
}

function saveReminder(entry: Deletion) {
  const key = keyOf(entry.base)
  if (key && entry.versioned && entry.commit) reminders.set(key, entry)
}

function dropReminder(entry: Deletion) {
  const key = keyOf(entry.base)
  const saved = key ? reminders.get(key) : undefined
  if (key && saved && saved.path === entry.path && saved.commit === entry.commit) reminders.delete(key)
}

export function KnowledgePage({
  workspace,
  admin = false,
  open: link,
  files,
}: {
  workspace: number
  admin?: boolean
  open?: string
  files?: { item?: string }
}) {
  const folderLink = link?.startsWith('folder:') ? parseDocumentItem(link.slice(7)) : null
  const target = folderLink ? { space: folderLink.space, path: undefined } : parseDocumentItem(link)
  const { spaces, space: selected, choose } = useSpaces(workspace, target?.space)
  const mine = files && spaces.data?.find((s) => s.kind === 'private')
  const space = mine ?? (target?.path || folderLink ? spaces.data?.find((s) => s.id === target?.space) : selected)
  const unavailable = (!!target?.path || !!folderLink) && !!spaces.data && !space
  const navigate = useNavigate()
  const base = space ? `${ws(workspace)}/spaces/${space.id}` : null
  const docs = useDocs(base)
  const marks = useAgentPrivate(base, docs.data, space?.kind === 'shared')
  const [open, setOpen] = useState<{ path: string; editing?: boolean; fromTree?: boolean } | null>(
    target?.path ? { path: target.path, fromTree: true } : null,
  )
  const personal =
    space?.kind === 'private' && target?.space === space.id && target.path && isPersonalPath(target.path)
      ? personalFilePath(workspace, space.id, target.path)
      : null
  useLayoutEffect(() => {
    if (personal) navigate(personal, { replace: true })
  }, [navigate, personal])
  const [query, setQuery] = useState<(SearchQuery & { n: number }) | null>(null)
  const [resultsInFront, setResultsInFront] = useState(false)
  const [typed, setTyped] = useState({ base, text: '' })
  const [emptied, setEmptied] = useState(0)
  const filter = typed.text
  const emptyBox = () => {
    setTyped((was) => ({ ...was, text: '' }))
    setEmptied((n) => n + 1)
  }
  if (typed.base !== base) {
    setTyped({ base, text: '' })
    if (typed.text) setEmptied((n) => n + 1)
  }
  const matches = useMemo(() => matchNames(filter), [filter])
  const nothingMatches =
    !!matches &&
    !!docs.data?.length &&
    !docs.data.some((doc) => (isWhiteboard(doc.path) ? boardMatches(doc, matches) : matches(doc.path)))
  const showResults = !!query && (!(open || files) || resultsInFront)
  const closeResults = () => {
    setQuery(null)
    setResultsInFront(false)
  }
  const filesPlace = files ? (files.item ?? '') : null
  const mineId = mine?.id
  useLayoutEffect(() => {
    if (filesPlace === null) return
    setQuery(null)
    setResultsInFront(false)
  }, [filesPlace])
  useLayoutEffect(() => {
    if (mineId !== undefined) choose(mineId)
  }, [mineId, choose])
  const [adding, setAdding] = useState<{ kind: 'new' | 'whiteboard' | 'upload' | 'folder'; folder?: string } | null>(
    null,
  )
  const [deleted, setDeleted] = useState<Deletion | null>(null)
  const [published, setPublished] = useState(false)
  const [site, setSite] = useState<{ base: string; path: string }>()
  const indexes = useMemo(
    () => new Set(docs.data?.filter((doc) => doc.path.endsWith('/index.html')).map((doc) => doc.path)),
    [docs.data],
  )
  const [listingDeleted, setListingDeleted] = useState(false)
  const reminderKey = keyOf(base)
  useLayoutEffect(() => {
    setDeleted(savedReminder(reminderKey))
  }, [reminderKey])
  const [fileAction, setFileAction] = useState<{ base: string; doc: Doc; mode: 'move' | 'delete' | 'publish' } | null>(
    null,
  )
  const [folderAction, setFolderAction] = useState<{ path: string; mode: 'rename' | 'move' } | null>(null)
  const [deletingFolder, setDeletingFolder] = useState<string | null>(null)
  const [editing, setEditing] = useState(false)
  const [browsing, setBrowsing] = useState(!!folderLink)
  const canWrite = space?.access === 'write'
  const t = useT()
  const library = t('shell.sections.knowledge')
  const spaceName = space?.kind === 'shared' ? spaceLabel(space) : library
  usePlaceTitle((files || (open && base)) && !showResults ? null : spaceName)
  const guard = useGuard()
  const { ask } = guard
  const chat = useFileChat(workspace, marks.loading || marks.error ? undefined : space?.id, space?.kind !== 'shared')
  useBeforeLeave((go) => ask(go))
  const now = useLatest({ base, path: open?.path, filter })
  const asking = guard.asking !== null
  const pageGuard = useMemo<Guard>(
    () => ({
      ...guard,
      keep: () => {
        setResultsInFront(false)
        guard.keep()
      },
    }),
    [guard],
  )

  const [reveal, setReveal] = useState<Reveal | null>(null)
  useLayoutEffect(() => {
    if (!folderLink?.path || !folderLink.space) return
    setBrowsing(true)
    setQuery(null)
    setTyped((was) => ({ ...was, text: '' }))
    setEmptied((n) => n + 1)
    setReveal({ path: `${folderLink.path}/` })
  }, [folderLink?.space, folderLink?.path])
  const previousLink = useRef(link)
  const ownLink = useRef<string | null>(null)
  const route = (spaceId: number, path: string) =>
    routePath({ workspace, section: 'knowledge', item: documentItem(spaceId, path) })
  const listRoute = routePath({ workspace, section: 'knowledge', item: space ? String(space.id) : undefined })
  useLayoutEffect(() => {
    if (previousLink.current === link) return
    previousLink.current = link
    if (ownLink.current === link) {
      ownLink.current = null
      return
    }
    const addressed = link?.startsWith('folder:') ? null : parseDocumentItem(link)
    if (addressed?.space !== undefined) choose(addressed.space)
    setOpen(addressed?.path ? { path: addressed.path, fromTree: true } : null)
  }, [link, choose])
  const show = (path: string, editing = false, fromTree = false, spaceId = space?.id) => {
    setOpen({ path, editing, fromTree })
    if (!fromTree) {
      setReveal({ path })
      if (now.current.filter) emptyBox()
    }
    setResultsInFront(false)
    setAdding(null)
    setDeleted(null)
    if (spaceId !== undefined && link !== documentItem(spaceId, path)) {
      ownLink.current = documentItem(spaceId, path)
      navigate(route(spaceId, path), { replace: !files })
    }
  }
  const openDoc = (path: string, go: () => void) => {
    if (path !== now.current.path) return ask(go)
    guard.forget()
    go()
  }
  const listChanged = (changed: string) => {
    if (now.current.base === changed) docs.reload()
  }
  const dropFolder = open?.path.includes('/') ? open.path.slice(0, open.path.lastIndexOf('/')) : ''
  const drop = useDropUpload({
    base,
    folder: dropFolder,
    sharedSpace: space?.kind === 'shared' ? space.name : undefined,
    mode: !base ? 'off' : canWrite && !space?.archived_at ? 'accept' : 'refuse',
    onChanged: () => base && listChanged(base),
  })
  const finished = (path: string, editing = false) => {
    setAdding(null)
    setDeleted(null)
    ask(() => show(path, editing))
  }

  const finishedAt = (path: string, id: number | undefined, editing = false) => {
    if (!id || id === space?.id) return finished(path, editing)
    setAdding(null)
    ask(() => navigate(routePath({ workspace, section: 'knowledge', item: documentItem(id, path) })))
  }

  const currentDoc = (was: Doc) => docs.data?.find((d) => d.path === was.path) ?? was

  const openFromList = (path: string) =>
    openDoc(path, () => {
      if (query && !now.current.filter) emptyBox()
      setQuery(null)
      show(path, false, true)
    })

  const deletedDoc = (from: string, doc: Doc, change: Change) => {
    const entry = { base: from, path: doc.path, versioned: doc.versioned !== false, commit: change.commit }
    saveReminder(entry)
    if (now.current.base !== from) return
    docs.reload()
    if (now.current.path === doc.path) {
      ask(() => {
        if (now.current.base === from && now.current.path === doc.path) {
          setOpen(null)
          navigate(listRoute, { replace: true })
        }
      }, 'deleted')
    }
    setDeleted(entry)
  }

  const side = useRef<HTMLDivElement>(null)
  const main = useRef<HTMLDivElement>(null)
  const backFrom = useRef<string | null>(null)
  const opener = useRef<HTMLElement | null>(null)
  const mounted = useRef(false)
  const browseFocus = useRef(false)
  useLayoutEffect(() => {
    if (!browseFocus.current) return
    browseFocus.current = false
    const target = browsing
      ? side.current?.querySelector<HTMLElement>('.ui-pane-title')
      : main.current?.querySelector<HTMLElement>('.kb-landing .ui-page-header-title')
    target?.focus()
  }, [browsing])
  useLayoutEffect(() => {
    const path = backFrom.current
    backFrom.current = null
    if (!mounted.current) {
      mounted.current = true
      return
    }
    if (!focusLost()) return
    const notice = deleted ? main.current?.querySelector<HTMLElement>('[data-deleted]') : null
    const item = [...(side.current?.querySelectorAll<HTMLElement>('[data-path]') ?? [])].find(
      (el) => el.dataset.path === path,
    )
    const treeVisible = side.current && getComputedStyle(side.current).display !== 'none'
    const results = query && showResults
    const to =
      notice?.querySelector<HTMLElement>('button') ??
      notice ??
      (results
        ? opener.current?.isConnected
          ? opener.current
          : main.current?.querySelector<HTMLElement>('[data-results-title]')
        : null) ??
      (open ? main.current?.querySelector<HTMLElement>('article .ui-page-header-title') : null) ??
      (treeVisible ? item : null) ??
      main.current?.querySelector<HTMLElement>('.kb-landing .ui-page-header-title') ??
      side.current?.querySelector<HTMLElement>('.ui-pane-title')
    to?.focus()
  }, [open, query, deleted, showResults])

  const loadingList = (spaces.data === undefined || !!base) && docs.data === undefined && !docs.error && !spaces.error
  const viewed = !files && space && open && docs.data?.some((d) => d.path === open.path) ? open.path : null
  const viewedSpace = space?.id
  useEffect(() => {
    if (viewed && viewedSpace !== undefined) rememberViewed(workspace, viewedSpace, viewed)
  }, [workspace, viewedSpace, viewed])
  const empty = docs.data?.length === 0
  const landing = !!base && !!docs.data?.length && space?.kind === 'shared' && !files && !open && !query && !browsing
  const listing = !files && !open && !query && !landing
  const deletedNotice = base && deleted && deleted.base === base && (
    <div data-deleted tabIndex={-1} className="kb-deleted">
      <Deleted
        key={`${deleted.base}/${deleted.path}`}
        base={deleted.base}
        path={deleted.path}
        versioned={deleted.versioned}
        deletionCommit={deleted.commit}
        canWrite={canWrite}
        admin={admin}
        onChanged={() => listChanged(deleted.base)}
        onGone={() => dropReminder(deleted)}
        onRemoved={() => dropReminder(deleted)}
        onSeeDeleted={() => setListingDeleted(true)}
        onRestored={(path) => {
          if (now.current.base === deleted.base) {
            setDeleted(null)
            finished(path)
          }
        }}
      />
    </div>
  )

  return (
    <GuardContext.Provider value={pageGuard}>
      <LoadingStatus>
        <div className="kb-frame">
          <div
            {...(files ? {} : drop.dropProps)}
            className="kb kb-droppable"
            data-open={files || open || query || landing ? 'main' : 'list'}
          >
            <div {...(files ? drop.dropProps : {})} className="kb-side kb-droppable" ref={side}>
              <PaneHead
                level={files || open || landing ? 2 : 1}
                title={spaceName}
                actions={
                  <>
                    {base && canWrite && (
                      <Menu>
                        <MenuButton
                          label={t('knowledge.newMenuLabel', { space: spaceName })}
                          variant={editing || files || open || (listing && empty) ? 'secondary' : 'primary'}
                          size="sm"
                          indicator={null}
                        >
                          {t('knowledge.new')}
                        </MenuButton>
                        <MenuList>
                          <MenuItem icon="file" onSelect={() => setAdding({ kind: 'new' })}>
                            {t('knowledge.newDoc.label')}
                          </MenuItem>
                          {!space?.archived_at && (
                            <MenuItem icon="folder" onSelect={() => setAdding({ kind: 'folder' })}>
                              {t('files.mine.newFolder')}
                            </MenuItem>
                          )}
                          <MenuItem icon="whiteboard" onSelect={() => setAdding({ kind: 'whiteboard' })}>
                            {t('knowledge.newWhiteboard.label')}
                          </MenuItem>
                          <MenuItem icon="upload" onSelect={() => setAdding({ kind: 'upload' })}>
                            {t('knowledge.upload')}
                          </MenuItem>
                        </MenuList>
                      </Menu>
                    )}
                    {base && (
                      <PaneMore label={t('knowledge.deletedList.menuLabel', { space: spaceName })}>
                        <MenuItem icon="share" onSelect={() => setPublished(true)}>
                          {t('publish.list.title')}
                        </MenuItem>
                        <MenuItem icon="trash" onSelect={() => setListingDeleted(true)}>
                          {t('knowledge.deletedList.menu')}
                        </MenuItem>
                      </PaneMore>
                    )}
                  </>
                }
              />
              {listing && drop.status}
              {spaces.data && spaces.data.length > 1 && (
                <Select
                  aria-label={t('knowledge.spaces.label')}
                  value={space?.id}
                  onChange={(e) => {
                    const id = Number(e.target.value)
                    ask(() => {
                      setOpen(null)
                      setBrowsing(false)
                      setAdding(null)
                      choose(id)
                      navigate(routePath({ workspace, section: 'knowledge', item: String(id) }))
                    })
                  }}
                >
                  {spaces.data.map((s) => (
                    <option key={s.id} value={s.id}>
                      {spaceLabel(s)}
                    </option>
                  ))}
                </Select>
              )}
              {spaces.data && spaces.data.length > 0 && (
                <SearchBox
                  space={space}
                  emptied={emptied}
                  onType={(text) => setTyped({ base, text })}
                  onSearch={(q) => {
                    setQuery((last) => ({ ...q, n: (last?.n ?? 0) + 1 }))
                    setResultsInFront(true)
                    setTyped({ base, text: '' })
                  }}
                />
              )}
              {space?.kind === 'shared' && (
                <PaneLink icon="back" href={routePath({ workspace, section: 'knowledge' })}>
                  {library}
                </PaneLink>
              )}
              {space?.kind === 'shared' && browsing && !open && !query && (
                <Button
                  size="sm"
                  onClick={() => {
                    browseFocus.current = true
                    setBrowsing(false)
                  }}
                >
                  {t('knowledge.landing.back')}
                </Button>
              )}
              {spaces.error && (
                <Notice
                  tone="danger"
                  title={t('knowledge.errors.spaces')}
                  action={
                    <Button size="sm" onClick={spaces.reload}>
                      {t('app.tryAgain')}
                    </Button>
                  }
                >
                  {spaces.error}
                </Notice>
              )}
              {docs.error && (
                <Notice
                  tone="danger"
                  title={t('knowledge.errors.documents')}
                  action={
                    <Button size="sm" onClick={docs.reload}>
                      {t('app.tryAgain')}
                    </Button>
                  }
                >
                  {docs.error}
                </Notice>
              )}
              {spaces.data?.length === 0 && <EmptyState title={t('knowledge.noSpaces')} />}
              {space?.kind === 'private' && spaces.data && (
                <PersonalPlaces
                  workspace={workspace}
                  spaces={spaces.data}
                  current={showResults ? undefined : files}
                  onOpen={closeResults}
                />
              )}
              {base && docs.data && marks.error && <PrivateNotes marks={marks} />}
              {base && (
                <Whiteboards
                  boards={whiteboardsOf(docs.data)}
                  current={open?.path}
                  filter={filter}
                  marks={marks}
                  onOpen={openFromList}
                  onNew={canWrite ? () => setAdding({ kind: 'whiteboard' }) : undefined}
                  onMove={
                    canWrite && !space?.archived_at
                      ? (doc) => ask(() => setFileAction({ base, doc, mode: 'move' }))
                      : undefined
                  }
                  onDelete={
                    canWrite && !space?.archived_at
                      ? (doc) => ask(() => setFileAction({ base, doc, mode: 'delete' }))
                      : undefined
                  }
                />
              )}
              {nothingMatches && (
                <p role="status" className="kb-no-matches">
                  {t('knowledge.tree.noMatches')}
                </p>
              )}
              <DocList
                key={base ?? ''}
                marks={marks}
                hideWhiteboards
                actions={{
                  extraFolder: (path) => (
                    <>
                      {!marks.state(path) && chat.actions(path, { folder: true })}
                      {canWrite && !space?.archived_at && (
                        <MenuItem icon="folder" onSelect={() => setAdding({ kind: 'folder', folder: path })}>
                          {t('files.mine.newFolder')}
                        </MenuItem>
                      )}
                    </>
                  ),
                  extraFile: (doc) => !marks.state(doc.path) && chat.actions(doc.path, { version: doc.version }),
                  drop: drop.propsFor,
                  folder: (folder) => (
                    <>
                      {' '}
                      {space && <SaveDeskFolder workspace={workspace} space={space.id} folder={folder} />}{' '}
                      {canWrite && !space?.archived_at && (
                        <>
                          {base && indexes.has(`${folder}/index.html`) && (
                            <MenuItem icon="share" onSelect={() => setSite({ base, path: `${folder}/index.html` })}>
                              {t('publish.list.publishSite')}
                            </MenuItem>
                          )}
                          <MenuItem icon="file" onSelect={() => setAdding({ kind: 'new', folder })}>
                            {t('knowledge.newDoc.label')}
                          </MenuItem>
                          <MenuItem icon="upload" onSelect={() => setAdding({ kind: 'upload', folder })}>
                            {t('knowledge.upload')}
                          </MenuItem>
                        </>
                      )}
                    </>
                  ),
                  file: (doc) =>
                    base &&
                    space && (
                      <FileActions
                        base={base}
                        doc={doc}
                        route={route(space.id, doc.path)}
                        onOpen={openFromList}
                        onAction={
                          canWrite && !space.archived_at
                            ? (mode) => ask(() => setFileAction({ base, doc, mode }))
                            : undefined
                        }
                      />
                    ),
                  deleteFile:
                    base && canWrite && !space?.archived_at
                      ? (doc) => ask(() => setFileAction({ base, doc, mode: 'delete' }))
                      : undefined,
                }}
                onFolderAction={
                  canWrite && !space?.archived_at
                    ? (path, mode) => ask(() => setFolderAction({ path, mode }))
                    : undefined
                }
                docs={docs.data}
                loading={loadingList}
                current={open?.path}
                reveal={reveal}
                filter={filter}
                onDeleteFolder={
                  canWrite && base && !space?.archived_at ? (path) => ask(() => setDeletingFolder(path)) : undefined
                }
                onOpen={openFromList}
              />
            </div>
            <div className="kb-main" ref={main}>
              {!listing && drop.status}
              {deletedNotice}
              {query && (
                <Page className="kb-page kb-results" hidden={!showResults || asking}>
                  <SearchResults
                    key={query.n}
                    workspace={workspace}
                    space={space}
                    query={query}
                    onOpen={(r) => {
                      const at = document.activeElement
                      opener.current = at instanceof HTMLElement && main.current?.contains(at) ? at : null
                      const go = () => {
                        if (r.space_id !== space?.id) choose(r.space_id)
                        show(r.path, false, false, r.space_id)
                      }
                      if (r.space_id === space?.id) openDoc(r.path, go)
                      else ask(go)
                    }}
                    onClose={() => {
                      if (!filter) emptyBox()
                      closeResults()
                    }}
                  />
                </Page>
              )}
              {files && (
                <div className="kb-files" hidden={showResults && !asking}>
                  <FilesPage workspace={workspace} item={files.item} role={admin ? 'admin' : undefined} />
                </div>
              )}
              <Page className="kb-page" hidden={!!files || (showResults && !asking)}>
                {unavailable ? (
                  <EmptyState
                    title={t('knowledge.unavailable')}
                    actions={
                      <>
                        <RequestAccess
                          key={`${workspace}:${target?.space}`}
                          workspace={workspace}
                          space={target?.space}
                        />
                        <Button onClick={() => navigate(listRoute)}>{t('knowledge.backToDocuments')}</Button>
                      </>
                    }
                  />
                ) : personal || files ? null : base && space && open ? (
                  <DocView
                    key={`${base}/${open.path}`}
                    base={base}
                    workspace={workspace}
                    spaceInfo={space}
                    path={open.path}
                    space={space ? spaceLabel(space) : ''}
                    canWrite={canWrite}
                    shared={space?.kind === 'shared'}
                    archived={!!space?.archived_at}
                    visible={!showResults || asking}
                    admin={admin}
                    editing={open.editing ?? false}
                    takeFocus={!open.fromTree}
                    onEditing={setEditing}
                    back={query ? 'results' : 'list'}
                    onBack={() => {
                      if (query) return setResultsInFront(true)
                      backFrom.current = open.path
                      setOpen(null)
                      setDeleted(savedReminder(reminderKey))
                      navigate(listRoute)
                    }}
                    onOpen={(path) => show(path)}
                    onSeeDeleted={() => setListingDeleted(true)}
                    onChanged={docs.reload}
                    onDeleted={(doc, change) => deletedDoc(base, doc, change)}
                  />
                ) : landing && base && space ? (
                  <SpaceLanding
                    key={base}
                    base={base}
                    workspace={workspace}
                    name={spaceLabel(space)}
                    onBrowse={() => {
                      browseFocus.current = true
                      setBrowsing(true)
                    }}
                    onOpen={(path) => openDoc(path, () => show(path))}
                  />
                ) : empty ? (
                  <div className="kb-empty">
                    <EmptyState
                      icon={<PaperPlane landing />}
                      title={t('knowledge.empty', { space: spaceName })}
                      actions={
                        canWrite && (
                          <Button icon="plus" variant="primary" onClick={() => setAdding({ kind: 'new' })}>
                            {t('knowledge.newDoc.label')}
                          </Button>
                        )
                      }
                    >
                      {canWrite
                        ? t(space?.kind === 'private' ? 'knowledge.emptyHelpPrivate' : 'knowledge.emptyHelp')
                        : null}
                    </EmptyState>
                  </div>
                ) : (
                  docs.data &&
                  space && (
                    <RecentFiles
                      key={base}
                      workspace={workspace}
                      space={space.id}
                      docs={docs.data}
                      onOpen={(path) => openDoc(path, () => show(path))}
                    />
                  )
                )}
              </Page>
            </div>
            {published && <Published workspace={workspace} admin={admin} onClose={() => setPublished(false)} />}
            {base && site?.base === base && (
              <PublishDialog base={base} path={site.path} admin={admin} wholeSite onClose={() => setSite(undefined)} />
            )}
            {chat.dialog}
            {base && folderAction && docs.data && (
              <FolderMove
                base={base}
                path={folderAction.path}
                mode={folderAction.mode}
                docs={docs.data}
                onCancel={() => setFolderAction(null)}
                onReload={docs.reload}
                onMoved={(to) => {
                  const from = folderAction.path
                  setFolderAction(null)
                  docs.reload()
                  if (open?.path.startsWith(`${from}/`)) show(`${to}${open.path.slice(from.length)}`)
                }}
              />
            )}
            {base && fileAction?.base === base && fileAction.mode === 'publish' && (
              <PublishDialog admin={admin} base={base} path={fileAction.doc.path} onClose={() => setFileAction(null)} />
            )}
            {base && fileAction?.base === base && fileAction.mode === 'move' && (
              <Move
                documentImpact
                base={base}
                doc={currentDoc(fileAction.doc)}
                onMoved={(to) => {
                  const from = fileAction.doc.path
                  setFileAction(null)
                  docs.reload()
                  if (now.current.base === base && now.current.path === from) ask(() => show(to), 'moved')
                }}
                onReload={docs.reload}
                onCancel={() => setFileAction(null)}
              />
            )}
            {base && fileAction?.base === base && fileAction.mode === 'delete' && (
              <ConfirmDelete
                impactBase={base}
                url={`${base}/docs/${encodePath(fileAction.doc.path)}`}
                doc={currentDoc(fileAction.doc)}
                onDeleted={(change) => {
                  setFileAction(null)
                  deletedDoc(base, currentDoc(fileAction.doc), change)
                }}
                onReload={docs.reload}
                onCancel={() => setFileAction(null)}
                onSeeDeleted={() => {
                  setFileAction(null)
                  setListingDeleted(true)
                }}
              />
            )}
            {base && (adding?.kind === 'new' || adding?.kind === 'whiteboard' || adding?.kind === 'folder') && (
              <NewDoc
                base={base}
                whiteboard={adding?.kind === 'whiteboard'}
                newFolder={adding.kind === 'folder'}
                folder={adding.folder}
                destination={space ? { workspace, space: space.id } : undefined}
                onCreated={(path, id) => finishedAt(path, id, adding?.kind !== 'whiteboard')}
                onChanged={() => listChanged(base)}
                onCancel={() => setAdding(null)}
              />
            )}
            {base && adding?.kind === 'upload' && (
              <Upload
                base={base}
                folder={adding.folder}
                destination={space ? { workspace, space: space.id } : undefined}
                onDone={(path, id) => finishedAt(path, id)}
                onChanged={() => listChanged(base)}
                onCancel={() => setAdding(null)}
              />
            )}
            {base && listingDeleted && (
              <DeletedDocuments
                key={base}
                base={base}
                canWrite={canWrite && !space?.archived_at}
                onChanged={() => listChanged(base)}
                onRestored={(path) => {
                  const saved = savedReminder(reminderKey)
                  if (saved?.path === path) dropReminder(saved)
                  setDeleted((shown) => (shown?.base === base && shown.path === path ? null : shown))
                }}
                onOpen={(path) => {
                  setListingDeleted(false)
                  finished(path)
                }}
                onClose={() => setListingDeleted(false)}
              />
            )}
            {base && deletingFolder && (
              <ConfirmFolderDelete
                base={base}
                path={deletingFolder}
                onCancel={() => setDeletingFolder(null)}
                onDeleted={() => {
                  if (open?.path.startsWith(`${deletingFolder}/`)) {
                    setOpen(null)
                    navigate(listRoute, { replace: true })
                  }
                  setDeletingFolder(null)
                  listChanged(base)
                }}
              />
            )}
          </div>
        </div>
      </LoadingStatus>
    </GuardContext.Provider>
  )
}

function RequestAccess({ workspace, space }: { workspace: number; space?: number }) {
  const t = useT()
  const [state, setState] = useState<'ready' | 'sending' | 'sent' | 'error'>('ready')
  const send = async () => {
    setState('sending')
    try {
      await api(`${ws(workspace)}/space-access-requests`, { method: 'POST', body: { space_id: space } })
      setState('sent')
    } catch {
      setState('error')
    }
  }
  return state === 'sent' ? (
    <p>{t('knowledge.requestSent')}</p>
  ) : (
    <div>
      <Button onClick={send} loading={state === 'sending'}>
        {t('knowledge.requestAccess')}
      </Button>
      {state === 'error' && <p role="alert">{t('knowledge.requestError')}</p>}
    </div>
  )
}

function FileActions({
  base,
  doc,
  route,
  onOpen,
  onAction,
}: {
  base: string
  doc: Doc
  route: string
  onOpen: (path: string) => void
  onAction?: (mode: 'publish' | 'move') => void
}) {
  const t = useT()
  return (
    <>
      <MenuItem icon="file" onSelect={() => onOpen(doc.path)}>
        {t('files.mine.open')}
      </MenuItem>
      <FileLinks path={doc.path} route={route} />
      <MenuItem
        icon="download"
        onSelect={() => {
          const link = document.createElement('a')
          link.href = isWhiteboard(doc.path)
            ? `${base}/whiteboards/${encodePath(doc.path)}/file`
            : `${base}/docs/${encodePath(doc.path)}?raw=true`
          link.download = doc.path.slice(doc.path.lastIndexOf('/') + 1)
          link.click()
        }}
      >
        {t('knowledge.doc.download')}
      </MenuItem>
      {onAction && (
        <>
          {canPublishFile(doc.path) && (
            <MenuItem icon="share" onSelect={() => onAction('publish')}>
              {t('knowledge.doc.publish')}
            </MenuItem>
          )}
          <MenuItem icon="move" onSelect={() => onAction('move')}>
            {t('knowledge.tree.rename')}
          </MenuItem>
        </>
      )}
    </>
  )
}
