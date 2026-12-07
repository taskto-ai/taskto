import { useState } from 'react'
import { api, type RemovalPreview, type RemovedVersions } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { encodePath } from './docs'
import { Problem } from './Problem'

export function ConfirmRemoveHistory({
  base,
  path,
  version,
  onRemoved,
  onReload,
  onCancel,
}: {
  base: string
  path: string
  version?: string
  onRemoved: (result: RemovedVersions) => void
  onReload: () => void
  onCancel: () => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const t = useT()
  const f = useFormat()
  const deleted = version === undefined
  const preview = useLoad(() => api<RemovalPreview>(`${base}/history-removal/${encodePath(path)}`), [base, path])
  const remove = async () => {
    setBusy(true)
    setError(null)
    try {
      onRemoved(
        await api<RemovedVersions>(`${base}/history/${encodePath(path)}`, {
          method: 'DELETE',
          body: deleted ? {} : { base_version: version },
        }),
      )
    } catch (err) {
      setError(err)
      setBusy(false)
    }
  }
  return (
    <ConfirmDialog
      open
      title={t(deleted ? 'knowledge.history.removeDeletedLabel' : 'knowledge.history.removeLabel')}
      confirmLabel={t(deleted ? 'knowledge.history.removeDeletedSubmit' : 'knowledge.history.removeSubmit')}
      tone="danger"
      busy={busy}
      onConfirm={remove}
      onCancel={onCancel}
    >
      <div className="kb-dialog-text">
        <p>{t(deleted ? 'knowledge.history.removeDeletedQuestion' : 'knowledge.history.removeQuestion', { path })}</p>
        {preview.data && (
          <p>
            {t('knowledge.history.removeSize', {
              count: preview.data.versions,
              size: f.bytes(preview.data.bytes),
              total: f.bytes(preview.data.size),
            })}
          </p>
        )}
        {preview.error && <Notice tone="neutral">{t('knowledge.history.removeSizeUnknown')}</Notice>}
        <p>{t('knowledge.history.removeForGood')}</p>
        <p>{t('knowledge.history.removeBackups')}</p>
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

export function RemovedNotice({ result }: { result: RemovedVersions }) {
  const t = useT()
  const f = useFormat()
  const freed = result.size_before - result.size_after
  return (
    <Notice tone="success">
      {result.removed === 0
        ? t('knowledge.history.removedNone')
        : t('knowledge.history.removedCount', { count: result.removed })}
      {freed > 0 && (
        <>
          {' '}
          {t('knowledge.history.removedFreed', {
            freed: f.bytes(freed),
            size: f.bytes(result.size_after),
          })}
        </>
      )}
    </Notice>
  )
}
