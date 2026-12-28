import { type ChatMessage, LIVE_KEY } from './transcript'
import { entryOf } from './turnGroups'

export interface Identities {
  messages: readonly ChatMessage[]
  live: number
  settled: ReadonlyMap<string, string>
}

export const NO_IDENTITIES: Identities = { messages: [], live: 0, settled: new Map() }

const nameOf = (live: number) => `${LIVE_KEY}.${live}`

function settles(live: ChatMessage, saved: ChatMessage): boolean {
  if (saved.role !== 'assistant' || (!live.text && live.tools.length === 0)) return false
  return saved.text.startsWith(live.text) && live.tools.every((tool) => saved.tools.some((s) => s.id === tool.id))
}

export function follow(was: Identities, messages: readonly ChatMessage[]): Identities {
  if (was.messages === messages) return was
  const live = was.messages.find((m) => m.key === LIVE_KEY)
  const newest = Math.max(0, ...was.messages.map((m) => entryOf(m.key) ?? 0))
  const saved = live && messages.find((m) => (entryOf(m.key) ?? 0) > newest && settles(live, m))
  if (!saved) return { ...was, messages }
  return { messages, live: was.live + 1, settled: new Map(was.settled).set(saved.key, nameOf(was.live)) }
}

export const identityOf = ({ live, settled }: Identities, key: string): string =>
  key === LIVE_KEY ? nameOf(live) : (settled.get(key) ?? key)
