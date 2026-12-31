import {
  AgentDoc,
  type ConversationId,
  defineExtension,
  GenerationTask,
  hook,
  LiveDoc,
  type Tx,
} from '@earendil-works/pi-durable'
import { isComputerProvider } from './computer-model.js'
import { withMemory } from './memory-part.js'
import { send, ToolAccess } from './taskto-tools.js'

const MEMORY_PATH = '/memory'
const MEMORY_LIMIT_MS = 5_000
const MAX_MEMORY_BYTES = 64 << 10

export function onServerModel(provider: string): boolean {
  return provider !== '' && !provider.startsWith('cli-') && !isComputerProvider(provider)
}

export async function writeMemory(tx: Tx, conversation: ConversationId, given: boolean): Promise<void> {
  const access = await tx.doc(ToolAccess, conversation)
  if ((access.memory ?? false) !== given) access.memory = given
}

export async function readMemory(
  socketPath: string,
  capability: string,
  provider: string,
  signal?: AbortSignal,
  limitMs = MEMORY_LIMIT_MS,
): Promise<string | undefined> {
  const limit = AbortSignal.timeout(limitMs)
  try {
    const reply = await send(
      socketPath,
      capability,
      { method: 'GET', path: MEMORY_PATH, provider, timeoutMs: limitMs },
      signal ? AbortSignal.any([signal, limit]) : limit,
    )
    if (reply.status !== 200) return ''
    const { text } = JSON.parse(reply.body) as { text?: unknown }
    return typeof text === 'string' && Buffer.byteLength(text) <= MAX_MEMORY_BYTES ? text : ''
  } catch (error) {
    if (signal?.aborted) throw error
    console.error('saved notes: the server gave none:', (error as Error).message)
    return undefined
  }
}

export function memoryExtension(socketPath: string, limitMs = MEMORY_LIMIT_MS) {
  const unanswered = new Map<ConversationId, string>()
  return defineExtension({
    name: 'taskto-memory',
    hooks: [
      hook(GenerationTask, {
        beforeRequest: async ({ messages }, api, context) => {
          const provider = (await api.snapshot(AgentDoc, api.conversationId, context))?.model?.provider ?? ''
          const access = await api.snapshot(ToolAccess, api.conversationId, context)
          if (!access?.capability || !access.memory || !onServerModel(provider)) return undefined
          const turn = (await api.snapshot(LiveDoc, api.conversationId, context))?.run?.inputs.join()
          if (turn && unanswered.get(api.conversationId) === turn) return undefined
          const notes = await readMemory(socketPath, access.capability, provider, context.abortSignal, limitMs)
          if (notes === undefined && turn) unanswered.set(api.conversationId, turn)
          else unanswered.delete(api.conversationId)
          return { messages: withMemory(messages, notes ?? '') }
        },
      }),
    ],
  })
}
