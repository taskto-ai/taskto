import {
  AgentDoc,
  type ConversationId,
  defineDoc,
  defineExtension,
  defineTask,
  GenerationTask,
  hook,
  runEndTask,
  type Tx,
} from '@earendil-works/pi-durable'
import { serverToolNamesOfClasses } from './taskto-tools.js'
import { isToolClass, TOOL_CLASSES, type ToolClass } from './tool-class.js'

export function validDeniedClasses(value: unknown): value is ToolClass[] {
  return (
    Array.isArray(value) &&
    value.length <= TOOL_CLASSES.length &&
    value.every(isToolClass) &&
    new Set(value).size === value.length
  )
}

export const PendingToolPolicy = defineDoc({
  kind: 'taskto.pending-tool-policy',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'current',
  initial: () => ({ denied: null as ToolClass[] | null }),
  checkpointWhen: () => true,
})

function sameList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((name, index) => name === b[index])
}

async function hideClasses(tx: Tx, conversation: ConversationId, denied: readonly ToolClass[]): Promise<void> {
  const hidden = serverToolNamesOfClasses(denied)
  const state = await tx.doc(AgentDoc, conversation)
  const current = state.modelTools
  if (hidden.length === 0) {
    if (current !== undefined) delete state.modelTools
    return
  }
  if (current !== undefined && !Array.isArray(current) && sameList(current.remove ?? [], hidden)) return
  state.modelTools = { remove: hidden }
}

export async function writeToolPolicy(
  tx: Tx,
  conversation: ConversationId,
  denied: readonly ToolClass[],
  replyRunning: boolean,
): Promise<void> {
  const pending = await tx.doc(PendingToolPolicy, conversation)
  if (replyRunning) {
    pending.denied = [...denied]
    return
  }
  if (pending.denied !== null) pending.denied = null
  await hideClasses(tx, conversation, denied)
}

const ApplyPendingToolPolicy = defineTask<Record<string, never>, { phase: 'apply' }, null>({
  name: 'taskto.apply-pending-tool-policy',
  version: 1,
  initial: () => ({ phase: 'apply' }),
  phases: {
    apply: async (_task, runtime, context) => {
      await runtime.commit(async (tx) => {
        const pending = await tx.doc(PendingToolPolicy, runtime.conversationId)
        if (pending.denied !== null) {
          await hideClasses(tx, runtime.conversationId, pending.denied)
          pending.denied = null
        }
        return { status: 'terminal', outcome: { status: 'completed', result: null } }
      }, context)
    },
  },
  abort: (_task, runtime, context) =>
    runtime.commit(() => ({ status: 'terminal', outcome: { status: 'aborted' } }), context),
})

export const ToolPolicyExtension = defineExtension({
  name: 'taskto-tool-policy',
  tasks: [ApplyPendingToolPolicy],
  hooks: [
    hook(GenerationTask, {
      afterRun: async (_run, api, context) => {
        const pending = await api.snapshot(PendingToolPolicy, api.conversationId, context)
        if (pending?.denied == null) return undefined
        return { tasks: [runEndTask(ApplyPendingToolPolicy, {})] }
      },
    }),
  ],
})
