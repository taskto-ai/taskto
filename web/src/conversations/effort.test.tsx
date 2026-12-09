// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Conversation } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'
import { EffortChip } from './EffortChip'

const base = '/api/workspaces/1/conversations/7'
const other = '/api/workspaces/1/conversations/8'
const conversation = (id: number, extra: Record<string, unknown> = {}) => ({
  id,
  workspace_id: 1,
  title: 'Talk',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  cli_permissions: 'ask',
  effort: null,
  updated_at: '2026-12-06T10:00:00Z',
  ...extra,
})
type Answer = { status?: number; body: unknown }
const deferred = () => {
  let resolve!: (answer: Answer) => void
  const promise = new Promise<Answer>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

const thinking = {
  provider: 'gateway',
  name: 'Gateway',
  scope: 'workspace',
  models: [
    { id: 'think', name: 'Think', reasoning: true, effort: true },
    { id: 'plain', name: 'Plain', reasoning: true },
  ],
}

beforeEach(() => {
  window.localStorage.clear()
  window.history.replaceState(null, '', '/w/1/conversations/7')
  beginSession(1)
})
afterEach(() => {
  cleanup()
  resetSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

function setup(
  current: { provider: string; model_id: string } = { provider: 'gateway', model_id: 'think' },
  meta: Record<string, unknown> = {},
  extra: Parameters<typeof fakeFetch>[0] = {},
) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: conversation(7, meta) },
    [`GET ${other}`]: { body: conversation(8, { title: 'Other' }) },
    'GET /api/workspaces/1/models': { body: { providers: [thinking] } },
    [`GET ${base}/model`]: { body: current },
    [`GET ${other}/model`]: { body: current },
    [`PATCH ${base}`]: (call) => ({
      body: conversation(7, {
        updated_at: '2026-12-06T10:00:05Z',
        effort:
          (call.body as { effort: string }).effort === 'default' ? null : (call.body as { effort: string }).effort,
      }),
    }),
    ...extra,
  })
  const streams = fakeStreams()
  const props = { workspace: 1, backHref: '/', onChanged: () => {}, streams: streams.factory }
  const rendered = render(<ConversationView {...props} id={7} />)
  return { calls, props, ...rendered }
}

const chip = () => screen.findByRole('button', { name: /^Effort:/ })
const noChip = async () => {
  await screen.findByRole('button', { name: /^Model:/ })
  expect(screen.queryByRole('button', { name: /^Effort:/ })).toBeNull()
}
const value = (el: HTMLElement) => el.querySelector('.ui-menu-button-value')?.textContent
const patches = <T extends { method: string }>(calls: T[]) => calls.filter((c) => c.method === 'PATCH')
const reads = (calls: { method: string; path: string }[], path: string) =>
  calls.filter((c) => c.method === 'GET' && c.path === path).length

async function pick(name: string) {
  fireEvent.click(await chip())
  const menu = await screen.findByRole('menu')
  fireEvent.click(within(menu).getByRole('menuitemradio', { name }))
}

test('the owner picks an effort: one PATCH, the chip shows what the server says, and Default clears it', async () => {
  const { calls } = setup()
  expect(value(await chip())).toBe('Effort: default')

  await pick('High')
  await waitFor(() => expect(value(screen.getByRole('button', { name: /^Effort:/ }))).toBe('High effort'))
  expect(patches(calls).map((c) => c.body)).toEqual([{ effort: 'high' }])

  await pick('Default')
  await waitFor(() => expect(value(screen.getByRole('button', { name: /^Effort:/ }))).toBe('Effort: default'))
  expect(patches(calls).map((c) => c.body)).toEqual([{ effort: 'high' }, { effort: 'default' }])
})

test('the menu marks the current effort and picking it again sends nothing', async () => {
  const { calls } = setup(undefined, { effort: 'medium' })
  const button = await chip()
  expect(value(button)).toBe('Medium effort')
  fireEvent.click(button)
  const menu = await screen.findByRole('menu')
  const current = within(menu).getByRole('menuitemradio', {
    name: 'Medium',
    description: /Sets the model’s thinking effort/,
  })
  expect(current.getAttribute('aria-checked')).toBe('true')
  expect(within(menu).getByRole('menuitemradio', { name: 'Default' }).getAttribute('aria-checked')).toBe('false')
  fireEvent.click(within(menu).getByRole('menuitemradio', { name: 'Medium' }))
  await act(async () => {})
  expect(patches(calls)).toHaveLength(0)
})

test('the chip is hidden for a model whose server says it has no effort control', async () => {
  setup({ provider: 'gateway', model_id: 'plain' })
  await noChip()
})

test('the chip is hidden for a person who only reads the conversation', async () => {
  setup(undefined, { role: 'viewer' })
  await screen.findByText(/read only/i)
  expect(screen.queryByRole('button', { name: /^Effort:/ })).toBeNull()
})

test('the chip is hidden while the conversation is archived', async () => {
  setup(undefined, { archived_at: '2026-12-01T00:00:00Z' })
  await noChip()
})

