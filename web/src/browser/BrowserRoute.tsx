import { useEffect, useRef, useState } from 'react'
import { ApiError, api, BROWSER, type BrowserRouteStatus, codeText, forAccount, type NodeList } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { onSessionChange, sameLogin, sessionUser } from '../session'
import { useReauth } from '../settings/ComputersTab'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { offered } from './BrowserLocation'
import './Browser.css'

const SERVER = 'server'

export function BrowserRoute({
  route,
  onChanged,
  onBusy,
  onRefresh,
  locked,
  offOnly,
}: {
  route: BrowserRouteStatus
  onChanged: () => void
  onBusy: (busy: boolean) => void
  onRefresh: () => void
  locked: boolean
  offOnly: boolean
}) {
  const t = useT()
  const nodes = useLoad(() => {
    const mine = sameLogin()
    const user = sessionUser()
    return api<NodeList | null>('/api/me/nodes', user === null ? {} : { headers: forAccount(user) }).then(
      (r) => (mine() ? r : null),
      (e: unknown) => {
        if (mine()) throw e
        return null
      },
    )
  }, [])
  const list = nodes.data ?? undefined
  const ignored = nodes.data === null
  const reloadList = nodes.reload
  const reauth = useReauth()
  const [target, setTarget] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const inflight = useRef(false)
  const epoch = useRef(0)
  const chosen = route.state === 'direct' ? undefined : route.node_id
  const listed = (list?.nodes ?? []).filter(offered).filter((n) => !offOnly || n.id === chosen)
  const kept = chosen !== undefined && !listed.some((n) => n.id === chosen)
  const closed = route.state === 'direct' && !route.available
  const clear = reauth.clear
  const picked = target === null ? undefined : listed.find((n) => n.id === target)
  const dropped = target !== null && picked === undefined && list !== undefined

  useEffect(() => {
    if (ignored) reloadList()
  }, [ignored, reloadList])

  useEffect(() => {
    if (!dropped) return
    setTarget(null)
    clear()
  }, [dropped, clear])

  useEffect(() => {
    const mine = sameLogin()
    return onSessionChange(() => {
      if (mine()) return
      epoch.current += 1
      inflight.current = false
      setBusy(false)
      onBusy(false)
      setTarget(null)
      setError(null)
      clear()
    })
  }, [clear, onBusy])

  const failure = (e: unknown) =>
    e instanceof ApiError
      ? codeText(e.code, e.params, t('errors.http', { status: String(e.status) }))
      : t('browser.route.failed')

  const send = async (body: Record<string, unknown>) => {
    if (inflight.current) return
    inflight.current = true
    const run = epoch.current
    const mine = sameLogin()
    const live = () => run === epoch.current && mine()
    setBusy(true)
    onBusy(true)
    setError(null)
    try {
      await api(`${BROWSER}/route`, { method: 'PUT', body })
      if (live()) setTarget(null)
    } catch (e) {
      if (live()) setError(failure(e))
      if (live() && (!(e instanceof ApiError) || e.status >= 500)) onChanged()
      return
    } finally {
      if (run === epoch.current) {
        inflight.current = false
        setBusy(false)
        onBusy(false)
        if (!mine()) onRefresh()
      }
    }
    if (live()) onChanged()
  }

  const choose = (value: string) => {
    setError(null)
    if (target !== null) clear()
    if (value === SERVER) {
      setTarget(null)
      if (chosen !== undefined) send({ node_id: null })
      return
    }
    const id = Number(value)
    setTarget(id === chosen ? null : id)
  }

  const confirm = () => {
    if (target === null) return
    const { password, code } = reauth.take()
    send(code === '' ? { node_id: target, password } : { node_id: target, password, code })
  }

  const cancel = () => {
    setTarget(null)
    clear()
  }

  const name = route.name ?? t('browser.route.unknownComputer')
  const value = target !== null ? String(target) : chosen === undefined ? SERVER : String(chosen)
  const nothingServing = route.state === 'direct' && list !== undefined && listed.length === 0
  return (
    <div className="ui-browser-route">
      <Field label={t('browser.route.label')} hint={t('browser.route.hint')}>
        <Select value={value} disabled={busy || locked || closed} onChange={(e) => choose(e.target.value)}>
          <option value={SERVER}>{t('browser.route.server')}</option>
          {kept && <option value={String(chosen)}>{t('browser.route.computer', { name })}</option>}
          {listed.map((n) => (
            <option key={n.id} value={String(n.id)}>
              {t('browser.route.computer', { name: n.name })}
            </option>
          ))}
        </Select>
      </Field>
      {nodes.error && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" variant="ghost" onClick={nodes.reload}>
              {t('browser.route.retry')}
            </Button>
          }
        >
          {t('browser.route.computersFailed')}
        </Notice>
      )}
      {route.state === 'routed' && <p className="ui-browser-note">{t('browser.route.routed', { name })}</p>}
      {route.state === 'offline' && <Notice tone="warning">{t('browser.route.offline', { name })}</Notice>}
      {route.state === 'gone' && <Notice tone="warning">{t('browser.route.gone')}</Notice>}
      {closed && <p className="ui-browser-note">{t('browser.route.unavailable')}</p>}
      {!closed && nothingServing && <p className="ui-browser-note">{t('browser.route.noComputer')}</p>}
      {route.state === 'routed' && !route.available && (
        <Notice tone="warning">{t('browser.route.cannotNow', { name })}</Notice>
      )}
      {picked && !picked.online && <p className="ui-browser-note">{t('browser.route.targetOffline')}</p>}
      {target !== null && (
        <form
          className="ui-browser-reauth"
          onSubmit={(e) => {
            e.preventDefault()
            if (reauth.ready && !busy && !locked) confirm()
          }}
        >
          <p className="ui-browser-note">{t('browser.route.askAgain')}</p>
          {reauth.fields}
          <div className="ui-browser-actions">
            <Button type="submit" size="sm" disabled={!reauth.ready || busy || locked}>
              {t('browser.route.confirm')}
            </Button>
            <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={cancel}>
              {t('browser.route.cancel')}
            </Button>
          </div>
        </form>
      )}
      {error && <Notice tone="danger">{error}</Notice>}
    </div>
  )
}
