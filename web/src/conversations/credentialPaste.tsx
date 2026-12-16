import { type ClipboardEvent, useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { ApiError, api, type VaultSaved } from '../api'
import { useT } from '../i18n'
import { onSessionChange, sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { toast } from '../ui/Toast'

const provider =
  /(?:^|[^A-Za-z0-9])(?:sk[-_]|rk_(?:live|test)_|gh[pousr]_|github_pat_|glpat-|ttp_|xox[baprs]-|xai-|AIza|AKIA|ASIA|npm_|hf_|ya29\.|ops_|op_service_account_)[\w-]{12,}/i
const labeled = /(?:api[-_ ]?key|token|secret|password|passwd|private[-_ ]?key)["']?\s*[:=]\s*["']?[^\s"']{8,}/i
const header = /\b(?:bearer|basic)\s+[\w.+/=-]{12,}|-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----/i
const jwt = /eyJ[\w-]{6,}\.[\w-]{6,}\.[\w-]{8,}/
const opaque = /^[\w.+/=-]{32,512}$/

export function likelyCredential(value: string) {
  if (provider.test(value) || labeled.test(value) || header.test(value) || jwt.test(value)) return true
  const token = value.trim()
  return (
    /^[a-f0-9]{32,128}$/i.test(token) ||
    (opaque.test(token) && /[A-Z]/.test(token) && /[a-z]/.test(token) && /\d/.test(token))
  )
}

type Held = {
  value: string
  start: number
  end: number
  same: () => boolean
}

export function useCredentialPaste(workspace: number, base: string, mode: string, draft: string, disabled: boolean) {
  const held = useRef<Held | null>(null)
  const scope = useMemo(() => ({ workspace, base, mode, draft, disabled }), [workspace, base, mode, draft, disabled])
  const [pending, setPending] = useState<typeof scope | null>(null)
  const close = useCallback(() => {
    held.current = null
    setPending(null)
  }, [])

  useLayoutEffect(() => {
    if (pending && pending !== scope) close()
  }, [pending, scope, close])

  useLayoutEffect(() => {
    const unsubscribe = onSessionChange(close)
    return () => {
      unsubscribe()
      held.current = null
    }
  }, [close])

  const intercept = (event: ClipboardEvent<HTMLTextAreaElement>) => {
    const value = event.clipboardData?.getData?.('text/plain') ?? ''
    if (!likelyCredential(value)) return false
    event.preventDefault()
    event.stopPropagation()
    if (!disabled && !held.current) {
      const { selectionStart: start, selectionEnd: end } = event.currentTarget
      held.current = { value, start, end, same: sameLogin() }
      setPending(scope)
    }
    return true
  }

  const current = () => {
    const paste = held.current
    if (paste?.same()) return paste
    close()
    return null
  }

  const dialog = (insert: (value: string, start: number, end: number) => void) =>
    pending === scope &&
    createPortal(
      <CredentialDialog
        onClose={close}
        onInsert={() => {
          const paste = current()
          if (!paste) return
          close()
          insert(paste.value.replace(/\r\n?/g, '\n'), paste.start, paste.end)
        }}
        onSave={async (name) => {
          const paste = current()
          if (!paste) return false
          await api<VaultSaved>(`/api/me/workspaces/${workspace}/keys`, {
            method: 'POST',
            body: { name, value: paste.value },
          })
          if (held.current !== paste || !paste.same()) return false
          close()
          return true
        }}
      />,
      document.body,
    )
  return { intercept, dialog, blocked: () => held.current !== null }
}

function CredentialDialog({
  onSave,
  onClose,
  onInsert,
}: {
  onSave: (name: string) => Promise<boolean>
  onClose: () => void
  onInsert: () => void
}) {
  const t = useT()
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const shaped = likelyCredential(name)
  const valid = /^[a-zA-Z][a-zA-Z0-9_]{0,63}$/.test(name) && !shaped
  const save = async () => {
    setBusy(true)
    setError('')
    try {
      if (await onSave(name)) toast({ tone: 'success', message: t('conversations.composer.keySaved') })
    } catch (err) {
      const code = err instanceof ApiError ? err.code : null
      setError(
        code === 'vault_name_taken' || code === 'vault_limit'
          ? t(`errors.${code}`)
          : t('conversations.composer.keyFailed'),
      )
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open
      title={t('conversations.composer.keyTitle')}
      description={t('conversations.composer.keyDescription')}
      onClose={onClose}
      dismissible={!busy}
      actions={
        <>
          <Button disabled={busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button disabled={busy} onClick={onInsert}>
            {t('conversations.composer.keyPaste')}
          </Button>
          <Button variant="primary" loading={busy} disabled={!valid || busy} onClick={save}>
            {t('conversations.composer.keySave')}
          </Button>
        </>
      }
    >
      <Field
        label={t('conversations.composer.keyName')}
        hint={t('conversations.composer.keyHint')}
        error={shaped ? t('conversations.composer.keyLabelOnly') : undefined}
      >
        <Input
          autoComplete="off"
          spellCheck={false}
          value={name}
          disabled={busy}
          onPaste={(e) => {
            if (likelyCredential(e.clipboardData.getData('text/plain'))) e.preventDefault()
          }}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      {error && <Notice tone="danger">{error}</Notice>}
    </Dialog>
  )
}