test('a refused change shows the error, a retry works without a reload, and the chip shows the value the server returned', async () => {
  let attempt = 0
  const { calls } = setup(
    undefined,
    {},
    {
      [`PATCH ${base}`]: () => {
        attempt += 1
        return attempt === 1
          ? { status: 500, body: { error: 'could not save' } }
          : { body: conversation(7, { effort: 'medium', updated_at: '2026-12-06T10:05:00Z' }) }
      },
    },
  )
  await pick('High')
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened (error 500)')
  expect(value(await chip())).toBe('Effort: default')

  await pick('High')
  await waitFor(() => expect(value(screen.getByRole('button', { name: /^Effort:/ }))).toBe('Medium effort'))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(patches(calls)).toHaveLength(2)
})

test('Escape closes the menu and focus goes back to the chip', async () => {
  setup()
  const button = await chip()
  fireEvent.click(button)
  const menu = await screen.findByRole('menu')
  fireEvent.keyDown(within(menu).getAllByRole('menuitemradio')[0], { key: 'Escape' })
  await waitFor(() => expect(button.getAttribute('aria-expanded')).toBe('false'))
  expect(document.activeElement).toBe(button)
})

async function held() {
  const save = deferred()
  const view = setup(undefined, {}, { [`PATCH ${base}`]: () => save.promise })
  await pick('High')
  await waitFor(() => expect(patches(view.calls)).toHaveLength(1))
  const before = reads(view.calls, base)
  return { ...view, save, before }
}
const released = (save: ReturnType<typeof deferred>) =>
  act(async () => {
    save.resolve({ body: conversation(7, { effort: 'high' }) })
    await new Promise((r) => setTimeout(r, 20))
  })

test('a change that finishes after the person signed out does nothing', async () => {
  const { calls, save, before } = await held()
  act(() => endSession())
  await released(save)
  expect(reads(calls, base)).toBe(before)
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a change that finishes after another account signed in does nothing', async () => {
  const { calls, save, before } = await held()
  act(() => {
    endSession()
    beginSession(2)
  })
  await released(save)
  expect(reads(calls, base)).toBe(before)
})

test('a change that finishes after a newer login of the same account does nothing', async () => {
  rememberLogin(1, 'first', 1_000)
  const { calls, save, before } = await held()
  act(() => {
    rememberLogin(1, 'second', 2_000)
  })
  await released(save)
  expect(reads(calls, base)).toBe(before)
})

test('a change that finishes after the person opened another conversation does not touch it', async () => {
  const { calls, save, props, rerender } = await held()
  const otherReads = reads(calls, other)
  rerender(<ConversationView {...props} id={8} />)
  window.history.replaceState(null, '', '/w/1/conversations/8')
  await waitFor(() => expect(reads(calls, other)).toBeGreaterThan(otherReads))
  const afterOpen = reads(calls, other)
  await released(save)
  expect(reads(calls, other)).toBe(afterOpen)
  expect(patches(calls).every((c) => c.path === base)).toBe(true)
  const button = await chip()
  expect(value(button)).toBe('Effort: default')
})

test('a saved effort that another session has since replaced does not stay on the chip', async () => {
  fakeFetch({
    [`PATCH ${base}`]: {
      body: conversation(7, { effort: 'high', updated_at: '2026-12-06T10:05:00Z' }),
    },
  })
  const newer = conversation(7, { effort: 'low', updated_at: '2026-12-06T10:09:00Z' }) as unknown as Conversation
  render(<EffortChip conversation={newer} url={base} disabled={false} onChanged={() => {}} />)
  await pick('High')
  await act(async () => {
    await new Promise((r) => setTimeout(r, 20))
  })
  expect(value(await chip())).toBe('Low effort')
})

test('a saved effort stays on the chip until the conversation read is newer than it', async () => {
  fakeFetch({
    [`PATCH ${base}`]: {
      body: conversation(7, { effort: 'high', updated_at: '2026-12-06T10:05:00Z' }),
    },
  })
  const older = conversation(7, { effort: 'low', updated_at: '2026-12-06T10:01:00Z' }) as unknown as Conversation
  render(<EffortChip conversation={older} url={base} disabled={false} onChanged={() => {}} />)
  await pick('High')
  await waitFor(() => expect(value(screen.getByRole('button', { name: /^Effort:/ }))).toBe('High effort'))
})

test('a saved effort yields when another session replaces it in the same millisecond', async () => {
  const save = deferred()
  fakeFetch({ [`PATCH ${base}`]: () => save.promise })
  const props = { url: base, disabled: false, onChanged: () => {} }
  const before = conversation(7, { effort: null, updated_at: '2026-12-06T10:00:00.000Z' }) as unknown as Conversation
  const { rerender } = render(<EffortChip conversation={before} {...props} />)
  await pick('High')
  const replaced = conversation(7, { effort: 'low', updated_at: '2026-12-06T10:05:00.123Z' }) as unknown as Conversation
  rerender(<EffortChip conversation={replaced} {...props} />)
  await act(async () => {
    save.resolve({ body: conversation(7, { effort: 'high', updated_at: '2026-12-06T10:05:00.123Z' }) })
    await new Promise((r) => setTimeout(r, 20))
  })
  expect(value(await chip())).toBe('Low effort')
})
