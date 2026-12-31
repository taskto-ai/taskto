import type { Context } from '@earendil-works/chord/context'
import {
  type ConversationId,
  type Cursor,
  type EntryId,
  type EntryRecord,
  InboxDoc,
  LiveDoc,
  type Storage,
  type SubmissionRecord,
  type Tx,
} from '@earendil-works/pi-durable'
import { CLI_TOOL, type CliDetails } from './cli.js'
import { type CliOutcome, CliTurns } from './cli-outcome.js'
import { madeByServer } from './continue.js'

export type RunMessage = {
  id: number
  run?: number
  author?: number
  requestId?: string
  byServer?: true
  continued?: true
  automatic?: true
}

export type SettledRun = {
  id: number
  startedAt?: number
  endedAt?: number
  status: 'done' | 'unanswered'
  reason?: string
  outcome?: CliOutcome
  end?: number
  handedOver?: number
}

export type Runs = { runs: SettledRun[]; messages: RunMessage[]; pending: boolean }

export type RunsQuery = { after: number; since: number }

type Commit = <T>(run: (tx: Tx) => Promise<T>) => Promise<T>
type Submission = Exclude<SubmissionRecord, { type: 'write' }>
type Generation = { id: number; live: boolean; completed: boolean; startedAt?: number; endedAt?: number }
type Trigger = { submission: Submission; place?: number; run?: number }

const GENERATION = 'pi.generation'
const SCAN_PAGE = 50

const placeOf = (submission: Submission): number | undefined => {
  if (submission.type === 'continue') return Number(submission.id)
  return submission.entry === undefined ? undefined : Number(submission.entry)
}

const startedIdle = (submission: Submission): boolean => {
  const place = placeOf(submission)
  return place !== undefined && place <= Number(submission.id)
}

async function submissionsSince(storage: Storage, conversation: ConversationId, query: RunsQuery, context: Context) {
  const found: Submission[] = []
  let cursor: Cursor | undefined
  do {
    const page = await storage.scanSubmissions(
      { conversationId: conversation, order: 'descending' },
      SCAN_PAGE,
      cursor,
      context,
    )
    for (const submission of page.items) {
      if (submission.type === 'write') continue
      found.push(submission)
      if (!startedIdle(submission)) continue
      if (Number(placeOf(submission)) <= query.after) return found
      if (submission.type === 'continue' || submission.entry === undefined) continue
      const placed = await storage.entry(submission.entry, context)
      const placedAt = placed?.entry.model?.[0]?.timestamp
      if (placedAt !== undefined && placedAt < query.since) return found
    }
    cursor = page.next
  } while (cursor !== undefined)
  return found
}

async function generationsAfter(tx: Tx, conversation: ConversationId, first: number): Promise<Generation[]> {
  const found: Generation[] = []
  let cursor: Cursor | undefined
  do {
    const page = await tx.scanTasks(
      { conversationId: conversation, kind: GENERATION, order: 'descending' },
      SCAN_PAGE,
      cursor,
    )
    for (const task of page.items) {
      if (Number(task.id) < first) return found.reverse()
      found.push({
        id: Number(task.id),
        live: task.state.status !== 'terminal',
        completed: task.state.status === 'terminal' && task.state.outcome.status === 'completed',
        startedAt: task.startedAt,
        endedAt: task.endedAt,
      })
    }
    cursor = page.next
  } while (cursor !== undefined)
  return found.reverse()
}

async function runOf(tx: Tx, { submission, place }: Trigger, generations: Generation[]): Promise<number | undefined> {
  if (submission.status === 'done') {
    const by = submission.answer === undefined ? undefined : (await tx.entry(submission.answer))?.byTaskId
    return by === undefined ? undefined : Number(by)
  }
  if (submission.status !== 'unanswered' || place === undefined) return undefined
  return generations.find((task) => task.id > place && !task.live && !task.completed)?.id
}

function handOverOf(entry: EntryRecord): number | undefined {
  const result = entry.model?.[0]
  if (result?.role !== 'toolResult') return undefined
  if (result.toolName === 'browser_help') return result.isError ? undefined : Number(entry.id)
  return result.toolName === CLI_TOOL ? (result.details as CliDetails | undefined)?.handedOver : undefined
}

function outcomeAfter(entry: EntryRecord, before: CliOutcome | undefined, stored: CliOutcome | undefined) {
  const message = entry.model?.[0]
  if (message?.role === 'assistant') return message.provider.startsWith('cli-') ? before : undefined
  if (message?.role !== 'toolResult' || message.toolName !== CLI_TOOL) return before
  return (message.details as CliDetails | undefined)?.outcome ?? stored ?? (message.isError ? 'failed' : undefined)
}

export async function answeredOutcome(
  storage: Storage,
  answer: EntryId | undefined,
  turn: { outcome?: CliOutcome; unattended: boolean } | undefined,
  context: Context,
): Promise<CliOutcome | undefined> {
  const stored = turn?.outcome
  if (answer === undefined || stored === undefined || stored === 'effects_unknown') return stored
  if (turn?.unattended && stored === 'approval_expired') return stored
  const entry = await storage.entry(answer, context)
  return entry ? outcomeAfter(entry.entry, stored, stored) : stored
}

