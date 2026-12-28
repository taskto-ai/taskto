import { type ClipboardEvent, type DragEvent, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { ApiError, api, DisplayError, errorText, type Space, ws } from '../api'
import { PickPersonalFile } from '../files/PickPersonalFile'
import { useT } from '../i18n'
import { isImage } from '../knowledge/docs'
import { dropFiles } from '../knowledge/dropFiles'
import { useLoad } from '../load'
import { documentItem, Link, routePath } from '../router'
import { onSessionChange } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Spinner } from '../ui/Spinner'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { draftKey, readDraft, readState, writeDraft, writeState } from '../uiState'
import {
  cleanName,
  documentUrl,
  type FileRef,
  folderFor,
  MAX_ATTACHMENTS,
  MAX_NAME_TRIES,
  nameOf,
  numbered,
  parseRefs,
  pastedName,
  rawUrl,
} from './attachmentFiles'
import './Attach.css'

type Item = {
  key: string
  name: string
  status: 'uploading' | 'done' | 'failed'
  error?: string
  ref?: FileRef
  file?: File
  maybe?: string
}

function restored(base: string): Item[] {
  return parseRefs(readDraft(draftKey('attachments', base))).map((ref) => ({
    key: `kept ${ref.space}:${ref.path}`,
    name: nameOf(ref.path),
    status: 'done' as const,
    ref,
  }))
}

function useFirstNote(count: number): boolean {
  const [shown, setShown] = useState(false)
  useLayoutEffect(() => {
    if (count === 0) {
      setShown(false)
      return
    }
    if (shown) return
    const key = draftKey('attach-note')
    if (key !== null && readState(key) !== null) return
    if (key !== null) writeState(key, '1')
    setShown(true)
  }, [count, shown])
  return shown
}

const MAX_PROBLEMS = 3

const holdsFolder = (data: DataTransfer) =>
  Array.from(data.items ?? []).some((item) => item.webkitGetAsEntry?.()?.isDirectory)

function carriesFiles(e: DragEvent): boolean {
  return Array.from(e.dataTransfer?.types ?? []).includes('Files')
}

