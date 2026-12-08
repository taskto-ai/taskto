import { type DragEvent, type FormEvent, useId, useRef, useState } from 'react'
import { ApiError, api, type Doc, errorText, type Space, ws } from '../api'
import { cleanName, documentUrl, MAX_NAME_TRIES, numbered } from '../conversations/attachmentFiles'
import { useFormat, useT } from '../i18n'
import { CopyToTeam } from '../knowledge/CopyToTeam'
import { ConfirmDelete } from '../knowledge/Delete'
import { DestinationPicker, useDestination } from '../knowledge/DestinationPicker'
import { buildTree, type Folder } from '../knowledge/DocList'
import { encodePath, isImage, isWhiteboard, useDocs } from '../knowledge/docs'
import { Move } from '../knowledge/Move'
import { NewDoc } from '../knowledge/NewDoc'
import { useLoad } from '../load'
import { documentItem, routePath, useNavigate } from '../router'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Skeleton } from '../ui/Skeleton'

type Dialogs =
  | { kind: 'new' }
  | { kind: 'upload' }
  | { kind: 'folder' }
  | { kind: 'move'; doc: Doc }
  | { kind: 'delete'; doc: Doc }
  | { kind: 'copy'; doc: Doc }
  | null

const nameOf = (path: string) => path.slice(path.lastIndexOf('/') + 1)

function folderAt(root: Folder, path: string): Folder | null {
  if (!path) return root
  let at: Folder | undefined = root
  for (const name of path.split('/')) {
    at = at?.folders.find((f) => f.name === name)
    if (!at) return null
  }
  return at
}

export function useMySpace(workspace: number) {
  return useLoad(
    () =>
      api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then(
        (r) => r.spaces.find((s) => s.kind === 'private' && s.access === 'write' && !s.archived_at) ?? null,
      ),
    [workspace],
  )
}

