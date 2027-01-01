import { type MouseEvent, useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, errorText, forAccount, ws } from '../api'
import type {
  IntegrationConnectionStatus,
  IntegrationConnectStart,
  ManagedConnectResult,
  ManagedConnectStart,
} from '../api.gen'
import { useFileSources } from '../files/sources'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { Link, routePath } from '../router'
import { sameLogin, sessionUser, steps } from '../session'
import { Button, ButtonLink } from '../ui/Button'
import { Details } from '../ui/Details'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { AboutTip, Empty, Loading, SettingsTab } from './parts'
import './Connections.css'

function guard(alive: { readonly current: boolean }): () => boolean {
  const step = steps(alive)
  const login = sameLogin()
  return () => step.ok() && login()
}

type Handoff = { id: string; url: string; alive: () => boolean }
type Failure = { error: unknown; alive: () => boolean }

export function consentAddress(value: string): string | null {
  try {
    const url = new URL(value)
    return url.protocol === 'https:' && url.username === '' && url.password === '' ? url.href : null
  } catch {
    return null
  }
}

export function ConnectionsTab({ workspace, admin = false }: { workspace: number; admin?: boolean }) {
  const t = useT()
  const { sources, error } = useFileSources(workspace, undefined, true)
  return (
    <SettingsTab
      title={t('settings.connections.title')}
      titleAction={
        <AboutTip size="md" name={t('settings.connections.title')}>
          <p>{t('settings.connections.aboutText')}</p>
        </AboutTip>
      }
      help={t('settings.connections.intro')}
    >
      {!sources && !error && <Loading />}
      {error && <Notice tone="danger">{t('files.sourcesError')}</Notice>}
      {sources?.length === 0 && (
        <Empty
          title={t(admin ? 'settings.connections.emptyAdmin' : 'settings.connections.emptyMember')}
          actions={
            admin && (
              <Link href={routePath({ workspace, section: 'admin', item: 'integrations' })}>
                {t('settings.connections.openIntegrations')}
              </Link>
            )
          }
        />
      )}
      {sources && sources.length > 0 && (
        <Panel>
          <Rows>
            {sources.map((s) => (
              <Connection
                key={`${workspace}:${s.id}`}
                workspace={workspace}
                id={s.id}
                name={s.display_name}
                provider={s.provider}
              />
            ))}
          </Rows>
        </Panel>
      )}
    </SettingsTab>
  )
}

