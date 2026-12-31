import { defineDoc } from '@earendil-works/pi-durable'

export type CliOutcome =
  | 'ok'
  | 'failed'
  | 'login_required'
  | 'limit'
  | 'stopped'
  | 'approval_expired'
  | 'effects_unknown'

export const CliTurns = defineDoc<{ bySubmission: Record<string, { outcome?: CliOutcome; unattended: boolean }> }>({
  kind: 'taskto.cli-turns',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'initial',
  initial: () => ({ bySubmission: {} }),
  checkpointWhen: () => true,
})

export function cliOutcome(done: {
  status: string
  limited?: boolean
  approval_expired?: boolean
  effects_unknown?: boolean
}): CliOutcome {
  if (done.effects_unknown) return 'effects_unknown'
  if (done.status === 'stopped') return 'stopped'
  if (done.approval_expired) return 'approval_expired'
  if (done.limited) return 'limit'
  if (done.status === 'login_required' || done.status === 'ok') return done.status
  return 'failed'
}
