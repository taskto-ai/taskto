import { type ConversationId, type Cursor, defineDoc, type EntryId, type Tx } from '@earendil-works/pi-durable'
import { NOTE_KIND } from './input.js'

type ContinueState = { consumed: number; submission: number }

export const ContinuePin = defineDoc<ContinueState>({
  kind: 'taskto.continue-pin',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'initial',
  initial: () => ({ consumed: 0, submission: 0 }),
  checkpointWhen: () => true,
})

type Attempt = { id: string; submission: number; afterEntry: number; at: number }

export const ContinueAttempts = defineDoc<{ list: Attempt[] }>({
  kind: 'taskto.continue-attempts',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'initial',
  initial: () => ({ list: [] }),
  checkpointWhen: () => true,
})

export const ATTEMPT_KEPT_MS = 24 * 60 * 60 * 1000

export function withAttempt(list: readonly Attempt[], attempt: Attempt): Attempt[] {
  return [...list.filter((kept) => attempt.at - kept.at < ATTEMPT_KEPT_MS && kept.id !== attempt.id), attempt]
}

export function validAttemptId(value: unknown): value is string {
  return typeof value === 'string' && /^[0-9a-f]{32}$/.test(value)
}

export function pinHolds(pin: ContinueState | undefined, live: { run?: { inputs: readonly number[] } } | undefined) {
  return (
    pin !== undefined && pin.submission !== 0 && live?.run?.inputs.some((id) => Number(id) === pin.submission) === true
  )
}

const SCAN_PAGE = 50

export async function latestReplyEntryId(tx: Tx, conversation: ConversationId): Promise<EntryId | undefined> {
  let cursor: Cursor | undefined
  do {
    const page = await tx.scanEntries({ conversationId: conversation, order: 'descending' }, SCAN_PAGE, cursor)
    const found = page.items.find((entry) => entry.kind !== NOTE_KIND)
    if (found) return found.id
    cursor = page.next
  } while (cursor !== undefined)
  return undefined
}
