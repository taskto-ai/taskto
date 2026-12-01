// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Routine } from '../api'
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
  calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '08:00', time_zone: 'Europe/Lisbon' },
  model: { provider: '', model_id: '' },
  notify: 'agent',
  paused_at: '2026-12-01T06:00:00.000Z',
  next_run_at: null,
  last_run: null,
  created_at: '2026-12-01T06:00:00.000Z',
  updated_at: '2026-12-01T06:00:00.000Z',
  ...change,
})

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  beginSession(1)
})
afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

const card = () => <RoutineProposal workspace={1} routine={5} />
const patches = (calls: { method: string; body: unknown }[]) => calls.filter((c) => c.method === 'PATCH')

test('the card says what the routine does and waits for the person to turn it on', async () => {
  const calls = fakeFetch({ [`GET ${PATH}`]: { body: routine() } })
  render(card())
  await screen.findByRole('heading', { name: 'Overdue summary' })
  expect(screen.getByText('Every weekday at 08:00 (Lisbon)')).toBeTruthy()
  expect(screen.getByText('Your default model')).toBeTruthy()
  expect(screen.getByText('only when the agent asks to')).toBeTruthy()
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
  expect(patches(calls)).toEqual([
    { method: 'PATCH', path: PATH, body: { paused: false, if_updated_at: '2026-12-01T06:00:00.000Z' } },
  ])
  expect(screen.queryByRole('button', { name: /Turn on/ })).toBeNull()
})

test('a routine the agent changed after it was shown is not turned on: the card shows the new version', async () => {
  let reads = 0
  const calls = fakeFetch({
    [`GET ${PATH}`]: () => {
      reads += 1
      return {
        body: reads === 1 ? routine() : routine({ title: 'Rewritten', updated_at: '2026-12-01T06:05:00.000Z' }),
      }
    },
    [`PATCH ${PATH}`]: (call) =>
      (call.body as { if_updated_at: string }).if_updated_at === '2026-12-01T06:05:00.000Z'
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
  expect(patches(calls).map((c) => (c.body as { if_updated_at: string }).if_updated_at)).toEqual([
    '2026-12-01T06:00:00.000Z',
    '2026-12-01T06:05:00.000Z',
  ])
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
