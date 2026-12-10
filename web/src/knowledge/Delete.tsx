import { useState } from 'react'
import { api, DisplayError, type Doc, errorText, type RemovedVersions } from '../api'
import type { FolderDeletionPreview } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { steps } from '../session'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { DocumentImpact, useDocumentImpact } from './DocumentImpact'
import { type Change, type Commit, encodePath, useMounted } from './docs'
import { Problem } from './Problem'
import { ConfirmRemoveHistory, RemovedNotice } from './RemoveHistory'

export function ConfirmFolderDelete({
  base,
  path,
  onDeleted,
  onCancel,
}: {
  base: string
  path: string
  onDeleted: () => void
  onCancel: () => void
}) {
  const t = useT()
  const url = `${base}/folder-deletion/${encodePath(path)}`
  const preview = useLoad(() => api<FolderDeletionPreview>(url), [url])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const remove = async () => {
    if (!preview.data || preview.loading || preview.error || error) return
    setBusy(true)
    try {
      await api<Change>(url, { method: 'POST', body: { version: preview.data.version } })
      onDeleted()
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <ConfirmDialog
      open
      title={t('knowledge.folderDelete.title')}
      confirmLabel={t('knowledge.folderDelete.submit')}
      tone="danger"
      busy={busy}
      disabled={!preview.data || !!preview.loading || !!preview.error || !!error}
      onConfirm={remove}
      onCancel={onCancel}
    >
      <div className="kb-dialog-text">
        {preview.data && !preview.loading && !preview.error && (
          <>
            <p>{t('knowledge.folderDelete.question', { path, count: preview.data.count })}</p>
            <p>{t('knowledge.folderDelete.history')}</p>
            {preview.data.unversioned > 0 && (
              <p>{t('knowledge.folderDelete.unversioned', { count: preview.data.unversioned })}</p>
            )}
            <p>{t('knowledge.folderDelete.effects')}</p>
          </>
        )}
        {preview.loading && <p>{t('knowledge.folderDelete.loading')}</p>}
        {preview.error && (
          <Notice
            tone="danger"
            action={
              <Button size="sm" onClick={preview.reload}>
                {t('knowledge.reload')}
              </Button>
            }
          >
            {preview.error}
          </Notice>
        )}
        {error !== null && (
          <Problem
            error={error}
            reloadable
            onReload={() => {
              setError(null)
              preview.reload()
            }}
          />
        )}
      </div>
    </ConfirmDialog>
  )
}

export function ConfirmDelete({
  url,
  doc,
  onDeleted,
  onReload,
  onCancel,
  onSeeDeleted,
  impactBase,
}: {
  url: string
  impactBase?: string
  doc: Doc
  onDeleted: (change: Change) => void
  onReload: () => void
  onCancel: () => void
  onSeeDeleted?: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const t = useT()
  const impact = useDocumentImpact(impactBase, doc.path)
  const remove = async () => {
    if (impact.checking) return
    setBusy(true)
    setError(null)
    const s = steps()
    try {
      const change = await api<Change>(url, { method: 'DELETE', body: { base_version: doc.version } })
      if (s.ok()) onDeleted(change)
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <ConfirmDialog
      open
      title={t('knowledge.delete.label')}
      confirmLabel={t('knowledge.delete.submit')}
      tone="danger"
      busy={busy}
      disabled={impact.checking}
      onConfirm={remove}
      onCancel={onCancel}
    >
      <div className="kb-dialog-text">
        <p>
          {t(doc.versioned === false ? 'knowledge.delete.questionUnversioned' : 'knowledge.delete.question', {
            path: doc.path,
          })}
        </p>
        {onSeeDeleted && doc.versioned !== false && (
          <p>
            <Button size="sm" variant="ghost" disabled={busy} onClick={onSeeDeleted}>
              {t('knowledge.delete.seeDeleted')}
            </Button>
          </p>
        )}
        {impactBase && <DocumentImpact path={doc.path} impact={impact} />}
        {error !== null && (
          <Problem
            error={error}
            onReload={() => {
              setError(null)
              onReload()
            }}
          />
        )}
      </div>
    </ConfirmDialog>
  )
}

export function Deleted({
  base,
  path,
  versioned,
  deletionCommit,
  canWrite,
  admin,
  onRestored,
  onChanged,
  onGone,
  onRemoved,
  onSeeDeleted,
}: {
  base: string
  path: string
  versioned: boolean
  deletionCommit?: string
  canWrite: boolean
  admin: boolean
  onRestored: (path: string) => void
  onChanged: () => void
  onGone: () => void
  onRemoved: () => void
  onSeeDeleted?: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [removing, setRemoving] = useState(false)
  const [removed, setRemoved] = useState<RemovedVersions | null>(null)
  const t = useT()
  const mounted = useMounted()
  const restore = async () => {
    setBusy(true)
    setError(null)
    const s = steps()
    try {
      const history = `${base}/history/${encodePath(path)}`
      let before: Commit | undefined
      for (let page = '', first = true; !before; first = false) {
        const res = s.check(
          await api<{ commits: Commit[]; next?: string }>(
            page ? `${history}?before=${encodeURIComponent(page)}` : history,
          ),
        )
        if (first && deletionCommit && res.commits[0]?.commit !== deletionCommit) {
          throw new DisplayError(t('knowledge.deleted.changed', { path }))
        }
        if (first && res.commits[0] && res.commits[0].change !== 'delete') {
          onGone()
          onChanged()
          if (mounted.current) onRestored(path)
          return
        }
        before = res.commits.find((c) => c.change !== 'delete' && c.versioned !== false)
        if (!before && !res.next) throw new DisplayError(t('knowledge.deleted.noEarlier', { path }))
        page = res.next ?? ''
      }
      s.check(
        await api<Change>(`${base}/restore/${encodePath(path)}`, {
          method: 'POST',
          body: deletionCommit ? { commit: before.commit, deleted_at: deletionCommit } : { commit: before.commit },
        }),
      )
      onGone()
      onChanged()
      if (mounted.current) onRestored(path)
    } catch (err) {
      if (s.ok() && mounted.current) setError(errorText(err))
    } finally {
      if (mounted.current) setBusy(false)
    }
  }
  if (!versioned) {
    return (
      <div role="status">
        <Notice tone="neutral">{t('knowledge.deleted.unversioned', { path })}</Notice>
      </div>
    )
  }
  if (removed) return <RemovedNotice result={removed} />
  return (
    <>
      <Notice
        tone="info"
        action={
          <>
            {canWrite && (
              <Button size="sm" onClick={restore} loading={busy}>
                {t('knowledge.deleted.restore')}
              </Button>
            )}
            {onSeeDeleted && (
              <Button size="sm" variant="ghost" onClick={onSeeDeleted}>
                {t('knowledge.delete.seeDeleted')}
              </Button>
            )}
            {admin && canWrite && (
              <Button size="sm" variant="danger" onClick={() => setRemoving(true)}>
                {t('knowledge.deleted.removeHistory')}
              </Button>
            )}
          </>
        }
      >
        {t(canWrite ? 'knowledge.deleted.restorable' : 'knowledge.deleted.kept', { path })}
        {error && <span className="kb-error">{error}</span>}
      </Notice>
      {removing && (
        <ConfirmRemoveHistory
          base={base}
          path={path}
          onRemoved={(res) => {
            setRemoving(false)
            setRemoved(res)
            onChanged()
            onRemoved()
          }}
          onReload={onChanged}
          onCancel={() => setRemoving(false)}
        />
      )}
    </>
  )
}
