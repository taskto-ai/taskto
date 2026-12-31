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
import { isServerTool, serverToolNamesOfClasses } from './taskto-tools.js'
import { isToolClass, TOOL_CLASSES, type ToolClass } from './tool-class.js'

export function validDeniedClasses(value: unknown): value is ToolClass[] {
  return (
    Array.isArray(value) &&
    value.length <= TOOL_CLASSES.length &&
    value.every(isToolClass) &&
    new Set(value).size === value.length
  )
}

export function validOfferedTools(value: unknown): value is string[] {
  return (
    Array.isArray(value) &&
    value.every((name) => typeof name === 'string' && isServerTool(name)) &&
    new Set(value).size === value.length
  )
}

type PendingPolicy = { denied: ToolClass[] | null; hide?: string[] | null; offered?: string[] | null }

export const PendingToolPolicy = defineDoc({
  kind: 'taskto.pending-tool-policy',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'current',
  initial: (): PendingPolicy => ({ denied: null }),
  checkpointWhen: () => true,
})

function sameList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((name, index) => name === b[index])
}

async function hideTools(
  tx: Tx,
  conversation: ConversationId,
  denied: readonly ToolClass[],
  also: readonly string[],
): Promise<void> {
  const hidden = [...new Set([...serverToolNamesOfClasses(denied), ...also])]
  const state = await tx.doc(AgentDoc, conversation)
  const current = state.modelTools
  if (hidden.length === 0) {
    if (current !== undefined) delete state.modelTools
    return
  }
  if (current !== undefined && !Array.isArray(current) && sameList(current.remove ?? [], hidden)) return
  state.modelTools = { remove: hidden }
}

async function offerOnly(tx: Tx, conversation: ConversationId, offered: readonly string[]): Promise<void> {
  const state = await tx.doc(AgentDoc, conversation)
  const current = state.modelTools
  if (Array.isArray(current) && sameList(current, offered)) return
  state.modelTools = [...offered]
}

export async function writeOfferedTools(
  tx: Tx,
  conversation: ConversationId,
  offered: readonly string[],
  replyRunning: boolean,
): Promise<void> {
  const pending = await tx.doc(PendingToolPolicy, conversation)
  if (pending.denied !== null) pending.denied = null
  if (replyRunning) {
    pending.offered = [...offered]
    return
  }
  if (pending.offered != null) pending.offered = null
  await offerOnly(tx, conversation, offered)
}

export async function writeToolPolicy(
  tx: Tx,
  conversation: ConversationId,
  denied: readonly ToolClass[],
  replyRunning: boolean,
  also: readonly string[] = [],
): Promise<void> {
  const pending = await tx.doc(PendingToolPolicy, conversation)
  if (pending.offered != null) pending.offered = null
  if (replyRunning) {
    pending.denied = [...denied]
    pending.hide = [...also]
    return
  }
  if (pending.denied !== null) pending.denied = null
  await hideTools(tx, conversation, denied, also)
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
          await hideTools(tx, runtime.conversationId, pending.denied, pending.hide ?? [])
          pending.denied = null
        }
        if (pending.offered != null) {
          await offerOnly(tx, runtime.conversationId, pending.offered)
          pending.offered = null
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
        if (pending?.denied == null && pending?.offered == null) return undefined
        return { tasks: [runEndTask(ApplyPendingToolPolicy, {})] }
      },
    }),
  ],
})
