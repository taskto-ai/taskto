import { chmodSync, rmSync } from 'node:fs'
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http'
import { connect } from 'node:net'
import { format } from 'node:util'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage } from '@earendil-works/pi-ai/providers/faux'
import {
  AgentDoc,
  ConversationBusy,
  type ConversationId,
  type Cursor,
  createRegistry,
  type EntryId,
  Harness,
  InboxDoc,
  LiveDoc,
  ProviderDoc,
  type SubmissionId,
  type Tx,
} from '@earendil-works/pi-durable'
import { abortSubmission } from './abort.js'
import { AdmissionProofs } from './admission.js'
import { Agent, MAX_AGENT_BYTES, validAgent } from './agent.js'
import { isAccountHandle } from './cli.js'
import { CliTurns } from './cli-outcome.js'
import { computerCompaction, fitTools, giveToolsBack, reachComputers, rememberSession } from './computer-model.js'
import {
  ContinueAttempts,
  ContinuePin,
  continueDraft,
  continueLimitedCLI,
  latestReplyEntryId,
  pinHolds,
  reopenEndedCLI,
  validAttemptId,
  withAttempt,
} from './continue.js'
import { type Effort, replyRuns, validEffort, writeEffort } from './effort.js'
import { excerptOf } from './excerpt.js'
import { installExtensions } from './extensions.js'
import { ImagesError, MAX_SUBMIT_BODY, parseImages, userContent, withoutImageData } from './images.js'
import { InputError, type NoteInput, noteEntry, parseNote, type TasktoInputEntry, validInputEntry } from './input.js'
import { Language, validLanguage } from './language.js'
import { Lifecycle } from './lifecycle.js'
import { writeMemory } from './memory.js'
import { ConfigError, hasModel, installProviders, loadProviders, type ModelRef, redact } from './providers.js'
import { purgeInFlight, purgeOnce, startCheckpointer, WalBusyError } from './purge.js'
import { ModelRevision, modelRevision, pastDeadline, writeModel } from './revision.js'
import { answeredOutcome, settledRuns } from './runs.js'
import { Skills, validSkills } from './skills.js'
import { speakerContent } from './speaker.js'
import { compactOnce, openHarnessStorage, recordFresh } from './storage.js'
import { ToolAccess, validCapability } from './taskto-tools.js'
import { testHooks } from './test-hooks.js'
import { Today, validToday } from './today.js'
import type { ToolClass } from './tool-class.js'
import { validDeniedClasses, validOfferedTools, writeOfferedTools, writeToolPolicy } from './tool-policy.js'

for (const level of ['error', 'warn', 'log', 'info', 'debug'] as const) {
  const write = console[level].bind(console)
  console[level] = (...args: unknown[]) => write(redact(format(...args)))
}

const socketPath = process.env.TASKTO_AGENT_SOCKET
const dbPath = process.env.TASKTO_AGENT_DB
if (!socketPath || !dbPath) {
  console.error('TASKTO_AGENT_SOCKET and TASKTO_AGENT_DB are required')
  process.exit(2)
}

const taken = await new Promise<boolean>((resolve) => {
  const probe = connect(socketPath)
  probe.once('connect', () => {
    probe.destroy()
    resolve(true)
  })
  probe.once('error', () => resolve(false))
})
if (taken) {
  console.error(`another agent runtime is already listening on ${socketPath}`)
  process.exit(1)
}

const context = BACKGROUND_CONTEXT
const models = createModels()
const providersFile = process.env.TASKTO_AGENT_PROVIDERS
let catalog: ReturnType<typeof installProviders>
try {
  catalog = installProviders(models, loadProviders(providersFile))
} catch (error) {
  if (!(error instanceof ConfigError)) throw error
  console.error(`invalid providers config: ${error.message}`)
  process.exit(2)
}
const registry = createRegistry()
installExtensions(registry, {
  spikeTools: testHooks.spikeTools,
  toolsSocket: process.env.TASKTO_AGENT_TOOLS_SOCKET,
  browser: process.env.TASKTO_AGENT_BROWSER === 'true',
  messagesOf: async (id) => {
    const conv = await harness.conversation(id as ConversationId, context)
    return conv ? await conv.context(context) : { messages: [], entries: [], contributions: [] }
  },
})

const compaction = compactOnce(dbPath as string)
if (compaction === 'compacted') console.error('agent.db compacted once, so content deleted before is gone from it')
const storage = await openHarnessStorage(dbPath as string)
const harness = await Harness.open(
  storage,
  {
    models,
    registry,
    identity: { attribution: null },
    settings: () => ({ compaction: computerCompaction() }),
    onReport: (report) => console.error(`report: ${report.kind}`, report.error ?? ''),
  },
  context,
)
const toolsSocket = process.env.TASKTO_AGENT_TOOLS_SOCKET
if (toolsSocket) {
  reachComputers({
    socketPath: toolsSocket,
    capability: async (id) => (await harness.snapshot(ToolAccess, id, context))?.capability,
  })
}
if (compaction === 'fresh') recordFresh(dbPath as string)
harness.resume()
startCheckpointer(dbPath as string)
void harness.closed.then((end) => {
  if (end.kind === 'failed') {
    console.error('harness failed; exiting for a restart', end.error)
    process.exit(1)
  }
})

