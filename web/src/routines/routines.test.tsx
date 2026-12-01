// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Routine, RoutineRun } from '../api'
import { ConversationsPage } from '../conversations/ConversationsPage'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'

const routine = (id: number, over: Partial<Routine> = {}): Routine => ({
  id,
  workspace_id: 1,
  title: 'Morning summary',
  prompt: 'Summarize what changed on my boards',
  calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '08:00', time_zone: 'Europe/Lisbon' },
  model: { provider: '', model_id: '' },
  notify: 'agent',
  paused_at: null,
  next_run_at: '2026-12-01T08:00:00.000Z',
  last_run: null,
  created_at: '2026-11-30T10:00:00.000Z',
  updated_at: '2026-11-30T10:00:00.000Z',
  ...over,
})

const run = (id: number, over: Partial<RoutineRun> = {}): RoutineRun => ({
  id,
  state: 'done',
  conversation_id: 40 + id,
  error_code: '',
  note: '',
  started_at: '2026-11-30T08:00:00.000Z',
  finished_at: '2026-11-30T08:01:00.000Z',
  ...over,
})

const me = {
  user: { id: 1, email: 'ana@example.com', name: 'Ana', time_zone: 'Europe/Lisbon' },
  workspaces: [],
  can_create_workspace: false,
  is_operator: false,
}

const models = {
  providers: [
    { provider: 'p1', name: 'Gateway', scope: 'workspace', models: [{ id: 'm1', name: 'Fast model' }] },
    { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'sonnet', name: 'Sonnet' }] },
  ],
}

const at = (item = '') => window.history.replaceState(null, '', `/w/1/conversations${item ? `/${item}` : ''}`)

function Page() {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} />
}

const count = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).length

beforeEach(() => at())
afterEach(() => {
  cleanup()
  endSession()
})

test('an empty list says what a routine is and offers to make one', async () => {
  fakeFetch({ 'GET /api/workspaces/1/routines': { body: { routines: [] } } })
  at('routines')
  render(<Page />)
  expect(await screen.findByText('No routines yet')).toBeTruthy()
  expect(screen.getAllByRole('link', { name: 'New routine' }).length).toBeGreaterThan(0)
  expect(screen.getByText('Pick a routine, or make a new one.')).toBeTruthy()
})

test('a routine is listed in plain words, with nothing run yet', async () => {
  fakeFetch({ 'GET /api/workspaces/1/routines': { body: { routines: [routine(5)] } } })
  at('routines')
  render(<Page />)
  const link = await screen.findByRole('link', { name: 'Morning summary' })
  const row = link.closest('li') as HTMLElement
  expect(within(row).getByText('Every weekday at 08:00 (Lisbon)')).toBeTruthy()
  expect(within(row).getByText('Notifies when the agent says so')).toBeTruthy()
  expect(within(row).getByText('Hasn’t run yet')).toBeTruthy()
  expect(link.getAttribute('href')).toBe('/w/1/conversations/routines%3A5')
})

test('the last run and a paused routine show in the list', async () => {
  fakeFetch({
    'GET /api/workspaces/1/routines': {
      body: {
        routines: [
          routine(5, {
            paused_at: '2026-11-30T12:00:00.000Z',
            next_run_at: null,
            last_run: run(1, { state: 'failed' }),
          }),
        ],
      },
    },
  })
  at('routines')
  render(<Page />)
  const row = (await screen.findByRole('link', { name: 'Morning summary' })).closest('li') as HTMLElement
  expect(within(row).getByText('Paused')).toBeTruthy()
  expect(within(row).getByText('Failed')).toBeTruthy()
})

test('the list head leads from the conversations list', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
  })
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Routines' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/routines'))
  expect(await screen.findByText('No routines yet')).toBeTruthy()
})

