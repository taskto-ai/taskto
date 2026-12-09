// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import ptBR from '../i18n/locales/pt-BR.json'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ContextMeter, contextTokens, contextWindowOf, engineOfLastTurn } from './ContextMeter'
import { ConversationView } from './ConversationView'
import type { ChatMessage, TurnMetrics } from './transcript'

const base = (id = 7) => `/api/workspaces/1/conversations/${id}`
const conversation = (id = 7, role = 'owner') => ({
  id,
  workspace_id: 1,
  title: 'Talk',
  role,
  owner: { id: 1, name: 'Ana' },
})
const providers = {
  providers: [
    {
      provider: 'script',
      name: 'Script',
      scope: 'instance',
      models: [
        { id: 'big', name: 'Big', context_window: 200_000 },
        { id: 'small', name: 'Small', context_window: 50_000 },
        { id: 'unknown', name: 'Unknown' },
      ],
    },
    {
      provider: 'cli-codex',
      name: 'Codex',
      scope: 'cli',
      models: [{ id: 'default', name: 'its default', context_window: 400_000 }],
    },
    {
      provider: 'cli-opencode',
      name: 'OpenCode',
      scope: 'cli',
      models: [{ id: 'default', name: 'its default', context_window: 400_000 }],
    },
  ],
}
const turn = (input: number, cacheRead = 0, cacheWrite = 0, extra: Partial<TurnMetrics> = {}): TurnMetrics => ({
  first_entry: 1,
  last_entry: 2,
  input_tokens: input * 3,
  output_tokens: 10,
  cache_read_tokens: cacheRead * 3,
  cache_write_tokens: cacheWrite * 3,
  last_call: { input_tokens: input, cache_read_tokens: cacheRead, cache_write_tokens: cacheWrite },
  ...extra,
})
const user = (id: number) => ({
  id,
  kind: 'taskto.input',
  data: { text: 'Hi' },
  model: [{ role: 'user', content: [{ type: 'text', text: 'Hi' }] }],
})
const reply = (id: number, cli?: string) => ({
  id,
  kind: 'pi.assistant',
  model: [
    {
      role: 'assistant',
      content: cli
        ? [{ type: 'toolCall', id: `call-${id}`, name: 'cli_turn', arguments: { cli, model: 'default' } }]
        : [{ type: 'text', text: 'Hello' }],
    },
  ],
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

type Routes = Parameters<typeof fakeFetch>[0]

function setup(
  current: { provider: string; model_id: string },
  turns: TurnMetrics[],
  extra: Routes = {},
  role = 'owner',
  id = 7,
) {
  const calls = fakeFetch({
    [`GET ${base(id)}`]: { body: conversation(id, role) },
    'GET /api/workspaces/1/models': { body: providers },
    [`GET ${base(id)}/model`]: { body: current },
    [`PUT ${base(id)}/model`]: (call) => ({ body: call.body }),
    [`GET ${base(id)}/entries`]: { body: { entries: [], turns } },
    'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
    [`GET ${base(id)}/cli-permissions`]: { body: { requests: [] } },
    ...extra,
  })
  const streams = fakeStreams()
  const props = { workspace: 1, backHref: '/', onChanged: () => {}, streams: streams.factory }
  const rendered = render(<ConversationView {...props} id={id} />)
  return { calls, streams, props, ...rendered }
}

const meter = () =>
  waitFor(() => {
    const control = document.querySelector<HTMLElement>('.ui-chat-context')
    expect(control).not.toBeNull()
    return control!
  })
const noMeter = () => document.querySelector('.ui-chat-context')
const tip = () => document.querySelector('.ui-chat-context-popover')?.textContent
const entriesReads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path.endsWith('/entries')).length
const snapshot = (source: ReturnType<typeof fakeStreams>['sources'][number], entries: unknown[], running = false) =>
  act(() => source.send({ type: 'value', value: { entries, docs: running ? { 'pi.live': { run: {} } } : {} } }))
const opened = async (streams: ReturnType<typeof fakeStreams>, cli?: string) => {
  await waitFor(() => expect(streams.sources).toHaveLength(1))
  await snapshot(streams.sources[0], [user(1), reply(2, cli)])
}
const pick = async (name: string) => {
  fireEvent.click(await screen.findByRole('button', { name: /^Model:/ }))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: new RegExp(`^${name}`) }))
}

