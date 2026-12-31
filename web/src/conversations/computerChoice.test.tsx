// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, onTestFinished, test, vi } from 'vitest'
import type { AgentComputer, ComputerAgent, ComputerAgents, ComputerNode, ModelRef } from '../api'
import { ComputersContext } from '../browser/computers'
import { expectHere, hereComputer, settleHere } from '../settings/hereComputer'
import { fakeFetch } from '../test/fakes'
import { claimDrafts } from '../uiState'
import { FirstAccount } from './AccountPicker'
import { ModelPicker, type ModelProvider } from './ModelPicker'

const APP = 'Mozilla/5.0 (X11; Linux x86_64) taskto-desktop/1.4.0'
const BROWSER = 'Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0'
const LIST = 'GET /api/workspaces/1/computer-agents'
const CHECK = 'POST /api/me/cli-accounts/claude/check'
const browse = (agent: string) => vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(agent)

const agent = (cli: ComputerAgent['cli'], name: string, state: ComputerAgent['state']): ComputerAgent => ({
  cli,
  name,
  state,
  account: cli,
  slot: 1,
  label: '',
  selection: state === 'connected' ? `${cli}.4` : '',
  model: state === 'not_allowed' ? '' : 'default',
})
const laptop = (more: Partial<AgentComputer> = {}): AgentComputer => ({
  id: 5,
  name: 'Laptop',
  state: 'ready',
  restricted: false,
  agents: [
    agent('claude', 'Claude Code', 'connected'),
    agent('codex', 'Codex', 'signed_out'),
    agent('grok', 'Grok Build', 'not_installed'),
  ],
  ...more,
})
const listed = (...computers: AgentComputer[]): ComputerAgents => ({ blocked: '', computers })
const node = (more: Partial<ComputerNode> = {}) =>
  ({ id: 5, name: 'Laptop', os: 'linux', confirmed: true, online: true, workspaces: [1], ...more }) as ComputerNode
const saved = (more: object) => ({
  id: 'claude',
  cli: 'claude',
  slot: 1,
  label: '',
  name: 'Claude Code',
  available: true,
  state: 'connected',
  auth_method: '',
  limits: [],
  limits_at: null,
  login: null,
  node_id: 5,
  node_name: 'Laptop',
  node_online: true,
  selection: 'claude.7',
  ...more,
})
const providers: ModelProvider[] = [
  { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'default' }] },
]
const routes = (list: ComputerAgents, more: Parameters<typeof fakeFetch>[0] = {}) => ({
  [LIST]: { body: list },
  'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own_else_shared', accounts: [] } },
  'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
  'GET /api/me/nodes': { body: { nodes: [node()], workspaces_off: [] } },
  ...more,
})

function first(onChange = vi.fn(), current?: ModelRef, on = true) {
  render(
    <ComputersContext value={on}>
      <FirstAccount workspace={1} providers={providers} current={current} onChange={onChange} disabled={false} />
    </ComputersContext>,
  )
  return onChange
}
const openMenu = async () => fireEvent.click(await screen.findByRole('button', { name: /^Account:/ }))

beforeEach(() => {
  localStorage.clear()
  claimDrafts(1)
  browse(BROWSER)
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

test('a computer is offered by its name in a browser, with what each coding agent is ready for', async () => {
  fakeFetch(routes(listed(laptop())))
  const onChange = first()
  await openMenu()
  const group = await screen.findByRole('group', { name: 'Laptop' })
  within(group).getByRole('menuitem', { name: /Codex.*Not signed in/ })
  within(group).getByRole('menuitem', { name: /Grok Build.*Not installed/ })
  expect(screen.queryByText(/this computer/i)).toBeNull()
  fireEvent.click(within(group).getByRole('menuitemradio', { name: /Claude Code/ }))
  expect(onChange).toHaveBeenCalledWith({ provider: 'cli-claude', model_id: 'default', account: 'claude.4' })
})

test('the list of computers is asked for only when the menu opens', async () => {
  const calls = fakeFetch(routes(listed(laptop())))
  first()
  await screen.findByRole('button', { name: /^Account:/ })
  expect(calls.some((c) => c.path.includes('computer-agents'))).toBe(false)
  await openMenu()
  await screen.findByRole('group', { name: 'Laptop' })
})

test('with computers turned off nothing is asked and nothing is offered', async () => {
  browse(APP)
  const calls = fakeFetch(routes(listed(laptop())))
  first(vi.fn(), undefined, false)
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/cli-accounts')).toBe(true))
  expect(screen.queryByRole('button', { name: /^Account:/ })).toBeNull()
  expect(calls.some((c) => /computer-agents|nodes/.test(c.path))).toBe(false)
})

test('an agent already signed in on the computer is saved and picked without another sign-in', async () => {
  const list = listed(laptop({ agents: [agent('claude', 'Claude Code', 'signed_in')] }))
  const calls = fakeFetch(routes(list, { [CHECK]: { body: saved({}) } }))
  const onChange = first()
  await openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: /Claude Code/ }))
  await waitFor(() =>
    expect(onChange).toHaveBeenCalledWith({ provider: 'cli-claude', model_id: 'default', account: 'claude.7' }),
  )
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ node_id: 5 })
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('an agent that is signed out leads to its sign-in, and comes back selected', async () => {
  let signedIn = false
  const list = listed(laptop({ agents: [agent('claude', 'Claude Code', 'signed_out')] }))
  const calls = fakeFetch(
    routes(list, {
      [CHECK]: () => ({ body: signedIn ? saved({}) : saved({ state: 'disconnected', selection: undefined }) }),
      'POST /api/me/cli-accounts/claude/login': () => {
        signedIn = true
        return { body: { state: 'connected', url: '', needs_code: false } }
      },
    }),
  )
  const onChange = first()
  await openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: /Claude Code/ }))
  const dialog = await screen.findByRole('dialog', { name: 'Claude Code on Laptop' })
  fireEvent.click(await within(dialog).findByRole('button', { name: /^Sign in to Claude Code/ }))
  await waitFor(() => expect(onChange).toHaveBeenCalledTimes(1))
  expect(onChange.mock.calls[0]?.[0].account).toBe('claude.7')
  expect(calls.find((c) => c.path.endsWith('/login'))?.body).toEqual({ node_id: 5 })
})

