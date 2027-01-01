import { useEffect, useRef, useState } from 'react'
import {
  api,
  CLI_PRODUCTS,
  type ComputerNode,
  forAccount,
  isCliName,
  type NodeActivity,
  type NodeRunningItem,
} from '../api'
import { useFormat, useT } from '../i18n'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Details } from '../ui/Details'
import { AgentName } from '../ui/providerMarks/ProviderMark'

export const ACTIVITY_POLL_MS = 10_000
export const ACTIVITY_DEADLINE_MS = 8_000

const BROWSERS = ['personal', 'testing'] as const
const TERMINALS = ['shell', 'sign_in'] as const
const MODEL_PROGRAMS = ['ollama', 'lmstudio', 'other'] as const

function useActivity(node: number, user: number, onOffline: () => void) {
  const [shown, setShown] = useState<NodeActivity | 'failed' | null>(null)
  const offline = useRef(onOffline)
  offline.current = onOffline
  useEffect(() => {
    setShown(null)
    const mine = sameLogin()
    let open: AbortController | null = null
    let deadline = 0
    const drop = () => {
      window.clearTimeout(deadline)
      const dropped = open
      open = null
      dropped?.abort()
    }
    const ask = () => {
      if (open || document.visibilityState !== 'visible' || !mine()) return
      const request = new AbortController()
      open = request
      const settle = (next: NodeActivity | 'failed') => {
        if (open !== request) return
        drop()
        if (!mine()) return
        setShown(next)
        if (next !== 'failed' && next.state === 'offline') offline.current()
      }
      deadline = window.setTimeout(() => settle('failed'), ACTIVITY_DEADLINE_MS)
      api<NodeActivity>(`/api/me/nodes/${node}/activity`, { headers: forAccount(user), signal: request.signal }).then(
        settle,
        () => settle('failed'),
      )
    }
    const look = () => {
      if (document.visibilityState === 'visible') {
        ask()
        return
      }
      drop()
      setShown(null)
    }
    ask()
    const timer = window.setInterval(ask, ACTIVITY_POLL_MS)
    document.addEventListener('visibilitychange', look)
    return () => {
      drop()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', look)
    }
  }, [node, user])
  return shown
}

function useItemName() {
  const t = useT()
  return ({ kind, name }: NodeRunningItem) => {
    if (kind === 'browser') {
      const known = BROWSERS.find((b) => b === name)
      return known ? t(`settings.computers.activity.browser.${known}`) : name
    }
    if (kind === 'terminal') {
      const known = TERMINALS.find((s) => s === name)
      return known ? t(`settings.computers.activity.terminal.${known}`) : name
    }
    if (kind === 'model') {
      const known = MODEL_PROGRAMS.find((p) => p === name)
      return known ? t(`settings.computers.activity.model.${known}`) : name
    }
    return isCliName(name) ? (
      <AgentName key={name} cli={name}>
        {CLI_PRODUCTS[name]}
      </AgentName>
    ) : (
      name
    )
  }
}

export function ComputerActivity({
  node,
  user,
  onOffline,
}: {
  node: ComputerNode
  user: number
  onOffline: () => void
}) {
  const t = useT()
  const f = useFormat()
  const itemName = useItemName()
  const activity = useActivity(node.id, user, onOffline)
  if (!activity) return null
  if (activity === 'failed' || activity.state === 'unanswered')
    return <p className="settings-muted">{t('settings.computers.activity.unanswered')}</p>
  if (activity.state === 'not_reported')
    return <p className="settings-muted">{t('settings.computers.activity.notReported')}</p>
  const report = activity.report
  if (!report) return null
  const seen = new Map<string, number>()
  const items = report.running.map((item) => {
    const same = `${item.kind} ${item.name} ${item.since ?? ''}`
    const count = (seen.get(same) ?? 0) + 1
    seen.set(same, count)
    return { item, key: `${same} ${count}` }
  })
  return (
    <div className="computers-activity">
      {report.refuses && (
        <p className="settings-text">
          <Badge tone="danger">{t('settings.computers.activity.refuses')}</Badge>{' '}
          {t('settings.computers.activity.refusesHelp')}
        </p>
      )}
      {report.restricted && (
        <p className="settings-text">
          <Badge tone="warning">{t('settings.computers.activity.restricted')}</Badge>{' '}
          {t('settings.computers.activity.restrictedHelp')}
        </p>
      )}
      {report.paused && (
        <p className="settings-text">
          <Badge>{t('settings.computers.activity.paused')}</Badge> {t('settings.computers.activity.pausedHelp')}
        </p>
      )}
      {report.app && (
        <p className="settings-muted">{t('settings.computers.activity.app', { version: report.version })}</p>
      )}
      {items.length === 0 ? (
        <p className="settings-muted">{t('settings.computers.activity.idle')}</p>
      ) : (
        <>
          <p className="settings-muted">{t('settings.computers.activity.running')}</p>
          <ul
            className="computers-running"
            aria-label={t('settings.computers.activity.runningOn', { name: node.name })}
          >
            {items.map(({ item, key }) => (
              <li key={key}>
                <Details
                  items={[
                    t(`settings.computers.activity.kind.${item.kind}`),
                    itemName(item),
                    item.since && t('settings.computers.activity.since', { time: f.dateTime(item.since) }),
                  ]}
                />
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  )
}
