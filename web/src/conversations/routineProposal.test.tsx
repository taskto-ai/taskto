// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Routine } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { RoutineProposal } from './RoutineProposal'
import { ToolLine } from './ToolLine'

const PATH = '/api/workspaces/1/routines/5'

const routine = (change: Partial<Routine> = {}): Routine => ({
  id: 5,
  workspace_id: 1,
  title: 'Overdue summary',
  prompt: 'Summarize my overdue cards.',
  precheck: '',
  calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '08:00', time_zone: 'Europe/Lisbon' },
  model: { provider: '', model_id: '' },
  notify: 'agent',
  paused_at: '2026-12-01T06:00:00.000Z',
  paused_reason: '',
  next_run_at: null,
  last_run: null,
  last_check: null,
  created_at: '2026-12-01T06:00:00.000Z',
  updated_at: '2026-12-01T06:00:00.000Z',
  version: 1,
  ...change,
})

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  beginSession(1)
  rememberLogin(1, 'first', 1000)
})
afterEach(() => {
  cleanup()
  resetSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const card = () => <RoutineProposal workspace={1} routine={5} />
const patches = (calls: { method: string; body: unknown }[]) => calls.filter((c) => c.method === 'PATCH')

test('the card says what the routine does and waits for the person to turn it on', async () => {
  const calls = fakeFetch({ [`GET ${PATH}`]: { body: routine() } })
  render(card())
  await screen.findByRole('heading', { name: 'Overdue summary' })
  expect(screen.getByText('Every weekday at 8:00 AM (Europe/Lisbon)')).toBeTruthy()
  expect(screen.getByText('A model chosen when it runs')).toBeTruthy()
  expect(screen.getByText('when a run fails or the agent asks to')).toBeTruthy()
  expect(screen.getByText('Summarize my overdue cards.').closest('details')?.open).toBe(false)
  expect(screen.getByText('Paused: it does nothing until you turn it on.')).toBeTruthy()
  expect(patches(calls)).toHaveLength(0)
})

test('Turn on sends the paused flag with the version it showed, and the card then says it is on', async () => {
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: routine() },
    [`PATCH ${PATH}`]: { body: routine({ paused_at: null, next_run_at: '2026-12-02T08:00:00.000Z' }) },
  })
  render(card())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on Overdue summary' }))
  await screen.findByText(/^On\. Next run /)
  expect(patches(calls)).toEqual([{ method: 'PATCH', path: PATH, body: { paused: false, if_version: 1 } }])
  expect(screen.queryByRole('button', { name: /Turn on/ })).toBeNull()
})

test('a routine the agent changed after it was shown is not turned on: the card shows the new version', async () => {
  let reads = 0
  const calls = fakeFetch({
    [`GET ${PATH}`]: () => {
      reads += 1
      return {
        body: reads === 1 ? routine() : routine({ title: 'Rewritten', version: 2 }),
      }
    },
    [`PATCH ${PATH}`]: (call) =>
      (call.body as { if_version: number }).if_version === 2
        ? { body: routine({ title: 'Rewritten', paused_at: null }) }
        : { status: 409, body: { error: 'changed', code: 'routine_changed' } },
  })
  render(card())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on Overdue summary' }))
  await screen.findByRole('heading', { name: 'Rewritten' })
  expect(screen.getByText(/The agent changed this routine after you opened it/)).toBeTruthy()
  expect(screen.queryByText(/^On\./)).toBeNull()
  expect(patches(calls)).toHaveLength(1)

  fireEvent.click(screen.getByRole('button', { name: 'Turn on Rewritten' }))
  await screen.findByText('On.')
  expect(patches(calls).map((c) => (c.body as { if_version: number }).if_version)).toEqual([1, 2])
})

test('a routine that is gone says so, whether it was gone when shown or when turned on', async () => {
  fakeFetch({ [`GET ${PATH}`]: { status: 404, body: { error: 'no', code: 'routine_not_found' } } })
  render(card())
  await screen.findByText('This routine isn’t available any more.')
  cleanup()

  let reads = 0
  fakeFetch({
    [`GET ${PATH}`]: () =>
      ++reads === 1 ? { body: routine() } : { status: 404, body: { error: 'no', code: 'routine_not_found' } },
    [`PATCH ${PATH}`]: { status: 404, body: { error: 'no', code: 'routine_not_found' } },
  })
  render(card())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on Overdue summary' }))
  await screen.findByText('This routine isn’t available any more.')
})

