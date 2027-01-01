// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Routine, RoutineRun, RoutineRunReview } from '../api'
import { setPreferences } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { fakeFetch } from '../test/fakes'
import { RoutineDetail } from './RoutineDetail'

const path = '/api/workspaces/1/routines/5'
const until = '2026-12-01T08:00:00.000Z'

const run = (over: Partial<RoutineRun> = {}): RoutineRun => ({
  id: 9,
  state: 'failed',
  conversation_id: 49,
  error_code: 'routine_approval_expired',
  note: '',
  refused_class: '',
  error_reason: '',
  started_at: '2026-11-30T02:00:00.000Z',
  finished_at: '2026-11-30T02:41:00.000Z',
  waiting: '',
  waiting_until: null,
  continued: [],
  continue_until: until,
  ...over,
})

const routine = (over: Partial<Routine> = {}): Routine => ({
  id: 5,
  workspace_id: 1,
  version: 2,
  title: 'Nightly deploy',
  prompt: 'Deploy what is ready',
  precheck: '',
  calendar: { days: ['mon'], at: '02:00', time_zone: 'UTC' },
  model: { provider: 'cli-claude', model_id: 'default', account: 'claude.7' },
  notify: 'agent',
  paused_at: null,
  paused_reason: '',
  accepted_at: '2026-11-01T00:00:00.000Z',
  next_run_at: until,
  last_run: null,
  last_check: null,
  created_at: '2026-11-01T00:00:00.000Z',
  updated_at: '2026-11-01T00:00:00.000Z',
  ...over,
})

const review = (over: Partial<RoutineRunReview> = {}): RoutineRunReview => ({
  run: run(),
  attempt: 1,
  asked: [{ tool: 'Bash', kind: 'command', input: 'make deploy', input_cut: false }],
  unanswered: true,
  viewers: false,
  refusal: null,
  ...over,
})

