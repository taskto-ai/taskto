import { type ChatMessage, LIVE_KEY } from './transcript'
import { entryOf } from './turnGroups'

export interface Identities {
  messages: readonly ChatMessage[]
  live: number
  settled: ReadonlyMap<string, string>
}

export const NO_IDENTITIES: Identities = { messages: [], live: 0, settled: new Map() }

const nameOf = (live: number) => `${LIVE_KEY}.${live}`

const continues = (live: ChatMessage, next: ChatMessage) =>
  next.text.startsWith(live.text) && live.tools.every((tool) => next.tools.some((n) => n.id === tool.id))

const settles = (live: ChatMessage, saved: ChatMessage) =>
  saved.role === 'assistant' && Boolean(live.text || live.tools.length) && continues(live, saved)

export function follow(was: Identities, messages: readonly ChatMessage[]): Identities {
  if (was.messages === messages) return was
  const live = was.messages.find((m) => m.key === LIVE_KEY)
  if (!live) return { ...was, messages }
  const newest = Math.max(0, ...was.messages.map((m) => entryOf(m.key) ?? 0))
  const added = messages.filter((m) => (entryOf(m.key) ?? 0) > newest)
  const next = messages.find((m) => m.key === LIVE_KEY)
  if (next && continues(live, next) && added.every((m) => m.role === 'user')) return { ...was, messages }
  const settled = new Map(was.settled)
  if (added[0] && settles(live, added[0])) settled.set(added[0].key, nameOf(was.live))
  return { messages, live: was.live + 1, settled }
}

export const identityOf = ({ live, settled }: Identities, key: string): string =>
  key === LIVE_KEY ? nameOf(live) : (settled.get(key) ?? key)