export function useAttachments({
  workspace,
  base,
  owner,
  shared,
}: {
  workspace: number
  base: string
  owner: boolean
  shared: boolean | null
}) {
  const t = useT()
  const [items, setItems] = useState<Item[]>(() => restored(base))
  const itemsRef = useRef(items)
  itemsRef.current = items
  const [notice, setNotice] = useState<{ base: string; text: string } | null>(null)
  const [frozen, setFrozenState] = useState(false)
  const frozenRef = useRef(false)
  const [dragging, setDragging] = useState(false)
  const [version, setVersion] = useState(0)
  const controllers = useRef(new Map<string, AbortController>())
  const chain = useRef<Promise<void>>(Promise.resolve())
  const counter = useRef(0)
  const scan = useRef(0)

  const spaces = useLoad(
    () => (owner ? api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) => r.spaces) : Promise.resolve(null)),
    [workspace, owner],
  )
  const space = spaces.data?.find((s) => s.kind === 'private' && s.access === 'write' && !s.archived_at)
  const enabled = shared === false && space !== undefined
  const reason = !owner
    ? t('conversations.attach.ownerOnly')
    : shared === true
      ? t('conversations.attach.shared')
      : spaces.error
        ? t('conversations.attach.unavailable')
        : null

  useEffect(() => {
    const running = controllers.current
    setItems(restored(base))
    setNotice(null)
    const stop = () => {
      scan.current += 1
      for (const controller of running.values()) controller.abort()
      running.clear()
    }
    const endSession = onSessionChange(() => {
      stop()
      setItems([])
    })
    return () => {
      endSession()
      stop()
    }
  }, [base])

  const refs = items.flatMap((item) => (item.status === 'done' && item.ref ? [item.ref] : []))
  const refsKey = JSON.stringify(refs)
  useEffect(() => {
    writeDraft(draftKey('attachments', base), refsKey === '[]' ? null : refsKey)
  }, [base, refsKey])

  const patch = (key: string, next: Partial<Item>) =>
    setItems((all) => all.map((item) => (item.key === key ? { ...item, ...next } : item)))

  const upload = async (item: Item, target: Space) => {
    const controller = controllers.current.get(item.key)
    if (!controller || controller.signal.aborted || !item.file) return
    const { signal } = controller
    const url = (path: string) => documentUrl(`${ws(workspace)}/spaces/${target.id}`, path)
    let attempted = item.maybe
    try {
      if (item.maybe) {
        const found = await api<{ size: number }>(url(item.maybe), { signal }).catch((e) =>
          e instanceof ApiError ? null : Promise.reject(e),
        )
        if (found?.size === item.file.size) {
          patch(item.key, { status: 'done', ref: { space: target.id, path: item.maybe }, error: undefined })
          return
        }
      }
      for (let n = 1; n <= MAX_NAME_TRIES; n++) {
        const path = `${folderFor(new Date())}/${numbered(item.name, n)}`
        attempted = path
        try {
          await api(url(path), { method: 'PUT', bytes: item.file, signal })
        } catch (e) {
          if (e instanceof ApiError && e.status === 409 && e.code === 'doc_exists') continue
          throw e
        }
        patch(item.key, { status: 'done', ref: { space: target.id, path }, error: undefined })
        return
      }
      throw new DisplayError(t('conversations.attach.nameTaken', { name: item.name }))
    } catch (e) {
      patch(item.key, { status: 'failed', error: errorText(e), maybe: e instanceof ApiError ? undefined : attempted })
    } finally {
      if (controllers.current.get(item.key) === controller) controllers.current.delete(item.key)
    }
  }

  const start = (item: Item, target: Space) => {
    controllers.current.set(item.key, new AbortController())
    chain.current = chain.current.then(() => upload(item, target))
  }

  const add = (files: File[], pasted = false, problems: string[] = []) => {
    if (!enabled || frozenRef.current || !space || files.length + problems.length === 0) return
    const room = Math.max(MAX_ATTACHMENTS - itemsRef.current.length, 0)
    const taken = files.slice(0, room)
    const said = problems.slice(0, MAX_PROBLEMS)
    if (said.length < problems.length)
      said.push(t('conversations.attach.moreProblems', { count: problems.length - said.length }))
    if (taken.length < files.length) said.unshift(t('conversations.attach.tooMany', { max: MAX_ATTACHMENTS }))
    setNotice(said.length > 0 ? { base, text: said.join(' ') } : null)
    if (taken.length === 0) return
    const now = new Date()
    const fresh = taken.map((file): Item => {
      counter.current += 1
      return {
        key: `new ${counter.current}`,
        name: cleanName(pasted ? pastedName(file, now) : file.name),
        status: 'uploading',
        file,
      }
    })
    setItems((all) => [...all, ...fresh])
    setVersion((v) => v + 1)
    for (const item of fresh) start(item, space)
  }

  const latestAdd = useRef(add)
  latestAdd.current = add
  const addFolders = async (data: DataTransfer) => {
    const mine = scan.current
    const active = () => scan.current === mine
    const { files, failures } = await dropFiles(data, '', t, active)
    if (active())
      latestAdd.current(
        files.map(({ file }) => file),
        false,
        failures,
      )
  }

  const addExisting = (path: string, version: string) => {
    if (!space || !enabled || frozenRef.current || itemsRef.current.some((item) => item.ref?.path === path)) return
    if (itemsRef.current.length >= MAX_ATTACHMENTS) {
      setNotice({ base, text: t('conversations.attach.tooMany', { max: MAX_ATTACHMENTS }) })
      return
    }
    const ref = { space: space.id, path, version }
    setItems((all) => [...all, { key: `kept ${ref.space}:${path}`, name: nameOf(path), status: 'done', ref }])
    setVersion((v) => v + 1)
  }

  const remove = (key: string) => {
    controllers.current.get(key)?.abort()
    controllers.current.delete(key)
    setItems((all) => all.filter((item) => item.key !== key))
    setVersion((v) => v + 1)
  }

  const retry = (key: string) => {
    const item = itemsRef.current.find((it) => it.key === key)
    if (item?.status !== 'failed' || !space || !enabled) return
    patch(key, { status: 'uploading', error: undefined })
    setVersion((v) => v + 1)
    start({ ...item, status: 'uploading' }, space)
  }

  const clear = (sent: FileRef[]) =>
    setItems((all) =>
      all.filter(
        (item) => !(item.ref && sent.some((ref) => ref.space === item.ref?.space && ref.path === item.ref.path)),
      ),
    )

  const freeze = (on: boolean) => {
    frozenRef.current = on
    setFrozenState(on)
  }

  const explain = () => {
    if (reason) setNotice({ base, text: reason })
  }

  const dropProps = {
    onDragOver: (e: DragEvent) => {
      if (!carriesFiles(e)) return
      e.preventDefault()
      setDragging(enabled && !frozenRef.current)
    },
    onDragLeave: (e: DragEvent) => {
      if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget)) setDragging(false)
    },
    onDrop: (e: DragEvent) => {
      if (!carriesFiles(e)) return
      e.preventDefault()
      setDragging(false)
      if (!enabled) explain()
      else if (holdsFolder(e.dataTransfer)) void addFolders(e.dataTransfer)
      else add(Array.from(e.dataTransfer.files))
    },
    'data-dropping': dragging || undefined,
  }

  const pasteProps = {
    onPaste: (e: ClipboardEvent) => {
      const files = Array.from(e.clipboardData?.files ?? [])
      const folder = e.clipboardData !== null && holdsFolder(e.clipboardData)
      if (files.length === 0 && !folder) return
      e.preventDefault()
      if (!enabled) explain()
      else if (folder) void addFolders(e.clipboardData)
      else add(files, true)
    },
  }

  const uploading = items.filter((item) => item.status === 'uploading').length
  const failed = items.filter((item) => item.status === 'failed').length
  return {
    items,
    refs,
    workspace,
    enabled,
    reason,
    frozen,
    uploading,
    failed,
    blocking: uploading > 0 || failed > 0,
    notice: notice?.base === base ? notice.text : null,
    dismiss: () => setNotice(null),
    version,
    add,
    addExisting,
    space: space?.id,
    remove,
    retry,
    clear,
    freeze,
    explain,
    dropProps,
    pasteProps,
  }
}

