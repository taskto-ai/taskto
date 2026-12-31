import type { Message } from '@earendil-works/pi-ai'

type MemoryPart = { type: 'text'; text: string; tasktoMemory: true }

function isMemory(part: unknown): part is MemoryPart {
  return typeof part === 'object' && part !== null && (part as Partial<MemoryPart>).tasktoMemory === true
}

export function withMemory(messages: readonly Message[], text: string): readonly Message[] {
  const at = messages.findIndex((message) => message.role === 'user')
  const first = messages[at]
  if (text === '' || first?.role !== 'user') return messages
  const own = typeof first.content === 'string' ? [{ type: 'text' as const, text: first.content }] : first.content
  const notes: MemoryPart = { type: 'text', text: `${text}\n\n`, tasktoMemory: true }
  return messages.with(at, { ...first, content: [notes, ...own] })
}

export function withoutMemory<M extends { role: string; content?: unknown }>(messages: readonly M[]): M[] {
  return messages.map((message) =>
    message.role === 'user' && Array.isArray(message.content) && message.content.some(isMemory)
      ? { ...message, content: message.content.filter((part) => !isMemory(part)) }
      : message,
  )
}
