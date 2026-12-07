import {
  AgentDoc,
  type ConversationId,
  configure,
  defineDoc,
  defineExtension,
  defineTask,
  GenerationTask,
  hook,
  LiveDoc,
  runEndTask,
  type Tx,
} from '@earendil-works/pi-durable'

export type Effort = 'low' | 'medium' | 'high'

export function validEffort(value: unknown): value is Effort | '' {
  return value === '' || value === 'low' || value === 'medium' || value === 'high'
}

export const PendingEffort = defineDoc({
  kind: 'taskto.pending-effort',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'current',
  initial: () => ({ value: null as Effort | '' | null }),
  checkpointWhen: () => true,
})

async function setLevel(tx: Tx, conversation: ConversationId, effort: Effort | ''): Promise<void> {
  const wanted = effort === '' ? undefined : effort
  if ((await tx.doc(AgentDoc, conversation)).thinkingLevel === wanted) return
  await configure(tx, conversation, { thinkingLevel: wanted ?? null })
}

export async function replyRuns(tx: Tx, conversation: ConversationId): Promise<boolean> {
  return (await tx.doc(LiveDoc, conversation)).run !== undefined
}

export async function writeEffort(
  tx: Tx,
  conversation: ConversationId,
  effort: Effort | '',
  replyRunning: boolean,
): Promise<void> {
  const pending = await tx.doc(PendingEffort, conversation)
  if (replyRunning) {
    if (pending.value !== effort) pending.value = effort
    return
  }
  if (pending.value !== null) pending.value = null
  await setLevel(tx, conversation, effort)
}

const ApplyPendingEffort = defineTask<Record<string, never>, { phase: 'apply' }, null>({
  name: 'taskto.apply-pending-effort',
  version: 1,
  initial: () => ({ phase: 'apply' }),
  phases: {
    apply: async (_task, runtime, context) => {
      await runtime.commit(async (tx) => {
        const pending = await tx.doc(PendingEffort, runtime.conversationId)
        if (pending.value !== null) {
          await setLevel(tx, runtime.conversationId, pending.value)
          pending.value = null
        }
        return { status: 'terminal', outcome: { status: 'completed', result: null } }
      }, context)
    },
  },
  abort: (_task, runtime, context) =>
    runtime.commit(() => ({ status: 'terminal', outcome: { status: 'aborted' } }), context),
})

export const EffortExtension = defineExtension({
  name: 'taskto-effort',
  tasks: [ApplyPendingEffort],
  hooks: [
    hook(GenerationTask, {
      afterRun: async (_run, api, context) => {
        const pending = await api.snapshot(PendingEffort, api.conversationId, context)
        if (pending?.value == null) return undefined
        return { tasks: [runEndTask(ApplyPendingEffort, {})] }
      },
    }),
  ],
})