test('creating sends the calendar the API takes, the default model and the chosen notification', async () => {
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
    'POST /api/workspaces/1/routines': { status: 201, body: routine(9, { title: 'Digest' }) },
    'GET /api/workspaces/1/routines/9': { body: routine(9, { title: 'Digest' }) },
  })
  at('routines%3Anew')
  render(<Page />)
  fireEvent.change(await screen.findByRole('textbox', { name: /Name/ }), { target: { value: ' Digest ' } })
  fireEvent.change(screen.getByRole('textbox', { name: /What should the agent do/ }), {
    target: { value: 'Read the boards' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Saturdays' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Always' }))
  fireEvent.click(screen.getByRole('button', { name: 'Create routine' }))

  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/routines%3A9'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
    title: 'Digest',
    prompt: 'Read the boards',
    calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri', 'sat'], at: '08:00', time_zone: 'Europe/Lisbon' },
    model: { provider: '', model_id: '' },
    notify: 'always',
  })
})

test('every few hours sends every_minutes', async () => {
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
    'POST /api/workspaces/1/routines': { status: 201, body: routine(9) },
    'GET /api/workspaces/1/routines/9': { body: routine(9) },
  })
  at('routines%3Anew')
  render(<Page />)
  fireEvent.change(await screen.findByRole('textbox', { name: /Name/ }), { target: { value: 'Digest' } })
  fireEvent.change(screen.getByRole('textbox', { name: /What should the agent do/ }), { target: { value: 'Go' } })
  fireEvent.click(screen.getByRole('radio', { name: 'Every few hours' }))
  fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '3' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create routine' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({
    calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], every_minutes: 180, time_zone: 'Europe/Lisbon' },
  })
})

test('a form with no day picked cannot be sent', async () => {
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
  })
  at('routines%3Anew')
  render(<Page />)
  await screen.findByRole('textbox', { name: /Name/ })
  for (const day of ['Mondays', 'Tuesdays', 'Wednesdays', 'Thursdays', 'Fridays']) {
    fireEvent.click(screen.getByRole('button', { name: day }))
  }
  expect(screen.getByText('Pick at least one day.')).toBeTruthy()
  const create = screen.getByRole('button', { name: 'Create routine' }) as HTMLButtonElement
  expect(create.disabled).toBe(true)
  fireEvent.submit(create.closest('form') as HTMLFormElement)
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('command-line models are not offered', async () => {
  fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
  })
  at('routines%3Anew')
  render(<Page />)
  const select = (await screen.findByRole('combobox', { name: 'Model' })) as HTMLSelectElement
  await waitFor(() => expect(within(select).queryByRole('option', { name: 'Fast model' })).toBeTruthy())
  expect(within(select).queryByRole('option', { name: /Sonnet/ })).toBeNull()
  expect(within(select).getByRole('option', { name: 'My default model' })).toBeTruthy()
})

test('a refused save shows its translated error and can be sent again', async () => {
  let refuse = true
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
    'POST /api/workspaces/1/routines': () =>
      refuse ? { status: 409, body: { error: 'limit', code: 'routine_limit' } } : { status: 201, body: routine(9) },
    'GET /api/workspaces/1/routines/9': { body: routine(9) },
  })
  at('routines%3Anew')
  render(<Page />)
  fireEvent.change(await screen.findByRole('textbox', { name: /Name/ }), { target: { value: 'Digest' } })
  fireEvent.change(screen.getByRole('textbox', { name: /What should the agent do/ }), { target: { value: 'Go' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create routine' }))
  expect(await screen.findByText(/already have 20 routines/)).toBeTruthy()
  refuse = false
  fireEvent.click(screen.getByRole('button', { name: 'Create routine' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/routines%3A9'))
  expect(count(calls, 'POST', '/api/workspaces/1/routines')).toBe(2)
})

test('submitting twice while the save is in flight sends one request', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
    'POST /api/workspaces/1/routines': async () => {
      await held
      return { status: 201, body: routine(9) }
    },
    'GET /api/workspaces/1/routines/9': { body: routine(9) },
  })
  at('routines%3Anew')
  const view = render(<Page />)
  fireEvent.change(await screen.findByRole('textbox', { name: /Name/ }), { target: { value: 'Digest' } })
  fireEvent.change(screen.getByRole('textbox', { name: /What should the agent do/ }), { target: { value: 'Go' } })
  const form = view.container.querySelector('form') as HTMLFormElement
  fireEvent.submit(form)
  fireEvent.submit(form)
  release()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/routines%3A9'))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

function detail(over: Partial<Routine> = {}) {
  let current = routine(5, over)
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': () => ({ body: { routines: [current] } }),
    'GET /api/workspaces/1/routines/5': () => ({ body: current }),
    'PATCH /api/workspaces/1/routines/5': (call: Call) => {
      const body = call.body as { paused?: boolean }
      if (body.paused !== undefined) {
        current = { ...current, paused_at: body.paused ? '2026-11-30T12:00:00.000Z' : null, updated_at: 'x' }
      }
      return { body: current }
    },
    'DELETE /api/workspaces/1/routines/5': { status: 204 },
  })
  at('routines%3A5')
  return calls
}

test('pausing sends paused true and resuming sends paused false', async () => {
  const calls = detail()
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Pause' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Resume' }))
  await screen.findByRole('button', { name: 'Pause' })
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ paused: true }, { paused: false }])
})

