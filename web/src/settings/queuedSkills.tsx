import { useEffect, useState } from 'react'
import { api, ws } from '../api'
import type { SkillReviewList, SkillSubmissionPreview, SkillsReview, SkillsSkillPackage } from '../api.gen'
import { useFormat, useLocale, useT } from '../i18n'
import { useLoad } from '../load'
import { Button, ButtonLink } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Dialog, DialogActions } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Textarea } from '../ui/Textarea'
import { Alert, Loading, MoreAbout, useAction } from './parts'

function Copy({ data }: { data: SkillsSkillPackage }) {
  const t = useT()
  return (
    <div className="settings-form">
      <strong>{data.title}</strong>
      <p>{data.description}</p>
      <pre className="skills-review-copy">{data.body}</pre>
      <MoreAbout label={t('settings.skills.review.entry')}>
        <pre className="skills-review-copy">{data.entry}</pre>
      </MoreAbout>
    </div>
  )
}

export function SubmitSkill({ base, name }: { base: string; name: string }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const locale = useLocale().startsWith('pt') ? 'pt-BR' : 'en'
  return (
    <>
      <Button
        size="sm"
        variant="ghost"
        aria-label={t('common.labelFor', { label: t('settings.skills.review.submit'), name })}
        onClick={() => setOpen(true)}
      >
        {t('settings.skills.review.submit')}
      </Button>
      {open && <Preview key={locale} url={`${base}/submission?locale=${locale}`} close={() => setOpen(false)} />}
    </>
  )
}

function Preview({ url, close }: { url: string; close: () => void }) {
  const t = useT()
  const preview = useLoad(() => api<SkillSubmissionPreview>(url), [url])
  const [sent, setSent] = useState(false)
  const [confirmed, setConfirmed] = useState(false)
  const action = useAction()
  const { reload } = preview
  useEffect(() => {
    if (action.code !== 'skill_preview_stale') return
    setConfirmed(false)
    reload()
  }, [action.code, reload])
  const send = async () => {
    if (!preview.data?.package || !confirmed) return
    if (await action.run(() => api(url, { method: 'POST', body: { revision: preview.data?.revision, confirm: true } })))
      setSent(true)
  }
  return (
    <Dialog open size="lg" title={t('settings.skills.review.preview')} dismissible={!action.busy} onClose={close}>
      <Alert error={action.error ?? preview.error} />
      {preview.loading && <Loading />}
      {sent || preview.data?.pending ? (
        <Notice>{t('settings.skills.review.waiting')}</Notice>
      ) : (
        preview.data?.package && (
          <>
            <Notice>{t('settings.skills.review.privacy')}</Notice>
            <Copy data={preview.data.package} />
            <Checkbox
              checked={confirmed}
              label={t('settings.skills.review.confirm')}
              onChange={(e) => setConfirmed(e.target.checked)}
            />
            <DialogActions>
              <Button variant="primary" disabled={!confirmed || action.busy || preview.loading} onClick={send}>
                {t('settings.skills.review.send')}
              </Button>
            </DialogActions>
          </>
        )
      )}
    </Dialog>
  )
}

export function SkillReviews({ workspace, queue }: { workspace: number; queue: boolean }) {
  const t = useT()
  const [before, setBefore] = useState(0)
  const base = `${ws(workspace)}/skill-reviews`
  const url = `${base}?queue=${queue ? 1 : 0}${before ? `&before=${before}` : ''}`
  const list = useLoad(() => api<SkillReviewList>(url), [url])
  if (list.error) return <Alert error={list.error} />
  if (!list.data || list.loading) return <Loading />
  const { reviews, more } = list.data
  return (
    <div className="settings-form">
      <p>{t('settings.skills.review.process')}</p>
      {!reviews.length && <p>{t('settings.skills.review.empty')}</p>}
      {reviews.map((item) => (
        <Review key={item.id} item={item} url={`${base}/${item.id}`} reload={list.reload} />
      ))}
      {more && <Button onClick={() => setBefore(reviews.at(-1)?.id ?? 0)}>{t('settings.skills.review.older')}</Button>}
      {before > 0 && <Button onClick={() => setBefore(0)}>{t('settings.skills.review.newest')}</Button>}
    </div>
  )
}

function Review({ item, url, reload }: { item: SkillsReview; url: string; reload: () => void }) {
  const t = useT()
  const format = useFormat()
  const [message, setMessage] = useState('')
  const [checked, setChecked] = useState(false)
  const action = useAction()
  const decide = async (state: 'approved' | 'refused') => {
    if (await action.run(() => api(url, { method: 'POST', body: { message, state, checked } }))) reload()
  }
  const status = t(
    item.state === 'approved'
      ? 'settings.skills.review.approved'
      : item.state === 'refused'
        ? 'settings.skills.review.refused'
        : 'settings.skills.review.pending',
  )
  return (
    <details>
      <summary>
        {t('settings.skills.review.label', {
          status,
          id: item.package.id,
          version: format.number(item.package.version),
        })}
      </summary>
      <div className="settings-form">
        {item.message && <Notice>{item.message}</Notice>}
        <Copy data={item.package} />
        {!item.mine && item.state === 'approved' && (
          <ButtonLink plain download href={`${url}/package`}>
            {t('settings.skills.review.download')}
          </ButtonLink>
        )}
        {!item.mine && item.state === 'pending' && (
          <>
            <Checkbox
              checked={checked}
              label={t('settings.skills.review.checked')}
              onChange={(e) => setChecked(e.target.checked)}
            />
            <Field label={t('settings.skills.review.feedback')}>
              <Textarea value={message} onChange={(e) => setMessage(e.target.value)} maxLength={500} />
            </Field>
            <Alert error={action.error} />
            <div className="skills-head">
              <Button disabled={!checked || !message.trim() || action.busy} onClick={() => decide('approved')}>
                {t('settings.skills.review.approve')}
              </Button>
              <Button disabled={!message.trim() || action.busy} onClick={() => decide('refused')}>
                {t('settings.skills.review.refuse')}
              </Button>
            </div>
          </>
        )}
      </div>
    </details>
  )
}
