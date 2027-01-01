import { useCallback, useContext, useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import { api, type Doc, errorText, type Space } from '../api'
import { byPlace } from '../byPlace'
import { OpenBesideButton } from '../desk/OpenBesideButton'
import { isPersonalPath, personalFilePath, personalLabel, personalMoveRoot, personalRoot } from '../files/personalPaths'
import { useFormat, useT } from '../i18n'
import { canPublishFile } from '../publish/PublishDialog'
import { documentItem, routePath, useNavigate } from '../router'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { MenuItem, MenuSeparator, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { PageHeader } from '../ui/PageHeader'
import { Skeleton } from '../ui/Skeleton'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { Whiteboard } from '../whiteboard/Whiteboard'
import { Content } from './Content'
import { CopyToTeam } from './CopyToTeam'
import { ConfirmDelete } from './Delete'
import { DocumentComments } from './DocumentComments'
import type { Change } from './docs'
import {
  docName,
  editableText,
  encodePath,
  isEditableText,
  isMarkdown,
  isWhiteboard,
  MAX_EDIT_TEXT_BYTES,
  resolveDocLink,
  useDoc,
  useLatest,
  useMounted,
} from './docs'
import { Editor } from './Editor'
import { focusLost } from './focus'
import { GuardContext } from './guard'
import { History } from './History'
import { useLoadingStatus } from './loading'
import { Move } from './Move'
import { usePin } from './PinButton'
import { ShareDialog } from './ShareDialog'

type Mode = 'view' | 'edit' | 'history'

export function DocView({
  base,
  path,
  space,
  workspace,
  spaceInfo,
  canWrite,
  shared,
  archived,
  visible,
  admin,
  editing,
  back,
  takeFocus,
  onBack,
  onOpen,
  onChanged,
  onDeleted,
  onEditing,
  onSeeDeleted,
}: {
  base: string
  path: string
  space: string
  workspace: number
  spaceInfo: Space
  canWrite: boolean
  shared: boolean
  archived: boolean
  visible: boolean
  admin: boolean
  editing: boolean
  back: 'list' | 'results' | 'files'
  takeFocus: boolean
  onBack: () => void
  onOpen: (path: string) => void
  onChanged: () => void
  onDeleted: (doc: Doc, change: Change) => void
  onEditing?: (editing: boolean) => void
  onSeeDeleted?: () => void
}) {
  const navigate = useNavigate()
  const privateSpace = spaceInfo.kind === 'private' ? spaceInfo.id : undefined
  const personal = privateSpace !== undefined && isPersonalPath(path)
  const url = `${base}/docs/${encodePath(path)}`
  const doc = useDoc(url, path)
  const pin = usePin(base, path, doc.data?.identity, shared && canWrite)
  const [revision, reloadPreview] = useState(0)
  const [source, setSource] = useState(false)
  const [commentsOpen, setCommentsOpen] = useState(false)
  const [mode, setMode] = useState<Mode>(editing ? 'edit' : 'view')
  const [asking, setAsking] = useState<'move' | 'delete' | 'share' | 'copy' | 'to-files' | null>(null)
  const [fileEdit, setFileEdit] = useState<{ doc: Doc; text: string } | null>(null)
  const [fileError, setFileError] = useState<string | null>(null)
  const [openingFile, setOpeningFile] = useState(false)
  const text = doc.data?.content
  const t = useT()
  const f = useFormat()
  const canComment = mode === 'view' && shared && isMarkdown(path) && text !== undefined
  const isEditing = mode === 'edit' && (text !== undefined || fileEdit !== null)
  const fileEditable =
    isEditableText(path) && doc.data?.versioned !== false && (doc.data?.size ?? 0) <= MAX_EDIT_TEXT_BYTES
  const openTextFile = async () => {
    if (openingFile) return
    setOpeningFile(true)
    setFileError(null)
    try {
      const current = await api<Doc>(url)
      const content = editableText(current)
      if (content === undefined || current.versioned === false || (current.size ?? 0) > MAX_EDIT_TEXT_BYTES) {
        setFileError(t('knowledge.editor.notText'))
        return
      }
      setFileEdit({ doc: current, text: content })
      setMode('edit')
    } catch (err) {
      setFileError(t('knowledge.editor.openFailed', { error: errorText(err) }))
    } finally {
      setOpeningFile(false)
    }
  }
  const reportEditing = useRef(onEditing)
  reportEditing.current = onEditing
  useLayoutEffect(() => {
    reportEditing.current?.(isEditing)
    return () => reportEditing.current?.(false)
  }, [isEditing])
  const onLink = (href: string) => {
    const target = resolveDocLink(path, href)
    return target === null ? null : () => ask(() => onOpen(target))
  }

  const title = useRef<HTMLHeadingElement>(null)
  const editButton = useRef<HTMLButtonElement>(null)
  const toggleButton = useRef<HTMLButtonElement>(null)
  const next = useRef<'edit' | 'heading' | null>(null)
  const first = useRef(true)
  const lastMode = useRef(mode)
  const focusEditIfWanted = useCallback(() => {
    if (next.current !== 'edit' || !editButton.current) return
    next.current = null
    editButton.current.focus()
  }, [])
  const editButtonRef = useCallback(
    (el: HTMLButtonElement | null) => {
      editButton.current = el
      focusEditIfWanted()
    },
    [focusEditIfWanted],
  )
  const placeFocus = useEffectEvent((mode: Mode) => {
    const modeChanged = lastMode.current !== mode
    lastMode.current = mode
    if (first.current) {
      first.current = false
      const hidden = document.activeElement !== document.body && focusLost()
      if (mode !== 'edit' && (takeFocus || hidden)) title.current?.focus()
      return
    }
    if (next.current === 'edit') return focusEditIfWanted()
    const want = next.current
    next.current = null
    if (want === 'heading') return title.current?.focus()
    if (modeChanged && focusLost()) (toggleButton.current ?? title.current)?.focus()
  })
  useLayoutEffect(() => placeFocus(mode), [mode])

  const { ask } = useContext(GuardContext)
  const shown = useLatest(mode)
  const mounted = useMounted()
  const changed = (focus: 'edit' | 'heading') => {
    next.current = focus
    doc.reload()
    onChanged()
    setMode('view')
  }
  const restored = () => {
    doc.reload()
    onChanged()
    if (shown.current === 'history') {
      next.current = 'heading'
      setMode('view')
    }
  }

  const name = path.split('/').pop() ?? path
  const route = personal
    ? personalFilePath(workspace, spaceInfo.id, path)
    : routePath({ workspace, section: 'knowledge', item: documentItem(spaceInfo.id, path) })
  const folders = (personal ? personalLabel(path) : path).split('/').slice(0, -1)

  return (
    <article className="kb-doc" aria-label={path}>
      <PageHeader
        title={docName(path)}
        titleRef={title}
        help={
          doc.data && (
            <Details
              className="kb-doc-meta"
              items={[
                f.bytes(doc.data.size),
                doc.data.versioned === false && t('knowledge.noHistory'),
                / \((?:[2-9]|[1-9][0-9]+)\)(?:\.[^./]+)?$/.test(name) && t('knowledge.numberedCopy'),
              ]}
            />
          )
        }
        path={
          <div className="kb-doc-path">
            <span className="kb-back" data-back={back}>
              <IconButton
                icon="back"
                label={t(
                  back === 'results'
                    ? 'knowledge.doc.backToResults'
                    : back === 'files'
                      ? 'knowledge.doc.backToFiles'
                      : 'knowledge.doc.back',
                )}
                onClick={() => (back === 'results' ? onBack() : ask(onBack))}
              />
            </span>
            {space && (
              <>
                <span className="kb-doc-crumb">{space}</span>
                {folders.length > 0 && <Separator />}
              </>
            )}
            {byPlace(folders).map(({ key, item: folder }, index) => (
              <span key={key} className="kb-doc-crumbs">
                <span className="kb-doc-crumb">{folder}</span>
                {index < folders.length - 1 && <Separator />}
              </span>
            ))}
          </div>
        }
        actions={
          doc.data &&
          mode !== 'edit' && (
            <>
              <OpenBesideButton />
              {!personal && (
                <Button icon="share" onClick={() => setAsking('share')}>
                  {t('knowledge.share.title')}
                </Button>
              )}
              {mode === 'history' ? (
                <Button ref={toggleButton} variant="ghost" icon="back" onClick={() => setMode('view')}>
                  {t(text !== undefined ? 'knowledge.doc.document' : 'knowledge.doc.file')}
                </Button>
              ) : (
                <>
                  {isMarkdown(path) && text !== undefined && (
                    <Button variant="ghost" aria-pressed={source} onClick={() => setSource(!source)}>
                      {t('knowledge.doc.source')}
                    </Button>
                  )}
                  {canWrite && (text !== undefined || fileEditable) && (
                    <Button
                      ref={editButtonRef}
                      icon="edit"
                      variant="primary"
                      loading={openingFile}
                      onClick={() => {
                        if (text !== undefined) ask(() => setMode('edit'))
                        else void openTextFile()
                      }}
                    >
                      {t('knowledge.doc.edit')}
                    </Button>
                  )}
                  <Button ref={toggleButton} variant="ghost" icon="clock" onClick={() => ask(() => setMode('history'))}>
                    {t('knowledge.doc.history')}
                  </Button>
                </>
              )}
              <MoreMenu>
                <MenuItem
                  icon="restart"
                  onSelect={() =>
                    ask(() => {
                      reloadPreview((n) => n + 1)
                      changed('heading')
                    })
                  }
                >
                  {t('knowledge.tree.reload')}
                </MenuItem>
                <MenuItem icon="browser" onSelect={() => window.open(route, '_blank', 'noopener,noreferrer')}>
                  {t('knowledge.tree.browserTab')}
                </MenuItem>
                <MenuItem
                  icon="download"
                  onSelect={() => {
                    const a = document.createElement('a')
                    a.href = isWhiteboard(path) ? `${base}/whiteboards/${encodePath(path)}/file` : `${url}?raw=true`
                    a.download = name
                    a.click()
                  }}
                >
                  {t('knowledge.doc.download')}
                </MenuItem>
                {canComment && (
                  <MenuItem icon="conversations" onSelect={() => setCommentsOpen(true)}>
                    {t('knowledge.comments.title')}
                  </MenuItem>
                )}
                {canWrite && (
                  <>
                    {privateSpace && !isWhiteboard(path) && (
                      <MenuItem icon="file" onSelect={() => setAsking('copy')}>
                        {t('knowledge.copy.title')}
                      </MenuItem>
                    )}
                    <MenuItem icon="move" onSelect={() => setAsking('move')}>
                      {t('knowledge.doc.move')}
                    </MenuItem>
                    {privateSpace && !personal && !isWhiteboard(path) && (
                      <MenuItem icon="folder" onSelect={() => setAsking('to-files')}>
                        {t('files.mine.moveHere')}
                      </MenuItem>
                    )}
                    {shared && (
                      <MenuItem icon="pin" disabled={pin.disabled} onSelect={pin.toggle}>
                        {t(pin.pinned ? 'knowledge.landing.unpin' : 'knowledge.landing.pin')}
                      </MenuItem>
                    )}
                    <MenuSeparator />
                    <MenuItem icon="trash" tone="danger" onSelect={() => setAsking('delete')}>
                      {t('knowledge.doc.delete')}
                    </MenuItem>
                  </>
                )}
              </MoreMenu>
            </>
          )
        }
      />
      {shared && canWrite && pin.error && (
        <Notice
          tone="danger"
          title={t('knowledge.landing.pinError')}
          action={
            <Button
              size="sm"
              onClick={() => {
                doc.reload()
                pin.retry()
              }}
            >
              {t('app.tryAgain')}
            </Button>
          }
        >
          {pin.error}
        </Notice>
      )}
      {doc.error && (
        <Notice
          tone="danger"
          title={t('knowledge.errors.document')}
          action={
            <Button
              size="sm"
              onClick={() => {
                title.current?.focus()
                doc.reload()
              }}
            >
              {t('app.tryAgain')}
            </Button>
          }
        >
          {doc.error}
        </Notice>
      )}
      {fileError && <Notice tone="danger">{fileError}</Notice>}
      {!doc.data && !doc.error && <DocSkeleton />}
      {doc.data && mode === 'edit' && (text !== undefined || fileEdit !== null) && (
        <Editor
          url={url}
          doc={fileEdit?.doc ?? doc.data}
          base={base}
          path={path}
          binary={text === undefined}
          initialText={fileEdit?.text}
          onSaved={() => {
            setFileEdit(null)
            changed('edit')
          }}
          onCancel={() => {
            setFileEdit(null)
            next.current = 'edit'
            setMode('view')
          }}
        />
      )}
      {doc.data && mode === 'history' && (
        <History
          base={base}
          url={url}
          current={doc.data}
          canWrite={canWrite}
          admin={admin && canWrite}
          onLink={onLink}
          onRestored={restored}
          onReload={doc.reload}
        />
      )}
      {doc.data &&
        mode === 'view' &&
        (isWhiteboard(path) ? (
          <Whiteboard base={base} path={path} canWrite={canWrite} />
        ) : source && text !== undefined ? (
          <pre className="kb-preview-text">{text}</pre>
        ) : (
          <Content key={revision} url={url} doc={doc.data} onLink={onLink} />
        ))}
      {doc.data && canComment && (
        <DocumentComments
          base={base}
          path={path}
          canWrite={canWrite}
          archived={archived}
          open={commentsOpen && visible}
          onClose={() => setCommentsOpen(false)}
        />
      )}
      {doc.data && asking === 'copy' && privateSpace && (
        <CopyToTeam
          workspace={workspace}
          sourceSpace={privateSpace}
          path={path}
          onCancel={() => setAsking(null)}
          onCopied={(id, copied) => {
            navigate(routePath({ workspace, section: 'knowledge', item: documentItem(id, copied) }))
          }}
        />
      )}
      {doc.data && (asking === 'move' || asking === 'to-files') && (
        <Move
          documentImpact
          base={base}
          doc={doc.data}
          destinationRoot={asking === 'to-files' ? personalRoot : personal ? personalMoveRoot(path) : undefined}
          onMoved={(to) => {
            onChanged()
            if (mounted.current) ask(() => onOpen(to), 'moved')
          }}
          onReload={doc.reload}
          onCancel={() => setAsking(null)}
        />
      )}
      {doc.data && asking === 'share' && (
        <ShareDialog
          workspace={workspace}
          space={spaceInfo}
          base={base}
          path={doc.data.path}
          canPublish={canWrite && canPublishFile(path)}
          onCopyToShared={canWrite && privateSpace && !isWhiteboard(path) ? () => setAsking('copy') : undefined}
          admin={admin}
          onClose={() => setAsking(null)}
        />
      )}
      {doc.data && asking === 'delete' && (
        <ConfirmDelete
          impactBase={base}
          url={url}
          doc={doc.data}
          onDeleted={(change) => doc.data && onDeleted(doc.data, change)}
          onReload={doc.reload}
          onCancel={() => setAsking(null)}
          onSeeDeleted={
            onSeeDeleted
              ? () => {
                  setAsking(null)
                  onSeeDeleted()
                }
              : undefined
          }
        />
      )}
    </article>
  )
}

function Separator() {
  const t = useT()
  return (
    <>
      <Icon name="chevron-end" size={14} className="kb-doc-separator" />
      <VisuallyHidden>{t('knowledge.doc.separator')}</VisuallyHidden>
    </>
  )
}

function DocSkeleton() {
  useLoadingStatus(true)
  return (
    <div className="kb-doc-loading">
      <Skeleton width="55%" height="var(--space-8)" />
      {['100%', '92%', '96%', '70%'].map((width) => (
        <Skeleton key={width} width={width} />
      ))}
      <Skeleton shape="block" />
    </div>
  )
}
