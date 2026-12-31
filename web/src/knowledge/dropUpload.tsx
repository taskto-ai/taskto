import { type DragEvent, type ReactNode, useLayoutEffect, useRef, useState } from 'react'
import { ApiError, api, errorText } from '../api'
import { documentUrl, MAX_NAME_TRIES, numbered } from '../conversations/attachmentFiles'
import { useT } from '../i18n'
import { onSessionChange, sameLogin } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Spinner } from '../ui/Spinner'
import { dropFiles } from './dropFiles'
import './dropUpload.css'

export type DropMode = 'accept' | 'refuse' | 'off'

type Failure = { id: number; text: string }

const carriesFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes('Files')
const inDialog = (e: DragEvent) => e.target instanceof Element && e.target.closest('dialog') !== null

export function useDropUpload(options: {
  base: string | null
  folder: string
  mode: DropMode
  sharedSpace?: string
  onChanged: () => void
}) {
  const { base, folder, mode, onChanged } = options
  const t = useT()
  const [dialog, confirm, dismiss] = useConfirm()
  const [uploading, setUploading] = useState(0)
  const [scanning, setScanning] = useState(0)
  const [failures, setFailures] = useState<Failure[]>([])
  const [dropping, setDropping] = useState<string | null>(null)
  const [refused, setRefused] = useState(false)
  const failureCount = useRef(0)
  const inFlight = useRef(new Set<AbortController>())

  useLayoutEffect(() => {
    const pending = inFlight.current
    const stop = () => {
      for (const controller of pending) controller.abort()
      pending.clear()
      dismiss()
    }
    setScanning(0)
    setUploading(0)
    setDropping(null)
    setFailures([])
    setRefused(false)
    if (!base || mode !== 'accept') return
    const unsubscribe = onSessionChange(() => {
      stop()
      setUploading(0)
      setScanning(0)
      setFailures([])
    })
    return () => {
      stop()
      unsubscribe()
    }
  }, [base, mode, dismiss])

  const cancel = () => {
    for (const controller of inFlight.current) controller.abort()
    inFlight.current.clear()
    dismiss()
    setScanning(0)
    setUploading(0)
    onChanged()
  }

  const upload = async (data: File[] | DataTransfer, target = folder) => {
    if (!base || mode !== 'accept') return
    if (!inFlight.current.size) setFailures([])
    const controller = new AbortController()
    const { signal } = controller
    const same = sameLogin()
    const active = () => !signal.aborted && same()
    inFlight.current.add(controller)
    const fail = (...messages: string[]) => {
      const errors = messages.map((text) => ({ id: ++failureCount.current, text }))
      setFailures((earlier) => [...earlier, ...errors])
    }
    setScanning((n) => n + 1)
    const batch = await dropFiles(data, target, t, active)
    if (!active()) return
    setScanning((n) => n - 1)
    if (batch.failures.length) fail(...batch.failures)
    const nested = batch.files.some(({ path }) => path.slice(target ? target.length + 1 : 0).includes('/'))
    if (options.sharedSpace !== undefined && nested) {
      const approved = await confirm({
        title: t('knowledge.drop.share', { space: options.sharedSpace }),
        description: t('knowledge.drop.review', { count: batch.files.length }),
        confirmLabel: t('knowledge.drop.proceed'),
      })
      if (!approved || !active()) {
        inFlight.current.delete(controller)
        return
      }
    }
    setUploading((n) => n + batch.files.length)
    for (const { file, path } of batch.files) {
      const name = target ? path.slice(target.length + 1) : path
      const prefix = path.slice(0, path.lastIndexOf('/') + 1)
      try {
        let stored = false
        for (let n = 1; n <= MAX_NAME_TRIES && !stored; n++) {
          if (!active()) return
          const leaf = numbered(file.name, n)
          try {
            await api(documentUrl(base, prefix + leaf), { method: 'PUT', bytes: file, signal })
            stored = true
          } catch (e) {
            if (!(e instanceof ApiError && e.status === 409 && e.code === 'doc_exists')) throw e
          }
        }
        if (active() && !stored) fail(t('knowledge.drop.nameTaken', { name }))
      } catch (e) {
        if (active()) fail(`${name}: ${errorText(e)}`)
      }
      if (!active()) return
      setUploading((n) => n - 1)
    }
    inFlight.current.delete(controller)
    if (batch.files.length) onChanged()
  }

  const propsFor = (target?: string) =>
    mode === 'off'
      ? {}
      : {
          onDragOver: (e: DragEvent) => {
            if (!carriesFiles(e) || inDialog(e)) return
            e.preventDefault()
            e.stopPropagation()
            if (mode === 'accept') setDropping(target ?? '')
            else setRefused(false)
          },
          onDragLeave: (e: DragEvent) => {
            if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget)) setDropping(null)
          },
          onDrop: (e: DragEvent) => {
            if (!carriesFiles(e) || inDialog(e)) return
            e.preventDefault()
            e.stopPropagation()
            setDropping(null)
            if (mode === 'accept') void upload(e.dataTransfer, target)
            else setRefused(true)
          },
          'data-dropping': dropping === (target ?? '') || undefined,
        }

  const status: ReactNode = (
    <>
      {dialog}
      {(scanning > 0 || uploading > 0) && (
        <div className="kb-drop-progress">
          <span role="status">
            <Spinner size="sm" />{' '}
            {scanning ? t('knowledge.drop.scanning') : t('knowledge.drop.uploading', { count: uploading })}
          </span>
          <Button size="sm" onClick={cancel}>
            {t('common.cancel')}
          </Button>
        </div>
      )}
      {refused && <Notice tone="neutral">{t('knowledge.drop.readOnly')}</Notice>}
      {failures.length > 0 && (
        <Notice
          tone="danger"
          title={t('knowledge.drop.failed')}
          action={
            <Button size="sm" onClick={() => setFailures([])}>
              {t('common.close')}
            </Button>
          }
        >
          <ul className="kb-drop-failures">
            {failures.map((failure) => (
              <li key={failure.id}>{failure.text}</li>
            ))}
          </ul>
        </Notice>
      )}
    </>
  )

  return { upload, dropProps: propsFor(), propsFor, status }
}

export type FolderDrop = ReturnType<typeof useDropUpload>['propsFor']