class HttpError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly reason?:
      | 'unknown_model'
      | 'no_model'
      | 'busy'
      | 'moved'
      | 'queued'
      | 'model_changed'
      | 'too_late'
      | 'unknown_attempt',
  ) {
    super(message)
  }
}

const MAX_BODY = 1 << 20

const walBusyMs = () => testHooks.walBusyMs?.() ?? 15_000

async function readJson(req: IncomingMessage, limit = MAX_BODY): Promise<Record<string, unknown>> {
  const chunks: Buffer[] = []
  let size = 0
  for await (const chunk of req) {
    size += (chunk as Buffer).length
    if (size > limit) throw new HttpError(413, 'body too large')
    chunks.push(chunk as Buffer)
  }
  if (!size) return {}
  let parsed: unknown
  try {
    parsed = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(Buffer.concat(chunks)))
  } catch {
    throw new HttpError(400, 'invalid JSON body')
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
    throw new HttpError(400, 'body must be a JSON object')
  }
  return parsed as Record<string, unknown>
}

function send(res: ServerResponse, status: number, body: unknown): void {
  res.writeHead(status, { 'Content-Type': 'application/json' })
  res.end(redact(withoutImageData(JSON.stringify(body))))
}

function modelRef(value: unknown): ModelRef {
  const ref = value as Partial<ModelRef> | null
  if (typeof ref !== 'object' || ref === null || typeof ref.provider !== 'string' || typeof ref.modelId !== 'string') {
    throw new HttpError(400, 'model must be { provider, modelId }')
  }
  const model = { provider: ref.provider, modelId: ref.modelId }
  if (!hasModel(catalog, model)) throw new HttpError(400, 'unknown model', 'unknown_model')
  return model
}

function accountOf(value: unknown): string | undefined {
  const account = (value as { account?: unknown } | undefined)?.account
  if (account === undefined) return
  if (typeof account !== 'string' || !isAccountHandle(account)) throw new HttpError(400, 'invalid account')
  return account
}

function expectedRevision(value: unknown): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) {
    throw new HttpError(400, 'expectRevision must be the model revision the caller read')
  }
  return value
}

function admitBy(value: unknown): number | undefined {
  if (value === undefined) return undefined
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 1) {
    throw new HttpError(400, 'admitBy must be a time in milliseconds')
  }
  return value
}

function toolPolicyOf(body: Record<string, unknown>): { denied?: ToolClass[]; hidden: string[]; memory?: boolean } {
  const { deniedClasses: denied, hiddenTools: hidden, memory } = body
  if (denied != null && !validDeniedClasses(denied)) {
    throw new HttpError(400, 'deniedClasses must be a list of distinct tool class names')
  }
  if (hidden != null && (!validOfferedTools(hidden) || denied == null)) {
    throw new HttpError(400, 'hiddenTools must be a list of distinct tool names, sent with deniedClasses')
  }
  if (memory !== undefined && typeof memory !== 'boolean') throw new HttpError(400, 'memory must be true or false')
  return { denied: denied ?? undefined, hidden: hidden ?? [], memory }
}

async function requireRevision(tx: Tx, conversationId: ConversationId, expected: number) {
  if ((await modelRevision(tx, conversationId)) !== expected) {
    throw new HttpError(409, 'the conversation is on another model', 'model_changed')
  }
}

function requireInTime(by: number | undefined) {
  if (pastDeadline(by)) throw new HttpError(503, 'the time to admit this request has passed', 'too_late')
}

function parseId(segment: string): number {
  const id = /^\d+$/.test(segment) ? Number(segment) : NaN
  if (!Number.isSafeInteger(id)) throw new HttpError(400, 'invalid id')
  return id
}

async function conversation(segment: string) {
  const id = parseId(segment) as ConversationId
  const found = await harness.conversation(id, context)
  if (!found || (await harness.snapshot(Lifecycle, id, context))?.retiredAt != null) {
    throw new HttpError(404, 'unknown conversation')
  }
  return found
}

async function listConversations() {
  const out: { id: number; createdAt: number; retired: boolean }[] = []
  let cursor: Cursor | undefined
  do {
    const page = await harness.commit((tx) => tx.scanConversations({}, 500, cursor), context)
    for (const record of page.items) {
      if (record.owner) continue
      const life = await harness.snapshot(Lifecycle, record.id, context)
      out.push({ id: record.id, createdAt: life?.createdAt ?? 0, retired: life?.retiredAt != null })
    }
    cursor = page.next
  } while (cursor)
  return out
}

