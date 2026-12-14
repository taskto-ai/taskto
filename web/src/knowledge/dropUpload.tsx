import { type DragEvent, type ReactNode, useEffect, useRef, useState } from 'react'
import { ApiError, api, errorText } from '../api'
import { cleanName, documentUrl, MAX_NAME_TRIES, numbered } from '../conversations/attachmentFiles'
import { useT } from '../i18n'
import { Notice } from '../ui/Notice'
import './dropUpload.css'

export type DropMode = 'accept' | 'refuse' | 'off'

type Failure = { id: number; text: string }

const carriesFiles = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes('Files')
const inDialog = (e: DragEvent) => e.target instanceof Element && e.target.closest('dialog') !== null

export function useDropUpload(options: { base: string | null; folder: string; mode: DropMode; onChanged: () => void }) {
  const { base, folder, mode, onChanged } = options
  const t = useT()
  const [uploading, setUploading] = useState(0)
  const [failures, setFailures] = useState<Failure[]>([])
  const [dropping, setDropping] = useState(false)
  const [refused, setRefused] = useState(false)
  const failureCount = useRef(0)
  const inFlight = useRef(0)

  const [scope, setScope] = useState(base)
  if (scope !== base) {
    setScope(base)
    setFailures([])
    setRefused(false)
  }

  useEffect(() => {
    if (mode !== 'accept') setDropping(false)
    if (mode !== 'refuse') setRefused(false)
  }, [mode])

  const upload = async (files: File[]) => {
    if (!base || files.length === 0) return
    if (inFlight.current === 0) setFailures([])
    inFlight.current += files.length
    setUploading((n) => n + files.length)
    const failed: Failure[] = []
    const fail = (text: string) => {
      failureCount.current += 1
      failed.push({ id: failureCount.current, text })
    }
    for (const file of files) {
      const name = cleanName(file.name)
      try {
        let stored = false
        for (let n = 1; n <= MAX_NAME_TRIES && !stored; n++) {
          const leaf = numbered(name, n)
          try {
            await api(documentUrl(base, folder ? `${folder}/${leaf}` : leaf), { method: 'PUT', bytes: file })
            stored = true
          } catch (e) {
            if (!(e instanceof ApiError && e.status === 409 && e.code === 'doc_exists')) throw e
          }
        }
        if (!stored) fail(t('knowledge.drop.nameTaken', { name }))
      } catch (e) {
        fail(`${name}: ${errorText(e)}`)
      } finally {
        setUploading((n) => n - 1)
        inFlight.current -= 1
      }
    }
    setFailures((earlier) => [...earlier, ...failed])
    onChanged()
  }

  const dropProps =
    mode === 'off'
      ? {}
      : {
          onDragOver: (e: DragEvent) => {
            if (!carriesFiles(e) || inDialog(e)) return
            e.preventDefault()
            if (mode === 'accept') setDropping(true)
            else setRefused(false)
          },
          onDragLeave: (e: DragEvent) => {
            if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget)) setDropping(false)
          },
          onDrop: (e: DragEvent) => {
            if (!carriesFiles(e) || inDialog(e)) return
            e.preventDefault()
            setDropping(false)
            if (mode === 'accept') void upload(Array.from(e.dataTransfer.files))
            else setRefused(true)
          },
          'data-dropping': dropping || undefined,
        }

  const status: ReactNode = (
    <>
      {uploading > 0 && <p role="status">{t('knowledge.drop.uploading', { count: uploading })}</p>}
      {refused && <Notice tone="neutral">{t('knowledge.drop.readOnly')}</Notice>}
      {failures.length > 0 && (
        <Notice tone="danger" title={t('knowledge.drop.failed')}>
          <ul>
            {failures.map((failure) => (
              <li key={failure.id}>{failure.text}</li>
            ))}
          </ul>
        </Notice>
      )}
    </>
  )

  return { upload, dropProps, status }
}