test('with no finished turn there is no meter', async () => {
  const { calls, streams } = setup({ provider: 'script', model_id: 'big' }, [])
  await opened(streams)
  await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(entriesReads(calls)).toBeGreaterThan(0))
  expect(noMeter()).toBeNull()
})

test('a half full context shows half the ring, the figures and what came from the cache', async () => {
  const { streams } = setup({ provider: 'script', model_id: 'big' }, [turn(40_000, 50_000, 10_000)])
  await opened(streams)
  const gauge = await meter()
  expect(gauge.getAttribute('aria-label')).toBe('Context used: 50%')
  expect(gauge.textContent).toBe('Context used: 50%')
  expect(gauge.hasAttribute('data-nearly-full')).toBe(false)
  expect(tip()).toBe(
    'After the last turn: 100,000 of 200,000 tokens (50%).Tokens are pieces of text. The engine decides what happens as its context fills; you can start a new conversation.',
  )
  expect(document.querySelector('.ui-chat-context-fill')?.getAttribute('stroke-dasharray')).toBe('50 100')
})

test('a turn of three model calls shows the last call’s figure, not the sum of the calls', async () => {
  const calls = turn(10_000, 20_000, 0, {
    input_tokens: 30_000,
    cache_read_tokens: 60_000,
    last_call: { input_tokens: 10_000, cache_read_tokens: 40_000, cache_write_tokens: 0 },
  })
  const { streams } = setup({ provider: 'script', model_id: 'big' }, [calls])
  await opened(streams)
  const gauge = await meter()
  expect(gauge.textContent).toBe('Context used: 25%')
  expect(gauge.hasAttribute('data-nearly-full')).toBe(false)
  expect(tip()).toBe(
    'After the last turn: 50,000 of 200,000 tokens (25%).Tokens are pieces of text. The engine decides what happens as its context fills; you can start a new conversation.',
  )
})

test('a turn with no last call figure has no meter, whatever its totals', async () => {
  const { last_call: _, ...totalsOnly } = turn(40_000, 50_000, 10_000)
  const { calls, streams } = setup({ provider: 'script', model_id: 'big' }, [totalsOnly])
  await opened(streams)
  await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(entriesReads(calls)).toBeGreaterThan(0))
  await new Promise((r) => setTimeout(r, 20))
  expect(noMeter()).toBeNull()
})

test('a nearly full context is marked, and one past the window stops at the window', async () => {
  const first = setup({ provider: 'script', model_id: 'big' }, [turn(190_000)])
  await opened(first.streams)
  const gauge = await meter()
  expect(gauge.textContent).toBe('Context used: 95%')
  expect(gauge.hasAttribute('data-nearly-full')).toBe(true)
  cleanup()
  const second = setup({ provider: 'script', model_id: 'big' }, [turn(500_000, 100_000)])
  await opened(second.streams)
  expect((await meter()).textContent).toBe('Context used: 100%')
  expect(tip()).toContain('200,000 of 200,000 tokens')
})

test('a model whose window is not known has no meter', async () => {
  const { calls, streams } = setup({ provider: 'script', model_id: 'unknown' }, [turn(40_000)])
  await opened(streams)
  await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(entriesReads(calls)).toBeGreaterThan(0))
  expect(noMeter()).toBeNull()
})

