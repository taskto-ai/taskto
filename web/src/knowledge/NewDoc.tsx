import { type FormEvent, useId, useState } from 'react'
import { api } from '../api'
import { useRequestError } from '../connection'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { DestinationForm, DestinationPicker, type useDestination } from './DestinationPicker'
import { type Change, encodePath, isConflict, isMarkdown, isWhiteboard, useMounted } from './docs'

export const EMPTY_WHITEBOARD =
  '{"type":"excalidraw","version":2,"source":"taskto","elements":[],"appState":{},"files":{}}'

type Props = {
  base: string
  folder?: string
  whiteboard?: boolean
  newFolder?: boolean
  destination?: { workspace: number; space: number }
  onCreated: (path: string, space?: number) => void
  onChanged: () => void
  onCancel: () => void
}

export function NewDoc(props: Props) {
  if (props.destination)
    return (
      <DestinationForm workspace={props.destination.workspace} space={props.destination.space} folder={props.folder}>
        {(d) => <NewDocForm {...props} choice={d} />}
      </DestinationForm>
    )
  return <NewDocForm {...props} />
}

function NewDocForm({
  base,
  folder = '',
  whiteboard = false,
  newFolder = false,
  onCreated,
  onChanged,
  onCancel,
  choice,
}: Props & { choice?: ReturnType<typeof useDestination> }) {
  const mounted = useMounted()
  const [name, setName] = useState('')
  const [subfolder, setSubfolder] = useState('')
  const child = subfolder.trim()
  const invalid = newFolder && (!child || child === '.' || child === '..' || /[\\/]/.test(child) || /[\\/]/.test(name))
  const [busy, setBusy] = useState(false)
  const [error, setError, clearError] = useRequestError()
  const t = useT()
  const form = useId()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const trimmed = name.trim().replace(/^\/+/, '')
    if (invalid || !trimmed || busy || (choice && !choice.ready)) return
    const named = whiteboard
      ? isWhiteboard(trimmed)
        ? trimmed
        : `${trimmed}.whiteboard.json`
      : isMarkdown(trimmed)
        ? trimmed
        : `${trimmed}.md`
    const parent = choice?.folder ?? folder
    const selectedFolder = newFolder ? [parent, child].filter(Boolean).join('/') : parent
    const path = selectedFolder ? `${selectedFolder}/${named}` : named
    const title = (path.split('/').pop() ?? path).replace(/\.md$/i, '')
    setBusy(true)
    clearError()
    try {
      await api<Change>(`${choice?.base ?? base}/docs/${encodePath(path)}`, {
        method: 'PUT',
        body: whiteboard ? { content_base64: btoa(EMPTY_WHITEBOARD) } : { content: `# ${title}\n` },
      })
      onChanged()
      if (mounted.current) onCreated(path, choice?.selected)
    } catch (err) {
      setError(isConflict(err) ? t('knowledge.newDoc.exists', { path }) : err)
    } finally {
      setBusy(false)
    }
  }
  const heading = t(
    newFolder ? 'files.mine.newFolder' : whiteboard ? 'knowledge.newWhiteboard.label' : 'knowledge.newDoc.label',
  )
  return (
    <Dialog
      open
      title={heading}
      onClose={onCancel}
      actions={
        <>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
          <Button
            type="submit"
            form={form}
            variant="primary"
            loading={busy}
            disabled={invalid || busy || !name.trim() || (choice && !choice.ready)}
          >
            {t('knowledge.newDoc.create')}
          </Button>
        </>
      }
    >
      <form id={form} className="kb-form" onSubmit={submit} aria-label={heading}>
        {choice && <DestinationPicker destination={choice} disabled={busy} />}
        {newFolder && (
          <Field label={t('files.mine.folderName')} hint={t('knowledge.tree.folderHelp')}>
            <Input data-autofocus value={subfolder} onChange={(e) => setSubfolder(e.target.value)} />
          </Field>
        )}
        <Field
          label={t('knowledge.newDoc.name')}
          hint={newFolder ? undefined : t(whiteboard ? 'knowledge.newWhiteboard.hint' : 'knowledge.newDoc.hint')}
          error={error ?? undefined}
        >
          <Input
            data-autofocus={!newFolder || undefined}
            value={name}
            placeholder={
              newFolder
                ? undefined
                : t(whiteboard ? 'knowledge.newWhiteboard.placeholder' : 'knowledge.newDoc.placeholder')
            }
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
      </form>
    </Dialog>
  )
}
