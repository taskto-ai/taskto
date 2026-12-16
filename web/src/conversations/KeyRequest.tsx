import { useEffect, useRef, useState } from 'react'
import { ApiError, api, forAccount, type VaultCard } from '../api'
import { useT } from '../i18n'
import { onSessionChange, sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { toast } from '../ui/Toast'

export function KeyRequest({ base, user }: { base: string; user: number }) {
  const path = `${base}/key-request`
  const [card, setCard] = useState<VaultCard>()
  const [same] = useState(() => sameLogin())
  const dismissed = useRef('')
  useEffect(() => {
    let timer: number | undefined
    const controller = new AbortController()
    const stop = () => {
      controller.abort()
      clearTimeout(timer)
    }
    const poll = async () => {
      const next = await api<VaultCard | undefined>(path, {
        headers: forAccount(user),
        signal: controller.signal,
      }).catch(() => undefined)
      if (controller.signal.aborted) return
      setCard(same() && next?.id !== dismissed.current ? next : undefined)
      if (same()) timer = window.setTimeout(poll, 2000)
    }
    void poll()
    const off = onSessionChange(() => {
      stop()
      setCard(undefined)
    })
    return () => {
      stop()
      off()
    }
  }, [path, user, same])
  if (!card || !same()) return null
  return (
    <Answer
      key={card.id}
      card={card}
      save={async (value) => {
        if (!same()) return
        await api(path, {
          method: 'POST',
          headers: forAccount(user),
          body: value === undefined ? { id: card.id, cancel: true } : { id: card.id, value },
        })
        if (!same()) return
        dismissed.current = card.id
        setCard((current) => (current?.id === card.id ? undefined : current))
      }}
    />
  )
}

function Answer({ card, save }: { card: VaultCard; save: (value?: string) => Promise<void> }) {
  const t = useT()
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const answer = async (cancel: boolean) => {
    const field = input.current
    if (!field || busy || (!cancel && !field.reportValidity())) return
    const same = sameLogin()
    setBusy(true)
    try {
      const sent = save(cancel ? undefined : field.value)
      field.value = ''
      await sent
      if (!cancel && same()) toast({ tone: 'success', message: t('conversations.composer.keySaved') })
    } catch (e) {
      setError(
        e instanceof ApiError && e.code === 'vault_name_taken'
          ? t('errors.vault_name_taken')
          : t('conversations.composer.keyFailed'),
      )
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="ui-chat-ask">
      <Notice title={t('conversations.composer.requestTitle', { name: card.name })}>
        <p>{card.purpose}</p>
        <p>{t('conversations.composer.requestHint', { where: card.where_to_get })}</p>
        <Field
          required
          label={t('conversations.composer.requestValue')}
          hint={t('conversations.composer.requestPrivacy')}
          error={error}
        >
          <Input
            type="password"
            ref={input}
            autoComplete="new-password"
            spellCheck={false}
            disabled={busy}
            onPaste={(event) => event.stopPropagation()}
          />
        </Field>
        <Button disabled={busy} onClick={() => answer(true)}>
          {t('common.cancel')}
        </Button>
        <Button variant="primary" loading={busy} disabled={busy} onClick={() => answer(false)}>
          {t('conversations.composer.keySave')}
        </Button>
      </Notice>
    </div>
  )
}