test('after a model switch the meter uses the new model’s window, never the old one', async () => {
  const { streams } = setup({ provider: 'script', model_id: 'big' }, [turn(40_000)])
  await opened(streams)
  expect((await meter()).textContent).toBe('Context used: 20%')
  await pick('Small')
  await waitFor(() => expect(noMeter()?.textContent).toBe('Context used: 80%'))
  expect(tip()).toContain('of 50,000 tokens')
  expect(tip()).not.toContain('200,000')
  await pick('Unknown')
  await waitFor(() => expect(noMeter()).toBeNull())
})

test('the same counts fill the window differently for each engine, and the last turn’s engine decides, not the chosen model’s', async () => {
  const counts = turn(100_000, 60_000, 20_000)
  const codex = { provider: 'cli-codex', model_id: 'default' }
  const first = setup(codex, [counts])
  await opened(first.streams, 'codex')
  expect((await meter()).textContent).toBe('Context used: 25%')
  cleanup()
  const second = setup(codex, [counts])
  await opened(second.streams, 'claude')
  expect((await meter()).textContent).toBe('Context used: 45%')
  cleanup()
  const third = setup(codex, [counts])
  await opened(third.streams)
  expect((await meter()).textContent).toBe('Context used: 45%')
})

test('after switching from Claude Code to Codex the last turn is still counted as Claude Code’s, and back', async () => {
  const counts = turn(100_000, 60_000, 20_000)
  const { streams } = setup({ provider: 'script', model_id: 'big' }, [counts])
  await opened(streams, 'claude')
  expect((await meter()).textContent).toBe('Context used: 90%')
  await pick('Small')
  await waitFor(() => expect(noMeter()?.textContent).toBe('Context used: 100%'))
  cleanup()
  const codex = setup({ provider: 'script', model_id: 'big' }, [counts])
  await opened(codex.streams, 'codex')
  expect((await meter()).textContent).toBe('Context used: 50%')
  await pick('Small')
  await waitFor(() => expect(noMeter()?.textContent).toBe('Context used: 100%'))
  expect(tip()).toContain('50,000 of 50,000 tokens')
})

test('a figure kept from a Claude Code turn is not recounted the Codex way when a Codex turn ends and its read fails', async () => {
  let answer: { status?: number; body: unknown } = { body: { entries: [], turns: [turn(100_000, 80_000)] } }
  const { streams } = setup({ provider: 'cli-codex', model_id: 'default' }, [], {
    [`GET ${base()}/entries`]: () => answer,
  })
  await opened(streams, 'claude')
  expect((await meter()).textContent).toBe('Context used: 45%')
  answer = { status: 500, body: { error: 'down' } }
  await snapshot(streams.sources[0], [user(1), reply(2, 'claude'), user(3), reply(4, 'codex')])
  await new Promise((r) => setTimeout(r, 20))
  expect(noMeter()?.textContent).toBe('Context used: 45%')
})

test('what the tooltip says came from the cache never exceeds what it says is in use', async () => {
  const { streams } = setup({ provider: 'script', model_id: 'small' }, [turn(10_000, 100_000)])
  await opened(streams)
  await meter()
  expect(tip()).toBe(
    'After the last turn: 50,000 of 50,000 tokens (100%).Tokens are pieces of text. The engine decides what happens as its context fills; you can start a new conversation.',
  )
})

test('when the last turn’s engine cannot be told there is no meter', async () => {
  const { calls, streams } = setup({ provider: 'cli-codex', model_id: 'default' }, [turn(40_000)])
  await waitFor(() => expect(streams.sources).toHaveLength(1))
  await snapshot(streams.sources[0], [reply(2, 'claude')])
  await waitFor(() => expect(entriesReads(calls)).toBeGreaterThan(0))
  await new Promise((r) => setTimeout(r, 20))
  expect(noMeter()).toBeNull()
})

test('an engine whose counts are not understood has no meter', async () => {
  const { calls, streams } = setup({ provider: 'cli-opencode', model_id: 'default' }, [turn(40_000)])
  await opened(streams, 'opencode')
  await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(entriesReads(calls)).toBeGreaterThan(0))
  expect(noMeter()).toBeNull()
})