const entries = {
  entries: [
    { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Deploy what is ready' }] },
    {
      id: 2,
      kind: 'pi.assistant',
      model: [
        {
          role: 'assistant',
          content: [{ type: 'toolCall', id: 'c1', name: 'cli_turn', arguments: { cli: 'claude' } }],
        },
      ],
    },
    {
      id: 3,
      kind: 'pi.tool-result',
      model: [
        {
          role: 'toolResult',
          toolCallId: 'c1',
          toolName: 'cli_turn',
          content: [],
          details: { transcript: 'The tests pass.\n▸ Read release.md\n' },
          isError: true,
        },
      ],
    },
  ],
}

type Shown = { runs?: RoutineRun[]; seen?: RoutineRunReview; r?: Routine; answer?: { status: number; body: unknown } }

function show({ runs = [run()], seen = review(), r = routine(), answer = { status: 202, body: run() } }: Shown = {}) {
  const calls = fakeFetch({
    [`GET ${path}`]: { body: r },
    [`GET ${path}/runs`]: { body: { runs } },
    [`GET ${path}/runs/9/review`]: { body: seen },
    [`POST ${path}/runs/9/continue`]: answer,
    'GET /api/workspaces/1/conversations/49/entries': { body: entries },
  })
  const onChanged = vi.fn()
  render(<RoutineDetail workspace={1} id={5} backHref="/back" onChanged={onChanged} />)
  return { calls, onChanged }
}

const opened = async () => {
  fireEvent.click(await screen.findByRole('button', { name: /^Review and continue the run of/ }))
  return within(await screen.findByRole('dialog', { name: 'Review and continue' }))
}

beforeEach(() => {
  rememberLogin(1, 'first', 1000)
  window.history.replaceState(null, '', '/w/1/conversations/routines%3A5')
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('refused, expired, stopped, unknown and failed runs each have their own word', async () => {
  const codes = {
    routine_approval_expired: 'Approval expired',
    routine_effects_unknown: 'Effects unknown',
    routine_stopped: 'Stopped',
    agent_policy_model_denied: 'Refused',
    routine_run_failed: 'Failed',
  }
  show({ runs: Object.keys(codes).map((error_code, id) => run({ id, error_code, continue_until: null })) })
  const history = within(await screen.findByRole('list', { name: 'Run history' }))
  for (const label of Object.values(codes)) expect(history.getByText(label, { exact: true })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Review and continue/ })).toBeNull()
})

test('the review shows the question, the work and that this is a new attempt before it offers to go on', async () => {
  show()
  const dialog = await opened()
  expect(await dialog.findByText('make deploy')).toBeTruthy()
  expect(await dialog.findByText('The tests pass.')).toBeTruthy()
  expect(dialog.getByText(/It isn’t a late answer/)).toBeTruthy()
  expect(dialog.getByText(/You can continue until .*2026/)).toBeTruthy()
  expect(dialog.queryByText(/stays paused/)).toBeNull()
  expect(dialog.getByRole('link', { name: 'Open chat' }).getAttribute('href')).toBe('/w/1/conversations/49')
})

test('continuing sends the attempt that was reviewed, once, for the account and login that clicked', async () => {
  const { calls, onChanged } = show({ seen: review({ attempt: 3 }) })
  const dialog = await opened()
  const go = await dialog.findByRole('button', { name: 'Continue in the same chat' })
  act(() => {
    go.click()
    go.click()
  })
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/49'))
  const posts = calls.filter((c) => c.method === 'POST')
  expect(posts.map((c) => [c.path, c.body])).toEqual([[`${path}/runs/9/continue`, { if_attempt: 3 }]])
  expect(posts[0]?.headers).toMatchObject({ 'x-taskto-expected-user': '1', 'x-taskto-expected-session': 'first' })
  expect(onChanged).toHaveBeenCalledOnce()
})

test('a run that can’t go on says why and has no button for it', async () => {
  show({ seen: review({ refusal: { code: 'routine_continue_limit', params: { max: 6 } } }) })
  const dialog = await opened()
  expect((await dialog.findByRole('alert')).textContent).toContain('already had 6 attempts')
  expect(dialog.queryByRole('button', { name: 'Continue in the same chat' })).toBeNull()
  expect(dialog.queryByText(/It isn’t a late answer/)).toBeNull()
})

test('a refusal at the click is shown in the dialog, which reads the run again', async () => {
  const { calls, onChanged } = show({
    answer: { status: 409, body: { error: 'x', code: 'routine_continue_moved' } },
  })
  const dialog = await opened()
  fireEvent.click(await dialog.findByRole('button', { name: 'Continue in the same chat' }))
  expect((await dialog.findByRole('alert')).textContent).toContain('chat has changed since')
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/review'))).toHaveLength(2))
  expect(onChanged).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/w/1/conversations/routines%3A5')
})

test('unknown effects are not presented as everything the agent did', async () => {
  const lost = run({ error_code: 'routine_effects_unknown' })
  show({ runs: [lost], seen: review({ run: lost, asked: [] }) })
  const dialog = await opened()
  expect(await dialog.findByText(/may have done more than you see here/)).toBeTruthy()
  expect(dialog.queryByText('What it asked')).toBeNull()
})

test('a paused routine says that it stays off, and the history says who went on and after what', async () => {
  const again = run({
    continued: [{ at: '2026-11-30T07:00:00.000Z', after: 'routine_effects_unknown', refused: false }],
  })
  show({
    runs: [again],
    seen: review({ run: again }),
    r: routine({ paused_at: '2026-11-30T03:00:00.000Z', next_run_at: null }),
  })
  expect(await screen.findByText(/You continued it on .*, after: Effects unknown/)).toBeTruthy()
  const dialog = await opened()
  expect(await dialog.findByText(/The routine stays paused/)).toBeTruthy()
})

test('in Portuguese the offer and its dialog are translated', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    show()
    fireEvent.click(await screen.findByRole('button', { name: /^Revisar e continuar a execução de/ }))
    const dialog = within(await screen.findByRole('dialog', { name: 'Revisar e continuar' }))
    expect(await dialog.findByText(/Não é uma resposta atrasada/)).toBeTruthy()
    expect(dialog.getByRole('button', { name: 'Continuar na mesma conversa' })).toBeTruthy()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

test('people who can read the chat, and a question that may have been answered, are said only when it is so', async () => {
  const lines = [/This chat is shared/, /You may have answered this already/]
  show()
  let dialog = await opened()
  await dialog.findByText('What it asked')
  for (const line of lines) expect(dialog.queryByText(line)).toBeNull()
  cleanup()
  show({ seen: review({ viewers: true, unanswered: false, refusal: { code: 'routine_continue_moved', params: {} } }) })
  dialog = await opened()
  for (const line of lines) expect(await dialog.findByText(line)).toBeTruthy()
  expect(dialog.queryByRole('button', { name: 'Continue in the same chat' })).toBeNull()
})

test('the history says when the agent did not take a new attempt', async () => {
  show({
    runs: [run({ continued: [{ at: '2026-11-30T07:00:00.000Z', after: 'routine_approval_expired', refused: true }] })],
  })
  expect(await screen.findByText(/You tried to continue it on .*, but the agent didn’t start/)).toBeTruthy()
  expect(screen.queryByText(/You continued it on/)).toBeNull()
})
