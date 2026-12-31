import type { RoutineRun } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { Badge } from '../ui/Badge'

const RUN_TONES = { starting: 'info', running: 'info', done: 'success', failed: 'danger' } as const

export function RunState({ run }: { run: RoutineRun }) {
  const t = useT()
  const f = useFormat()
  if (run.waiting !== 'approval') {
    return <Badge tone={RUN_TONES[run.state]}>{t(`routines.runs.state.${run.state}` as Key)}</Badge>
  }
  return (
    <>
      <Badge tone="warning">{t('routines.runs.needsYou')}</Badge>
      {run.waiting_until && <> {t('routines.runs.answerBy', { when: f.dateTime(run.waiting_until) })}</>}
    </>
  )
}
