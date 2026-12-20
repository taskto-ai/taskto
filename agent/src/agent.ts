import { defineDoc, defineExtension, section } from '@earendil-works/pi-durable'

export const Agent = defineDoc({
  kind: 'taskto.agent',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'current',
  initial: () => ({ guidance: '' }),
  checkpointWhen: () => true,
})

export const MAX_AGENT_BYTES = 17 << 10

export function validAgent(value: unknown): value is string {
  if (typeof value !== 'string' || Buffer.byteLength(value) > MAX_AGENT_BYTES) return false
  for (const char of value) {
    if (char !== '\n' && char !== '\t' && /[\p{Cc}\p{Cs}]/u.test(char)) return false
  }
  return true
}

export const AgentSection = defineExtension({
  name: 'taskto-agent',
  sections: [
    section('agent', async (input, context) => {
      const doc = await input.read.snapshot(Agent, input.conversationId, context)
      return doc?.guidance || undefined
    }),
  ],
})