test('the last turn’s engine is told from its own messages, and a turn still running is left out', () => {
  const m = (role: ChatMessage['role'], cli?: ChatMessage['tools'][number]['cli'], pending = false): ChatMessage => ({
    key: `${role}${cli}${pending}`,
    role,
    text: '',
    tools: cli ? [{ id: 'c', key: 'k', name: 'cli_turn', cli }] : [],
    ...(pending ? { pending } : {}),
  })
  expect(engineOfLastTurn([], false)).toBeNull()
  expect(engineOfLastTurn([m('assistant')], false)).toBeNull()
  expect(engineOfLastTurn([m('user'), m('assistant')], false)).toBe('pi')
  expect(engineOfLastTurn([m('user'), m('assistant', 'codex'), m('assistant')], false)).toBe('codex')
  expect(engineOfLastTurn([m('user'), m('assistant', 'codex'), m('user'), m('assistant')], false)).toBe('pi')
  expect(engineOfLastTurn([m('user'), m('assistant', 'codex'), m('user')], false)).toBe('codex')
  expect(engineOfLastTurn([m('user'), m('assistant', 'codex'), m('user'), m('assistant')], true)).toBe('codex')
  expect(engineOfLastTurn([m('user'), m('assistant', 'codex'), m('user'), m('assistant', undefined, true)], true)).toBe(
    'codex',
  )
  expect(engineOfLastTurn([m('user'), m('assistant', 'codex'), m('user'), m('assistant', 'claude')], true)).toBe(
    'codex',
  )
})

test('the fill counts follow the engine and the window is the chosen model’s', () => {
  const call = turn(10, 20, 30).last_call
  expect(contextTokens(call, 'pi')).toBe(60)
  expect(contextTokens(call, 'claude')).toBe(60)
  expect(contextTokens(call, 'codex')).toBe(10)
  expect(contextTokens(call, 'grok')).toBeNull()
  expect(contextTokens(call, 'opencode')).toBeNull()
  expect(contextTokens(call, null)).toBeNull()
  expect(contextTokens(undefined, 'pi')).toBeNull()
  expect(contextWindowOf(providers.providers, { provider: 'script', model_id: 'big' })).toBe(200_000)
  expect(contextWindowOf(providers.providers, { provider: 'script', model_id: 'unknown' })).toBeUndefined()
  expect(contextWindowOf(providers.providers, { provider: 'script', model_id: 'gone' })).toBeUndefined()
  expect(contextWindowOf(providers.providers, undefined)).toBeUndefined()
  expect(contextWindowOf(undefined, { provider: 'script', model_id: 'big' })).toBeUndefined()
})

test('turns are read again when a run ends, not while it runs', async () => {
  let answer = [turn(20_000)]
  const { calls, streams } = setup({ provider: 'script', model_id: 'big' }, [], {
    [`GET ${base()}/entries`]: () => ({ body: { entries: [], turns: answer } }),
  })
  await opened(streams)
  expect((await meter()).textContent).toBe('Context used: 10%')
  await snapshot(streams.sources[0], [user(1), reply(2)], true)
  answer = [turn(100_000)]
  const reads = entriesReads(calls)
  await snapshot(streams.sources[0], [user(1), reply(2), user(3)], true)
  expect(entriesReads(calls)).toBe(reads)
  await snapshot(streams.sources[0], [user(1), reply(2), user(3), reply(4)])
  await waitFor(() => expect(noMeter()?.textContent).toBe('Context used: 50%'))
  expect(entriesReads(calls)).toBeGreaterThan(reads)
})

