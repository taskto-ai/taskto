import { useState } from 'react'
import { type App, api } from '../api'
import type { AppGallerySubmission, AppGalleryUpdate } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { appError } from './AppPublish'
import { LoadingRows } from './AppsLoading'

export function GalleryPreviews({ base, app, reload }: { base: string; app: App; reload: () => void }) {
  const t = useT()
  const [saved, setSaved] = useState(false)
  const [open, setOpen] = useState<'update' | 'submission' | null>(null)
  if (!app.access.design || app.archived_at) return null
  return (
    <div className="apps-actions">
      {app.origin?.startsWith('gallery:') && (
        <Button size="sm" onClick={() => setOpen('update')}>
          {t('apps.gallery.update')}
        </Button>
      )}
      <Button size="sm" variant="ghost" onClick={() => setOpen('submission')}>
        {t('apps.gallery.submission')}
      </Button>
      <Dialog
        open={open !== null}
        onClose={() => setOpen(null)}
        title={t(open === 'update' ? 'apps.gallery.update' : 'apps.gallery.submission')}
      >
        {open && (
          <GalleryPreview
            key={`${base}-${app.version}`}
            base={base}
            app={app}
            kind={open}
            applied={() => {
              setOpen(null)
              setSaved(true)
              reload()
            }}
          />
        )}
      </Dialog>
      {saved && <Notice>{t('apps.gallery.saved')}</Notice>}
    </div>
  )
}

function GalleryPreview({
  base,
  app,
  kind,
  applied,
}: {
  base: string
  app: App
  applied: () => void
  kind: 'update' | 'submission'
}) {
  const t = useT()
  const { data, error } = useLoad(
    () =>
      api<AppGalleryUpdate | AppGallerySubmission>(
        `${base}/gallery-${kind === 'update' ? 'update?details=1' : 'submission-preview'}`,
      ),
    [base, kind],
  )
  if (error) return <Notice tone="danger">{error}</Notice>
  if (!data) return <LoadingRows count={1} />
  if (data.draft_version !== app.version) return <Notice tone="warning">{t('apps.changed', { name: app.name })}</Notice>
  if ('status' in data) return <UpdatePreview data={data} base={base} app={app} applied={applied} />
  if (!data.template) return <Notice>{t('apps.gallery.noFields')}</Notice>
  return (
    <div className="apps-stack">
      <Notice>{t('apps.gallery.generic')}</Notice>
      {data.omitted > 0 && <p>{t('apps.gallery.omitted')}</p>}
      <strong>{t('apps.gallery.guideTitle')}</strong>
      <p>{t('apps.gallery.guide')}</p>
      <strong>{t('apps.gallery.manifest')}</strong>
      <pre className="apps-gallery-manifest">{data.template}</pre>
    </div>
  )
}

function UpdatePreview({
  data,
  base,
  app,
  applied,
}: {
  data: AppGalleryUpdate
  base: string
  app: App
  applied: () => void
}) {
  const [choices, setChoices] = useState<string[]>(() =>
    data.changes.map((c) => (c.conflict || c.review ? '' : 'gallery')),
  )
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const apply = async () => {
    setBusy(true)
    setError('')
    try {
      await api<App>(`${base}/gallery-update`, {
        method: 'POST',
        body: { revision: data.revision, choices, confirm: true },
      })
      applied()
    } catch (err) {
      setError(appError(err, app.name))
    } finally {
      setBusy(false)
    }
  }
  const t = useT()
  const f = useFormat()
  if (data.status === 'unknown_base') return <Notice tone="warning">{t('apps.gallery.unknown')}</Notice>
  if (data.status === 'current') return <Notice>{t('apps.gallery.current')}</Notice>
  if (data.status !== 'available' || !data.installed || !data.available)
    return <Notice tone="warning">{t('apps.gallery.noUpdate')}</Notice>
  return (
    <div className="apps-stack">
      <strong>{t('apps.gallery.versions', { from: f.number(data.installed), to: f.number(data.available) })}</strong>
      <p>{t('apps.gallery.previewOnly')}</p>
      {!data.changes.length && <Notice>{t('apps.gallery.same')}</Notice>}
      {data.changes.map((change, index) => (
        <Notice key={change.path} tone={change.conflict || change.review ? 'warning' : 'neutral'} live={false}>
          <div className="apps-actions">
            <Badge tone={change.conflict ? 'warning' : 'neutral'}>
              {t(
                change.conflict
                  ? 'apps.gallery.conflict'
                  : change.review
                    ? 'apps.gallery.review'
                    : 'apps.gallery.proposed',
              )}
            </Badge>
            {t(
              change.operation === 'remove'
                ? 'apps.gallery.remove'
                : change.operation === 'add'
                  ? 'apps.gallery.add'
                  : 'apps.gallery.change',
            )}
          </div>
          <code>{change.path}</code>
          {change.proposed && <pre className="apps-gallery-manifest">{change.proposed}</pre>}
          {change.review && <p>{t('apps.gallery.protected')}</p>}
          <Select
            aria-label={t('apps.gallery.choice', { path: change.path })}
            value={choices[index]}
            disabled={busy}
            onChange={(e) => setChoices(choices.with(index, e.target.value))}
          >
            <option disabled value="">
              {t('apps.gallery.choose')}
            </option>
            <option value="local">{t('apps.gallery.local')}</option>
            <option value="gallery">{t('apps.gallery.take')}</option>
          </Select>
        </Notice>
      ))}
      {error && <Notice tone="danger">{error}</Notice>}
      <Button disabled={busy || !data.revision || choices.includes('')} onClick={() => void apply()}>
        {t('apps.gallery.apply')}
      </Button>
    </div>
  )
}
