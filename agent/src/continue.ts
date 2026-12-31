import type { Context } from '@earendil-works/chord/context'
import {
  type ContextEdit,
  type ConversationId,
  type Cursor,
  defineDoc,
  type EntryId,
  type Storage,
  type SubmissionId,
  type Tx,
} from '@earendil-works/pi-durable'
import type { CliDetails } from './cli.js'
import { NOTE_KIND } from './input.js'

type ContinueState = { consumed: number; submission: number; resumeAttempt?: string }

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

const BY_SERVER = 'automatic:'

export function continueDraft(attempt: string, automatic: boolean) {
  return { type: 'continue' as const, ...(automatic ? { requestId: `${BY_SERVER}${attempt}` } : {}) }
}

export const madeByServer = (requestId: string | undefined): boolean => requestId?.startsWith(BY_SERVER) === true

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

async function latestEntries(tx: Tx, conversation: ConversationId, count: number) {
  let cursor: Cursor | undefined
  const entries = []
  do {
    const page = await tx.scanEntries({ conversationId: conversation, order: 'descending' }, SCAN_PAGE, cursor)
    for (const entry of page.items) {
      if (entry.kind !== NOTE_KIND) entries.push(entry)
      if (entries.length === count) return entries
    }
    cursor = page.next
  } while (cursor !== undefined)
  return entries
}

export async function latestReplyEntryId(tx: Tx, conversation: ConversationId): Promise<EntryId | undefined> {
  return (await latestEntries(tx, conversation, 1))[0]?.id
}

export async function continueLimitedCLI(tx: Tx, conversation: ConversationId, turn?: string, fresh = false) {
  const [failure, entry] = await latestEntries(tx, conversation, 2)
  const reply = failure?.model?.[0]
  const result = entry?.model?.[0]
  if (
    reply?.role !== 'assistant' ||
    reply.stopReason !== 'error' ||
    entry?.model?.length !== 1 ||
    result?.role !== 'toolResult' ||
    result.toolName !== 'cli_turn'
  )
    return
  const details = result.details as CliDetails | undefined
  if (!details?.limited || (turn !== undefined && turn !== details.turn)) return
  const continued: CliDetails = { ...details, continued: true, ...(fresh ? { fresh: true } : {}) }
  return () =>
    tx.appendEntry(conversation, {
      kind: 'taskto.cli-continuation',
      edits: [{ target: entry.id, action: 'replace', messages: [{ ...result, details: continued }] }],
    })
}

type Ended = NonNullable<Awaited<ReturnType<Tx['submission']>>>

const placeOfEnded = (ended: Ended): number | undefined => {
  if (ended.type === 'write' || (ended.status !== 'done' && ended.status !== 'unanswered')) return undefined
  return ended.type === 'continue' ? Number(ended.id) : ended.entry === undefined ? undefined : Number(ended.entry)
}

async function latestTurn(storage: Storage, conversation: ConversationId, context: Context) {
  let cursor: Cursor | undefined
  do {
    const page = await storage.scanSubmissions(
      { conversationId: conversation, order: 'descending' },
      SCAN_PAGE,
      cursor,
      context,
    )
    const turn = page.items.find((submission) => submission.type !== 'write')
    if (turn) return Number(turn.id)
    cursor = page.next
  } while (cursor !== undefined)
}

export async function reopenEndedCLI(
  tx: Tx,
  storage: Storage,
  conversation: ConversationId,
  submission: number,
  context: Context,
) {
  if ((await latestTurn(storage, conversation, context)) !== submission) return
  const ended = await tx.submission(submission as SubmissionId)
  const place = ended && placeOfEnded(ended)
  if (place === undefined) return
  const edits: ContextEdit[] = []
  let cursor: Cursor | undefined
  do {
    const page = await tx.scanEntries({ conversationId: conversation, order: 'descending' }, SCAN_PAGE, cursor)
    for (const entry of page.items) {
      if (Number(entry.id) <= place) return
      const message = entry.model?.[0]
      if (message?.role === 'assistant') edits.push({ target: entry.id, action: 'omit' })
      if (message?.role === 'user') return
      if (message?.role !== 'toolResult') continue
      if (message.toolName !== 'cli_turn' || entry.model?.length !== 1) return
      const reopened: CliDetails = { ...(message.details as CliDetails | undefined), continued: true, reopened: true }
      edits.push({ target: entry.id, action: 'replace', messages: [{ ...message, details: reopened }] })
      return () => tx.appendEntry(conversation, { kind: 'taskto.cli-continuation', edits })
    }
    cursor = page.next
  } while (cursor !== undefined)
}
