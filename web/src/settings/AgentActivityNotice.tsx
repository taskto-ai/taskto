import { useEffect, useState } from 'react'
import { type AgentActivityNotice, agentActivityNoticePath, api } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import './AgentActivity.css'
import { Alert, useAction } from './parts'

function NoticeFacts({ notice }: { notice: AgentActivityNotice }) {
  const t = useT()
  const f = useFormat()
  return (
    <>
      <p>
        {notice.by_name ? t('settings.agentActivity.notice.byNameOn') : t('settings.agentActivity.notice.byNameOff')}
      </p>
      <p>{t('settings.agentActivity.notice.cost')}</p>
      <p>{t('settings.agentActivity.notice.kept', { days: f.number(notice.retention_days) })}</p>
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

export function FirstUseNotice({ workspace }: { workspace: number }) {
  const t = useT()
  const notice = useLoad(() => api<AgentActivityNotice>(agentActivityNoticePath(workspace)), [workspace])
  const [confirmed, setConfirmed] = useState<{ workspace: number; version: number } | null>(null)
  const saving = useAction()
  const { reload } = notice
  useEffect(() => {
    const onReturn = () => {
      if (!document.hidden) reload()
    }
    document.addEventListener('visibilitychange', onReturn)
    return () => document.removeEventListener('visibilitychange', onReturn)
  }, [reload])
  const now = notice.data
  if (!now?.due || (confirmed?.workspace === workspace && confirmed.version === now.version)) return null
  const confirm = () =>
    saving.run(async () => {
      const saved = await api<AgentActivityNotice>(agentActivityNoticePath(workspace), {
        method: 'POST',
        body: { version: now.version },
      })
      if (saved.due) reload()
      else setConfirmed({ workspace, version: saved.version })
    })
  return (
    <Notice
      title={t('settings.agentActivity.notice.title')}
      action={
        <Button size="sm" loading={saving.busy} onClick={confirm}>
          {t('settings.agentActivity.notice.confirm')}
        </Button>
      }
    >
      <div className="agent-activity-notice">
        <p>{t('settings.agentActivity.notice.short')}</p>
        <NoticeFacts notice={now} />
        <p>
          <Link href={routePath({ workspace, section: 'settings', item: 'agent-activity' })}>
            {t('settings.agentActivity.notice.own')}
          </Link>
        </p>
      </div>
      <Alert error={saving.error} code={saving.code} />
    </Notice>
  )
}
