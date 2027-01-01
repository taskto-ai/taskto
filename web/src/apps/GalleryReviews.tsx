import { useState } from 'react'
import { api, errorText, ws } from '../api'
import type { AppGalleryReviews, AppGallerySubmission, AppsGalleryReview } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button, ButtonLink } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Dialog, DialogActions } from '../ui/Dialog'
import { Disclosure } from '../ui/Disclosure'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { LoadingRows } from './AppsLoading'

function Package({ data }: { data: AppGallerySubmission }) {
  const t = useT()
  const f = useFormat()
  const p = data.package
  return (
    <>
      {p?.images.map((image, index) => (
        <img
          key={image}
          width="360"
          className="apps-review-image"
          alt={t('apps.review.image', { n: f.number(index + 1) })}
          src={`data:image/svg+xml;base64,${image}`}
        />
      ))}
      <strong>{t('apps.gallery.guideTitle')}</strong>
      <p>{t('apps.gallery.guide')}</p>
      {p && (
        <Disclosure look="text" summary={t('apps.review.entry')}>
          <pre className="apps-gallery-manifest">{p.entry}</pre>
          <p>{p.guide}</p>
        </Disclosure>
      )}
      <Disclosure look="text" summary={t('apps.gallery.manifest')}>
        <pre className="apps-gallery-manifest">{data.template}</pre>
      </Disclosure>
    </>
  )
}

export function SubmitForm({ base, data }: { base: string; data: AppGallerySubmission }) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [sent, setSent] = useState(false)
  const [error, setError] = useState('')
  if (sent || data.pending) return <Notice>{t('apps.review.waiting')}</Notice>
  async function submit() {
    setBusy(true)
    try {
      await api(`${base}/gallery-submissions`, { method: 'POST', body: { revision: data.revision, confirm: true } })
      setSent(true)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="apps-stack">
      <Notice>{t('apps.review.local')}</Notice>
      {data.omitted > 0 && <p>{t('apps.gallery.omitted')}</p>}
      <Package data={data} />
      {error && <Notice tone="danger">{error}</Notice>}
      {data.revision && (
        <DialogActions>
          <Button variant="primary" disabled={busy} onClick={() => void submit()}>
            {t('apps.review.confirm')}
          </Button>
        </DialogActions>
      )}
    </div>
  )
}

export function GalleryReviews({ workspace }: { workspace: number }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  return (
    <div className="apps-actions">
      <Button onClick={() => setOpen(true)}>{t('apps.review.title')}</Button>
      <Dialog size="lg" open={open} title={t('apps.review.title')} onClose={() => setOpen(false)}>
        {open && <Queue base={`${ws(workspace)}/gallery-reviews`} />}
      </Dialog>
    </div>
  )
}

function Queue({ base }: { base: string }) {
  const t = useT()
  const [before, setBefore] = useState(0)
  const list = useLoad(() => api<AppGalleryReviews>(before ? `${base}?before=${before}` : base), [base, before])
  if (list.error) return <Notice tone="danger">{list.error}</Notice>
  if (list.loading || !list.data) return <LoadingRows count={1} />
  const { reviews, more } = list.data
  return (
    <div className="apps-stack">
      <Notice>{t('apps.review.offline')}</Notice>
      {!reviews.length && <p>{t('apps.review.empty')}</p>}
      {reviews.map((item) => (
        <Review key={item.id} item={item} path={`${base}/${item.id}`} reload={list.reload} />
      ))}
      <div className="apps-actions">
        {more && <Button onClick={() => setBefore(reviews.at(-1)?.id ?? 0)}>{t('apps.review.older')}</Button>}
        {before > 0 && <Button onClick={() => setBefore(0)}>{t('apps.review.latest')}</Button>}
      </div>
    </div>
  )
}

function Review({ item, path, reload }: { item: AppsGalleryReview; path: string; reload: () => void }) {
  const t = useT()
  const f = useFormat()
  const [message, setMessage] = useState('')
  const [checked, setChecked] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function decide(state: 'approved' | 'refused') {
    setBusy(true)
    try {
      await api(path, { method: 'POST', body: { state, message, checked } })
      reload()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  const p = item.submission.package
  if (!p) return null
  return (
    <Disclosure
      summary={`${p.id} ${t('apps.review.version', { n: f.number(p.version) })}`}
      end={
        <Badge tone={item.state === 'approved' ? 'success' : item.state === 'refused' ? 'neutral' : 'info'}>
          {t(
            item.state === 'approved'
              ? 'apps.review.approved'
              : item.state === 'refused'
                ? 'apps.review.refused'
                : 'apps.review.pending',
          )}
        </Badge>
      }
    >
      <div className="apps-stack">
        {item.mine && <strong>{t('apps.review.mine')}</strong>}
        {item.message && <Notice>{item.message}</Notice>}
        <Package data={item.submission} />
        {item.state === 'approved' && !item.mine && (
          <ButtonLink plain download href={`${path}/package`}>
            {t('apps.review.download')}
          </ButtonLink>
        )}
        {item.state === 'pending' && !item.mine && (
          <>
            <Checkbox label={t('apps.review.check')} checked={checked} onChange={(e) => setChecked(e.target.checked)} />
            <Field label={t('apps.review.feedback')}>
              <Textarea value={message} maxLength={500} onChange={(e) => setMessage(e.target.value)} />
            </Field>
            {error && <Notice tone="danger">{error}</Notice>}
            <div className="apps-actions">
              <Button disabled={busy || !checked || !message.trim()} onClick={() => void decide('approved')}>
                {t('apps.review.approve')}
              </Button>
              <Button disabled={busy || !message.trim()} onClick={() => void decide('refused')}>
                {t('apps.review.refuse')}
              </Button>
            </div>
          </>
        )}
      </div>
    </Disclosure>
  )
}