function createRequestId(value: unknown): string | undefined {
  if (value === undefined) return undefined
  if (typeof value !== 'string' || !/^[\x20-\x7e]{1,200}$/.test(value)) {
    throw new HttpError(400, 'requestId must be 1 to 200 printable ASCII characters')
  }
  return value
}

async function findByRequestId(requestId: string): Promise<number | undefined> {
  let cursor: Cursor | undefined
  do {
    const page = await harness.commit((tx) => tx.scanConversations({}, 500, cursor), context)
    for (const record of page.items) {
      if (record.owner) continue
      const life = await harness.snapshot(Lifecycle, record.id, context)
      if (life?.requestId === requestId && life.retiredAt == null) return record.id
    }
    cursor = page.next
  } while (cursor)
  return undefined
}

const PAGE_ENTRIES = 50
const MAX_PAGE_ENTRIES = 100

async function entries(id: string, query: URLSearchParams) {
  const conv = await conversation(id)
  const before = query.has('before') ? parseId(query.get('before') ?? '') : undefined
  const limit = query.has('limit') ? parseId(query.get('limit') ?? '') : PAGE_ENTRIES
  if (limit < 1 || limit > MAX_PAGE_ENTRIES) throw new HttpError(400, `limit must be 1 to ${MAX_PAGE_ENTRIES}`)
  if (before === 0) return { entries: [] }
  const page = await conv.entries(
    before === undefined ? {} : { maxEntryId: (before - 1) as EntryId },
    limit + 1,
    undefined,
    context,
  )
  const items = page.items.slice(0, limit).reverse()
  return page.items.length > limit ? { entries: items, before: page.items[limit].id } : { entries: items }
}

async function firstInput(id: string): Promise<string> {
  const conv = await conversation(id)
  const page = await conv.entries({ order: 'ascending' }, 100, undefined, context)
  return excerptOf(page.items)
}

async function writeLine(res: ServerResponse, line: unknown): Promise<void> {
  if (res.destroyed || res.write(`${redact(withoutImageData(JSON.stringify(line)))}\n`)) return
  await new Promise<void>((resolve) => {
    const done = () => {
      res.off('drain', done)
      res.off('close', done)
      res.off('error', done)
      resolve()
    }
    res.once('drain', done)
    res.once('close', done)
    res.once('error', done)
  })
}

async function watch(id: string, req: IncomingMessage, res: ServerResponse): Promise<void> {
  const handle = await (await conversation(id)).watch(context)
  const stop = () => handle.stop().catch((error: unknown) => console.error('watch stop failed', error))
  req.on('close', () => void stop())
  res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
  await writeLine(res, { type: 'value', value: handle.value })
  handle.start(async (call) => {
    if (call.kind !== 'value') return
    try {
      await writeLine(res, { type: 'ops', ops: call.ops })
    } catch (error) {
      console.error('watch write failed', error)
      res.destroy()
      void stop()
    }
  })
  const end = await handle.closed
  if (!res.writableEnded && !res.destroyed) {
    res.end(`${JSON.stringify({ type: 'end', kind: end.kind })}\n`)
  }
}

function queryCount(url: URL, name: string): number {
  const value = Number(url.searchParams.get(name) ?? 0)
  if (!Number.isSafeInteger(value) || value < 0) throw new HttpError(400, `${name} must be a whole number`)
  return value
}

