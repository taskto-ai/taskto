import type { ChatMessage, TurnMetrics } from './transcript'

export type TurnGroup = {
  user?: ChatMessage
  reply: ChatMessage
  speakable: ChatMessage[]
  markdown: string
  turn?: TurnMetrics
  last: boolean
}

export const HELD_TURN: TurnMetrics = {
  first_entry: 0,
  last_entry: 0,
  started_at: '2026-01-01T12:00:00Z',
  ended_at: '2026-01-01T12:00:09Z',
  duration_ms: 9000,
  input_tokens: 120,
  output_tokens: 340,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
}

export type Placement = { day?: string; footer?: TurnGroup }

export function entryOf(key: string): number | undefined {
  const match = /^(\d+)\./.exec(key)
  return match ? Number(match[1]) : undefined
}

export function dayKey(iso: string, timeZone?: string): string | null {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return null
  return new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(at)
}

function turnOf(turns: TurnMetrics[], members: ChatMessage[]): TurnMetrics | undefined {
  for (const m of [...members].reverse()) {
    const entry = entryOf(m.key)
    if (entry === undefined) continue
    const turn = turns.find((t) => t.first_entry <= entry && entry <= t.last_entry)
    if (turn) return turn
  }
  return undefined
}

type Draft = { members: ChatMessage[]; user?: ChatMessage }

function drafts(messages: ChatMessage[]): Draft[] {
  const out: Draft[] = []
  for (const m of messages) {
    if (m.role === 'note') continue
    if (m.role === 'user') {
      out.push({ members: [m], user: m })
      continue
    }
    if (out.length === 0) out.push({ members: [] })
    out[out.length - 1].members.push(m)
  }
  return out
}

export function placeTurns(
  messages: ChatMessage[],
  turns: TurnMetrics[],
  running: boolean,
  timeZone?: string,
): Map<string, Placement> {
  const placed = new Map<string, Placement>()
  const all = drafts(messages)
  let shown: string | null = null
  all.forEach((draft, n) => {
    const replies = draft.members.filter((m) => m.role === 'assistant')
    const turn = turnOf(turns, draft.members)
    const start = draft.members.find((m) => m.at)?.at ?? turn?.started_at ?? turn?.ended_at
    const day = start ? dayKey(start, timeZone) : null
    const first = draft.members[0]
    if (first && start && day && day !== shown) {
      shown = day
      placed.set(first.key, { day: start })
    }
    const reply = replies.at(-1)
    const last = n === all.length - 1
    if (!reply || reply.pending || (last && running)) return
    const group: TurnGroup = {
      reply,
      markdown: replies
        .map((m) => m.text)
        .filter(Boolean)
        .join('\n\n'),
      speakable: replies.filter((m) => m.text && entryOf(m.key) !== undefined),
      last,
    }
    if (draft.user) group.user = draft.user
    const final = turnOf(turns, [reply])
    if (final) group.turn = final
    placed.set(reply.key, { ...placed.get(reply.key), footer: group })
  })
  return placed
}