export type Attachments = ReturnType<typeof useAttachments>

export function AttachButton({ attachments, off }: { attachments: Attachments; off: boolean }) {
  const t = useT()
  const input = useRef<HTMLInputElement>(null)
  const [picking, setPicking] = useState(false)
  const unavailable = off || !attachments.enabled || attachments.frozen
  const hint = useId()
  return (
    <>
      <VisuallyHidden>
        <span id={hint}>{t('conversations.attach.hint', { max: MAX_ATTACHMENTS })}</span>
      </VisuallyHidden>
      <IconButton
        size="sm"
        icon="paperclip"
        className="ui-chat-attach-button"
        aria-describedby={hint}
        label={attachments.reason ?? t('conversations.attach.label')}
        aria-disabled={unavailable || undefined}
        aria-haspopup="dialog"
        onClick={() => {
          if (unavailable) attachments.explain()
          else setPicking(true)
        }}
      />
      <Input
        ref={input}
        type="file"
        multiple
        hidden
        tabIndex={-1}
        aria-hidden="true"
        onChange={(e) => {
          attachments.add(Array.from(e.target.files ?? []))
          e.target.value = ''
          setPicking(false)
        }}
      />
      {picking && !unavailable && attachments.space && (
        <PickPersonalFile
          base={`${ws(attachments.workspace)}/spaces/${attachments.space}`}
          selected={attachments.refs.map((file) => file.path)}
          onUpload={() => input.current?.click()}
          onClose={() => setPicking(false)}
          onPick={(path, version) => {
            attachments.addExisting(path, version)
            setPicking(false)
          }}
        />
      )}
    </>
  )
}