export function MyFiles({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const navigate = useNavigate()
  const space = useMySpace(workspace)
  const base = space.data ? `${ws(workspace)}/spaces/${space.data.id}` : null
  const docs = useDocs(base)
  const [folder, setFolder] = useState('')
  const [dialog, setDialog] = useState<Dialogs>(null)
  const [uploading, setUploading] = useState(0)
  const [failures, setFailures] = useState<{ id: number; text: string }[]>([])
  const failureCount = useRef(0)
  const inFlight = useRef(0)
  const [dropping, setDropping] = useState(false)

  if (space.error) return <Notice tone="danger">{space.error}</Notice>
  if (space.data === null) return <EmptyState title={t('files.mine.none')} />
  if (!base || !space.data) return <Skeleton shape="block" height="160px" />
  const spaceId = space.data.id

  const root = buildTree(docs.data ?? [])
  const here = folderAt(root, folder)
  const crumbs = folder ? folder.split('/') : []

  const upload = async (files: File[], targetBase = base, targetFolder = folder) => {
    if (files.length === 0) return
    if (inFlight.current === 0) setFailures([])
    inFlight.current += files.length
    setUploading((n) => n + files.length)
    const failed: { id: number; text: string }[] = []
    const fail = (text: string) => {
      failureCount.current += 1
      failed.push({ id: failureCount.current, text })
    }
    for (const file of files) {
      const name = cleanName(file.name)
      try {
        let stored = false
        for (let n = 1; n <= MAX_NAME_TRIES && !stored; n++) {
          const path = targetFolder ? `${targetFolder}/${numbered(name, n)}` : numbered(name, n)
          try {
            await api(documentUrl(targetBase, path), { method: 'PUT', bytes: file })
            stored = true
          } catch (e) {
            if (!(e instanceof ApiError && e.status === 409 && e.code === 'doc_exists')) throw e
          }
        }
        if (!stored) fail(t('files.mine.nameTaken', { name }))
      } catch (e) {
        fail(`${name}: ${errorText(e)}`)
      } finally {
        setUploading((n) => n - 1)
        inFlight.current -= 1
      }
    }
    setFailures((earlier) => [...earlier, ...failed])
    docs.reload()
  }

  const dropProps = {
    onDragOver: (e: DragEvent) => {
      if (!Array.from(e.dataTransfer?.types ?? []).includes('Files')) return
      e.preventDefault()
      setDropping(true)
    },
    onDragLeave: (e: DragEvent) => {
      if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget)) setDropping(false)
    },
    onDrop: (e: DragEvent) => {
      if (!Array.from(e.dataTransfer?.types ?? []).includes('Files')) return
      e.preventDefault()
      setDropping(false)
      void upload(Array.from(e.dataTransfer.files))
    },
  }

  const open = (path: string) => routePath({ workspace, section: 'knowledge', item: documentItem(spaceId, path) })
  const raw = (path: string) => `${documentUrl(base, path)}?raw=true`

  return (
    <section
      className="files-mine"
      aria-label={t('files.mine.title')}
      data-dropping={dropping || undefined}
      {...dropProps}
    >
      <div className="files-toolbar">
        <nav aria-label={t('files.breadcrumbs')} className="files-breadcrumbs">
          <Button variant="ghost" onClick={() => setFolder('')} aria-current={folder === '' || undefined}>
            {t('files.mine.title')}
          </Button>
          {crumbs.map((name, i) => {
            const path = crumbs.slice(0, i + 1).join('/')
            return (
              <Button
                key={path}
                variant="ghost"
                onClick={() => setFolder(path)}
                aria-current={path === folder || undefined}
              >
                {name}
              </Button>
            )
          })}
        </nav>
        <div className="files-actions">
          <Button icon="upload" variant="primary" onClick={() => setDialog({ kind: 'upload' })}>
            {t('files.mine.upload')}
          </Button>
          <Button icon="plus" onClick={() => setDialog({ kind: 'new' })}>
            {t('files.mine.newDocument')}
          </Button>
          <Button icon="folder" onClick={() => setDialog({ kind: 'folder' })}>
            {t('files.mine.newFolder')}
          </Button>
        </div>
      </div>
      {uploading > 0 && <p role="status">{t('files.mine.uploading', { count: uploading })}</p>}
      {failures.length > 0 && (
        <Notice tone="danger" title={t('files.mine.uploadFailed')}>
          <ul>
            {failures.map((failure) => (
              <li key={failure.id}>{failure.text}</li>
            ))}
          </ul>
        </Notice>
      )}
      {docs.error && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" onClick={docs.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {docs.error}
        </Notice>
      )}
      {docs.data === undefined && !docs.error && <Skeleton shape="block" height="160px" />}
      {docs.data && (!here || (here.folders.length === 0 && here.files.length === 0)) && (
        <EmptyState icon={<Icon name="folder" size={24} />} title={t('files.mine.empty')}>
          {t('files.mine.emptyHelp')}
        </EmptyState>
      )}
      {here && (here.folders.length > 0 || here.files.length > 0) && (
        <Rows label={folder || t('files.mine.title')}>
          {here.folders.map((sub) => (
            <Row
              key={sub.path}
              title={sub.name}
              leading={<Icon name="folder" />}
              detail={t('files.mine.items', { count: sub.count })}
              onOpen={() => setFolder(sub.path)}
            />
          ))}
          {here.files.map((doc) => {
            const name = nameOf(doc.path)
            return (
              <Row
                key={doc.path}
                title={name}
                href={open(doc.path)}
                leading={
                  isImage(doc.path) ? (
                    <img className="files-thumb" src={raw(doc.path)} alt="" loading="lazy" decoding="async" />
                  ) : (
                    <Icon name="file" />
                  )
                }
                detail={f.bytes(doc.size)}
                actions={
                  <Menu>
                    <MenuButton label={t('files.mine.actions', { name })} indicator={null} />
                    <MenuList>
                      <MenuItem icon="file" onSelect={() => navigate(open(doc.path))}>
                        {t('files.mine.open')}
                      </MenuItem>
                      <MenuItem
                        icon="down"
                        onSelect={() => {
                          const a = document.createElement('a')
                          a.href = raw(doc.path)
                          a.download = name
                          a.click()
                        }}
                      >
                        {t('knowledge.doc.download')}
                      </MenuItem>
                      {!isWhiteboard(doc.path) && (
                        <MenuItem icon="file" onSelect={() => setDialog({ kind: 'copy', doc })}>
                          {t('knowledge.copy.title')}
                        </MenuItem>
                      )}
                      <MenuItem icon="edit" onSelect={() => setDialog({ kind: 'move', doc })}>
                        {t('files.mine.rename')}
                      </MenuItem>
                      <MenuItem icon="trash" tone="danger" onSelect={() => setDialog({ kind: 'delete', doc })}>
                        {t('files.mine.delete')}
                      </MenuItem>
                    </MenuList>
                  </Menu>
                }
              />
            )
          })}
        </Rows>
      )}
      {dialog?.kind === 'copy' && (
        <CopyToTeam
          workspace={workspace}
          sourceSpace={spaceId}
          path={dialog.doc.path}
          onCancel={() => setDialog(null)}
          onCopied={(id, path) =>
            navigate(routePath({ workspace, section: 'knowledge', item: documentItem(id, path) }))
          }
        />
      )}
      {dialog?.kind === 'upload' && (
        <MultiUpload
          workspace={workspace}
          space={spaceId}
          folder={folder}
          onCancel={() => setDialog(null)}
          onUpload={(files, targetBase, targetFolder) => {
            setDialog(null)
            void upload(files, targetBase, targetFolder)
          }}
        />
      )}
      {dialog?.kind === 'new' && (
        <NewDoc
          base={base}
          folder={folder}
          destination={{ workspace, space: spaceId }}
          onCreated={(path, id) =>
            navigate(routePath({ workspace, section: 'knowledge', item: documentItem(id ?? spaceId, path) }))
          }
          onChanged={docs.reload}
          onCancel={() => setDialog(null)}
        />
      )}
      {dialog?.kind === 'folder' && (
        <NewFolder
          onCreate={(name) => {
            setFolder(folder ? `${folder}/${name}` : name)
            setDialog(null)
          }}
          onCancel={() => setDialog(null)}
        />
      )}
      {dialog?.kind === 'move' && (
        <Move
          base={base}
          doc={dialog.doc}
          onMoved={() => {
            setDialog(null)
            docs.reload()
          }}
          onReload={docs.reload}
          onCancel={() => setDialog(null)}
        />
      )}
      {dialog?.kind === 'delete' && (
        <ConfirmDelete
          url={`${base}/docs/${encodePath(dialog.doc.path)}`}
          doc={dialog.doc}
          onDeleted={() => {
            setDialog(null)
            docs.reload()
          }}
          onReload={docs.reload}
          onCancel={() => setDialog(null)}
        />
      )}
    </section>
  )
}

