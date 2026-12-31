import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText, fauxToolCall } from '@earendil-works/pi-ai/providers/faux'
import {
  AgentDoc,
  type Conversation,
  type ConversationId,
  createRegistry,
  defineExtension,
  defineTask,
  defineTool,
  type EntryId,
  GenerationTask,
  Harness,
  hook,
  runEndTask,
  type Storage,
} from '@earendil-works/pi-durable'
import { obj } from '@earendil-works/pi-schema'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { CLI_TOOL, type CliDetails, Helps, handOverPlace } from './cli.js'
import type { CliOutcome } from './cli-outcome.js'
import { continueDraft } from './continue.js'
import { answeredOutcome, settledRuns } from './runs.js'
import { openHarnessStorage } from './storage.js'

const context = BACKGROUND_CONTEXT
const HELD = 60

const says = (text: string) => fauxAssistantMessage(fauxText(text))
const fails = (message = 'invalid request') => fauxAssistantMessage([], { stopReason: 'error', errorMessage: message })
const calls = (tool: string, args = {}) => fauxAssistantMessage(fauxToolCall(tool, args), { stopReason: 'toolUse' })
const holds = () => calls('hold')

const SlowEnd = defineTask<Record<string, never>, { phase: 'run' }, null>({
  name: 'test.slow-end',
  version: 1,
  initial: () => ({ phase: 'run' }),
  phases: {
    run: async (_task, runtime, context) => {
      await new Promise((resolve) => setTimeout(resolve, HELD))
      await runtime.commit(
        () => ({ status: 'terminal', outcome: { status: 'completed', result: null } }) as const,
        context,
      )
    },
  },
  abort: (_task, runtime, context) =>
    runtime.commit(() => ({ status: 'terminal', outcome: { status: 'aborted' } }), context),
})