function Connection({
  workspace,
  id,
  name,
  provider,
}: {
  workspace: number
  id: number
  name: string
  provider?: string | undefined
}) {
  const t = useT()
  const microsoft = provider === 'microsoft_files'
  const personal = provider === 'google_gmail' || provider === 'google_calendar'
  const [status, setStatus] = useState<IntegrationConnectionStatus | null>(null)
  const [statusError, setStatusError] = useState<unknown>(null)
  const [connectError, setConnectError] = useState<Failure | null>(null)
  const [addressRefused, setAddressRefused] = useState<(() => boolean) | null>(null)
  const [busy, setBusy] = useState(false)
  const [handoff, setHandoff] = useState<Handoff | null>(null)
  const [waitingFor, setWaitingFor] = useState<Handoff | null>(null)
  const waiting = handoff !== null && waitingFor === handoff
  const mounted = useMounted()
  const base = `${ws(workspace)}/integrations/${id}`
  const latest = useRef(0)
  const discard = useCallback(() => {
    setStatus(null)
    setStatusError(null)
    setConnectError((c) => (c?.alive() ? c : null))
    setAddressRefused((a) => (a?.() ? a : null))
    setHandoff((h) => (h?.alive() ? h : null))
  }, [])
  const read = useCallback(
    async (signal?: AbortSignal) => {
      const mine = ++latest.current
      const live = guard(mounted)
      const user = sessionUser()
      const replace = () => {
        if (!mounted.current) return
        discard()
        void read()
      }
      try {
        const result = await api<IntegrationConnectionStatus>(`${base}/connection`, {
          signal,
          ...(user !== null ? { headers: forAccount(user) } : {}),
        })
        if (signal?.aborted || mine !== latest.current) return
        if (!live()) return replace()
        setStatus(result)
        setStatusError(null)
      } catch (e) {
        if (signal?.aborted || mine !== latest.current) return
        if (!live()) return replace()
        setStatusError(e)
      }
    },
    [base, mounted, discard],
  )
  useEffect(() => {
    const controller = new AbortController()
    void read(controller.signal)
    return () => controller.abort()
  }, [read])

  const forget = () => {
    if (!mounted.current) return
    discard()
    void read()
  }

  const connect = async () => {
    setBusy(true)
    setConnectError(null)
    const live = guard(mounted)
    try {
      const result = await api<IntegrationConnectStart>(`${base}/connect`, { method: 'POST' })
      if (live()) window.location.assign(result.url)
      else forget()
    } catch (e) {
      if (live()) setConnectError({ error: e, alive: live })
      else forget()
    } finally {
      if (mounted.current) setBusy(false)
    }
  }

  const disconnect = async () => {
    const user = sessionUser()
    if (user === null) return
    const live = guard(mounted)
    setBusy(true)
    setConnectError(null)
    try {
      await api(`${base}/connection`, { method: 'DELETE', headers: forAccount(user) })
      if (live()) {
        setHandoff(null)
        void read()
      } else forget()
    } catch (e) {
      if (live()) setConnectError({ error: e, alive: live })
      else forget()
    } finally {
      if (mounted.current) setBusy(false)
    }
  }

  const startManaged = async () => {
    setBusy(true)
    setConnectError(null)
    setAddressRefused(null)
    setHandoff(null)
    const live = guard(mounted)
    try {
      const result = await api<ManagedConnectStart>(`${base}/managed-connect`, { method: 'POST' })
      if (!live()) return forget()
      const url = consentAddress(result.url)
      if (url === null) setAddressRefused(() => live)
      else setHandoff({ id: result.handoff, url, alive: live })
    } catch (e) {
      if (live()) setConnectError({ error: e, alive: live })
      else forget()
    } finally {
      if (mounted.current) setBusy(false)
    }
  }

  const finishManaged = async () => {
    if (!handoff) return
    if (!handoff.alive()) return forget()
    setBusy(true)
    setConnectError(null)
    const live = guard(mounted)
    try {
      const result = await api<ManagedConnectResult>(
        `${base}/managed-connect/${encodeURIComponent(handoff.id)}/finish`,
        { method: 'POST' },
      )
      if (!live()) return forget()
      if (result.state === 'pending') {
        setWaitingFor(handoff)
        return
      }
      setHandoff(null)
      void read()
    } catch (e) {
      if (!live()) return forget()
      if (!(e instanceof ApiError && e.code === 'integration_managed_credential')) setHandoff(null)
      setConnectError({ error: e, alive: live })
      void read()
    } finally {
      if (mounted.current) setBusy(false)
    }
  }

  const refuseStaleLink = (e: MouseEvent<HTMLAnchorElement>) => {
    if (!handoff || handoff.alive()) return
    e.preventDefault()
    forget()
  }

  const cancelManaged = () => {
    setHandoff(null)
    setConnectError(null)
  }

  const failure = connectError !== null ? connectError.error : statusError
  const state =
    status?.state === 'connected' || status?.state === 'reconnect' ? status.state : status ? 'disconnected' : null
  const managed = status?.managed_available === true
  const custom = status?.custom_available === true || (statusError !== null && !managed)
  const stateText = state ? t(`settings.connections.${state}`) : null
  const drive = !microsoft && state === 'connected' ? status : null
  const source = drive?.drive_source
  const scopes = drive?.drive_scopes ?? []
  const detail = stateText ? (
    <Details
      items={[
        stateText,
        personal &&
          t(provider === 'google_gmail' ? 'settings.connections.gmailRead' : 'settings.connections.calendarRead'),
        status?.account &&
          t(microsoft ? 'settings.connections.accountMicrosoft' : 'settings.connections.account', {
            account: status.account,
          }),
        source === 'managed' && t('settings.integrations.drive.managed'),
        source === 'custom' && t('settings.integrations.drive.custom'),
        scopes.includes('drive.readonly') && t('settings.connections.driveRead'),
        scopes.includes('openid') && t('settings.connections.identity'),
        scopes.includes('email') && t('settings.connections.emailScope'),
      ]}
    />
  ) : statusError === null ? (
    <span role="status">{t('app.loading')}</span>
  ) : null
  const needsAction = (state !== null && state !== 'connected') || statusError !== null
  const showManagedStart = managed && handoff === null && (needsAction || state === 'connected')
  const showCustomStart = custom && !managed && needsAction
  const noWay = status !== null && !managed && !custom && state !== 'connected'
  return (
    <Row
      title={name}
      detail={detail}
      actionsBelow={statusError !== null}
      actions={
        <>
          {provider?.startsWith('google_') && (state === 'connected' || state === 'reconnect') && (
            <Button variant="ghost" onClick={disconnect} disabled={busy}>
              {t('settings.connections.disconnect')}
            </Button>
          )}
          {showManagedStart && (
            <Button onClick={startManaged} loading={busy} variant={state === 'connected' ? 'secondary' : 'primary'}>
              {t(
                state === 'connected'
                  ? 'settings.connections.managedChange'
                  : state === 'reconnect'
                    ? 'settings.connections.reconnectAction'
                    : 'settings.connections.managedSignIn',
              )}
            </Button>
          )}
          {statusError !== null && (
            <Button variant="ghost" onClick={() => void read()}>
              {t('settings.connections.retry')}
            </Button>
          )}
          {showCustomStart && (
            <Button onClick={connect} loading={busy}>
              {t(
                personal
                  ? provider === 'google_gmail'
                    ? 'settings.connections.connectGmail'
                    : 'settings.connections.connectCalendar'
                  : state === 'reconnect'
                    ? microsoft
                      ? 'settings.connections.reconnectMicrosoft'
                      : 'settings.connections.reconnectAction'
                    : microsoft
                      ? 'files.microsoft.connect'
                      : 'files.connect',
              )}
            </Button>
          )}
        </>
      }
    >
      {noWay && <p className="settings-muted">{t('settings.connections.unavailable')}</p>}
      {handoff && (
        <fieldset className="connections-handoff" aria-label={t('settings.connections.managedGroup', { name })}>
          <p className="settings-text">{t('settings.connections.managedSteps')}</p>
          <div className="connections-handoff-actions">
            <ButtonLink
              href={handoff.url}
              target="_blank"
              rel="noopener noreferrer"
              variant="secondary"
              onClick={refuseStaleLink}
              onAuxClick={refuseStaleLink}
            >
              {t('settings.connections.managedOpen')}
            </ButtonLink>
            <Button variant="primary" onClick={finishManaged} loading={busy}>
              {t('settings.connections.managedConfirm')}
            </Button>
            <Button variant="ghost" onClick={cancelManaged} disabled={busy}>
              {t('common.cancel')}
            </Button>
          </div>
          {waiting && <Notice tone="info">{t('settings.connections.managedWaiting')}</Notice>}
        </fieldset>
      )}
      {addressRefused !== null && <Notice tone="danger">{t('settings.connections.badAddress')}</Notice>}
      {failure !== null && <Notice tone="danger">{errorText(failure)}</Notice>}
    </Row>
  )
}
