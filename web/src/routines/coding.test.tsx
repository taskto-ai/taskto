// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Routine, RoutineCodingAgent, RoutineRun } from '../api'
import { ConversationsPage } from '../conversations/ConversationsPage'
import { setPreferences } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'

const LIST = '/api/workspaces/1/routines'
const ONE = `${LIST}/5`
const AGENTS = `${LIST}/coding-agents`

const routine = (over: Partial<Routine> = {}): Routine => ({
  id: 5,
  workspace_id: 1,
  version: 7,
  title: 'Release notes',
  prompt: 'Write what is missing',
  precheck: '',
  calendar: { days: ['mon'], at: '08:00', time_zone: 'UTC' },
  model: { provider: 'cli-claude', model_id: 'opus' },
  notify: 'agent',
  paused_at: '2026-11-30T10:00:00.000Z',
  paused_reason: '',
  next_run_at: null,
  last_run: null,
  last_check: null,
  created_at: '2026-11-30T10:00:00.000Z',
  updated_at: '2026-11-30T10:00:00.000Z',
  ...over,
})

const run = (over: Partial<RoutineRun> = {}): RoutineRun => ({
  id: 1,
  state: 'running',
  conversation_id: 41,
  error_code: '',
  note: '',
  refused_class: '',
  error_reason: '',
  started_at: '2026-11-30T08:00:00.000Z',
  finished_at: null,
  continued: [],
  continue_until: null,
  waiting: '',
  waiting_until: null,
  ...over,
})

const agent = (cli: string, over: Partial<RoutineCodingAgent> = {}): RoutineCodingAgent => ({
  cli,
  state: 'ready',
  reason: '',
  models: ['default', 'opus'],
  accounts: [{ account: `${cli}.3`, label: 'Work', number: 1 }],
  ...over,
})
const off = (cli: string, state: string) => agent(cli, { state, models: [], accounts: [] })

const me = {
  user: { id: 1, email: 'ana@example.com', name: 'Ana', time_zone: 'UTC' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const models = {
  providers: [{ provider: 'p1', name: 'Gateway', scope: 'workspace', models: [{ id: 'm1', name: 'Fast model' }] }],
}

function Page() {
  return <ConversationsPage workspace={1} open={parseRoute(usePath())?.item} />
}

function open(item: string, stored: Routine | null, agents: RoutineCodingAgent[], more = {}) {
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/models': { body: models },
    [`GET ${LIST}`]: { body: { routines: stored ? [stored] : [] } },
    [`GET ${AGENTS}`]: { body: { agents } },
    ...(stored
      ? {
          [`GET ${ONE}`]: { body: stored },
          [`GET ${ONE}/runs`]: { body: { runs: stored.last_run ? [stored.last_run] : [] } },
        }
      : {}),
    ...more,
  })
  window.history.replaceState(null, '', `/w/1/conversations/${item}`)
  render(<Page />)
  return calls
}

const writes = (calls: Call[]) => calls.filter((c) => c.method !== 'GET')
const button = (name: string) => screen.getByRole('button', { name }) as HTMLButtonElement
const select = async (name: string) => (await screen.findByRole('combobox', { name })) as HTMLSelectElement
const ACCEPT = 'Accept this routine and account'

beforeEach(() => {
  beginSession(1)
  rememberLogin(1, 'first', 1000)
})
afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
})

test('the form offers the coding agents with the owner’s accounts, and saves the one chosen', async () => {
  const two = [
    { account: 'claude.3', label: 'Work', number: 1 },
    { account: 'claude-2.4', label: 'Work', number: 2 },
  ]
  const calls = open('routines%3Anew', null, [agent('claude', { accounts: two }), agent('codex')], {
    [`POST ${LIST}`]: { status: 201, body: routine() },
  })
  const model = await select('Model')
  await within(model).findByRole('option', { name: 'Codex' })
  expect(screen.queryByRole('combobox', { name: 'Account' })).toBeNull()
  fireEvent.change(model, { target: { value: 'coding:codex' } })
  expect((await select('Account')).value).toBe('codex.3')
  fireEvent.change(model, { target: { value: 'coding:claude' } })
  const account = await select('Account')
  expect(account.value).toBe('')
  expect(button('Create routine').disabled).toBe(true)
  expect(
    within(account)
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['Choose an account', 'Claude Code (Work) (account 1)', 'Claude Code (Work) (account 2)'])
  fireEvent.change(account, { target: { value: 'claude-2.4' } })
  fireEvent.change(await select('Coding agent’s model'), { target: { value: 'opus' } })
  fireEvent.click(button('Create routine'))
  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  expect((writes(calls)[0].body as Routine).model).toEqual({
    provider: 'cli-claude',
    model_id: 'opus',
    account: 'claude-2.4',
  })
})