test('any other refusal is said where the person looks and can be tried again', async () => {
  let tries = 0
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: routine() },
    [`PATCH ${PATH}`]: () =>
      ++tries === 1 ? { status: 500, body: { error: 'x', code: 'internal' } } : { body: routine({ paused_at: null }) },
  })
  render(card())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on Overdue summary' }))
  await screen.findByRole('alert')
  const again = screen.getByRole('button', { name: 'Turn on Overdue summary' }) as HTMLButtonElement
  await waitFor(() => expect(again.disabled).toBe(false))
  fireEvent.click(again)
  await screen.findByText('On.')
  expect(patches(calls)).toHaveLength(2)
})

test('two clicks while the first is still on its way send one request', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: routine() },
    [`PATCH ${PATH}`]: async () => {
      await held
      return { body: routine({ paused_at: null }) }
    },
  })
  render(card())
  const button = await screen.findByRole('button', { name: 'Turn on Overdue summary' })
  fireEvent.click(button)
  fireEvent.click(button)
  await act(async () => release())
  await screen.findByText('On.')
  expect(patches(calls)).toHaveLength(1)
})

test('a card shown to one person sends nothing once another login has begun', async () => {
  const calls = fakeFetch({ [`GET ${PATH}`]: { body: routine() }, [`PATCH ${PATH}`]: { body: routine() } })
  render(card())
  const button = await screen.findByRole('button', { name: 'Turn on Overdue summary' })
  act(() => beginSession(2))
  fireEvent.click(button)
  await act(async () => {})
  expect(patches(calls)).toHaveLength(0)
})

test('an answer that comes back after the login changed turns nothing on in the next person’s view', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    [`GET ${PATH}`]: { body: routine() },
    [`PATCH ${PATH}`]: async () => {
      await held
      return { body: routine({ paused_at: null }) }
    },
  })
  render(card())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on Overdue summary' }))
  act(() => beginSession(2))
  await act(async () => release())
  expect(screen.queryByText('On.')).toBeNull()
})

test('the chat shows the card only for a tool use that names a routine', async () => {
  fakeFetch({ [`GET ${PATH}`]: { body: routine() } })
  const base = { id: 'a', key: '1.0.0', name: 'propose_routine' }
  const { rerender } = render(<ToolLine tool={base} workspace={1} launched={false} />)
  expect(screen.queryByRole('heading', { name: 'Overdue summary' })).toBeNull()
  rerender(<ToolLine tool={{ ...base, routine: { id: 5 } }} workspace={1} launched={false} />)
  await screen.findByRole('heading', { name: 'Overdue summary' })
})

test('an older tab’s card sends nothing once another tab has signed in again as the same person', async () => {
  const calls = fakeFetch({ [`GET ${PATH}`]: { body: routine() }, [`PATCH ${PATH}`]: { body: routine() } })
  render(card())
  const button = await screen.findByRole('button', { name: 'Turn on Overdue summary' })
  rememberLogin(1, 'second', 2000)
  fireEvent.click(button)
  await act(async () => {})
  expect(patches(calls)).toHaveLength(0)
})

test('an answer that comes back after another tab signed in again as the same person is not shown', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    [`GET ${PATH}`]: { body: routine() },
    [`PATCH ${PATH}`]: async () => {
      await held
      return { body: routine({ paused_at: null }) }
    },
  })
  render(card())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on Overdue summary' }))
  rememberLogin(1, 'second', 2000)
  await act(async () => release())
  expect(screen.queryByText('On.')).toBeNull()
})

test('a first load that fails can be tried again from the card', async () => {
  let reads = 0
  fakeFetch({
    [`GET ${PATH}`]: () =>
      ++reads === 1 ? { status: 500, body: { error: 'x', code: 'internal' } } : { body: routine() },
  })
  render(card())
  await screen.findByRole('alert')
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByRole('heading', { name: 'Overdue summary' })
  expect(reads).toBe(2)
})

test('the card names the provider with the model, so the same model of two providers reads differently', async () => {
  const models = (name: string, provider: string) => ({
    provider,
    name,
    scope: 'workspace',
    models: [{ id: 'shared-name', name: 'Shared name' }],
  })
  fakeFetch({
    [`GET ${PATH}`]: { body: routine({ model: { provider: 'w1-second', model_id: 'shared-name' } }) },
    'GET /api/workspaces/1/models': {
      body: { providers: [models('First gateway', 'w1-first'), models('Second gateway', 'w1-second')] },
    },
  })
  render(card())
  await screen.findByText('Shared name on Second gateway')
})

