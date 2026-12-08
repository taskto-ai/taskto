import { type ReactNode, useState } from 'react'
import { api, type Space, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { buildTree, type Folder } from './DocList'
import { useDocs } from './docs'

// The same folder tree used by Copy to team: only folders represented by existing files.
export function destinationFolders(root: Folder): string[] {
  return root.folders.flatMap((f) => [f.path, ...destinationFolders(f)])
}

export function useDestination(workspace: number, initialSpace: number, initialFolder = '') {
  const [selected, setSelected] = useState(initialSpace)
  const [folder, setFolder] = useState(initialFolder)
  const spaces = useLoad(
    () =>
      api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) =>
        r.spaces.filter((s) => s.access === 'write' && !s.archived_at),
      ),
    [workspace],
  )
  const base = `${ws(workspace)}/spaces/${selected}`
  const docs = useDocs(base)
  const space = spaces.data?.find((s) => s.id === selected)
  const ready = !!space && !!docs.data && !spaces.loading && !docs.loading && !docs.error
  return { selected, setSelected, folder, setFolder, spaces, docs, space, base, ready, initialSpace, initialFolder }
}

type Destination = ReturnType<typeof useDestination>
export function DestinationPicker({
  destination: d,
  disabled = false,
}: {
  destination: Destination
  disabled?: boolean
}) {
  const t = useT()
  const paths = d.docs.data ? destinationFolders(buildTree(d.docs.data)) : []
  // A newly created empty folder in My files exists only in the current view.
  if (d.selected === d.initialSpace && d.initialFolder && !paths.includes(d.initialFolder)) paths.push(d.initialFolder)
  return (
    <>
      {d.spaces.error && (
        <Notice
          tone="danger"
          action={
            <Button type="button" onClick={d.spaces.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {d.spaces.error}
        </Notice>
      )}
      <Field label={t('knowledge.destination.space')}>
        <Select
          value={d.selected}
          disabled={disabled || !d.spaces.data}
          onChange={(e) => {
            d.setSelected(Number(e.target.value))
            d.setFolder(Number(e.target.value) === d.initialSpace ? d.initialFolder : '')
          }}
        >
          {d.spaces.data?.map((s) => (
            <option key={s.id} value={s.id}>
              {`${s.name} — ${t(s.kind === 'private' ? 'knowledge.destination.private' : 'knowledge.destination.team')}`}
            </option>
          ))}
        </Select>
      </Field>
      {d.space && (
        <p>
          {t(d.space.kind === 'private' ? 'knowledge.destination.privateScope' : 'knowledge.destination.teamScope')}
        </p>
      )}
      {d.docs.error && (
        <Notice
          tone="danger"
          action={
            <Button type="button" onClick={d.docs.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {d.docs.error}
        </Notice>
      )}
      <Field label={t('knowledge.copy.folder')}>
        <Select value={d.folder} disabled={disabled || !d.ready} onChange={(e) => d.setFolder(e.target.value)}>
          <option value="">{t('knowledge.copy.root')}</option>
          {paths.map((path) => (
            <option key={path} value={path}>
              {path}
            </option>
          ))}
        </Select>
      </Field>
    </>
  )
}

export function DestinationForm({
  workspace,
  space,
  folder,
  children,
}: {
  workspace: number
  space: number
  folder?: string
  children: (d: ReturnType<typeof useDestination>) => ReactNode
}) {
  const d = useDestination(workspace, space, folder)
  return children(d)
}