test('a read that fails keeps the last figure, and a reply that lists no turn does not blank it', async () => {
  let answer: { status?: number; body: unknown } = { body: { entries: [], turns: [turn(100_000)] } }
  const { streams } = setup({ provider: 'script', model_id: 'big' }, [], {
    [`GET ${base()}/entries`]: () => answer,
  })
  await opened(streams)
  expect((await meter()).textContent).toBe('Context used: 50%')
  answer = { status: 500, body: { error: 'down' } }
  await snapshot(streams.sources[0], [user(1), reply(2)])
  answer = { body: { entries: [], turns: [] } }
  await snapshot(streams.sources[0], [user(1), reply(2), user(3), reply(4)])
  await new Promise((r) => setTimeout(r, 20))
  expect(noMeter()?.textContent).toBe('Context used: 50%')
})

const direct = (id: number, turns: TurnMetrics[], over: Partial<Parameters<typeof ContextMeter>[0]> = {}) => (
  <ContextMeter base={base(id)} turns={turns} engine="pi" window={200_000} {...over} />
)

const held = () => {
  let release!: () => void
  const wait = new Promise<void>((done) => {
    release = done
  })
  return { wait, release }
}

test('another conversation never shows the figure of the one before while its own is not read', async () => {
  const { rerender } = render(direct(7, [turn(150_000)]))
  expect((await meter()).textContent).toBe('Context used: 75%')
  rerender(direct(8, []))
  expect(noMeter()).toBeNull()
  rerender(direct(8, [turn(20_000)]))
  await waitFor(() => expect(noMeter()?.textContent).toBe('Context used: 10%'))
})

test('the meter reads no turns of its own: one read of the entries serves the footer and the meter', async () => {
  const { calls, streams } = setup({ provider: 'script', model_id: 'big' }, [turn(40_000)])
  await opened(streams)
  expect((await meter()).textContent).toBe('Context used: 20%')
  expect(entriesReads(calls)).toBe(1)
})

test('while a conversation’s model is not read yet there is no meter, not the one before’s', async () => {
  const next = held()
  const { rerender, props, streams } = setup({ provider: 'script', model_id: 'big' }, [turn(150_000)], {
    [`GET ${base(8)}`]: { body: conversation(8) },
    [`GET ${base(8)}/model`]: async () => {
      await next.wait
      return { body: { provider: 'script', model_id: 'small' } }
    },
    [`GET ${base(8)}/entries`]: { body: { entries: [], turns: [turn(20_000)] } },
    [`GET ${base(8)}/cli-permissions`]: { body: { requests: [] } },
  })
  await opened(streams)
  expect((await meter()).textContent).toBe('Context used: 75%')
  rerender(<ConversationView {...props} id={8} />)
  await waitFor(() => expect(streams.sources).toHaveLength(2))
  await snapshot(streams.sources[1], [user(1), reply(2)])
  expect(noMeter()).toBeNull()
  await act(async () => next.release())
  await waitFor(() => expect(noMeter()?.textContent).toBe('Context used: 40%'))
})

test('a shared viewer has no chat box, so no meter', async () => {
  setup({ provider: 'script', model_id: 'big' }, [turn(40_000)], {}, 'viewer')
  await screen.findByText(/shared/i)
  await new Promise((r) => setTimeout(r, 20))
  expect(noMeter()).toBeNull()
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
})

test('in Portuguese the figures use the language’s separators', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    const { streams } = setup({ provider: 'script', model_id: 'big' }, [turn(40_000, 50_000, 10_000)])
    await opened(streams)
    const gauge = await meter()
    expect(gauge.getAttribute('aria-label')).toBe(ptBR.conversations.context.label.replace('{percent}', '50%'))
    expect(tip()).toContain('100.000 de 200.000')
    expect(tip()).toContain('Tokens são partes de texto')
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

test('context details open and close from the keyboard-accessible control', async () => {
  render(direct(7, [turn(40_000)]))
  const control = await meter()
  const details = control.closest('details')!
  expect(details.open).toBe(false)
  fireEvent.click(control)
  expect(details.open).toBe(true)
  expect(tip()).toContain('40,000 of 200,000 tokens')
  fireEvent.click(control)
  expect(details.open).toBe(false)
})
