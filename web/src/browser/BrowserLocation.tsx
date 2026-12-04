import { useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  BROWSER,
  type BrowserStatus,
  type ComputerNode,
  errorText,
  forAccount,
  type NodeList,
} from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { onSessionChange, sameLogin, sessionUser } from '../session'
import { useReauth } from '../settings/ComputersTab'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import './Browser.css'

const SERVER = 'server'

export const offered = (n: ComputerNode) => n.confirmed && n.workspaces.length > 0

export function BrowserLocation({
  status,
  workspace,
  onChanged,
  onBusy,
  onRefresh,
  locked,
}: {
  status: BrowserStatus | undefined
  workspace?: number
  onChanged: () => void
  onBusy: (busy: boolean) => void
  onRefresh: () => void
  locked: boolean
}) {
  const t = useT()
  const nodes = useLoad(() => {
    const mine = sameLogin()
    const user = sessionUser()
    return api<NodeList>('/api/me/nodes', user === null ? {} : { headers: forAccount(user) }).then((r) =>
      mine() ? r : { nodes: [], workspaces_off: [] },
    )
  }, [])
  const reauth = useReauth()
  const [target, setTarget] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const inflight = useRef(false)
  const epoch = useRef(0)
  const location = status?.location
  const chosen = location?.kind === 'computer' ? location.node_id : undefined
  const listed = (nodes.data?.nodes ?? []).filter(offered)
  const kept = chosen !== undefined && !listed.some((n) => n.id === chosen)
  const clear = reauth.clear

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
      await api(`${BROWSER}/location`, { method: 'PUT', body })
      if (live()) setTarget(null)
    } catch (e) {
      if (live()) setError(errorText(e))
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

  const here = nodes.data?.nodes.find((n) => n.id === chosen)
  const otherWorkspace = here !== undefined && workspace !== undefined && !here.workspaces.includes(workspace)
  const workspaceOff = workspace !== undefined && nodes.data?.workspaces_off.includes(workspace) === true
  const value = target !== null ? String(target) : chosen === undefined ? SERVER : String(chosen)
  return (
    <div className="ui-browser-location">
      <Field label={t('browser.location.label')} hint={t('browser.location.filter')}>
        <Select
          value={value}
          disabled={busy || locked || status === undefined}
          onChange={(e) => choose(e.target.value)}
        >
          <option value={SERVER}>{t('browser.location.server')}</option>
          {kept && <option value={String(chosen)}>{location?.name ?? t('browser.location.unknownComputer')}</option>}
          {listed.map((n) => (
            <option key={n.id} value={String(n.id)}>
              {n.name}
            </option>
          ))}
        </Select>
      </Field>
      {nodes.error && <Notice tone="danger">{nodes.error}</Notice>}
      {target !== null && (
        <form
          className="ui-browser-reauth"
          onSubmit={(e) => {
            e.preventDefault()
            if (reauth.ready && !busy) confirm()
          }}
        >
          <p className="ui-browser-note">{t('browser.location.askAgain')}</p>
          {reauth.fields}
          <div className="ui-browser-actions">
            <Button type="submit" size="sm" disabled={!reauth.ready || busy}>
              {t('browser.location.confirm')}
            </Button>
            <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={cancel}>
              {t('browser.location.cancel')}
            </Button>
          </div>
        </form>
      )}
      {error && <Notice tone="danger">{error}</Notice>}
      {otherWorkspace && (
        <Notice tone="warning">
          {t(workspaceOff ? 'browser.location.workspaceOff' : 'browser.location.otherWorkspace')}
        </Notice>
      )}
    </div>
  )
}
