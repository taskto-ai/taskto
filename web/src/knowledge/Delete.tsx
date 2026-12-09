import { useState } from 'react'
import { api, type Doc, errorText, type RemovedVersions } from '../api'
import { useT } from '../i18n'
import { steps } from '../session'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { type Change, type Commit, encodePath, useMounted } from './docs'
import { Problem } from './Problem'
import { ConfirmRemoveHistory, RemovedNotice } from './RemoveHistory'

export function ConfirmDelete({
  url,
  doc,
  onDeleted,
  onReload,
  onCancel,
}: {
  url: string
  doc: Doc
  onDeleted: (change: Change) => void
  onReload: () => void
  onCancel: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const t = useT()
  const remove = async () => {
    setBusy(true)
    setError(null)
    try {
      const change = await api<Change>(url, { method: 'DELETE', body: { base_version: doc.version } })
      onDeleted(change)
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
      onConfirm={remove}
      onCancel={onCancel}
    >
      <div className="kb-dialog-text">
        <p>
          {t(doc.versioned === false ? 'knowledge.delete.questionUnversioned' : 'knowledge.delete.question', {
            path: doc.path,
          })}
        </p>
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
  onRemoved,
}: {
  base: string
  path: string
  versioned: boolean
  deletionCommit?: string
  canWrite: boolean
  admin: boolean
  onRestored: (path: string) => void
  onChanged: () => void
  onRemoved: () => void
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
          throw new Error(t('knowledge.deleted.changed', { path }))
        }
        if (first && res.commits[0] && res.commits[0].change !== 'delete') {
          onChanged()
          if (mounted.current) onRestored(path)
          return
        }
        before = res.commits.find((c) => c.change !== 'delete' && c.versioned !== false)
        if (!before && !res.next) throw new Error(t('knowledge.deleted.noEarlier', { path }))
        page = res.next ?? ''
      }
      s.check(
        await api<Change>(`${base}/restore/${encodePath(path)}`, { method: 'POST', body: { commit: before.commit } }),
      )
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