async function route(req: IncomingMessage, res: ServerResponse): Promise<void> {
  const url = new URL(req.url ?? '/', 'http://agent')
  const parts = url.pathname.split('/').filter(Boolean)
  const [resource, id = '', action] = parts

  if (req.method === 'GET' && url.pathname === '/healthz') return send(res, 200, { status: 'ok', pid: process.pid })

  if (req.method === 'GET' && url.pathname === '/models') return send(res, 200, catalog)

  if (req.method === 'POST' && url.pathname === '/providers/reload') {
    try {
      catalog = installProviders(models, loadProviders(providersFile), catalog)
    } catch (error) {
      if (!(error instanceof ConfigError)) throw error
      console.error(`providers reload refused: ${error.message}`)
      throw new HttpError(400, `invalid providers config: ${error.message}`)
    }
    console.error(`providers reloaded: ${catalog.providers.length}`)
    return send(res, 200, catalog)
  }

  if (req.method === 'POST' && url.pathname === '/conversation-first-inputs') {
    const body = await readJson(req)
    if (
      !Array.isArray(body.ids) ||
      body.ids.length > 100 ||
      body.ids.some((id) => !Number.isSafeInteger(id) || id < 1)
    ) {
      throw new HttpError(400, 'ids must be a list of up to 100 conversation ids')
    }
    const excerpts: Record<string, string> = {}
    for (let i = 0; i < body.ids.length; i += 8) {
      const found = await Promise.all(
        body.ids.slice(i, i + 8).map(async (id: number) => {
          try {
            return [String(id), await firstInput(String(id))] as const
          } catch {
            return [String(id), ''] as const
          }
        }),
      )
      Object.assign(excerpts, Object.fromEntries(found))
    }
    return send(res, 200, { excerpts })
  }

  if (req.method === 'POST' && url.pathname === '/conversation-copies') {
    const body = await readJson(req, 7 << 20)
    const model = body.model === undefined ? catalog.default : modelRef(body.model)
    if (!Array.isArray(body.history) || body.history.length === 0 || body.history.length > 4096) {
      throw new HttpError(400, 'expected a bounded history')
    }
    let budget = 1 << 20
    const messages = body.history.map((item) => {
      if (
        !item ||
        (item.role !== 'user' && item.role !== 'assistant') ||
        typeof item.text !== 'string' ||
        !item.text.trim()
      ) {
        throw new HttpError(400, 'expected user or assistant text')
      }
      budget -= Buffer.byteLength(item.text)
      if (budget < 0) throw new HttpError(413, 'history too large')
      return item.role === 'user'
        ? { role: 'user' as const, content: String(item.text), timestamp: Date.now() }
        : fauxAssistantMessage(item.text)
    })
    const created = await harness.createConversation(
      {
        ownership: { kind: 'ownerless' },
        ...(model ? { agent: { model } } : {}),
        init: async (tx, id) => {
          const life = await tx.doc(Lifecycle, id)
          life.createdAt = Date.now()
          for (const message of messages) await tx.appendEntry(id, { kind: 'taskto.copy', model: [message] })
        },
      },
      context,
    )
    return send(res, 201, { id: created.id })
  }

  if (req.method === 'POST' && url.pathname === '/conversations') {
    const body = await readJson(req)
    const model = body.model === undefined ? catalog.default : modelRef(body.model)
    const requestId = createRequestId(body.requestId)
    const existing = requestId === undefined ? undefined : await findByRequestId(requestId)
    if (existing !== undefined) return send(res, 200, { id: existing, model })
    const created = await harness.createConversation(
      {
        ownership: { kind: 'ownerless' },
        ...(model ? { agent: { model } } : {}),
        init: async (tx, id) => {
          const life = await tx.doc(Lifecycle, id)
          life.createdAt = Date.now()
          const account = accountOf(body.model)
          if (account) {
            const revision = await tx.doc(ModelRevision, id)
            revision.account = account
          }
          if (requestId !== undefined) life.requestId = requestId
        },
      },
      context,
    )
    return send(res, 201, { id: created.id, model })
  }

  if (req.method === 'GET' && url.pathname === '/conversations') {
    return send(res, 200, { conversations: await listConversations() })
  }

  if (resource === 'conversations' && parts.length === 3) {
    if (req.method === 'POST' && action === 'submit') {
      const body = await readJson(req, MAX_SUBMIT_BODY)
      let entry: TasktoInputEntry | undefined
      if (typeof body.content !== 'string') throw new HttpError(400, 'content must be a string')
      let images: ReturnType<typeof parseImages>
      try {
        images = parseImages(body.images)
      } catch (error) {
        if (error instanceof ImagesError) throw new HttpError(400, error.message)
        throw error
      }
      const content =
        typeof body.speaker === 'string' && !images.length
          ? speakerContent(body.content, body.speaker)
          : userContent(body.content, images)
      const whenBusy = body.whenBusy
      if (whenBusy !== undefined && whenBusy !== 'steer' && whenBusy !== 'followUp' && whenBusy !== 'reject') {
        throw new HttpError(400, 'whenBusy must be steer, followUp or reject')
      }
      if (body.requestId !== undefined && typeof body.requestId !== 'string') {
        throw new HttpError(400, 'requestId must be a string')
      }
      if (body.capability !== undefined && !validCapability(body.capability)) {
        throw new HttpError(400, 'capability must be up to 256 printable ASCII characters')
      }
      if (body.language !== undefined && !validLanguage(body.language)) {
        throw new HttpError(400, 'language must be a BCP 47 tag such as "pt-BR", or ""')
      }
      if (body.today !== undefined && !validToday(body.today)) {
        throw new HttpError(400, 'today must be a date such as "2027-01-31", or ""')
      }
      if (body.agent !== undefined && !validAgent(body.agent)) {
        throw new HttpError(400, `agent must be printable text of at most ${MAX_AGENT_BYTES} bytes`)
      }
      if (body.skills !== undefined && !validSkills(body.skills)) {
        throw new HttpError(400, 'skills must be printable text of at most 8192 bytes')
      }
      if (body.effort !== undefined && !validEffort(body.effort)) {
        throw new HttpError(400, 'effort must be low, medium, high or ""')
      }
      if (body.offeredTools != null && (!validOfferedTools(body.offeredTools) || body.deniedClasses != null)) {
        throw new HttpError(400, 'offeredTools must be a list of distinct tool names, sent without deniedClasses')
      }
      const policy = toolPolicyOf(body)
      if (body.entry !== undefined) {
        if (!validInputEntry(body.entry)) throw new HttpError(400, 'entry must be a bounded taskto.input entry')
        entry = body.entry
      }
      if (
        body.admissionProof !== undefined &&
        (typeof body.admissionProof !== 'string' ||
          !/^[0-9a-f]{64}$/.test(body.admissionProof) ||
          typeof body.requestId !== 'string' ||
          body.requestId.length === 0)
      ) {
        throw new HttpError(400, 'admissionProof requires a requestId and 64 lowercase hexadecimal characters')
      }
      const expected = body.expectRevision === undefined ? undefined : expectedRevision(body.expectRevision)
      const by = admitBy(body.admitBy)
      const conv = await conversation(id)
      const { capability, language, today, agent, skills, effort, offeredTools } = body as {
        capability?: string
        language?: string
        today?: string
        agent?: string
        skills?: string
        effort?: Effort | ''
        offeredTools?: string[] | null
      }
      let submissionId: SubmissionId | undefined
      let session = ''
      let admissionProof: string | undefined
      let replayed = false
      try {
        await conv.commit(async (tx) => {
          if ((await tx.doc(Lifecycle, conv.id)).retiredAt != null) throw new HttpError(404, 'unknown conversation')
          if (expected !== undefined) await requireRevision(tx, conv.id, expected)
          const existing =
            typeof body.requestId === 'string' ? await tx.submissionByRequest(conv.id, body.requestId) : undefined
          replayed = existing !== undefined
          const replyRunning = await replyRuns(tx, conv.id)
          submissionId = await conv.submit(tx, {
            type: 'input',
            content,
            ...(entry !== undefined ? { entry } : {}),
            ...(whenBusy ? { whenBusy } : {}),
            ...(typeof body.requestId === 'string' ? { requestId: body.requestId } : {}),
          })
          const onCli = (await tx.doc(AgentDoc, conv.id)).model?.provider.startsWith('cli-') === true
          const unattended = body.unattended === true
          if (!existing && (onCli || unattended)) {
            const turns = await tx.doc(CliTurns, conv.id)
            turns.bySubmission[String(submissionId)] = { ...(onCli ? { outcome: 'failed' } : {}), unattended }
          }
          if (typeof body.requestId === 'string') {
            const proofs = await tx.doc(AdmissionProofs, conv.id)
            if (existing === undefined && typeof body.admissionProof === 'string') {
              proofs.bySubmission[String(submissionId)] = body.admissionProof
            }
            admissionProof = proofs.bySubmission[String(submissionId)]
          }
          if (capability !== undefined) {
            const access = await tx.doc(ToolAccess, conv.id)
            if (access.capability !== capability) access.capability = capability
          }
          if (policy.memory !== undefined) await writeMemory(tx, conv.id, policy.memory)
          if (language !== undefined) {
            const lang = await tx.doc(Language, conv.id)
            if (lang.tag !== language) lang.tag = language
          }
          if (!existing && today !== undefined) {
            const doc = await tx.doc(Today, conv.id)
            if (doc.date !== today) doc.date = today
          }
          if (agent !== undefined) {
            const doc = await tx.doc(Agent, conv.id)
            if (doc.guidance !== agent) doc.guidance = agent
          }
          if (skills !== undefined) {
            const doc = await tx.doc(Skills, conv.id)
            if (doc.index !== skills) doc.index = skills
          }
          if (effort !== undefined) await writeEffort(tx, conv.id, effort, replyRunning)
          session = (await tx.doc(ProviderDoc, conv.id)).sessionId
          await giveToolsBack(tx, conv.id)
          if (policy.denied) await writeToolPolicy(tx, conv.id, policy.denied, replyRunning, policy.hidden)
          if (offeredTools != null) await writeOfferedTools(tx, conv.id, offeredTools, replyRunning)
          await fitTools(tx, conv.id)
          requireInTime(by)
        }, context)
      } catch (error) {
        if (error instanceof ConversationBusy) throw new HttpError(409, 'the conversation is busy', 'busy')
        throw error
      }
      rememberSession(session, conv.id)
      return send(res, 202, { submissionId, admissionProof, created: replayed === false })
    }
    if (req.method === 'POST' && action === 'continue') {
      const body = await readJson(req)
      const model = modelRef(body.model)
      const afterEntry = body.afterEntry
      if (typeof afterEntry !== 'number' || !Number.isSafeInteger(afterEntry) || afterEntry < 1) {
        throw new HttpError(400, 'afterEntry must be the id of the last entry')
      }
      if (body.effort !== undefined && !validEffort(body.effort)) {
        throw new HttpError(400, 'effort must be low, medium, high or ""')
      }
      const effort = body.effort
      const policy = toolPolicyOf(body)
      const expected = expectedRevision(body.expectRevision)
      const by = admitBy(body.admitBy)
      const attemptId = body.attemptId
      if (!validAttemptId(attemptId)) throw new HttpError(400, 'attemptId must be 32 lowercase hexadecimal characters')
      const conv = await conversation(id)
      let submissionId: SubmissionId | undefined
      await testHooks.beforeContinueWrite?.()
      try {
        await conv.commit(async (tx) => {
          if ((await tx.doc(Lifecycle, conv.id)).retiredAt != null) throw new HttpError(404, 'unknown conversation')
          await requireRevision(tx, conv.id, expected)
          const pin = await tx.doc(ContinuePin, conv.id)
          if (afterEntry <= pin.consumed || (await latestReplyEntryId(tx, conv.id)) !== afterEntry) {
            throw new HttpError(409, 'the conversation moved on', 'moved')
          }
          if ((await tx.doc(LiveDoc, conv.id)).run !== undefined) {
            throw new HttpError(409, 'the conversation is busy', 'busy')
          }
          if ((await tx.doc(InboxDoc, conv.id)).items.length > 0) {
            throw new HttpError(409, 'messages are queued behind the failed reply', 'queued')
          }
          await testHooks.duringContinueCommit?.()
          if (!hasModel(catalog, model)) throw new HttpError(400, 'unknown model', 'unknown_model')
          if (body.limitSubmission !== undefined) {
            const failed = (await tx.doc(LiveDoc, conv.id)).runFailure
            if (
              model.provider.startsWith('cli-') ||
              failed?.reason !== 'model_error' ||
              failed.inputs.length !== 1 ||
              failed.inputs[0] !== body.limitSubmission
            )
              throw new HttpError(409, 'the failed run changed', 'moved')
          }
          const turn = body.limitTurn
          if (turn !== undefined && typeof turn !== 'string') throw new HttpError(400, 'invalid limit turn')
          const ended = body.endedSubmission
          if (
            ended !== undefined &&
            (typeof ended !== 'number' || !Number.isSafeInteger(ended) || turn !== undefined)
          ) {
            throw new HttpError(400, 'invalid ended submission')
          }
          const toCLI = model.provider.startsWith('cli-')
          const handoff = !toCLI
            ? undefined
            : ended === undefined
              ? await continueLimitedCLI(tx, conv.id, turn, body.limitFresh === true)
              : await reopenEndedCLI(tx, storage, conv.id, ended, context)
          const resumes = turn !== undefined || ended !== undefined
          if (resumes && !handoff) throw new HttpError(409, 'the turn to go on from changed', 'moved')
          if (resumes) pin.resumeAttempt = attemptId
          else delete pin.resumeAttempt
          submissionId = await conv.submit(tx, continueDraft(attemptId, body.automatic === true))
          await handoff?.()
          pin.consumed = afterEntry
          pin.submission = submissionId
          if (body.unattended === true) {
            const turns = await tx.doc(CliTurns, conv.id)
            turns.bySubmission[String(submissionId)] = { outcome: 'failed', unattended: true }
          }
          const attempts = await tx.doc(ContinueAttempts, conv.id)
          attempts.list = withAttempt(attempts.list, {
            id: attemptId,
            submission: submissionId,
            afterEntry,
            at: Date.now(),
          })
          await writeModel(tx, conv.id, model, accountOf(body.model))
          if (policy.memory !== undefined) await writeMemory(tx, conv.id, policy.memory)
          if (policy.denied) {
            await giveToolsBack(tx, conv.id)
            await writeToolPolicy(tx, conv.id, policy.denied, false, policy.hidden)
          }
          await fitTools(tx, conv.id)
          if (effort !== undefined) await writeEffort(tx, conv.id, effort, false)
          requireInTime(by)
          await testHooks.afterAdmitCheck?.()
        }, context)
      } catch (error) {
        if (error instanceof ConversationBusy) throw new HttpError(409, 'the conversation is busy', 'busy')
        throw error
      } finally {
        testHooks.afterContinueWrite?.()
      }
      await testHooks.beforeContinueReply?.()
      return send(res, 202, { submissionId, model: { ...model, account: accountOf(body.model) } })
    }
    if (req.method === 'POST' && action === 'note') {
      let note: NoteInput
      const body = await readJson(req)
      try {
        note = parseNote(body)
      } catch (error) {
        if (error instanceof InputError) throw new HttpError(400, error.message)
        throw error
      }
      const by = admitBy(body.admitBy)
      const conv = await conversation(id)
      let submissionId: SubmissionId | undefined
      let created = false
      await conv.commit(async (tx) => {
        if ((await tx.doc(Lifecycle, conv.id)).retiredAt != null) throw new HttpError(404, 'unknown conversation')
        created = !note.requestId || (await tx.submissionByRequest(conv.id, note.requestId)) === undefined
        submissionId = await conv.submit(tx, {
          type: 'write',
          entry: noteEntry(note),
          ...(note.requestId ? { requestId: note.requestId } : {}),
        })
        requireInTime(by)
      }, context)
      return send(res, 202, { submissionId, created })
    }
    if (req.method === 'POST' && action === 'retire') {
      const found = await conversation(id)
      await found.commit(async (tx) => {
        ;(await tx.doc(Lifecycle, found.id)).retiredAt = Date.now()
      }, context)
      await found.abort(context, { background: true })
      console.error(`conversation ${found.id} retired`)
      res.writeHead(204).end()
      return
    }
    if (req.method === 'POST' && action === 'purge') {
      const num = parseId(id) as ConversationId
      const running = purgeInFlight(dbPath as string, num)
      if (running) {
        console.error(`conversation ${num} purge joins the running one`)
        await running
        res.writeHead(204).end()
        return
      }
      const found = await harness.conversation(num, context)
      if (found) {
        if ((await harness.snapshot(Lifecycle, num, context))?.retiredAt == null) {
          throw new HttpError(409, 'retire the conversation before purging it')
        }
        await found.abort(context, { background: true })
        await purgeOnce({ path: dbPath as string, root: num, timeoutMs: walBusyMs() })
        console.error(`conversation ${num} purged`)
      } else {
        await purgeOnce({ path: dbPath as string, root: num, timeoutMs: walBusyMs() })
      }
      res.writeHead(204).end()
      return
    }
    if (req.method === 'POST' && action === 'abort') {
      await (await conversation(id)).abort(context)
      res.writeHead(204).end()
      return
    }
    if (req.method === 'POST' && action === 'abort-submission') {
      const body = await readJson(req)
      const conv = await conversation(id)
      const target =
        typeof body.submissionId === 'number' && Number.isSafeInteger(body.submissionId) && body.submissionId > 0
          ? { submission: body.submissionId as SubmissionId }
          : typeof body.requestId === 'string' && body.requestId !== ''
            ? { requestId: body.requestId }
            : undefined
      if (!target) throw new HttpError(400, 'submissionId or requestId is required')
      const result = await abortSubmission(harness, conv.id, target, context)
      if (result === 'not_found') throw new HttpError(404, 'unknown submission')
      return send(res, 200, { result })
    }
    if (req.method === 'GET' && action === 'busy') {
      const conv = await conversation(id)
      const busy = await conv.commit(
        async (tx) =>
          (await tx.doc(LiveDoc, conv.id)).run !== undefined || (await tx.doc(InboxDoc, conv.id)).items.length > 0,
        context,
      )
      return send(res, 200, { busy })
    }
    if (req.method === 'POST' && action === 'clear-guidance') {
      const conv = await conversation(id)
      await conv.commit(async (tx) => {
        const doc = await tx.doc(Skills, conv.id)
        if (doc.index !== '') doc.index = ''
        const agent = await tx.doc(Agent, conv.id)
        if (agent.guidance !== '') agent.guidance = ''
      }, context)
      res.writeHead(204).end()
      return
    }
    if (req.method === 'GET' && action === 'entries') return send(res, 200, await entries(id, url.searchParams))
    if (req.method === 'GET' && action === 'watch') return watch(id, req, res)
    if (req.method === 'GET' && action === 'model') {
      const conv = await conversation(id)
      const state = await conv.commit(async (tx) => {
        const model = (await tx.doc(AgentDoc, conv.id)).model
        return {
          model: model && {
            provider: model.provider,
            modelId: model.modelId,
            account: (await tx.doc(ModelRevision, conv.id)).account,
          },
          revision: await modelRevision(tx, conv.id),
        }
      }, context)
      if (!state.model) throw new HttpError(409, 'conversation has no model', 'no_model')
      return send(res, 200, { ...state.model, revision: state.revision })
    }
    if (req.method === 'PUT' && action === 'model') {
      const body = await readJson(req)
      const model = modelRef(body)
      const expected = expectedRevision(body.expectRevision)
      const conv = await conversation(id)
      const admitted = (await harness.snapshot(ContinuePin, conv.id, context))?.submission ?? 0
      await testHooks.beforeModelWrite?.()
      const revision = await conv.commit(async (tx) => {
        if ((await tx.doc(Lifecycle, conv.id)).retiredAt != null) throw new HttpError(404, 'unknown conversation')
        await requireRevision(tx, conv.id, expected)
        const pin = await tx.doc(ContinuePin, conv.id)
        if (pin.submission !== admitted || pinHolds(pin, await tx.doc(LiveDoc, conv.id))) {
          throw new HttpError(409, 'a continued reply keeps its model until it ends', 'busy')
        }
        return writeModel(tx, conv.id, model, accountOf(body))
      }, context)
      return send(res, 200, { ...model, revision })
    }
    if (req.method === 'GET' && action === 'messages') {
      const view = await (await conversation(id)).context(context)
      return send(
        res,
        200,
        view.messages.map((m) => ({
          role: m.role,
          text:
            typeof m.content === 'string'
              ? m.content
              : m.content.map((part) => (part.type === 'text' ? part.text : '')).join(''),
        })),
      )
    }
  }

  if (req.method === 'GET' && resource === 'conversations' && action === 'attempts' && parts.length === 4) {
    if (!validAttemptId(parts[3])) throw new HttpError(400, 'invalid attempt id')
    const conv = await conversation(id)
    const found = await conv.commit(async (tx) => {
      if ((await tx.doc(Lifecycle, conv.id)).retiredAt != null) throw new HttpError(404, 'unknown conversation')
      const kept = (await tx.doc(ContinueAttempts, conv.id)).list.find((entry) => entry.id === parts[3])
      return kept && { submissionId: Number(kept.submission), afterEntry: Number(kept.afterEntry) }
    }, context)
    if (!found) throw new HttpError(404, 'no continue was admitted under this attempt', 'unknown_attempt')
    return send(res, 200, found)
  }

  if (req.method === 'GET' && resource === 'conversations' && action === 'runs' && parts.length === 3) {
    const conv = await conversation(id)
    const query = { after: queryCount(url, 'after'), since: queryCount(url, 'since') }
    return send(res, 200, await settledRuns(storage, (run) => conv.commit(run, context), conv.id, query, context))
  }

  if (req.method === 'GET' && resource === 'submissions' && parts.length === 2) {
    const submission = await harness.submission(parseId(id) as SubmissionId, context)
    if (!submission) throw new HttpError(404, 'unknown submission')
    const { status, answer, conversationId, requestId, reason } = await submission.status(context)
    const outcome =
      status === 'done' || status === 'unanswered' ? await outcomeOf(conversationId, id, answer) : undefined
    const proofs =
      requestId === undefined ? undefined : await harness.snapshot(AdmissionProofs, conversationId, context)
    return send(res, 200, {
      status,
      outcome,
      reason,
      answer,
      conversationId,
      requestId,
      admissionProof: proofs?.bySubmission[String(parseId(id))],
    })
  }

  if (req.method === 'POST' && resource === 'submissions' && action === 'wait' && parts.length === 3) {
    const submission = await harness.submission(parseId(id) as SubmissionId, context)
    if (!submission) throw new HttpError(404, 'unknown submission')
    const settled = await submission.wait(context)
    const outcome = await outcomeOf(settled.conversationId, String(settled.id), settled.answer)
    return send(res, 200, { ...settled, outcome })
  }

  throw new HttpError(404, 'not found')
}

