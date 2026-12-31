import type { RoutineRun } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { Badge } from '../ui/Badge'
import { waitsForOwner } from './coding'

const RUN_TONES = { starting: 'info', running: 'info', done: 'success', failed: 'danger' } as const

const WAITS = {
  approval: { tone: 'warning', label: 'routines.runs.needsYou', until: 'routines.runs.answerBy' },
  limit: { tone: 'info', label: 'routines.runs.waiting', until: 'routines.runs.limitUntil' },
} as const

export function RunState({ run }: { run: RoutineRun }) {
  const t = useT()
  const f = useFormat()
  const reason = run.waiting === 'limit' ? 'limit' : waitsForOwner(run) ? 'approval' : null
  if (!reason) {
    if (run.waiting) return <Badge tone="info">{t('routines.runs.waiting')}</Badge>
    if (run.error_code === 'routine_approval_expired') {
      return <Badge tone="warning">{t('routines.runs.approvalExpired')}</Badge>
    }
    return <Badge tone={RUN_TONES[run.state]}>{t(`routines.runs.state.${run.state}` as Key)}</Badge>
  }
  const wait = WAITS[reason]
  return (
    <>
      <Badge tone={wait.tone}>{t(wait.label)}</Badge>
      {run.waiting_until && <> {t(wait.until, { when: f.dateTime(run.waiting_until) })}</>}
    </>
  )
}
