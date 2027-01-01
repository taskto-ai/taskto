import type { RoutineRun } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { Badge } from '../ui/Badge'
import { waitsForOwner } from './coding'

const RUN_TONES = { starting: 'info', running: 'info', done: 'success', failed: 'danger' } as const

const WAITS = {
  approval: { tone: 'warning', label: 'routines.runs.needsYou', until: 'routines.runs.answerBy' },
  limit: { tone: 'info', label: 'routines.runs.waiting', until: 'routines.runs.limitUntil' },
} as const

const EXPIRED = { tone: 'warning', label: 'routines.runs.approvalExpired' } as const
const UNKNOWN = { tone: 'warning', label: 'routines.runs.effectsUnknown' } as const
const STOPPED = { tone: 'neutral', label: 'routines.runs.stopped' } as const
const REFUSED = { tone: 'danger', label: 'routines.runs.refused' } as const

const ENDINGS: Record<string, typeof EXPIRED | typeof UNKNOWN | typeof STOPPED | typeof REFUSED> = {
  routine_approval_expired: EXPIRED,
  routine_effects_unknown: UNKNOWN,
  routine_stopped: STOPPED,
  agent_approval_unavailable: REFUSED,
  agent_policy_model_denied: REFUSED,
}

export function RunState({ run }: { run: RoutineRun }) {
  const t = useT()
  const f = useFormat()
  const reason = run.waiting === 'limit' ? 'limit' : waitsForOwner(run) ? 'approval' : null
  if (!reason) {
    if (run.waiting) return <Badge tone="info">{t('routines.runs.waiting')}</Badge>
    if (run.state === 'failed' && ENDINGS[run.error_code]) {
      const { tone, label } = ENDINGS[run.error_code]
      return <Badge tone={tone}>{t(label)}</Badge>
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
