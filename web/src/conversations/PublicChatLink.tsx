import { useState } from 'react'
import { ApiError, api } from '../api'
import type { ChatLink, ChatPreview } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { ChatSnapshot } from '../publish/ChatSnapshot'
import { CopyField, useAction } from '../settings/parts'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { type PrivateReads, PrivateReadsNotice } from './PrivateReadsNotice'

export function PublicChatLink({
  url,
  attached,
  privateReads,
  onReview,
}: {
  url: string
  attached: boolean
  privateReads?: PrivateReads
  onReview: () => void
}) {
  const t = useT()
  const format = useFormat()
  const link = useLoad(() => api<ChatLink>(url), [url])
  const [preview, setPreview] = useState<ChatPreview>()
  const action = useAction()
  const busy = action.busy || link.loading
  const state = link.data
  if (link.error)
    return (
      <Notice tone="danger" action={<Button onClick={link.reload}>{t('app.tryAgain')}</Button>}>
        {link.error}
      </Notice>
    )
  if (!state) return null
  const version = state.version
  const review = async () => {
    let next: ChatPreview | undefined
    onReview()
    if (
      await action.run(async () => {
        next = await api<ChatPreview>(`${url}/preview`, { method: 'POST', body: { version } })
      })
    )
      setPreview(next)
    else link.reload()
  }
  const change = async (method: 'PUT' | 'DELETE') => {
    const body =
      method === 'PUT' ? { version, proof: preview?.proof, private_reads: privateReads?.private_reads } : { version }
    let unseen = false
    await action.run(async () => {
      try {
        await api(url, { method, body })
      } catch (e) {
        unseen = e instanceof ApiError && e.code === 'conversation_private_reads_unseen'
        throw e
      }
    })
    if (unseen) {
      onReview()
      return
    }
    setPreview(undefined)
    link.reload()
  }
  return (
    <section className="pub-chat-link" aria-label={t('publish.chat.title')}>
      <strong>{t('publish.chat.title')}</strong>
      <p className="ui-chat-share-note">{t(state.enabled ? 'publish.chat.explain' : 'publish.chat.disabled')}</p>
      {action.error && <Notice tone="danger">{action.error}</Notice>}
      {state.updated_at && <span>{t('publish.public.updated', { date: format.date(state.updated_at) })}</span>}
      {state.url && <CopyField value={state.url} label={t('publish.link')} />}
      {preview && (
        <>
          <Notice tone="warning">{t('publish.chat.warning')}</Notice>
          {privateReads && <PrivateReadsNotice reads={privateReads} />}
          <section className="pub-chat-preview" aria-label={t('publish.chat.review')}>
            <ChatSnapshot messages={preview.messages} />
          </section>
        </>
      )}
      <div className="pub-chat-actions">
        {state.enabled &&
          !attached &&
          (preview ? (
            <>
              <Button disabled={busy || !privateReads} variant="primary" onClick={() => change('PUT')}>
                {t(state.updated_at ? 'publish.chat.update' : 'publish.chat.publish')}
              </Button>
              <Button disabled={busy} onClick={() => setPreview(undefined)}>
                {t('common.cancel')}
              </Button>
            </>
          ) : (
            <Button disabled={busy} onClick={review}>
              {t('publish.chat.review')}
            </Button>
          ))}
        {state.updated_at && (
          <Button disabled={busy} onClick={() => change('DELETE')}>
            {t('publish.withdraw')}
          </Button>
        )}
      </div>
    </section>
  )
}