test('the card says the time zone by its full name, so Etc/GMT+5 is not read as GMT+5', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: routine({ calendar: { at: '08:00', time_zone: 'Etc/GMT+5' } }),
    },
  })
  render(card())
  await screen.findByText('Every day at 8:00 AM (Etc/GMT+5)')
})

test('the next run is shown in the routine’s own zone, not the browser’s', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: routine({
        calendar: { days: ['mon'], at: '08:00', time_zone: 'Asia/Tokyo' },
        paused_at: null,
        paused_reason: '',
        next_run_at: '2026-12-01T23:00:00.000Z',
      }),
    },
  })
  render(card())
  expect(await screen.findByText('On. Next run Dec 2, 2026, 8:00 AM (Asia/Tokyo).')).toBeTruthy()
})

test('an unknown zone does not break the card: the next run is shown as the server sent it', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: routine({
        calendar: { days: ['mon'], at: '08:00', time_zone: 'Factory' },
        paused_at: null,
        next_run_at: '2026-12-01T23:00:00.000Z',
      }),
    },
  })
  render(card())
  expect(await screen.findByText(/^On\. Next run 2026-12-01T23:00:00\.000Z/)).toBeTruthy()
})

test('the card links to the routine editor', async () => {
  fakeFetch({ [`GET ${PATH}`]: { body: routine() } })
  render(card())
  await screen.findByRole('heading', { name: 'Overdue summary' })
  expect(screen.getByRole('link', { name: 'Edit' }).getAttribute('href')).toBe('/w/1/conversations/routines%3A5')
})

test('a proposed date is shown before confirmation and an ended schedule needs an edit', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: routine({ once_on: '2027-01-01', calendar: { at: '09:00', time_zone: 'America/New_York' } }),
    },
  })
  render(card())
  expect(await screen.findByText('Once on Jan 1, 2027 at 9:00 AM (America/New_York)')).toBeTruthy()
  expect(screen.getByRole('button', { name: /Turn on/ })).toBeTruthy()
  cleanup()
  fakeFetch({ [`GET ${PATH}`]: { body: routine({ end_date: '2027-03-31', ended: true }) } })
  render(card())
  expect(await screen.findByText('Every weekday at 8:00 AM (Europe/Lisbon), through Mar 31, 2027')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Turn on/ })).toBeNull()
})

test('a routine proposed on a coding agent is reviewed by its owner, never turned on from the card', async () => {
  const model = { provider: 'cli-codex', model_id: 'default' }
  fakeFetch({ [`GET ${PATH}`]: { body: routine({ model }) } })
  render(card())
  const review = await screen.findByRole('link', { name: 'Review and accept Overdue summary' })
  expect(review.getAttribute('href')).toBe('/w/1/conversations/routines%3A5')
  expect(screen.getByText('It does nothing until you choose the account and accept it.')).toBeTruthy()
  expect(screen.getByText(/on Codex$/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Turn on/ })).toBeNull()
  cleanup()
  const accepted = { model: { ...model, account: 'codex.1' }, accepted_at: '2026-12-01T07:00:00.000Z' }
  fakeFetch({ [`GET ${PATH}`]: { body: routine(accepted) } })
  render(card())
  expect(await screen.findByRole('button', { name: 'Turn on Overdue summary' })).toBeTruthy()
})

test.each([
  [
    '[routine_coding_unavailable:codex:not_connected]',
    /Codex can’t run it, because you have no account of it connected/,
  ],
  ['[routine_coding_unavailable:claude:new_reason]', /Claude Code can’t run it, because it isn’t available right now/],
  ['[routine_chat_model:unsupported]', /a routine can’t run on this chat’s model/],
])('a refused choice of agent is explained to the owner: %s', (mark, said) => {
  const tool = { id: 'a', key: 'a', name: 'propose_routine', failed: true, reason: `why. ${mark}` }
  render(<ToolLine tool={tool} workspace={1} launched={false} />)
  expect(screen.getByText(said).textContent).toMatch(/No other model was chosen in its place/)
  cleanup()
  for (const other of [
    { ...tool, name: 'read_doc' },
    { ...tool, failed: false },
    { ...tool, reason: 'why' },
  ]) {
    render(<ToolLine tool={other} workspace={1} launched={false} />)
    expect(screen.queryByText(/No other model was chosen/)).toBeNull()
    cleanup()
  }
})