test('an account saved on another machine is never picked for this one', async () => {
  const list = listed(laptop({ agents: [agent('claude', 'Claude Code', 'signed_in')] }))
  fakeFetch(routes(list, { [CHECK]: { body: saved({ node_id: 9 }) } }))
  const onChange = first()
  await openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: /Claude Code/ }))
  await screen.findByRole('button', { name: /^Sign in to Claude Code/ })
  expect(onChange).not.toHaveBeenCalled()
})

test.each([
  ['offline', 'Offline', 'Laptop is offline'],
  ['paused', 'Paused', 'Laptop is paused'],
  ['unsafe', 'Refuses new work', 'Laptop refuses new work'],
  ['unanswered', 'Not answering', 'Laptop doesn’t answer'],
] as const)('a computer that is %s says why, and the menu comes back once that changes', async (state, item, title) => {
  let now = listed(laptop({ state, agents: [] }))
  fakeFetch(routes(now, { [LIST]: () => ({ body: now }) }))
  first()
  await openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: new RegExp(item) }))
  const dialog = await screen.findByRole('dialog', { name: title })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Check again' }))
  await within(dialog).findByText('Nothing has changed yet.')
  now = listed(laptop())
  fireEvent.click(within(dialog).getByRole('button', { name: 'Check again' }))
  await screen.findByRole('menuitemradio', { name: /Claude Code/ })
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('an agent that isn’t installed says so and is looked for again', async () => {
  fakeFetch(routes(listed(laptop())))
  first()
  await openMenu()
  fireEvent.click(await screen.findByRole('menuitem', { name: /Grok Build/ }))
  const dialog = await screen.findByRole('dialog', { name: 'Grok Build isn’t installed on Laptop' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Check again' }))
  await within(dialog).findByText('Nothing has changed yet.')
})

test('an agent the policy refuses can’t be chosen and says why', async () => {
  fakeFetch(routes(listed(laptop({ agents: [agent('codex', 'Codex', 'not_allowed')] }))))
  const onChange = first()
  await openMenu()
  const item = await screen.findByRole('menuitem', { name: /Codex.*agent policy/ })
  expect(item.getAttribute('aria-disabled')).toBe('true')
  fireEvent.click(item)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(onChange).not.toHaveBeenCalled()
})

test('in the app the workspace’s refusal is said in place of the computers', async () => {
  browse(APP)
  fakeFetch(routes({ blocked: 'workspace_off', computers: [] }))
  first()
  await openMenu()
  await screen.findByText(/This workspace doesn’t allow computers/)
  expect(screen.queryByRole('menuitem', { name: /Connect this computer/ })).toBeNull()
})

test('in the app an unpaired computer is offered to be connected, and in a browser it isn’t', async () => {
  browse(APP)
  fakeFetch(routes(listed()))
  first()
  await openMenu()
  await screen.findByRole('menuitem', { name: /Connect this computer/ })
  cleanup()
  browse(BROWSER)
  fakeFetch(routes(listed(laptop())))
  first()
  await openMenu()
  await screen.findByRole('group', { name: 'Laptop' })
  expect(screen.queryByRole('menuitem', { name: /Connect this computer/ })).toBeNull()
})

test('only the app, and only for the computer it connected, says this computer', async () => {
  browse(APP)
  expectHere([{ id: 3 }], Date.now() + 60_000)
  settleHere([node({ id: 3 }), node()])
  expect(hereComputer([node({ id: 3 }), node(), node({ id: 6 })])).toBe(5)
  fakeFetch(routes(listed(laptop({ id: 3, name: 'Tower' }), laptop())))
  first()
  await openMenu()
  await screen.findByRole('group', { name: 'This computer: Laptop' })
  screen.getByRole('group', { name: 'Tower' })
  expect(screen.queryByRole('menuitem', { name: /Connect this computer/ })).toBeNull()
  browse(BROWSER)
  expect(hereComputer([node({ id: 3 }), node(), node({ id: 6 })])).toBeNull()
})

test('the app’s own word names this computer in the menu, and one that isn’t in the list changes nothing', async () => {
  browse(APP)
  const page = document.documentElement
  onTestFinished(() => page.removeAttribute('data-taskto-computer'))
  page.setAttribute('data-taskto-computer', '5')
  fakeFetch(routes(listed(laptop({ id: 3, name: 'Tower' }), laptop())))
  first()
  await openMenu()
  await screen.findByRole('group', { name: 'This computer: Laptop' })
  expect(screen.queryByRole('menuitem', { name: /Connect this computer/ })).toBeNull()
  act(() => page.setAttribute('data-taskto-computer', '9'))
  await screen.findByRole('group', { name: 'Laptop' })
  screen.getByRole('menuitem', { name: /Connect this computer/ })
})

test.each([
  ['two computers appeared', [node(), node({ id: 6 })]],
  ['the one that appeared runs another system', [node({ os: 'windows' })]],
])('no computer is taken for this one when %s', (_, nodes) => {
  browse(APP)
  expectHere([], Date.now() + 60_000)
  settleHere(nodes)
  expect(hereComputer([node({ id: 3 }), node(), node({ id: 6 })])).toBeNull()
  settleHere([node()])
  expect(hereComputer([node({ id: 3 }), node(), node({ id: 6 })])).toBeNull()
})

test('the computer remembered belongs to the person who connected it', () => {
  browse(APP)
  expectHere([], Date.now() + 60_000)
  settleHere([node()])
  claimDrafts(2)
  expect(hereComputer([node({ id: 3 }), node(), node({ id: 6 })])).toBeNull()
})

test('the model menu of a conversation saves the login that was picked, not the account it had', async () => {
  const calls = fakeFetch(
    routes(listed(laptop()), {
      'GET /api/me/cli-accounts/switching': { body: { available: [], queue: [] } },
      'PUT /model': (call) => ({ body: call.body }),
    }),
  )
  const claimed = vi.fn()
  const picker = (own: boolean) => (
    <ComputersContext value>
      <ModelPicker
        workspace={1}
        url="/model"
        providers={providers}
        current={{ provider: 'cli-claude', model_id: 'default', account: 'claude-2.1' }}
        claim={() => claimed}
        disabled={false}
        ownLogins={own}
      />
    </ComputersContext>
  )
  const { rerender } = render(picker(false))
  fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
  expect(calls.some((c) => c.path.includes('computer-agents'))).toBe(false)
  rerender(picker(true))
  const group = await screen.findByRole('group', { name: 'Laptop' })
  fireEvent.click(within(group).getByRole('menuitemradio', { name: /Claude Code/ }))
  await waitFor(() => expect(claimed).toHaveBeenCalled())
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({
    provider: 'cli-claude',
    model_id: 'default',
    account: 'claude.4',
  })
})

test('another model of the same coding agent keeps the login picked for a new chat, and another agent’s drops it', async () => {
  fakeFetch(routes(listed(laptop())))
  const onPick = vi.fn()
  const more: ModelProvider[] = [
    {
      provider: 'cli-claude',
      name: 'Claude Code',
      scope: 'cli',
      models: [
        { id: 'default', name: 'default' },
        { id: 'opus', name: 'Opus' },
      ],
    },
    { provider: 'cli-codex', name: 'Codex', scope: 'cli', models: [{ id: 'default', name: 'Codex default' }] },
  ]
  render(
    <ModelPicker
      workspace={1}
      providers={more}
      current={{ provider: 'cli-claude', model_id: 'default', account: 'claude.4' }}
      onPick={onPick}
      disabled={false}
    />,
  )
  const pick = async (agent: string, name: RegExp) => {
    fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
    const group = await screen.findByRole('group', { name: agent })
    fireEvent.click(within(group).getByRole('menuitemradio', { name }))
  }
  await pick('Claude Code', /Opus/)
  expect(onPick).toHaveBeenLastCalledWith({ provider: 'cli-claude', model_id: 'opus', account: 'claude.4' })
  await pick('Codex', /Default model/)
  expect(onPick).toHaveBeenLastCalledWith({ provider: 'cli-codex', model_id: 'default' })
})