async function outcomeOf(conversation: ConversationId, submission: string, answer: EntryId | undefined) {
  const turns = await harness.snapshot(CliTurns, conversation, context)
  return answeredOutcome(storage, answer, turns?.bySubmission[submission], context)
}

const server = createServer((req, res) => {
  route(req, res).catch((error: unknown) => {
    const status = error instanceof HttpError ? error.status : error instanceof WalBusyError ? 503 : 500
    if (status === 500 || status === 503) console.error(error)
    const reason = error instanceof HttpError ? error.reason : undefined
    const message =
      error instanceof HttpError
        ? error.message
        : error instanceof WalBusyError
          ? 'the purge is not done: a reader holds the database'
          : 'internal error'
    if (!res.headersSent) send(res, status, { error: message, ...(reason ? { reason } : {}) })
    else res.end()
  })
})

rmSync(socketPath, { force: true })
const umask = process.umask(0o177)
server.once('error', (error) => {
  process.umask(umask)
  console.error(`agent runtime cannot listen on ${socketPath}:`, error)
  process.exit(1)
})
server.listen(socketPath, () => {
  process.umask(umask)
  chmodSync(socketPath, 0o600)
  console.error(`agent runtime listening on ${socketPath}`)
})

let stopping = false
const shutdown = async () => {
  if (stopping) return
  stopping = true
  server.close()
  server.closeAllConnections()
  const timeout = new Promise<'timeout'>((resolve) => setTimeout(() => resolve('timeout'), 10_000).unref())
  const closed = await Promise.race([harness.close(context).then(() => 'closed' as const), timeout])
  if (closed === 'timeout') console.error('harness did not close within 10 s; exiting anyway')
  process.exit(closed === 'closed' ? 0 : 1)
}
process.once('SIGTERM', () => void shutdown())
process.once('SIGINT', () => void shutdown())
if (process.env.TASKTO_AGENT_EXIT_ON_EOF === '1') {
  process.stdin.on('data', () => {})
  process.stdin.once('end', () => {
    console.error('stdin closed: the server is gone; shutting down')
    void shutdown()
  })
  process.stdin.once('error', () => void shutdown())
}
