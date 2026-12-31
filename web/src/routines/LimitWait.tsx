import { useState } from 'react'
import { api, errorText, type RoutineRun, ws } from '../api'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { sameSession } from '../session'
import { Button } from '../ui/Button'

export function LimitWait({
  workspace,
  run,
  onStopped,
}: {
  workspace: number
  run: RoutineRun
  onStopped: () => void
}) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [stopped, setStopped] = useState(false)
  if (run.error_code === 'routine_limit_reached') {
    return (
      <>
        {' '}
        <Link href={routePath({ workspace, section: 'settings', item: 'cli-accounts' })}>
          {t('routines.runs.limitSetting')}
        </Link>
      </>
    )
  }
  if (stopped && run.state === 'running') return <span role="status"> {t('routines.runs.limitStopped')}</span>
  if (run.waiting !== 'limit' || !run.conversation_id) return null
  const stop = async () => {
    const same = sameSession()
    setBusy(true)
    setError('')
    try {
      await api(`${ws(workspace)}/conversations/${run.conversation_id}/limit-wait`, { method: 'DELETE' })
      if (same()) {
        setStopped(true)
        onStopped()
      }
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      if (same()) setBusy(false)
    }
  }
  return (
    <>
      {' '}
      {t('routines.runs.limitSkips')}{' '}
      <Button size="sm" variant="ghost" disabled={busy} onClick={() => void stop()}>
        {t('routines.runs.stopWaiting')}
      </Button>
      {error && <span role="alert"> {error}</span>}
    </>
  )
}
