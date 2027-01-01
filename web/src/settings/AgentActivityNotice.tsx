import { createContext, type ReactNode, useContext, useEffect, useId, useState } from 'react'
import { type AgentActivityNotice, agentActivityNoticePath, api } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { onSessionChange } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import './AgentActivity.css'
import { Alert, useAction } from './parts'

export const NoticeDue = createContext(false)

const answered = new Map<number, boolean>()
const shown = new Set<() => void>()
onSessionChange(() => answered.clear())

function NoticeFacts({ notice }: { notice: AgentActivityNotice | undefined }) {
  const t = useT()
  const f = useFormat()
  const held = notice ? {} : { className: 'agent-activity-notice-held', 'aria-hidden': true }
  return (
    <>
      <p {...held}>
        {notice?.by_name ? t('settings.agentActivity.notice.byNameOn') : t('settings.agentActivity.notice.byNameOff')}
      </p>
      <p>{t('settings.agentActivity.notice.cost')}</p>
      <p {...held}>{t('settings.agentActivity.notice.kept', { days: f.number(notice?.retention_days ?? 0) })}</p>
    </>
  )
}

export function MemberNotice({ workspace }: { workspace: number }) {
  const t = useT()
  const notice = useLoad(() => api<AgentActivityNotice>(agentActivityNoticePath(workspace)), [workspace])
  return (
    <Notice tone="neutral" title={t('settings.agentActivity.notice.title')}>
      <div className="agent-activity-notice">
        {notice.data && <NoticeFacts notice={notice.data} />}
        {notice.error && !notice.data && <p>{t('settings.agentActivity.notice.unknown')}</p>}
        <p>{t('settings.agentActivity.notice.body')}</p>
      </div>
    </Notice>
  )
}

export function useFirstUseNotice(workspace: number, enabled = true): ReactNode {
  const t = useT()
  const expected = useContext(NoticeDue)
  const notice = useLoad(
    () => (enabled ? api<AgentActivityNotice>(agentActivityNoticePath(workspace)) : Promise.resolve(undefined)),
    [workspace, enabled],
  )
  const [confirmed, setConfirmed] = useState<{ workspace: number; version: number } | null>(null)
  const [open, setOpen] = useState(false)
  const detailsId = useId()
  const saving = useAction()
  const { reload } = notice
  useEffect(() => {
    const onReturn = () => {
      if (!document.hidden) reload()
    }
    document.addEventListener('visibilitychange', onReturn)
    shown.add(reload)
    return () => {
      document.removeEventListener('visibilitychange', onReturn)
      shown.delete(reload)
    }
  }, [reload])
  const now = notice.data
  useEffect(() => {
    if (now) answered.set(workspace, now.due)
  }, [workspace, now])
  if (!enabled) return null
  if (!now && (notice.error || !(answered.get(workspace) ?? expected))) return null
  if (now && (!now.due || (confirmed?.workspace === workspace && confirmed.version === now.version))) return null
  const confirm = (version: number) =>
    saving.run(async () => {
      const saved = await api<AgentActivityNotice>(agentActivityNoticePath(workspace), {
        method: 'POST',
        body: { version },
      })
      if (saved.due) return reload()
      answered.set(workspace, false)
      setConfirmed({ workspace, version: saved.version })
      for (const readAgain of shown) if (readAgain !== reload) readAgain()
    })
  return (
    <Notice
      tone="neutral"
      title={t('settings.agentActivity.notice.title')}
      action={
        <div className="agent-activity-notice-actions">
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={open}
            aria-controls={open ? detailsId : undefined}
            onClick={() => setOpen((o) => !o)}
          >
            {t('settings.agentActivity.notice.details')}
          </Button>
          <Button size="sm" disabled={!now} loading={saving.busy} onClick={() => now && confirm(now.version)}>
            {t('settings.agentActivity.notice.confirm')}
          </Button>
        </div>
      }
    >
      <div className="agent-activity-notice">
        <p
          role="status"
          className={now ? undefined : 'agent-activity-notice-held'}
          aria-hidden={now ? undefined : true}
        >
          {now?.by_name ? t('settings.agentActivity.notice.summaryOn') : t('settings.agentActivity.notice.summaryOff')}
        </p>
        {open && (
          <div id={detailsId} className="agent-activity-notice agent-activity-notice-more">
            <p>{t('settings.agentActivity.notice.short')}</p>
            <NoticeFacts notice={now} />
            <Link
              className="agent-activity-notice-link"
              href={routePath({ workspace, section: 'settings', item: 'agent-activity' })}
            >
              {t('settings.agentActivity.notice.own')}
            </Link>
          </div>
        )}
      </div>
      <Alert error={saving.error} code={saving.code} />
    </Notice>
  )
}

export function FirstUseNotice({ workspace }: { workspace: number }) {
  return useFirstUseNotice(workspace)
}
