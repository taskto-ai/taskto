import type { LabelHue } from '../ui/Label'

export const CURSOR_IDLE_MS = 5000
export const CURSOR_EVERY_MS = 100

export type Member = { user: number; name: string; color: LabelHue }
export type Cursor = { user: number; x: number; y: number; at: number }
export type PresenceState = { members: Member[]; cursors: Cursor[]; arriving?: Member[] }
export type PresenceEvent = { type: string; data?: unknown }

export const EMPTY_PRESENCE: PresenceState = { members: [], cursors: [] }

const HUES: readonly string[] = ['amber', 'blue', 'green', 'pink', 'teal', 'violet']

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null

function memberOf(v: unknown): Member | null {
  if (!isRecord(v) || typeof v.user !== 'number' || typeof v.name !== 'string') return null
  if (typeof v.color !== 'string' || !HUES.includes(v.color)) return null
  return { user: v.user, name: v.name, color: v.color as LabelHue }
}

const withMember = (members: Member[], member: Member) => [...members.filter((m) => m.user !== member.user), member]

export function reduce(state: PresenceState, event: PresenceEvent, me: number, now: number): PresenceState {
  const data = event.data
  switch (event.type) {
    case 'presence': {
      const list = isRecord(data) && Array.isArray(data.members) ? data.members : []
      const part = list.map(memberOf).filter((m): m is Member => m !== null)
      if (isRecord(data) && data.last === false) return { ...state, arriving: [...(state.arriving ?? []), ...part] }
      const members = [...(state.arriving ?? []), ...part]
      return { members, cursors: state.cursors.filter((c) => members.some((m) => m.user === c.user)) }
    }
    case 'join': {
      const member = memberOf(data)
      return member ? { ...state, members: withMember(state.members, member) } : state
    }
    case 'leave': {
      const user = isRecord(data) ? data.user : undefined
      return {
        members: state.members.filter((m) => m.user !== user),
        cursors: state.cursors.filter((c) => c.user !== user),
      }
    }
    case 'cursor': {
      if (!isRecord(data) || typeof data.user !== 'number' || typeof data.x !== 'number' || typeof data.y !== 'number')
        return state
      const { user, x, y } = data
      if (user === me || !state.members.some((m) => m.user === user)) return state
      return { ...state, cursors: [...state.cursors.filter((c) => c.user !== user), { user, x, y, at: now }] }
    }
    case 'resync':
      return EMPTY_PRESENCE
    default:
      return state
  }
}

export const isIdle = (cursor: Cursor, now: number) => now - cursor.at >= CURSOR_IDLE_MS