test('a second click while pausing sends no second request', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/routines': { body: { routines: [routine(5)] } },
    'GET /api/workspaces/1/routines/5': { body: routine(5) },
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'PATCH /api/workspaces/1/routines/5': async () => {
      await held
      return { body: routine(5, { paused_at: '2026-11-30T12:00:00.000Z' }) }
    },
  })
  at('routines%3A5')
  render(<Page />)
  const button = await screen.findByRole('button', { name: 'Pause' })
  fireEvent.click(button)
  fireEvent.click(button)
  release()
  await waitFor(() => expect(count(calls, 'GET', '/api/workspaces/1/routines/5')).toBe(2))
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
})

test('deleting asks first, and Cancel sends nothing', async () => {
  const calls = detail()
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(/Morning summary/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
})

test('confirming the deletion removes the routine and returns to the list', async () => {
  const calls = detail()
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/routines'))
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('a routine that is not there says so and offers the list', async () => {
  fakeFetch({
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
    'GET /api/workspaces/1/routines/8': { status: 404, body: { error: 'nope', code: 'routine_not_found' } },
  })
  at('routines%3A8')
  render(<Page />)
  expect(await screen.findByText('Routine not found.')).toBeTruthy()
  expect(screen.getAllByRole('link', { name: 'Routines' }).length).toBeGreaterThan(0)
})

test('an unknown routines item shows the list with nothing picked', async () => {
  fakeFetch({
    'GET /api/workspaces/1/routines': { body: { routines: [] } },
  })
  at('routines%3Aabc')
  render(<Page />)
  expect(await screen.findByText('Pick a routine, or make a new one.')).toBeTruthy()
})

test('a reply that arrives after sign-out changes nothing and reloads nothing', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'GET /api/workspaces/1/routines': { body: { routines: [routine(5)] } },
    'GET /api/workspaces/1/routines/5': { body: routine(5) },
    'PATCH /api/workspaces/1/routines/5': async () => {
      await held
      return { body: routine(5, { paused_at: '2026-11-30T12:00:00.000Z' }) }
    },
  })
  at('routines%3A5')
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Pause' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  const before = calls.length
  endSession()
  release()
  await new Promise((resolve) => setTimeout(resolve, 50))
  expect(calls.length).toBe(before)
})

test('a deletion that finishes after sign-out reloads and navigates nothing', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/routines': { body: { routines: [routine(5)] } },
    'GET /api/workspaces/1/routines/5': { body: routine(5) },
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    'DELETE /api/workspaces/1/routines/5': async () => {
      await held
      return { status: 204 }
    },
  })
  at('routines%3A5')
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  const before = calls.length
  endSession()
  release()
  await new Promise((resolve) => setTimeout(resolve, 50))
  expect(calls.length).toBe(before)
  expect(window.location.pathname).toBe('/w/1/conversations/routines%3A5')
})
