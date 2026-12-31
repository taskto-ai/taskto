import { useState } from 'react'
import { api, errorText, forAccount } from '../api'
import type { ConversationReminder } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sessionUser } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Skeleton } from '../ui/Skeleton'

function localMinute(date: Date) {
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}

export function ReminderDialog({ url, onClose }: { url: string; onClose: () => void }) {
  const t = useT()
  const format = useFormat()
  const [user] = useState(sessionUser)
  const headers = user === null ? {} : forAccount(user)
  const path = `${url}/reminder`
  const loaded = useLoad(() => api<ConversationReminder>(path, { headers }), [path, user])
  const [draft, setDraft] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const current = loaded.data?.at
  const local = draft ?? (current ? localMinute(new Date(current)) : '')
  const instant = new Date(local)
  const valid = Number.isFinite(instant.getTime()) && instant.getTime() > Date.now() && localMinute(instant) === local
  const save = async (cancel: boolean) => {
    if (busy || !loaded.data || (!cancel && !valid)) return
    setBusy(true)
    setError('')
    try {
      await api(
        path,
        cancel ? { method: 'DELETE', headers } : { method: 'PUT', headers, body: { at: instant.toISOString() } },
      )
      onClose()
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={t('conversations.reminder.title')}
      size="sm"
      description={t('conversations.reminder.hint')}
      actions={
        <>
          {current && (
            <Button variant="ghost" disabled={busy} onClick={() => save(true)}>
              {t('conversations.reminder.cancel')}
            </Button>
          )}
          <Button variant="primary" disabled={!loaded.data || !valid} loading={busy} onClick={() => save(false)}>
            {t(current ? 'conversations.reminder.change' : 'conversations.reminder.save')}
          </Button>
        </>
      }
    >
      {loaded.error ? (
        <Notice tone="danger">{loaded.error}</Notice>
      ) : !loaded.data ? (
        <Skeleton width="14rem" />
      ) : (
        <>
          {current && <p>{t('conversations.reminder.current', { when: format.dateTime(current) })}</p>}
          <Field
            label={t('conversations.reminder.when')}
            hint={Intl.DateTimeFormat().resolvedOptions().timeZone}
            error={local && !valid ? t('conversations.reminder.future') : undefined}
          >
            <Input type="datetime-local" value={local} disabled={busy} onChange={(e) => setDraft(e.target.value)} />
          </Field>
        </>
      )}
      {error && <Notice tone="danger">{error}</Notice>}
    </Dialog>
  )
}