function groupByRun(triggers: Trigger[]): Map<number, Trigger[]> {
  const groups = new Map<number, Trigger[]>()
  for (const trigger of triggers) {
    if (trigger.run === undefined) continue
    groups.set(trigger.run, [...(groups.get(trigger.run) ?? []), trigger])
  }
  return groups
}

const firstPlace = (triggers: Trigger[]): number =>
  Math.min(...triggers.flatMap(({ place }) => (place === undefined ? [] : [place])))

async function readEntries(
  tx: Tx,
  conversation: ConversationId,
  first: number,
  seen: (entry: EntryRecord) => void,
): Promise<void> {
  let cursor: Cursor | undefined
  do {
    const page = await tx.scanEntries(
      { conversationId: conversation, minEntryId: first as EntryId, order: 'ascending' },
      SCAN_PAGE,
      cursor,
    )
    page.items.forEach(seen)
    cursor = page.next
  } while (cursor !== undefined)
}

async function messagesOf(tx: Tx, conversation: ConversationId, triggers: Trigger[]): Promise<RunMessage[]> {
  const queued = new Map((await tx.doc(InboxDoc, conversation)).items.map((item) => [Number(item.id), item.entry]))
  const messages: RunMessage[] = []
  for (const { submission, run } of triggers) {
    const id = Number(submission.id)
    if (submission.type === 'continue') {
      messages.push({ id, run, continued: true, ...(madeByServer(submission.requestId) ? { automatic: true } : {}) })
      continue
    }
    const entry = submission.entry === undefined ? queued.get(id) : await tx.entry(submission.entry)
    const data = entry?.data as { author?: unknown; by_server?: unknown } | null | undefined
    messages.push({
      id,
      run,
      requestId: submission.requestId,
      author: typeof data?.author === 'number' ? data.author : undefined,
      ...(data?.by_server === true ? { byServer: true } : {}),
    })
  }
  return messages
}

export async function settledRuns(
  storage: Storage,
  commit: Commit,
  conversation: ConversationId,
  query: RunsQuery,
  context: Context,
): Promise<Runs> {
  const submissions = (await submissionsSince(storage, conversation, query, context)).reverse()
  if (submissions.length === 0) return { runs: [], messages: [], pending: false }
  return commit(async (tx) => {
    const triggers: Trigger[] = submissions.map((submission) => ({ submission, place: placeOf(submission) }))
    const first = firstPlace(triggers)
    const generations = Number.isFinite(first) ? await generationsAfter(tx, conversation, first) : []
    for (const trigger of triggers) trigger.run = await runOf(tx, trigger, generations)
    const groups = groupByRun(triggers)
    const settled = [...groups]
      .filter(([id]) => id > query.after && generations.some((task) => task.id === id && !task.live))
      .sort(([a], [b]) => a - b)
    const outcomes = (await tx.doc(CliTurns, conversation)).bySubmission
    const starts = [...groups.values(), triggers.filter(({ submission }) => submission.status === 'placed')]
      .map(firstPlace)
      .filter(Number.isFinite)
      .sort((a, b) => a - b)
    const runs = settled.map(([id, group]): SettledRun => {
      const last = group[group.length - 1].submission
      const begin = firstPlace(group)
      return {
        id,
        startedAt: generations.find((task) => task.id > begin)?.startedAt,
        endedAt: generations.find((task) => task.id === id)?.endedAt,
        status: last.status === 'done' ? 'done' : 'unanswered',
        reason: last.reason,
        end: last.answer === undefined ? undefined : Number(last.answer),
      }
    })
    if (settled.length > 0) {
      const byStart = new Map(settled.map(([, group], index) => [firstPlace(group), runs[index]]))
      const stored = new Map(
        settled.map(([id, group]) => [
          id,
          group.map(({ submission }) => outcomes[String(submission.id)]?.outcome).findLast(Boolean),
        ]),
      )
      await readEntries(tx, conversation, Math.min(...byStart.keys()), (entry) => {
        const run = byStart.get(starts.findLast((start) => start <= Number(entry.id)) ?? -1)
        if (!run) return
        run.handedOver = handOverOf(entry) ?? run.handedOver
        run.outcome = outcomeAfter(entry, run.outcome, stored.get(run.id))
        if (run.status !== 'done' && Number(entry.byTaskId) === run.id) run.end = Number(entry.id)
      })
    }
    for (const run of runs) {
      if (run.end !== undefined) continue
      const next = submissions.find((submission) => startedIdle(submission) && Number(placeOf(submission)) > run.id)
      if (next) run.end = Number(next.id) - 1
    }
    return {
      runs,
      messages: await messagesOf(tx, conversation, triggers),
      pending: (await tx.doc(LiveDoc, conversation)).run !== undefined || generations.some((task) => task.live),
    }
  })
}