test.each([
  ['no_worker', /no worker container/],
  ['shared_only', /only its shared accounts/],
  ['policy', /agent policy doesn’t allow it/],
  ['not_connected', /connect your own account/],
  ['something_new', /can’t run your routines right now/],
])('the form says why no coding agent can run a routine: %s', async (state, said) => {
  open('routines%3Anew', null, [off('claude', state), off('codex', state)])
  const model = await select('Model')
  const option = (await within(model).findByRole('option', {
    name: 'Claude Code (not available)',
  })) as HTMLOptionElement
  expect(option.disabled).toBe(true)
  expect(screen.getAllByText(said)).toHaveLength(1)
  expect(screen.getByText(said).textContent).toContain('Claude Code and Codex')
  const link = screen.queryByRole('link', { name: 'Connect an account' })
  expect(link?.getAttribute('href') ?? null).toBe(state === 'not_connected' ? '/w/1/settings/cli-accounts' : null)
})

test('a saved coding agent that is not available stays chosen, and other changes can be saved', async () => {
  const stored = routine({ model: { provider: 'cli-codex', model_id: 'default', account: 'codex.1' } })
  const calls = open('routines%3A5', stored, [agent('claude'), off('codex', 'not_connected')], {
    [`PATCH ${ONE}`]: { body: stored },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Edit routine' }))
  const model = await select('Model')
  await waitFor(() => expect(model.value).toBe('coding:codex'))
  expect(model.getAttribute('aria-invalid')).toBe('true')
  fireEvent.change(screen.getByRole('textbox', { name: /Name/ }), { target: { value: 'Renamed' } })
  fireEvent.click(button('Save changes'))
  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  expect(writes(calls)[0].body).toMatchObject({ title: 'Renamed', model: stored.model })
})

test('one screen shows what is accepted, and accepting saves the account first and then accepts that version', async () => {
  let stored = routine({ precheck: 'test -f notes' })
  const calls = open('routines%3A5', stored, [agent('claude'), agent('codex')], {
    [`GET ${ONE}`]: () => ({ body: stored }),
    [`PATCH ${ONE}`]: (call: Call) => {
      stored = { ...stored, version: 8, model: (call.body as Routine).model }
      return { body: stored }
    },
    [`POST ${ONE}/accept-coding-agent`]: () => {
      stored = { ...stored, version: 9, accepted_at: '2026-12-01T00:00:00.000Z' }
      return { body: stored }
    },
  })
  const review = within(await screen.findByRole('region', { name: 'Review and accept' }))
  for (const said of [
    'Write what is missing',
    /Mondays at 8:00 AM/,
    'test -f notes',
    'Claude Code',
    /Before any other command/,
    /git status/,
    /check command, before each scheduled run/,
    /your other chats, the cloud files you connected and the folders you share/,
    /the workspace’s connectors/,
  ])
    expect(review.getByText(said)).toBeTruthy()
  for (const name of ['Run now', 'Resume']) expect(screen.queryByRole('button', { name })).toBeNull()
  await waitFor(() => expect(button(ACCEPT).disabled).toBe(false))
  expect((await select('Account')).value).toBe('claude.3')
  expect(writes(calls)).toHaveLength(0)
  fireEvent.click(button(ACCEPT))
  await waitFor(() => expect(document.activeElement).toBe(button('Resume')))
  const model = { provider: 'cli-claude', model_id: 'opus', account: 'claude.3' }
  expect(writes(calls).map((c) => [c.method, c.path, c.body])).toEqual([
    ['PATCH', ONE, { model, if_version: 7 }],
    ['POST', `${ONE}/accept-coding-agent`, { if_version: 8, model }],
  ])
  expect(screen.getByText(/still paused/)).toBeTruthy()
  expect(button('Run now')).toBeTruthy()
})

test('a routine whose account is already saved is accepted as it is, and a change since is shown and not accepted', async () => {
  const model = { provider: 'cli-claude', model_id: 'opus', account: 'claude.3' }
  let stored = routine({ model })
  const calls = open('routines%3A5', stored, [agent('claude'), agent('codex')], {
    [`GET ${ONE}`]: () => ({ body: stored }),
    [`POST ${ONE}/accept-coding-agent`]: () => {
      stored = { ...stored, version: 8, prompt: 'Something else' }
      return { status: 409, body: { error: 'changed', code: 'routine_changed' } }
    },
  })
  await screen.findByRole('button', { name: ACCEPT })
  await waitFor(() => expect(button(ACCEPT).disabled).toBe(false))
  fireEvent.click(button(ACCEPT))
  expect(await screen.findByText('Something else')).toBeTruthy()
  expect(screen.getByText(/The routine changed since you opened it/)).toBeTruthy()
  expect(writes(calls).map((c) => c.body)).toEqual([{ if_version: 7, model }])
  expect(screen.queryByRole('button', { name: 'Run now' })).toBeNull()
})

test.each([
  ['the agent can’t be used', [off('claude', 'policy'), agent('codex')], undefined],
  [
    'no account is chosen',
    [agent('claude', { accounts: [...agent('claude').accounts, { account: 'claude-2.4', label: '', number: 2 }] })],
    undefined,
  ],
  ['the account is gone', [agent('claude')], 'claude.1'],
])('nothing can be accepted while %s', async (_, agents, account) => {
  open('routines%3A5', routine({ model: { provider: 'cli-claude', model_id: 'opus', account } }), agents)
  await screen.findByRole('button', { name: ACCEPT })
  await waitFor(() => expect(screen.queryByText(/agent policy|Choose the account|Choose an account\./)).toBeTruthy())
  expect(button(ACCEPT).disabled).toBe(true)
})

test('an active routine whose acceptance ended can be paused and reviewed, not run', async () => {
  const model = { provider: 'cli-claude', model_id: 'opus', account: 'claude.3' }
  open('routines%3A5', routine({ model, paused_at: null }), [agent('claude')])
  expect(await screen.findByRole('button', { name: 'Pause' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Run now' })).toBeNull()
  expect(button(ACCEPT)).toBeTruthy()
})

test('the list and the routine lead to the question of a run that needs its owner', async () => {
  const asks = run({ waiting: 'approval', waiting_until: '2026-11-30T08:50:00.000Z' })
  open('routines%3A5', routine({ last_run: asks, accepted_at: '2026-11-30T07:00:00.000Z' }), [agent('claude')])
  const inList = await screen.findByRole('link', { name: 'Answer Release notes' })
  expect(inList.getAttribute('href')).toBe('/w/1/conversations/41')
  expect(await screen.findByText('The coding agent needs your answer')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Answer' }).getAttribute('href')).toBe('/w/1/conversations/41')
  expect(screen.getAllByText('Needs you')).toHaveLength(3)
  expect(screen.getAllByText(/Answer by .*:50/)).toHaveLength(4)
})

test('a reason to wait that this page does not know is plain waiting, not a question and not an error', async () => {
  const waits = run({ waiting: 'future_reason', waiting_until: '2026-11-30T08:50:00.000Z' })
  open('routines%3A5', routine({ last_run: waits, accepted_at: '2026-11-30T07:00:00.000Z' }), [agent('claude')])
  await waitFor(() => expect(screen.getAllByText('Waiting')).toHaveLength(3))
  for (const said of ['Needs you', 'Failed', 'Running', 'The coding agent needs your answer'])
    expect(screen.queryByText(said)).toBeNull()
  expect(screen.queryByRole('link', { name: /Answer/ })).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('an approval that expired is said as that, not as needing the owner and not as a plain failure', async () => {
  const expired = run({ state: 'failed', error_code: 'routine_approval_expired' })
  open('routines', routine({ last_run: expired, accepted_at: '2026-11-30T07:00:00.000Z' }), [])
  expect(await screen.findByText('Approval expired')).toBeTruthy()
  for (const said of ['Needs you', 'Failed']) expect(screen.queryByText(said)).toBeNull()
  expect(screen.queryByRole('link', { name: /^Answer/ })).toBeNull()
})

test('a proposal on a coding agent is marked for review in the list, in Portuguese too', async () => {
  open('routines', routine(), [])
  expect(await screen.findByText('To review')).toBeTruthy()
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    expect(await screen.findByText('Para revisar')).toBeTruthy()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

const ACCEPTED = '2026-12-01T00:00:00.000Z'
const claude = { provider: 'cli-claude', model_id: 'opus', account: 'claude.3' }

test.each([
  ['no_worker', /no worker container/],
  ['shared_only', /only its shared accounts/],
  ['policy', /agent policy doesn’t allow it/],
])(
  'an accepted routine whose agent can’t be used any more says the real reason and can’t run: %s',
  async (state, said) => {
    open('routines%3A5', routine({ model: claude, accepted_at: ACCEPTED }), [off('claude', state)])
    expect(await screen.findByText(said)).toBeTruthy()
    expect(screen.queryByText(/isn’t connected any more/)).toBeNull()
    for (const name of ['Run now', 'Resume']) expect(button(name).disabled).toBe(true)
    cleanup()
    open('routines%3A5', routine({ model: claude, accepted_at: ACCEPTED, paused_at: null }), [off('claude', state)])
    await screen.findByText(said)
    expect(button('Pause').disabled).toBe(false)
  },
)

test.each([
  ['another account is connected', agent('claude', { accounts: [{ account: 'claude.9', label: '', number: 1 }] })],
  ['none is', off('claude', 'not_connected')],
])('an accepted routine whose account is gone says so and can’t run while %s', async (_, now) => {
  open('routines%3A5', routine({ model: claude, accepted_at: ACCEPTED }), [now])
  expect(await screen.findByText(/This account isn’t connected any more/)).toBeTruthy()
  expect(button('Run now').disabled).toBe(true)
})

test('an accepted routine whose model is refused says so, and one that can run says nothing', async () => {
  open('routines%3A5', routine({ model: claude, accepted_at: ACCEPTED }), [agent('claude', { models: ['default'] })])
  expect(await screen.findByText(/can’t be used here any more/)).toBeTruthy()
  expect(button('Run now').disabled).toBe(true)
  cleanup()
  open('routines%3A5', routine({ model: claude, accepted_at: ACCEPTED }), [agent('claude')])
  expect(await screen.findByText('Claude Code (Work)')).toBeTruthy()
  expect(button('Run now').disabled).toBe(false)
  expect(screen.queryByText(/any more/)).toBeNull()
})

test.each(['claude', 'codex'] as const)(
  'the review of a routine on %s says that it never uses the web tools, in both languages',
  async (cli) => {
    open('routines%3A5', routine({ model: { provider: `cli-${cli}`, model_id: 'default' } }), [agent(cli)])
    expect(await screen.findByText(/^The coding agent’s own web search and page reading/)).toBeTruthy()
    for (const other of [/can also/, /before each scheduled run/]) expect(screen.queryByText(other)).toBeNull()
    expect(screen.queryByText(/git status/) !== null).toBe(cli === 'claude')
    await act(() => setPreferences({ user: 'pt-BR' }))
    try {
      expect(await screen.findByText(/^A busca na web e a leitura de páginas do próprio agente/)).toBeTruthy()
      expect(screen.queryByText(/Também pode/)).toBeNull()
    } finally {
      await act(() => setPreferences({ user: null }))
    }
  },
)

function accepting(first: Routine, reply: 'given' | 'lost') {
  let stored = first
  return open('routines%3A5', first, [agent('claude')], {
    [`GET ${ONE}`]: () => ({ body: stored }),
    [`POST ${ONE}/accept-coding-agent`]: () => {
      stored = { ...stored, version: 8, accepted_at: ACCEPTED }
      return reply === 'given' ? { body: stored } : { status: 502, body: {} }
    },
  })
}

const accept = async () => {
  await screen.findByRole('button', { name: ACCEPT })
  await waitFor(() => expect(button(ACCEPT).disabled).toBe(false))
  fireEvent.click(button(ACCEPT))
}

test('a one-time routine shows its date for review, and accepted after it leads to Run now and not to Resume', async () => {
  const once = { calendar: { at: '09:00', time_zone: 'UTC' }, once_on: '2026-12-08', ended: true }
  accepting(routine({ model: claude, ...once }), 'given')
  const review = within(await screen.findByRole('region', { name: 'Review and accept' }))
  expect(review.getByText(/Once on Dec 8, 2026/)).toBeTruthy()
  await accept()
  expect(await screen.findByText(/The schedule has already ended, so it won’t run by itself/)).toBeTruthy()
  expect(screen.queryByText(/still paused/)).toBeNull()
  expect(button('Resume').disabled).toBe(true)
  await waitFor(() => expect(document.activeElement).toBe(button('Run now')))
})

test('accepting with no button to go on with puts the focus on the notice', async () => {
  accepting(routine({ model: claude, paused_reason: 'admin' }), 'given')
  await accept()
  const said = await screen.findByText(/^Accepted\./)
  await waitFor(() => expect(document.activeElement?.contains(said)).toBe(true))
  expect(document.activeElement).not.toBe(document.body)
})

test('an acceptance whose reply was lost shows the success and not an error', async () => {
  accepting(routine({ model: claude }), 'lost')
  await accept()
  expect(await screen.findByText(/still paused/)).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(button('Resume')))
})

test('an acceptance that failed and was not saved stays an error', async () => {
  const calls = open('routines%3A5', routine({ model: claude }), [agent('claude')], {
    [`POST ${ONE}/accept-coding-agent`]: { status: 502, body: {} },
  })
  await accept()
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(writes(calls)).toHaveLength(1)
  expect(screen.queryByText(/^Accepted\./)).toBeNull()
  expect(button(ACCEPT)).toBeTruthy()
})

test('a question whose chat is not available says what to do, and does not ask for an answer in the list', async () => {
  const asks = run({ waiting: 'approval', waiting_until: '2026-11-30T08:50:00.000Z', conversation_id: null })
  open('routines%3A5', routine({ last_run: asks, model: claude, accepted_at: ACCEPTED }), [agent('claude')])
  expect(await screen.findByText(/If it is in the trash, restore it to answer/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open conversations' }).getAttribute('href')).toBe('/w/1/conversations')
  expect(screen.queryByText('Needs you')).toBeNull()
  expect(screen.queryByRole('link', { name: /^Answer/ })).toBeNull()
})

const cliModels = {
  providers: [
    ...models.providers,
    {
      provider: 'cli-claude',
      name: 'Claude Code',
      scope: 'cli',
      models: [
        { id: 'default', name: 'Claude Code (its default model)' },
        { id: 'opus', name: 'Opus' },
      ],
    },
    { provider: 'cli-grok', name: 'Grok Build', scope: 'cli', models: [{ id: 'default', name: 'Grok model' }] },
    { provider: 'cli-opencode', name: 'OpenCode', scope: 'cli', models: [{ id: 'default', name: 'Open model' }] },
    { provider: 'cli-antigravity', name: 'Antigravity', scope: 'cli', models: [{ id: 'default', name: 'Anti model' }] },
  ],
}

test('a command-line agent is offered only as a coding agent, never as a model', async () => {
  open('routines%3Anew', null, [agent('claude'), agent('codex')], {
    'GET /api/workspaces/1/models': { body: cliModels },
  })
  const model = await select('Model')
  await within(model).findByRole('option', { name: 'Fast model' })
  await within(model).findByRole('option', { name: 'Codex' })
  expect(
    within(model)
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['A model chosen when it runs', 'Claude Code', 'Codex', 'Fast model'])
  expect(within(model).queryByRole('group', { name: /Grok|OpenCode|Antigravity/ })).toBeNull()
})

test('in Portuguese the default model of a coding agent has its Portuguese name', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    open('routines%3Anew', null, [agent('claude'), agent('codex')], {
      'GET /api/workspaces/1/models': { body: cliModels },
    })
    const model = await select('Modelo')
    await within(model).findByRole('option', { name: 'Fast model' })
    await within(model).findByRole('option', { name: 'Claude Code' })
    fireEvent.change(model, { target: { value: 'coding:claude' } })
    const options = within(await select('Modelo do agente de programação')).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Modelo padrão', 'Opus'])
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})