function NewFolder({ onCreate, onCancel }: { onCreate: (name: string) => void; onCancel: () => void }) {
  const t = useT()
  const form = useId()
  const [name, setName] = useState('')
  const clean = cleanName(name)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (name.trim()) onCreate(clean)
  }
  return (
    <Dialog
      open
      title={t('files.mine.newFolder')}
      onClose={onCancel}
      actions={
        <>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
          <Button type="submit" form={form} variant="primary" disabled={!name.trim()}>
            {t('files.mine.createFolder')}
          </Button>
        </>
      }
    >
      <form id={form} onSubmit={submit} aria-label={t('files.mine.newFolder')}>
        <Field label={t('files.mine.folderName')} hint={t('files.mine.folderHint')}>
          <Input data-autofocus value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
      </form>
    </Dialog>
  )
}

function MultiUpload({
  workspace,
  space,
  folder,
  onCancel,
  onUpload,
}: {
  workspace: number
  space: number
  folder: string
  onCancel: () => void
  onUpload: (files: File[], base: string, folder: string) => void
}) {
  const t = useT()
  const d = useDestination(workspace, space, folder)
  const [files, setFiles] = useState<File[]>([])
  return (
    <Dialog
      open
      title={t('files.mine.upload')}
      onClose={onCancel}
      actions={
        <>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
          <Button
            variant="primary"
            disabled={!d.ready || !files.length}
            onClick={() => onUpload(files, d.base, d.folder)}
          >
            {t('files.mine.upload')}
          </Button>
        </>
      }
    >
      <div className="kb-form">
        <DestinationPicker destination={d} />
        <Field label={t('knowledge.uploadForm.file')}>
          <Input type="file" multiple onChange={(e) => setFiles(Array.from(e.target.files ?? []))} />
        </Field>
      </div>
    </Dialog>
  )
}
