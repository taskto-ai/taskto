import { useId, useRef, useState } from 'react'
import { ApiError, api, DisplayError, type Doc, errorText } from '../api'
import { useFormat, useT } from '../i18n'
import { steps } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { FileDrop } from '../ui/FileDrop'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Spinner } from '../ui/Spinner'
import { DestinationForm, DestinationPicker, type useDestination } from './DestinationPicker'
import { type Change, encodePath, isMarkdown, useMounted } from './docs'

async function markdownText(file: File, messages: { notUtf8: string; unreadable: string }): Promise<string> {
  let bytes: ArrayBuffer
  try {
    bytes = await file.arrayBuffer()
  } catch {
    throw new DisplayError(messages.unreadable)
  }
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    throw new DisplayError(messages.notUtf8)
  }
}

type Props = {
  base: string
  folder?: string
  destination?: { workspace: number; space: number }
  onDone: (path: string, space?: number) => void
  onChanged: () => void
  onCancel: () => void
}

export function Upload(props: Props) {
  if (props.destination)
    return (
      <DestinationForm workspace={props.destination.workspace} space={props.destination.space} folder={props.folder}>
        {(d) => <UploadForm {...props} choice={d} />}
      </DestinationForm>
    )
  return <UploadForm {...props} />
}

function UploadForm({
  base,
  onDone,
  onChanged,
  onCancel,
  choice,
}: Props & { choice?: ReturnType<typeof useDestination> }) {
  const [file, setFile] = useState<File | null>(null)
  const [path, setPath] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [exists, setExists] = useState(false)
  const name = path.trim().replace(/^\/+/, '')
  const target = choice?.folder && name ? `${choice.folder}/${name}` : name
  const t = useT()
  const f = useFormat()
  const form = useId()
  const hint = useId()

  const sending = useRef<AbortController | null>(null)
  const mounted = useMounted()
  const cancel = () => {
    sending.current?.abort()
    onCancel()
  }

  const send = async (replace: boolean) => {
    if (!file || !target || busy || (choice && !choice.ready)) return
    setBusy(true)
    setError(null)
    sending.current = new AbortController()
    const { signal } = sending.current
    const s = steps()
    try {
      const url = `${choice?.base ?? base}/docs/${encodePath(target)}`
      const text = s.check(
        isMarkdown(target)
          ? await markdownText(file, {
              notUtf8: t('knowledge.uploadForm.notUtf8', { name: file.name }),
              unreadable: t('knowledge.uploadForm.unreadable', { name: file.name }),
            })
          : null,
      )
      const current = s.check(
        replace
          ? await api<Doc>(url, { signal }).catch((e: unknown) => {
              if (e instanceof ApiError && e.status === 404) return null
              throw e
            })
          : null,
      )
      if (text !== null) {
        const body = { content: text }
        await api<Change>(url, {
          method: 'PUT',
          body: current ? { ...body, base_version: current.version } : body,
          signal,
        })
      } else {
        const query = current ? `?base_version=${current.version}` : ''
        await api<Change>(`${url}${query}`, { method: 'PUT', bytes: file, signal })
      }
      s.check(undefined)
      onChanged()
      if (mounted.current && !signal.aborted) onDone(target, choice?.selected)
    } catch (err) {
      if (!s.ok()) return
      if (signal.aborted) return onChanged()
      const taken = err instanceof ApiError && err.code === 'doc_exists'
      setExists(taken && !replace)
      const occupied = err instanceof ApiError && err.code === 'doc_path_taken'
      setError(
        taken && !replace
          ? t('knowledge.uploadForm.exists', { path: target })
          : occupied
            ? t('knowledge.uploadForm.pathTaken', { path: target })
            : errorText(err),
      )
    } finally {
      if (!signal.aborted && mounted.current) setBusy(false)
    }
  }

  return (
    <Dialog
      open
      title={t('knowledge.uploadForm.label')}
      onClose={onCancel}
      actions={
        <>
          <Button onClick={cancel}>{t('common.cancel')}</Button>
          {exists ? (
            <Button
              variant="danger"
              loading={busy}
              disabled={busy || (choice && !choice.ready)}
              aria-describedby={hint}
              onClick={() => send(true)}
            >
              {t('knowledge.uploadForm.replace')}
            </Button>
          ) : (
            <Button
              type="submit"
              form={form}
              variant="primary"
              loading={busy}
              disabled={busy || !file || !target || (choice && !choice.ready)}
            >
              {t('knowledge.uploadForm.submit')}
            </Button>
          )}
        </>
      }
    >
      <form
        id={form}
        className="kb-form"
        aria-label={t('knowledge.uploadForm.label')}
        onSubmit={(e) => {
          e.preventDefault()
          send(false)
        }}
      >
        {choice && (
          <div
            onChange={() => {
              setExists(false)
              setError(null)
            }}
          >
            <DestinationPicker destination={choice} disabled={busy} />
          </div>
        )}
        <Field label={t('knowledge.uploadForm.file')}>
          <FileDrop
            data-autofocus
            disabled={busy}
            files={file ? [file] : []}
            onFiles={([chosen]) => {
              setFile(chosen)
              setExists(false)
              setError(null)
              setPath(chosen.name)
            }}
          />
        </Field>
        <Field label={t('knowledge.uploadForm.saveAs')} hint={t('knowledge.uploadForm.pathHint')}>
          <Input
            value={path}
            onChange={(e) => {
              setPath(e.target.value)
              setExists(false)
            }}
          />
        </Field>
        {busy && file && (
          <p className="kb-sending" role="status">
            <Spinner size="sm" />
            <span>{t('knowledge.uploadForm.sending', { name: file.name, size: f.bytes(file.size) })}</span>
          </p>
        )}
        {error && <Notice tone="danger">{error}</Notice>}
        {exists && (
          <div id={hint}>
            <Notice tone="neutral">
              <p>{t('knowledge.uploadForm.replaceHistory')}</p>
              <p>{t('knowledge.uploadForm.replaceLarge')}</p>
            </Notice>
          </div>
        )}
      </form>
    </Dialog>
  )
}