describe('the settled runs of a chat', () => {
  let dir: string
  let harness: Harness
  let conv: Conversation
  let started: () => void
  let storage: Storage
  let helpFails: boolean
  let endsSlowly: boolean
  let cliHolds: boolean
  let cliHandsOver: boolean
  let handed: () => void
  let cliResult: { details?: CliDetails; isError?: boolean }

  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-times-'))
    started = () => {}
    helpFails = false
    endsSlowly = false
    cliHolds = false
    cliHandsOver = false
    handed = () => {}
    cliResult = {}
  })
  afterEach(async () => {
    await harness.close(context)
    rmSync(dir, { recursive: true, force: true })
  })

  const open = async (...responses: ReturnType<typeof says>[]) => {
    const models = createModels()
    for (const name of ['api', 'cli-claude']) {
      const api = fauxProvider({ provider: name, models: [{ id: 'big' }] })
      api.setResponses(responses as never)
      models.setProvider(api.provider)
    }
    const registry = createRegistry()
    registry.install(
      defineExtension({
        name: 'test-hold',
        tasks: [SlowEnd],
        hooks: [
          hook(GenerationTask, {
            afterRun: async () => (endsSlowly ? { tasks: [runEndTask(SlowEnd, {})] } : undefined),
          }),
        ],
        tools: [
          defineTool({
            name: 'browser_help',
            description: 'Hand the browser over',
            parameters: obj({}),
            replay: 'safe',
            execute: async () => ({ output: [{ type: 'text', text: 'asked' }], isError: helpFails }),
          }),
          defineTool({
            name: CLI_TOOL,
            description: 'A coding agent',
            parameters: obj({}),
            replay: 'safe',
            execute: async (_args, api, context) => {
              started()
              if (cliHolds) await new Promise((resolve) => setTimeout(resolve, HELD))
              if (cliHandsOver) {
                await handOverPlace(api, 'x', context)
                handed()
                await new Promise((resolve) => setTimeout(resolve, HELD))
                const handedOver = await handOverPlace(api, 'x', context)
                cliResult = { ...cliResult, details: { ...cliResult.details, handedOver } }
              }
              return { output: [{ type: 'text', text: 'done' }], ...cliResult }
            },
          }),
          defineTool({
            name: 'hold',
            description: 'Take a while',
            parameters: obj({}),
            replay: 'safe',
            execute: async () => {
              started()
              await new Promise((resolve) => setTimeout(resolve, HELD))
              return { output: [{ type: 'text', text: 'held' }] }
            },
          }),
        ],
      }),
    )
    storage = await openHarnessStorage(join(dir, 'agent.db'))
    harness = await Harness.open(storage, { models, registry, identity: { attribution: null } }, context)
    harness.resume()
  }

  const create = async () => {
    const created = await harness.createConversation(
      { ownership: { kind: 'ownerless' }, agent: { model: { provider: 'api', modelId: 'big' } } },
      context,
    )
    const found = await harness.conversation(created.id as ConversationId, context)
    if (!found) throw new Error('the conversation was not created')
    conv = found
  }

  const read = (after = 0, since = 0) =>
    settledRuns(storage, (run) => conv.commit(run, context), conv.id, { after, since }, context)

  const submit = (content: string, author = 7, whenBusy?: 'steer' | 'followUp') =>
    conv.submit(
      { type: 'input', content, whenBusy, requestId: content, entry: { kind: 'taskto.input', data: { v: 1, author } } },
      context,
    )

  const send = async (content: string) => {
    const submission = await submit(content)
    await submission.wait(context)
    await conv.waitForIdle(context)
    return Number(submission.id)
  }

  const whileHeld = () =>
    new Promise<void>((resolve) => {
      started = resolve
    })

  const only = async (after = 0) => {
    const { runs } = await read(after)
    expect(runs).toHaveLength(1)
    return runs[0]
  }

  it('measures an answer over its tool calls, the same after a restart', async () => {
    await open(holds(), says('done'))
    await create()
    const before = Date.now()
    const id = await send('work')
    const found = await read()
    const [run] = found.runs
    expect(run.status).toBe('done')
    expect(run.handedOver).toBeUndefined()
    expect(run.startedAt).toBeGreaterThanOrEqual(before)
    expect(Number(run.endedAt) - Number(run.startedAt)).toBeGreaterThanOrEqual(HELD - 5)
    expect(found.messages).toEqual([{ id, run: run.id, requestId: 'work', author: 7 }])
    expect(found.pending).toBe(false)
    await harness.close(context)
    await open()
    conv = (await harness.conversation(conv.id, context)) as Conversation
    expect(await read()).toEqual(found)
  })

  it('gives only what ended after the last run that was handled', async () => {
    await open(says('one'), fails(), says('three'))
    await create()
    await send('one')
    await send('two')
    await send('three')
    const all = (await read()).runs
    expect(all.map(({ status }) => status)).toEqual(['done', 'unanswered', 'done'])
    for (const [index, { id }] of all.entries()) {
      expect((await read(id)).runs).toEqual(all.slice(index + 1))
      expect((await read(id - 1)).runs).toEqual(all.slice(index))
    }
  })

  it('stops at the message that was sent before the chat was watched', async () => {
    await open(says('one'), says('two'), says('three'))
    await create()
    await send('one')
    await new Promise((resolve) => setTimeout(resolve, 5))
    const second = await send('two')
    await new Promise((resolve) => setTimeout(resolve, 5))
    const since = Date.now()
    await send('three')
    expect((await read(0, since)).messages[0].id).toBe(second)
  })

  it('tells which messages came after the end of a run and which before', async () => {
    for (const goesOn of [true, false]) {
      await open(holds(), goesOn ? says('done') : fails(), says('queued'), says('later'))
      await create()
      const held = whileHeld()
      const first = await submit('first')
      await held
      const queued = await submit('queued', 7, 'followUp')
      await first.wait(context)
      if (goesOn) await queued.wait(context)
      const later = await send('later')
      const { runs, messages } = await read()
      const end = Number(runs[0].end)
      expect(messages.map(({ id }) => id > end)).toEqual([false, false, true])
      expect(later).toBeGreaterThan(end)
      await harness.close(context)
      rmSync(dir, { recursive: true, force: true })
      dir = mkdtempSync(join(tmpdir(), 'taskto-runs-'))
    }
    await open()
  })

  it('waits for the end of a run whose message is already answered', async () => {
    endsSlowly = true
    await open(says('done'))
    await create()
    const submission = await submit('one')
    await submission.wait(context)
    expect(await read()).toMatchObject({ runs: [], pending: true })
    await conv.waitForIdle(context)
    expect((await only()).endedAt).toBeDefined()
    expect((await read()).pending).toBe(false)
  })

  it('gives messages answered together one run, however late the second came', async () => {
    await open(holds(), says('both'))
    await create()
    const held = whileHeld()
    const first = await submit('one')
    await held
    expect(await read()).toMatchObject({ runs: [], pending: true })
    const second = await submit('two', 8, 'steer')
    await first.wait(context)
    await second.wait(context)
    await conv.waitForIdle(context)
    const { runs, messages } = await read()
    expect(runs).toHaveLength(1)
    expect(messages.map(({ run, author }) => [run, author])).toEqual([
      [runs[0].id, 7],
      [runs[0].id, 8],
    ])
  })

  it('knows who wrote a message that still waits its turn', async () => {
    await open(holds(), says('one'), says('two'))
    await create()
    const held = whileHeld()
    await submit('one')
    await held
    const queued = await submit('two', 9, 'followUp')
    expect((await read()).messages.at(-1)).toEqual({
      id: Number(queued.id),
      run: undefined,
      requestId: 'two',
      author: 9,
    })
    await queued.wait(context)
  })

  it('counts the tries of a failing model as one run that ends with the last', async () => {
    await open(fails('rate limit reached'), fails())
    await create()
    await send('work')
    const run = await only()
    expect(Number(run.endedAt) - Number(run.startedAt)).toBeGreaterThan(1500)
  }, 60_000)

  it('reports a stopped run as aborted', async () => {
    await open(holds(), says('never'))
    await create()
    const held = whileHeld()
    await submit('one')
    await held
    await conv.abort(context)
    await conv.waitForIdle(context)
    expect(await only()).toMatchObject({ status: 'unanswered', reason: 'aborted' })
    expect((await read()).pending).toBe(false)
  })

  it('knows which continue the server made by itself', async () => {
    await open(fails(), fails(), says('done'))
    await create()
    await send('work')
    for (const automatic of [true, false]) {
      const before = (await read()).runs.at(-1)
      const continued = await conv.submit(continueDraft('0'.repeat(32), automatic), context)
      await continued.wait(context)
      await conv.waitForIdle(context)
      const run = await only(before?.id)
      const { messages } = await read(before?.id)
      expect(messages.at(-1)).toEqual({
        id: Number(continued.id),
        run: run.id,
        continued: true,
        ...(automatic ? { automatic: true } : {}),
      })
      expect(Number(continued.id)).toBeGreaterThan(Number(before?.end))
    }
  })

  it('knows a message the server wrote in its owner’s name from their own', async () => {
    await open(says('one'), says('two'))
    await create()
    await send('origin:work')
    const byServer = await conv.submit(
      { type: 'input', content: 'x', entry: { kind: 'taskto.input', data: { v: 1, author: 7, by_server: true } } },
      context,
    )
    await byServer.wait(context)
    const { messages } = await read()
    expect(messages.map((message) => message.byServer)).toEqual([undefined, true])
  })

  it('is done with a chat whose failed run left a message in the queue', async () => {
    await open(holds(), fails(), says('both'))
    await create()
    const held = whileHeld()
    const first = await submit('one')
    await held
    const left = await submit('two', 7, 'followUp')
    expect((await read()).pending).toBe(true)
    await first.wait(context)
    await conv.waitForIdle(context)
    expect(await left.status(context)).toMatchObject({ status: 'queued' })
    const found = await read()
    expect(found.runs).toHaveLength(1)
    expect(found.pending).toBe(false)
    const next = await submit('three', 8)
    await next.wait(context)
    await left.wait(context)
  })

  const useCLI = () =>
    conv.commit(async (tx) => {
      const agent = await tx.doc(AgentDoc, conv.id)
      agent.model = { provider: 'cli-claude', modelId: 'big' }
    }, context)

  const useModel = () =>
    conv.commit(async (tx) => {
      const agent = await tx.doc(AgentDoc, conv.id)
      agent.model = { provider: 'api', modelId: 'big' }
    }, context)

  it('takes the outcome of the last coding turn of a run', async () => {
    for (const [second, outcome] of [
      ['ok', 'ok'],
      ['failed', 'failed'],
    ] as const) {
      await open(calls(CLI_TOOL), calls(CLI_TOOL), says('done'))
      await create()
      await useCLI()
      cliResult = { details: { outcome: 'limit' } }
      cliHolds = true
      const held = whileHeld()
      const submission = await submit('work')
      await held
      started = () => {
        cliResult = { details: { outcome: second }, isError: second !== 'ok' }
      }
      await submission.wait(context)
      await conv.waitForIdle(context)
      expect((await only()).outcome).toBe(outcome)
      await harness.close(context)
      rmSync(dir, { recursive: true, force: true })
      dir = mkdtempSync(join(tmpdir(), 'taskto-runs-'))
    }
    await open()
  })

  it('forgets the limit of a coding turn once another model has answered', async () => {
    for (const outcome of ['limit', 'login_required'] as CliOutcome[]) {
      await open(calls(CLI_TOOL), says('done'))
      await create()
      await useCLI()
      cliResult = { details: { outcome } }
      cliHolds = true
      const held = whileHeld()
      const submission = await submit('work')
      await held
      await useModel()
      await submission.wait(context)
      await conv.waitForIdle(context)
      const run = await only()
      expect(run).toMatchObject({ status: 'done' })
      expect(run.outcome).toBeUndefined()
      await harness.close(context)
      rmSync(dir, { recursive: true, force: true })
      dir = mkdtempSync(join(tmpdir(), 'taskto-runs-'))
    }
    await open()
  })

  it('says a submission ended as its answer did, and never forgets unknown effects or an approval nobody gave', async () => {
    const answered = (provider: string) =>
      ({ entry: async () => ({ entry: { model: [{ role: 'assistant', provider }] } }) }) as unknown as Storage
    const answer = 1 as EntryId
    for (const [provider, stored, unattended, outcome] of [
      ['script', 'limit', true, undefined],
      ['script', 'failed', true, undefined],
      ['cli-claude', 'limit', true, 'limit'],
      ['script', 'effects_unknown', true, 'effects_unknown'],
      ['script', 'effects_unknown', false, 'effects_unknown'],
      ['script', 'approval_expired', true, 'approval_expired'],
      ['script', 'approval_expired', false, undefined],
    ] as [string, CliOutcome, boolean, CliOutcome | undefined][]) {
      expect(await answeredOutcome(answered(provider), answer, { outcome: stored, unattended }, context)).toBe(outcome)
    }
    expect(await answeredOutcome(answered('script'), undefined, { outcome: 'limit', unattended: true }, context)).toBe(
      'limit',
    )
  })

  it('takes an older coding turn that failed, with no outcome on record, as failed', async () => {
    await open(calls(CLI_TOOL), says('it broke'), calls(CLI_TOOL), says('fine'))
    await create()
    await useCLI()
    cliResult = { isError: true }
    await send('one')
    cliResult = {}
    await send('two')
    expect((await read()).runs.map(({ outcome }) => outcome)).toEqual(['failed', undefined])
  })

  it('places the hand-over of a coding agent between the messages before and after it', async () => {
    cliHolds = true
    cliHandsOver = true
    await open(calls(CLI_TOOL), says('over to you'), says('two'), says('three'))
    await create()
    await useCLI()
    const held = whileHeld()
    const helped = new Promise<void>((resolve) => {
      handed = resolve
    })
    const first = await submit('one')
    await held
    const before = await submit('two', 7, 'followUp')
    await helped
    const after = await submit('three', 7, 'followUp')
    await first.wait(context)
    await before.wait(context)
    await after.wait(context)
    await conv.waitForIdle(context)
    const place = Number((await read()).runs[0].handedOver)
    expect(Number(first.id)).toBeLessThanOrEqual(place)
    expect(Number(before.id)).toBeLessThanOrEqual(place)
    expect(Number(after.id)).toBeGreaterThan(place)
  })

  it('places a hand-over after a message that was sent earlier in the same run', async () => {
    await open(holds(), calls('browser_help'), says('over to you'), says('two'))
    await create()
    const held = whileHeld()
    const first = await submit('one')
    await held
    const before = await submit('two', 7, 'followUp')
    await first.wait(context)
    await before.wait(context)
    expect(Number(before.id)).toBeLessThan(Number((await read()).runs[0].handedOver))
  })

  it('finds the hand-over in the run that made it, and only one that worked', async () => {
    await open(calls('browser_help'), says('over to you'), says('second'))
    await create()
    const first = await send('one')
    const second = await send('two')
    const { runs } = await read()
    expect(runs[0].handedOver).toBeGreaterThan(first)
    expect(runs[0].handedOver).toBeLessThan(second)
    expect(runs[1].handedOver).toBeUndefined()
    expect((await only(runs[0].id)).handedOver).toBeUndefined()
  })

  it('does not count a hand-over that failed', async () => {
    helpFails = true
    await open(calls('browser_help'), says('it failed'))
    await create()
    await send('one')
    expect((await only()).handedOver).toBeUndefined()
  })

  it('leaves the hand-over of a run that still goes on out of the one before', async () => {
    await open(says('one'), calls('browser_help'), holds(), says('two'))
    await create()
    await send('one')
    const held = whileHeld()
    const second = await submit('two')
    await held
    expect((await only()).handedOver).toBeUndefined()
    await second.wait(context)
  })

  it('sees a coding agent hand over only when its call has worked', async () => {
    const help = { id: 'x', name: 'mcp__taskto__browser_help', input: '{"message":"sign in"}' }
    for (const [status, key] of [
      ['completed', 'x'],
      ['failed', undefined],
    ] as const) {
      const calls: string[] = []
      const helps = new Helps((call) => calls.push(call))
      helps.see({ ...help, status: 'in_progress' })
      helps.see({ id: 'other', name: 'shell', status: 'completed' })
      expect(calls).toEqual([])
      helps.see({ id: 'x', name: help.name, status })
      expect(calls).toEqual(key === undefined ? [] : [key])
    }
    await open(calls(CLI_TOOL), says('one'), calls(CLI_TOOL), says('two'))
    await create()
    await send('one')
    cliHandsOver = true
    const second = await send('two')
    const { runs } = await read()
    expect(runs[0].handedOver).toBeUndefined()
    expect(runs[1].handedOver).toBeGreaterThanOrEqual(second)
  })
})
