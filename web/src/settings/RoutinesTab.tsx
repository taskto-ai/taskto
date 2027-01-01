import { useState } from 'react'
import { type AdminRoutine, type AdminRoutineList, api, errorText, ws } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { routineWhen } from '../routines/fields'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Empty, Loading, SettingsTab } from './parts'

export function RoutinesTab({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const list = useLoad(
    () => api<AdminRoutineList>(`${ws(workspace)}/admin/routines`).then((r) => r.routines),
    [workspace],
  )
  const [busy, setBusy] = useState<number | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)

  const switchTo = async (routine: AdminRoutine, enabled: boolean) => {
    setBusy(routine.id)
    setError(null)
    setSaved(false)
    try {
      await api(`${ws(workspace)}/admin/routines/${routine.id}`, { method: 'PATCH', body: { enabled } })
      setSaved(true)
      list.reload()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(null)
    }
  }

  return (
    <SettingsTab title={t('settings.tabs.routines')} help={t('routines.admin.help')}>
      {(list.error ?? error) && <Notice tone="danger">{list.error ?? error}</Notice>}
      {saved && <Notice tone="success">{t('routines.admin.changed')}</Notice>}
      {!list.data && !list.error && <Loading lines={3} />}
      {list.data?.length === 0 && <Empty title={t('routines.admin.empty')} />}
      {list.data && list.data.length > 0 && (
        <Panel>
          <Rows label={t('settings.tabs.routines')}>
            {list.data.map((r) => {
              const on = r.paused_at === null
              return (
                <Row
                  key={r.id}
                  title={r.title}
                  detail={
                    <Details
                      items={[
                        t('routines.admin.owner', { name: r.owner_name }),
                        routineWhen(r, f),
                        r.has_precheck && t('routines.admin.hasCheck'),
                        !on && r.paused_reason && t(`routines.pausedReason.${r.paused_reason}` as Key),
                      ]}
                    />
                  }
                  status={
                    <Badge tone={on ? 'success' : 'neutral'}>
                      {t(r.ended ? 'routines.ended' : on ? 'routines.admin.status.on' : 'routines.admin.status.off')}
                    </Badge>
                  }
                  actions={
                    <Button
                      size="sm"
                      disabled={busy === r.id || r.ended || r.paused_reason === 'restore'}
                      onClick={() => void switchTo(r, !on)}
                    >
                      {t(on ? 'routines.admin.off' : 'routines.admin.on')}
                    </Button>
                  }
                />
              )
            })}
          </Rows>
        </Panel>
      )}
    </SettingsTab>
  )
}
