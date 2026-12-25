import { useState } from 'react'
import { api, forAccount } from '../api'
import type { PublicationDomain } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Alert, CopyField, useAction } from '../settings/parts'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'

export function DomainPanel({ url, user }: { url: string; user: number }) {
  const t = useT()
  const [shown, setShown] = useState(false)
  const [host, setHost] = useState('')
  const [preview, setPreview] = useState<PublicationDomain>()
  const [same] = useState(sameLogin)
  const headers = forAccount(user)
  const saved = useLoad(
    () => (shown ? api<PublicationDomain>(url, { headers }) : Promise.resolve(null)),
    [url, shown, user],
  )
  const action = useAction()
  const change = async (method: 'GET' | 'POST' | 'DELETE') => {
    if (!same() || action.busy) return
    const ok = await action.run(async () => {
      const query =
        method === 'DELETE' ? '' : `?host=${encodeURIComponent(method === 'GET' ? host : (preview?.host ?? ''))}`
      const result = await api<PublicationDomain>(url + query, {
        headers,
        method,
        ...(method === 'POST' ? { body: {} } : {}),
      })
      if (same()) setPreview(method === 'GET' ? result : undefined)
    })
    if (ok && same() && method !== 'GET') {
      setHost('')
      saved.reload()
    }
  }
  const busy = action.busy || saved.loading
  return (
    <div className="pub-dialog">
      <Button aria-expanded={shown} onClick={() => setShown(!shown)}>
        {t('publish.domain.title')}
      </Button>
      {shown && same() && (
        <>
          <Alert error={saved.error ?? action.error} />
          {saved.data?.host && (
            <>
              <CopyField label={t('publish.domain.address')} value={`https://${saved.data.host}/`} />
              {!saved.data.verified && <Notice tone="warning">{t('publish.domain.expired')}</Notice>}
              <Button disabled={busy} onClick={() => change('DELETE')}>
                {t('publish.domain.remove')}
              </Button>
            </>
          )}
          <Field label={t('publish.domain.host')} hint={t('publish.domain.help')}>
            <Input
              disabled={busy}
              value={host}
              maxLength={245}
              onChange={(e) => {
                setHost(e.target.value)
                setPreview(undefined)
              }}
            />
          </Field>
          <Button disabled={busy || !host.trim()} onClick={() => change('GET')}>
            {t('publish.domain.steps')}
          </Button>
          {preview && (
            <>
              <p>{t('publish.domain.cname', { host: preview.host, target: preview.target })}</p>
              <p>{t('publish.domain.txt', { name: `_taskto.${preview.host}` })}</p>
              <Field label={t('publish.domain.txtName')}>
                <CopyField label={t('publish.domain.txtName')} value={`_taskto.${preview.host}`} />
              </Field>
              <Field label={t('publish.domain.txtValue')}>
                <CopyField label={t('publish.domain.txtValue')} value={preview.value} />
              </Field>
              <Button disabled={busy} onClick={() => change('POST')}>
                {t('publish.domain.verify')}
              </Button>
            </>
          )}
        </>
      )}
    </div>
  )
}
