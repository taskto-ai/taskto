import { useEffect, useRef, useState } from 'react'
import { type AppAgentConsent, api, errorText, ws } from '../api'
import type { ModelProvider } from '../conversations/ModelPicker'
import { withoutComputers } from '../conversations/modelReadiness'
import { useT } from '../i18n'
import { onSessionChange, sameSession } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'

type Pending = { resolve: (allowed: boolean) => void; retry: boolean }

export function useAgentConsent(base: string, workspace: number, enabled: boolean) {
  const [consent, setConsent] = useState<AppAgentConsent | null>(null)
  const [pending, setPending] = useState<Pending | null>(null)
  const current = useRef<Pending | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [revoked, setRevoked] = useState(false)
  const version = useRef(0)
  const mutation = useRef(false)
  const loading = useRef<Promise<AppAgentConsent | null> | null>(null)
  const alive = useRef(true)
  useEffect(
    () =>
      onSessionChange(() => {
        version.current++
        current.current?.resolve(false)
        current.current = null
        setPending(null)
        setConsent(null)
      }),
    [],
  )
  useEffect(() => {
    let live = true
    alive.current = true
    const at = ++version.current
    setConsent(null)
    if (enabled)
      loading.current = api<AppAgentConsent>(`${base}/agent-consent`).then(
        (value) => {
          if (live && at === version.current) setConsent(value)
          return live && at === version.current ? value : null
        },
        () => null,
      )
    return () => {
      live = false
      alive.current = false
      loading.current = null
      current.current?.resolve(false)
      current.current = null
    }
  }, [base, enabled])
  const ask = async (retry = false, force = false): Promise<boolean> => {
    const same = sameSession()
    if (mutation.current || current.current) return false
    let loaded = consent
    try {
      if (!force) {
        loaded = retry
          ? await api<AppAgentConsent>(`${base}/agent-consent`)
          : loading.current
            ? await loading.current
            : consent
      }
    } catch (e) {
      if (same() && alive.current) setError(errorText(e))
      return false
    }
    if (!same() || !alive.current || mutation.current || current.current) return false
    if (retry && !force) setConsent(loaded)
    if (!force && loaded?.granted) return true
    setError(null)
    return new Promise((resolve) => {
      const request = { resolve, retry }
      current.current = request
      setPending(request)
    })
  }
  const finish = (allowed: boolean) => {
    const request = current.current
    current.current = null
    setPending(null)
    request?.resolve(allowed)
  }
  const grant = async (provider: string, model_id: string) => {
    if (mutation.current) return
    mutation.current = true
    const same = sameSession()
    setBusy(true)
    setError(null)
    try {
      const value = await api<AppAgentConsent>(`${base}/agent-consent`, { method: 'PUT', body: { provider, model_id } })
      if (!same() || !current.current) return
      version.current++
      loading.current = null
      setConsent(value)
      setRevoked(false)
      finish(true)
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      mutation.current = false
      if (same()) setBusy(false)
    }
  }
  const revoke = async () => {
    if (mutation.current) return
    mutation.current = true
    const same = sameSession()
    setBusy(true)
    setError(null)
    try {
      await api(`${base}/agent-consent`, { method: 'DELETE' })
      if (same()) {
        version.current++
        loading.current = null
        setConsent(null)
        setRevoked(true)
      }
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      mutation.current = false
      if (same()) setBusy(false)
    }
  }
  return {
    ask,
    revoke,
    consent,
    busy,
    revoked,
    error,
    dialog: pending && (
      <ConsentDialog
        workspace={workspace}
        retry={pending.retry}
        busy={busy}
        error={error}
        onClose={() => finish(false)}
        onGrant={grant}
      />
    ),
  }
}

function ConsentDialog({
  workspace,
  retry,
  busy,
  error,
  onClose,
  onGrant,
}: {
  workspace: number
  retry: boolean
  busy: boolean
  error: string | null
  onClose: () => void
  onGrant: (provider: string, model: string) => void
}) {
  const t = useT()
  const [providers, setProviders] = useState<ModelProvider[]>([])
  const [model, setModel] = useState('')
  const [loadError, setLoadError] = useState<string | null>(null)
  const selectedProvider = model ? providers.find((p) => p.provider === (JSON.parse(model) as string[])[0]) : undefined
  useEffect(() => {
    let live = true
    api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then(
      (r) => {
        if (!live) return
        const available = withoutComputers(r.providers).filter(
          (p) => !p.provider.startsWith('cli-') && p.scope !== 'cli',
        )
        setProviders(available)
        const first = available.find((p) => p.models.length)
        if (first) setModel(JSON.stringify([first.provider, first.models[0].id]))
      },
      (e: unknown) => {
        if (live) setLoadError(errorText(e))
      },
    )
    return () => {
      live = false
    }
  }, [workspace])
  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      title={t('apps.agentConsent.title')}
      description={t('apps.agentConsent.intro')}
      actions={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="primary"
            disabled={!model || busy}
            loading={busy}
            onClick={() => {
              const [provider, id] = JSON.parse(model) as [string, string]
              onGrant(provider, id)
            }}
          >
            {t(retry ? 'apps.agentConsent.allowRetry' : 'apps.agentConsent.allow')}
          </Button>
        </>
      }
    >
      <p>{t('apps.agentConsent.noTools')}</p>
      <p>{t('apps.agentConsent.limit')}</p>
      {retry && <p>{t('apps.agentConsent.retryGrant')}</p>}
      <Field label={t('apps.agentConsent.model')}>
        <Select value={model} onChange={(e) => setModel(e.target.value)} disabled={busy || !model}>
          {!model && <option value="">{t('apps.agentConsent.noModels')}</option>}
          {providers.map((p) => (
            <optgroup key={p.provider} label={p.name}>
              {p.models.map((m) => (
                <option key={m.id} value={JSON.stringify([p.provider, m.id])}>
                  {m.name}
                </option>
              ))}
            </optgroup>
          ))}
        </Select>
      </Field>
      {selectedProvider && (
        <p>
          {t(
            selectedProvider.scope === 'user'
              ? 'apps.agentConsent.accountUser'
              : selectedProvider.scope === 'workspace'
                ? 'apps.agentConsent.accountWorkspace'
                : 'apps.agentConsent.accountServer',
            { account: selectedProvider.name },
          )}
        </p>
      )}
      {(error || loadError) && <Notice tone="danger">{error || loadError}</Notice>}
    </Dialog>
  )
}
