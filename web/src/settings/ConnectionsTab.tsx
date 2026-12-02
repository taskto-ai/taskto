import { useEffect, useState } from 'react'
import { api, errorText, ws } from '../api'
import type { IntegrationConnectStart } from '../api.gen'
import { useFileSources } from '../files/sources'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { steps } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Loading, SettingsTab } from './parts'

type State = 'connected' | 'reconnect' | 'disconnected'

export function ConnectionsTab({ workspace }: { workspace: number }) {
  const t = useT()
  const { sources, error } = useFileSources(workspace)
  return (
    <SettingsTab title={t('settings.connections.title')}>
      <p className="settings-muted">{t('settings.connections.intro')}</p>
      {!sources && !error && <Loading />}
      {error && <Notice tone="danger">{t('files.sourcesError')}</Notice>}
      {sources?.length === 0 && <p>{t('files.askAdmin')}</p>}
      {sources && sources.length > 0 && (
        <Rows>
          {sources.map((s) => (
            <Connection
              key={`${workspace}:${s.id}`}
              workspace={workspace}
              id={s.id}
              name={s.display_name}
              microsoft={s.provider === 'microsoft_files'}
            />
          ))}
        </Rows>
      )}
    </SettingsTab>
  )
}

function Connection({
  workspace,
  id,
  name,
  microsoft,
}: {
  workspace: number
  id: number
  name: string
  microsoft: boolean
}) {
  const t = useT()
  const [state, setState] = useState<State | null>(null)
  const [statusError, setStatusError] = useState<unknown>(null)
  const [connectError, setConnectError] = useState<unknown>(null)
  const [busy, setBusy] = useState(false)
  const mounted = useMounted()
  const base = `${ws(workspace)}/integrations/${id}`
  useEffect(() => {
    const controller = new AbortController()
    void api<{ state: State }>(`${base}/connection`, { signal: controller.signal })
      .then((result) => {
        if (!controller.signal.aborted) setState(result.state)
      })
      .catch((e: unknown) => {
        if (!controller.signal.aborted) setStatusError(e)
      })
    return () => controller.abort()
  }, [base])
  const connect = async () => {
    setBusy(true)
    setConnectError(null)
    const step = steps(mounted)
    try {
      const result = await api<IntegrationConnectStart>(`${base}/connect`, { method: 'POST' })
      if (step.ok()) window.location.assign(result.url)
    } catch (e) {
      if (step.ok()) setConnectError(e)
    } finally {
      if (step.ok()) setBusy(false)
    }
  }
  return (
    <Row
      title={name}
      detail={
        state ? (
          t(`settings.connections.${state}`)
        ) : statusError === null ? (
          <span role="status">{t('app.loading')}</span>
        ) : null
      }
      actions={
        ((state !== null && state !== 'connected') || statusError !== null) && (
          <Button onClick={connect} loading={busy}>
            {t(
              state === 'reconnect'
                ? 'settings.connections.reconnectAction'
                : microsoft
                  ? 'files.microsoft.connect'
                  : 'files.connect',
            )}
          </Button>
        )
      }
    >
      {(connectError ?? statusError) !== null && (
        <Notice tone="danger">{errorText(connectError ?? statusError)}</Notice>
      )}
    </Row>
  )
}