export function AttachChips({ attachments }: { attachments: Attachments }) {
  const t = useT()
  const { items, notice, uploading, failed } = attachments
  const first = useFirstNote(items.length)
  const [about, setAbout] = useState(false)
  useEffect(() => {
    if (items.length === 0) setAbout(false)
  }, [items.length])
  if (items.length === 0 && !notice) return null
  const status =
    uploading > 0
      ? t('conversations.attach.uploading', { count: uploading })
      : failed > 0
        ? t('conversations.attach.failed', { count: failed })
        : t('conversations.attach.ready')
  return (
    <div className="ui-chat-attach">
      {items.length > 0 && first && <p className="ui-chat-attach-note">{t('conversations.attach.once')}</p>}
      {items.length > 0 && (
        <div className="ui-chat-attach-row">
          <ul className="ui-chat-attach-list" aria-label={t('conversations.attach.listLabel')}>
            {items.map((item) => (
              <li key={item.key} className="ui-chat-attach-item" data-status={item.status}>
                {isImage(item.name) && item.status !== 'failed' && (
                  <Thumb
                    className="ui-chat-attach-thumb"
                    file={item.file}
                    src={item.ref ? rawUrl(ws(attachments.workspace), item.ref) : undefined}
                  />
                )}
                {(item.status !== 'done' || !isImage(item.name)) && (
                  <span className="ui-chat-attach-state" aria-hidden="true">
                    {item.status === 'uploading' ? (
                      <Spinner size="sm" />
                    ) : (
                      <Icon name={item.status === 'done' ? 'file' : 'alert'} size={14} />
                    )}
                  </span>
                )}
                <span className="ui-chat-attach-name" title={item.name}>
                  {item.name}
                </span>
                {item.status === 'failed' && (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => attachments.retry(item.key)}
                    disabled={attachments.frozen || !attachments.enabled}
                  >
                    {t('conversations.attach.retry')}
                  </Button>
                )}
                <IconButton
                  size="sm"
                  icon="close"
                  label={t('conversations.attach.remove', { name: item.name })}
                  disabled={attachments.frozen}
                  onClick={() => attachments.remove(item.key)}
                />
                {item.error && <span className="ui-chat-attach-error">{item.error}</span>}
              </li>
            ))}
          </ul>
          <IconButton
            size="sm"
            icon="info"
            className="ui-chat-attach-about"
            label={t('conversations.attach.about')}
            aria-haspopup="dialog"
            disabled={attachments.frozen}
            onClick={() => setAbout(true)}
          />
        </div>
      )}
      {notice && <Notice tone="warning">{notice}</Notice>}
      <VisuallyHidden>
        <span role="status">{items.length > 0 ? status : ''}</span>
      </VisuallyHidden>
      <Dialog
        open={about}
        onClose={() => setAbout(false)}
        title={t('conversations.attach.aboutTitle')}
        focusFirstField={false}
        describedByBody
        actions={
          <Button variant="primary" onClick={() => setAbout(false)}>
            {t('conversations.attach.aboutDone')}
          </Button>
        }
      >
        <ul className="ui-chat-attach-rules">
          <li>{t('conversations.attach.ruleWhere')}</li>
          <li>{t('conversations.attach.ruleKept')}</li>
          <li>{t('conversations.attach.ruleShare')}</li>
          <li>{t('conversations.attach.ruleOwner')}</li>
          <li>{t('conversations.attach.capabilities', { max: MAX_ATTACHMENTS })}</li>
        </ul>
      </Dialog>
    </div>
  )
}

export function SentFiles({ files, workspace }: { files: FileRef[]; workspace: number }) {
  const t = useT()
  return (
    <ul className="ui-chat-attach-sent" aria-label={t('conversations.attach.sentLabel')}>
      {files.map((file) => {
        const name = nameOf(file.path)
        const href = routePath({ workspace, section: 'knowledge', item: documentItem(file.space, file.path) })
        return (
          <li key={`${file.space}:${file.path}`}>
            {isImage(name) ? (
              <SentImage href={href} name={name} path={file.path} src={rawUrl(ws(workspace), file)} />
            ) : (
              <FileChip href={href} name={name} path={file.path} />
            )}
            <span className="ui-chat-attach-caption">{t('conversations.attach.saved')}</span>
          </li>
        )
      })}
    </ul>
  )
}

function FileChip({ href, name, path }: { href: string; name: string; path: string }) {
  return (
    <Link className="ui-chat-attach-chip" href={href} title={path}>
      <Icon name="file" size={14} />
      <span className="ui-chat-attach-chip-name">{name}</span>
    </Link>
  )
}

function SentImage({ href, name, path, src }: { href: string; name: string; path: string; src: string }) {
  const [broken, setBroken] = useState(false)
  if (broken) return <FileChip href={href} name={name} path={path} />
  return (
    <Link className="ui-chat-attach-image" href={href} title={path}>
      <img src={src} alt={name} loading="lazy" decoding="async" onError={() => setBroken(true)} />
    </Link>
  )
}

export function Thumb({ file, src, className }: { file?: File; src?: string; className: string }) {
  const [local, setLocal] = useState<string | null>(null)
  const [broken, setBroken] = useState(false)
  useEffect(() => {
    setBroken(false)
    if (!file || typeof URL.createObjectURL !== 'function') {
      setLocal(null)
      return
    }
    const url = URL.createObjectURL(file)
    setLocal(url)
    return () => URL.revokeObjectURL(url)
  }, [file])
  const shown = local ?? src
  if (!shown || broken) return null
  return <img className={className} src={shown} alt="" aria-hidden="true" onError={() => setBroken(true)} />
}
