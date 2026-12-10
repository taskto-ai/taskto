import { useState } from 'react'
import { type AppDefinition, type AppSchedule, type AppSchedules as AppScheduleList, api, errorText } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Heading } from '../ui/Heading'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import './AppSchedules.css'
import { actionLabels } from './actionLabels'
import { scheduleWhen } from './scheduleLines'

const KNOWN_ERRORS = ['access', 'invalid', 'full', 'limit']

export function AppSchedules(props: { base: string; canChange: boolean; definition?: AppDefinition }) {
  return <Schedules key={props.base} {...props} />
}

function Schedules({ base, canChange, definition }: { base: string; canChange: boolean; definition?: AppDefinition }) {
  const t = useT()
  const f = useFormat()
  const list = useLoad(() => api<AppScheduleList>(`${base}/schedules`), [base])
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [confirmDialog, confirm] = useConfirm()

  const labels = actionLabels(definition)
  const schedules = list.data?.schedules ?? []
  if (schedules.length === 0 && !list.error) return null

  const change = async (s: AppSchedule, verb: 'pause' | 'resume') => {
    if (verb === 'resume') {
      const yes = await confirm({
        title: t('apps.schedules.resumeTitle'),
        body: t('apps.schedules.resumeNote'),
        confirmLabel: t('apps.schedules.resume'),
      })
      if (!yes) return
    }
    setBusy(s.name)
    setError(null)
    try {
      await api<AppSchedule>(`${base}/schedules/${encodeURIComponent(s.name)}/${verb}`, { method: 'POST', body: {} })
    } catch (e) {
      setError(errorText(e))
    }
    setBusy(null)
    list.reload()
  }

  return (
    <section className="ui-schedules" aria-labelledby="ui-schedules-title">
      {confirmDialog}
      <Heading level={2} id="ui-schedules-title" className="ui-schedules-title">
        {t('apps.schedules.title')}
      </Heading>
      <p className="ui-schedules-note">{t('apps.schedules.intro')}</p>
      {(list.error || error) && <Notice tone="danger">{error ?? list.error}</Notice>}
      <Rows label={t('apps.schedules.list')}>
        {schedules.map((s) => {
          const when = scheduleWhen(s.calendar, f)
          const paused = s.paused_at !== undefined
          return (
            <Row
              key={s.name}
              title={when}
              status={paused ? <Badge tone="neutral">{t('apps.schedules.paused')}</Badge> : undefined}
              detail={
                <>
                  <span className="ui-schedule-line">
                    {t('apps.schedules.action', { action: labels.get(s.action) ?? s.action })}
                  </span>
                  {s.runner && (
                    <span className="ui-schedule-line">{t('apps.schedules.runner', { name: s.runner.name })}</span>
                  )}
                  {s.next_run_at && (
                    <span className="ui-schedule-line">
                      {t('apps.schedules.next', { when: f.dateTime(s.next_run_at) })}
                    </span>
                  )}
                  <span className="ui-schedule-line">
                    {s.last_run_at
                      ? t('apps.schedules.last', { when: f.dateTime(s.last_run_at) })
                      : t('apps.schedules.never')}
                  </span>
                  {s.last_error && (
                    <span className="ui-schedule-line" data-tone="danger" role="alert">
                      {t(
                        `apps.schedules.error.${KNOWN_ERRORS.includes(s.last_error) ? s.last_error : 'unknown'}` as Key,
                      )}
                    </span>
                  )}
                </>
              }
              actions={
                canChange ? (
                  <Button
                    size="sm"
                    loading={busy === s.name}
                    disabled={busy !== null}
                    aria-label={t(paused ? 'apps.schedules.resumeNamed' : 'apps.schedules.pauseNamed', { when })}
                    onClick={() => change(s, paused ? 'resume' : 'pause')}
                  >
                    {t(paused ? 'apps.schedules.resume' : 'apps.schedules.pause')}
                  </Button>
                ) : undefined
              }
            />
          )
        })}
      </Rows>
    </section>
  )
}
