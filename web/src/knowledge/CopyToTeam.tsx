import { type FormEvent, useId, useState } from 'react'
import { ApiError, api, errorText, type Space, type SpaceMember, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Button } from '../ui/Button'
import { Dialog, DialogActions } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { destinationFolders } from './DestinationPicker'
import { buildTree } from './DocList'
import { type Change, useDocs } from './docs'

export function CopyToTeam({
  workspace,
  sourceSpace,
  path,
  onCopied,
  onCancel,
}: {
  workspace: number
  sourceSpace: number
  path: string
  onCopied: (space: number, path: string) => void
  onCancel: () => void
}) {
  const t = useT()
  const spaces = useLoad(
    () =>
      api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`).then((r) =>
        r.spaces.filter((s) => s.kind === 'shared' && s.access === 'write' && !s.archived_at),
      ),
    [workspace],
  )
  const [selected, setSelected] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const space = spaces.data?.find((s) => s.id === selected)
  return (
    <Dialog open title={t('knowledge.copy.title')} onClose={onCancel} dismissible={!busy}>
      {spaces.error && (
        <Notice tone="danger" action={<Button onClick={spaces.reload}>{t('app.tryAgain')}</Button>}>
          {spaces.error}
        </Notice>
      )}
      {!spaces.data && !spaces.error && <p role="status">{t('app.loading')}</p>}
      {spaces.data && spaces.data.length === 0 && <p>{t('knowledge.copy.noSpaces')}</p>}
      {spaces.data && spaces.data.length > 0 && (
        <>
          <Field label={t('knowledge.copy.space')}>
            <Select
              disabled={busy}
              value={selected ?? ''}
              onChange={(e) => setSelected(e.target.value ? Number(e.target.value) : null)}
            >
              <option value="">{t('knowledge.copy.chooseSpace')}</option>
              {spaces.data.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>
          </Field>
          {space && (
            <Destination
              key={space.id}
              workspace={workspace}
              space={space}
              sourceSpace={sourceSpace}
              path={path}
              onCopied={onCopied}
              onCancel={onCancel}
              busy={busy}
              setBusy={setBusy}
            />
          )}
        </>
      )}
      {!space && (
        <DialogActions>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
        </DialogActions>
      )}
    </Dialog>
  )
}

function Destination({
  workspace,
  space,
  sourceSpace,
  path,
  onCopied,
  onCancel,
  busy,
  setBusy,
}: {
  workspace: number
  space: Space
  sourceSpace: number
  path: string
  onCopied: (space: number, path: string) => void
  onCancel: () => void
  busy: boolean
  setBusy: (busy: boolean) => void
}) {
  const t = useT()
  const base = `${ws(workspace)}/spaces/${space.id}`
  const docs = useDocs(base)
  const members = useLoad(() => api<{ members: SpaceMember[] | null }>(`${base}/members`), [base])
  const audienceReady = !!members.data && !members.loading && !members.error
  const mounted = useMounted()
  const [folder, setFolder] = useState('')
  const [name, setName] = useState(path.split('/').pop() ?? path)
  const [error, setError] = useState<string | null>(null)
  const form = useId()
  const target = folder ? `${folder}/${name.trim()}` : name.trim()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!name.trim() || name.includes('/') || busy || !docs.data || docs.loading || !audienceReady) return
    setBusy(true)
    setError(null)
    try {
      const result = await api<Change>(`${base}/copy`, {
        method: 'POST',
        body: {
          source_space: sourceSpace,
          source_path: path,
          destination_path: target,
        },
      })
      if (!result.doc) throw new Error('Missing copied document')
      if (mounted.current) onCopied(space.id, result.doc.path)
    } catch (err) {
      setError(
        err instanceof ApiError && err.code === 'doc_exists'
          ? t('knowledge.copy.exists', { path: target })
          : errorText(err),
      )
    } finally {
      setBusy(false)
    }
  }
  return (
    <form id={form} className="kb-form" onSubmit={submit}>
      <p>{t('knowledge.copy.confirm', { space: space.name })}</p>
      <p>{t('knowledge.copy.audience')}</p>
      {members.data?.members && (
        <ul>
          {members.data.members.map((m) => (
            <li key={m.id}>
              {t('apps.builder.audience.person', { name: m.name, roles: t(`settings.spaces.roles.${m.role}`) })}
            </li>
          ))}
        </ul>
      )}
      {members.loading && <p role="status">{t('app.loading')}</p>}
      {members.error && (
        <Notice
          tone="danger"
          action={
            <Button type="button" onClick={members.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {members.error}
        </Notice>
      )}
      {docs.error && (
        <Notice
          tone="danger"
          action={
            <Button type="button" onClick={docs.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {docs.error}
        </Notice>
      )}
      <Field label={t('knowledge.copy.folder')}>
        <Select
          value={folder}
          disabled={busy || !docs.data || docs.loading}
          onChange={(e) => setFolder(e.target.value)}
        >
          <option value="">{t('knowledge.copy.root')}</option>
          {docs.data &&
            destinationFolders(buildTree(docs.data)).map((f) => (
              <option key={f} value={f}>
                {f}
              </option>
            ))}
        </Select>
      </Field>
      <Field label={t('knowledge.copy.name')}>
        <Input value={name} disabled={busy} onChange={(e) => setName(e.target.value)} />
      </Field>
      {error && <Notice tone="danger">{error}</Notice>}
      <DialogActions>
        <Button type="button" disabled={busy} onClick={onCancel}>
          {t('common.cancel')}
        </Button>
        <Button
          type="submit"
          form={form}
          variant="primary"
          loading={busy}
          disabled={busy || !docs.data || docs.loading || !audienceReady || !name.trim() || name.includes('/')}
        >
          {t('knowledge.copy.submit')}
        </Button>
      </DialogActions>
    </form>
  )
}
