import { type FormEvent, useId, useState } from 'react'
import { api, type Doc, type PublicationList } from '../api'
import type { DocumentPinList } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Select } from '../ui/Select'
import { destinationFolders } from './DestinationPicker'
import { buildTree } from './DocList'
import { encodePath } from './docs'
import { Problem } from './Problem'

export function FolderMove({
  base,
  path,
  docs,
  destinationRoot = '',
  mode,
  onMoved,
  onReload,
  onCancel,
}: {
  base: string
  path: string
  docs: Doc[]
  destinationRoot?: string
  mode: 'rename' | 'move'
  onMoved: (to: string) => void
  onReload: () => void
  onCancel: () => void
}) {
  const t = useT()
  const form = useId()
  const parent = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : ''
  const [name, setName] = useState(path.slice(path.lastIndexOf('/') + 1))
  const [folder, setFolder] = useState(parent)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const pins = useLoad(() => api<DocumentPinList>(`${base}/document-pins`), [base])
  const publications = useLoad(() => api<PublicationList>(`${base}/publications`), [base])
  const inside = (p: string) => p.startsWith(`${path}/`)
  const knownPins = pins.data?.docs.filter((d) => inside(d.path)) ?? []
  const knownLinks = publications.data?.publications.filter((p) => p.kind === 'document' && inside(p.subject)) ?? []
  const target = [mode === 'rename' ? parent : folder, name.trim()].filter(Boolean).join('/')
  const folders = destinationFolders(buildTree(docs)).filter(
    (p) => p !== path && !inside(p) && (!destinationRoot || p.startsWith(`${destinationRoot}/`)),
  )
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await api(`${base}/docs/${encodePath(path)}`, { method: 'PATCH', body: { to: target } })
      onMoved(target)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  const title = t(mode === 'rename' ? 'knowledge.folderMove.rename' : 'knowledge.folderMove.move')
  return (
    <Dialog
      open
      title={title}
      onClose={onCancel}
      actions={
        <>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
          <Button
            type="submit"
            form={form}
            variant="primary"
            loading={busy}
            disabled={busy || !name.trim() || name.includes('/') || target === path}
          >
            {title}
          </Button>
        </>
      }
    >
      <form id={form} className="kb-form" onSubmit={submit}>
        {mode === 'rename' && (
          <Field label={t('knowledge.folderMove.name')}>
            <Input data-autofocus value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
        )}
        {mode === 'move' && (
          <Field label={t('knowledge.copy.folder')}>
            <Select value={folder} onChange={(e) => setFolder(e.target.value)}>
              <option value={destinationRoot}>{t('knowledge.copy.root')}</option>
              {folders.map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <p>{t('knowledge.folderMove.warning')}</p>
        {knownLinks.length > 0 && (
          <>
            <p>{t('knowledge.folderMove.links')}</p>
            <ul>
              {knownLinks.map((p) => (
                <li key={p.id}>{p.title}</li>
              ))}
            </ul>
          </>
        )}
        {knownPins.length > 0 && (
          <>
            <p>{t('knowledge.folderMove.pins')}</p>
            <ul>
              {knownPins.map((d) => (
                <li key={d.path}>{d.path}</li>
              ))}
            </ul>
          </>
        )}
        {error !== null && (
          <Problem
            error={error}
            onReload={() => {
              setError(null)
              onReload()
            }}
          />
        )}
      </form>
    </Dialog>
  )
}
