// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { CliAccount } from '../api'
import { isNonPresencePost } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { PermissionMenu } from './CliPermissions'
import { ConversationView } from './ConversationView'
import { ModelPicker } from './ModelPicker'

const base = '/api/workspaces/1/conversations/7'
const conversation = { id: 7, workspace_id: 1, title: 'Talk', role: 'owner', owner: { id: 1, name: 'Ana' } }
type Answer = { status?: number; body: unknown }
const deferred = () => {
  let resolve!: (answer: Answer) => void
  const promise = new Promise<Answer>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

const names = ['Alpha', 'Beta', 'Gamma', 'Delta', 'Epsilon', 'Zeta', 'Eta', 'Theta', 'Iota']
const many = {
  provider: 'script',
  name: 'Script',
  scope: 'instance',
  models: names.map((name) => ({ id: name.toLowerCase(), name })),
}
const few = {
  provider: 'script',
  name: 'Script',
  scope: 'instance',
  models: [
    { id: 'big', name: 'Big', context_window: 1_500_000, reasoning: true },
    { id: 'plain', name: 'Plain' },
  ],
}
const codex = { provider: 'cli-codex', name: 'Codex', scope: 'cli', models: [{ id: 'default', name: 'its default' }] }
const connected: CliAccount = {
  id: 'codex',
  cli: 'codex',
  slot: 1,
  label: '',
  name: 'Codex',
  available: true,
  state: 'connected',
  auth_method: '',
  limits: [],
  limits_at: null,
  login: null,
  node_id: null,
  node_name: '',
  node_online: false,
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function setup(
  providers: unknown[],
  current: { provider: string; model_id: string },
  extra: Parameters<typeof fakeFetch>[0] = {},
  meta: Record<string, unknown> = {},
) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: { ...conversation, cli_permissions: 'ask', ...meta } },
    'GET /api/workspaces/1/models': { body: { providers } },
    [`GET ${base}/model`]: { body: current },
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
    'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [connected] } },
    [`GET ${base}/cli-permissions`]: { body: { requests: [] } },
    ...extra,
  })
  const streams = fakeStreams()
  const props = { workspace: 1, backHref: '/', onChanged: () => {}, streams: streams.factory }
  const rendered = render(<ConversationView {...props} id={7} />)
  return { calls, streams, props, ...rendered }
}

const modelChip = () => screen.findByRole('button', { name: /^Model:/ })
const value = (chip: HTMLElement) => chip.querySelector('.ui-menu-button-value')?.textContent

test('a model shows its context window and whether it reasons, in the language of the page', async () => {
  setup([few], { provider: 'script', model_id: 'plain' })
  fireEvent.click(await modelChip())
  const menu = await screen.findByRole('menu', {
    description: 'Switching keeps this conversation. The history available to the new model can vary.',
  })
  expect(
    within(menu).getByRole('menuitemradio', {
      name: 'Plain',
      description: 'AI service: responds using taskto.ai’s tools.',
    }),
  ).toBeTruthy()
  const meta = (name: string) =>
    within(menu)
      .getByRole('menuitemradio', { name: new RegExp(name) })
      .querySelector('.ui-chat-model-meta')?.textContent
  expect(meta('Big')).toBe('1.5M token context, Supports reasoning')
  expect(meta('Plain')).toBeUndefined()
  expect(within(menu).queryByRole('searchbox')).toBeNull()
  expect(within(menu).queryByLabelText('Search models')).toBeNull()
})

test('a long list is searchable: the search takes focus, typing stays in it, Enter picks the first match and sends nothing', async () => {
  const { calls } = setup([many], { provider: 'script', model_id: 'alpha' })
  const chip = await modelChip()
  fireEvent.click(chip)
  const search = (await screen.findByLabelText('Search models')) as HTMLInputElement
  await waitFor(() => expect(document.activeElement).toBe(search))

  fireEvent.change(search, { target: { value: 'eta' } })
  fireEvent.keyDown(search, { key: 'e' })
  expect(document.activeElement).toBe(search)
  const menu = screen.getByRole('menu')
  expect(
    within(menu)
      .getAllByRole('menuitemradio')
      .map((o) => o.textContent),
  ).toEqual(['Beta', 'Zeta', 'Eta', 'Theta'])
  expect(within(menu).getByRole('status').textContent).toBe('4 models found')

  fireEvent.keyDown(search, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(within(menu).getAllByRole('menuitemradio')[0])
  fireEvent.keyDown(document.activeElement as Element, { key: 'ArrowUp' })
  expect(document.activeElement).toBe(search)

  fireEvent.change(search, { target: { value: 'zzz' } })
  expect(within(menu).queryAllByRole('menuitemradio')).toHaveLength(0)
  expect(within(menu).getByRole('status').textContent).toBe('No model matches your search.')

  fireEvent.change(search, { target: { value: 'gam' } })
  expect(fireEvent.keyDown(search, { key: 'Enter' })).toBe(false)
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { provider: 'script', model_id: 'gamma' },
    ]),
  )
  expect(calls.filter(isNonPresencePost)).toHaveLength(0)
  await waitFor(() => expect(value(chip)).toBe('Gamma'))
  expect(document.activeElement).toBe(chip)
})

test('Escape in the search closes the menu and puts focus back on the chip', async () => {
  setup([many], { provider: 'script', model_id: 'alpha' })
  const chip = await modelChip()
  fireEvent.click(chip)
  const search = await screen.findByLabelText('Search models')
  fireEvent.keyDown(search, { key: 'Escape' })
  await waitFor(() => expect(chip.getAttribute('aria-expanded')).toBe('false'))
  expect(document.activeElement).toBe(chip)
})

test('Home and End in the search move the caret, not the menu', async () => {
  setup([many], { provider: 'script', model_id: 'alpha' })
  fireEvent.click(await modelChip())
  const search = await screen.findByLabelText('Search models')
  expect(fireEvent.keyDown(search, { key: 'Home' })).toBe(true)
  expect(fireEvent.keyDown(search, { key: 'End' })).toBe(true)
  expect(document.activeElement).toBe(search)
})

test('the chip stays focusable while a choice is saved, and a second choice made meanwhile is ignored', async () => {
  const save = deferred()
  const { calls } = setup(
    [many],
    { provider: 'script', model_id: 'alpha' },
    { [`PUT ${base}/model`]: () => save.promise },
  )
  const chip = await modelChip()
  fireEvent.click(chip)
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Beta' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  expect((chip as HTMLButtonElement).disabled).toBe(false)
  expect(chip.getAttribute('aria-busy')).toBe('true')
  expect(document.activeElement).toBe(chip)

  fireEvent.click(chip)
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Gamma' }))
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
  await act(async () => save.resolve({ body: { provider: 'script', model_id: 'beta' } }))
  await waitFor(() => expect(value(chip)).toBe('Beta'))
  expect(chip.getAttribute('aria-busy')).toBeNull()
  await act(async () => {})
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
  expect(value(chip)).toBe('Beta')
})

test('a model the server no longer lists shows on the chip as unavailable and is not a choice', async () => {
  setup([few], { provider: 'script', model_id: 'gone' })
  const chip = await modelChip()
  expect(value(chip)).toBe('gone (script, not available)')
  fireEvent.click(chip)
  const row = await screen.findByRole('menuitemradio', { name: 'gone (script, not available)' })
  expect(row.getAttribute('aria-disabled')).toBe('true')
  expect(row.getAttribute('aria-checked')).toBe('true')
})

const permissionsChip = () => screen.findByRole('button', { name: /^Permissions:/ })

test('only the owner of the conversation gets the model and permissions chips, and only on a CLI model while it is open', async () => {
  const cli = [many, codex]
  const current = { provider: 'cli-codex', model_id: 'default' }
  const opened = setup(cli, current)
  expect(value(await permissionsChip())).toBe('Asks first')
  opened.unmount()

  for (const [meta, why] of [
    [{ role: 'participant' }, 'a participant'],
    [{ role: 'viewer' }, 'a viewer'],
    [{ archived_at: '2026-11-18T10:00:00.000Z' }, 'an archived conversation'],
  ] as const) {
    const view = setup(cli, current, {}, meta)
    await screen.findByRole('heading', { name: 'Talk' })
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Permissions:/ }), why).toBeNull())
    if (meta.role) expect(screen.queryByRole('button', { name: /^Model:/ }), why).toBeNull()
    view.unmount()
  }

  setup(cli, { provider: 'script', model_id: 'alpha' })
  await modelChip()
  expect(screen.queryByRole('button', { name: /^Permissions:/ })).toBeNull()
})

test('Allow all stays unchosen until it is confirmed, and Cancel puts focus back on the chip', async () => {
  const { calls } = setup([codex], { provider: 'cli-codex', model_id: 'default' })
  const chip = await permissionsChip()
  fireEvent.click(chip)
  fireEvent.click(
    await screen.findByRole('menuitemradio', { name: 'Let Codex act without asking in this conversation' }),
  )
  const dialog = await screen.findByRole('alertdialog')
  expect(value(chip)).toBe('Asks first')
  fireEvent.keyDown(dialog, { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
  expect(document.activeElement).toBe(chip)
  expect(value(chip)).toBe('Asks first')
})

test('a confirmation left open on one conversation does nothing once another is shown', async () => {
  const { calls, rerender, props } = setup(
    [codex],
    { provider: 'cli-codex', model_id: 'default' },
    {
      'GET /api/workspaces/1/conversations/8': { body: { ...conversation, id: 8, cli_permissions: 'ask' } },
      'GET /api/workspaces/1/conversations/8/model': { body: { provider: 'cli-codex', model_id: 'default' } },
      'GET /api/workspaces/1/conversations/8/cli-permissions': { body: { requests: [] } },
    },
  )
  fireEvent.click(await permissionsChip())
  fireEvent.click(
    await screen.findByRole('menuitemradio', { name: 'Let Codex act without asking in this conversation' }),
  )
  await screen.findByRole('alertdialog')
  rerender(<ConversationView {...props} id={8} />)
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(value(await permissionsChip())).toBe('Asks first')
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
})

test('a failed change tells the owner and leaves the chip on what the server holds', async () => {
  const { calls } = setup(
    [codex],
    { provider: 'cli-codex', model_id: 'default' },
    {
      [`PATCH ${base}`]: { status: 500, body: { error: 'could not save', code: 'internal' } },
    },
  )
  const chip = await permissionsChip()
  fireEvent.click(chip)
  fireEvent.click(
    await screen.findByRole('menuitemradio', { name: 'Let Codex act without asking in this conversation' }),
  )
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Allow everything' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
  expect((await screen.findByRole('alert')).textContent).not.toBe('')
  expect(value(chip)).toBe('Asks first')
  expect((chip as HTMLButtonElement).disabled).toBe(false)
})

test('the permissions chip is described by what it means, and the menu explains each choice', async () => {
  const asking = setup([codex], { provider: 'cli-codex', model_id: 'default' })
  expect(value(await permissionsChip())).toBe('Asks first')
  expect(screen.queryByText(/It runs commands, edits files and fetches pages without asking/)).toBeNull()
  await screen.findByRole('button', { name: 'Permissions: Asks first', description: /You approve each command/ })
  asking.unmount()

  setup([codex], { provider: 'cli-codex', model_id: 'default' }, {}, { cli_permissions: 'allow_all' })
  const acts = /It runs commands, edits files and fetches pages without asking/
  const chip = await screen.findByRole('button', { name: 'Permissions: Acts without asking', description: acts })
  expect(value(chip)).toBe('Acts without asking')
  expect(chip.querySelector('svg.ui-chat-mark')).toBeTruthy()
  fireEvent.click(chip)
  const menu = await screen.findByRole('menu')
  within(menu).getByRole('menuitemradio', { name: 'Ask before acting', description: /You approve each command/ })
  within(menu).getByRole('menuitemradio', { name: /^Let Codex act without asking/, description: acts, checked: true })
})

test('asking is promised for a coding agent only: with the built-in assistant the chip and the menu say so', async () => {
  const promise = /^You approve each command/
  const condition = /^If a coding agent answers here, you approve each command/
  fakeFetch({})
  for (const [cli, says] of [
    ['codex', promise],
    [null, condition],
  ] as const) {
    const view = render(<PermissionMenu workspace={1} cli={cli} allowAll={false} disabled={false} onPick={() => {}} />)
    const chip = await screen.findByRole('button', { name: 'Permissions: Asks first', description: says })
    fireEvent.click(chip)
    const menu = await screen.findByRole('menu')
    within(menu).getByRole('menuitemradio', { name: 'Ask before acting', description: says })
    view.unmount()
  }
})

test('a coding agent that can’t ask says on the box why it does not run yet', async () => {
  const antigravity = { ...codex, provider: 'cli-antigravity', name: 'Antigravity' }
  setup([antigravity], { provider: 'cli-antigravity', model_id: 'default' })
  const needed = /It runs here only after you allow everything/
  await screen.findByText(needed, { selector: '.ui-chat-model-note' })
  fireEvent.click(await screen.findByRole('button', { name: 'Permissions: Asks first', description: needed }))
  const menu = await screen.findByRole('menu')
  within(menu).getByRole('menuitemradio', { name: 'Ask before acting', description: needed })
  expect(screen.queryByText(/you approve each command/i)).toBeNull()
})

test('the model chip is short on screen and keeps its full name for a screen reader and its tooltip', async () => {
  setup([codex], { provider: 'cli-codex', model_id: 'default' })
  const chip = await screen.findByRole('button', { name: 'Model: Codex: default model' })
  expect(value(chip)).toBe('Codex')
  expect(screen.getAllByText('Codex: default model').some((el) => el.getAttribute('role') === 'tooltip')).toBe(true)
})

test('who answers comes before how: account, then model, then permissions, and the tools after them', async () => {
  setup(
    [codex],
    { provider: 'cli-codex', model_id: 'default' },
    {
      'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own' } },
      'GET /api/me/cli-accounts': {
        body: { enabled: true, mode: 'local', accounts: [{ ...connected, label: 'Work', selection: 'own:codex:1' }] },
      },
    },
  )
  const account = await screen.findByRole('button', { name: /^Account:/ })
  const order = [
    account,
    await modelChip(),
    await permissionsChip(),
    screen.getByRole('button', { name: /^Mention/ }),
    screen.getByRole('button', { name: 'Send' }),
  ]
  for (const [i, el] of order.slice(1).entries())
    expect(order[i].compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

test('a choice from a menu that was open when the picker was disabled sends nothing', async () => {
  const calls = fakeFetch({ [`PUT ${base}/model`]: (call) => ({ body: call.body }) })
  const props = {
    workspace: 1,
    url: `${base}/model`,
    providers: [few],
    current: { provider: 'script', model_id: 'plain' },
    cli: null,
    claim: () => () => {},
  }
  const { rerender } = render(<ModelPicker {...props} disabled={false} />)
  fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
  const row = await screen.findByRole('menuitemradio', { name: /Big/ })
  rerender(<ModelPicker {...props} disabled />)
  fireEvent.click(row)
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(0)
})

test('arrow keys in the search while an input method is composing leave focus in it', async () => {
  setup([many], { provider: 'script', model_id: 'alpha' })
  fireEvent.click(await modelChip())
  const search = await screen.findByLabelText('Search models')
  fireEvent.keyDown(search, { key: 'ArrowDown', isComposing: true })
  expect(document.activeElement).toBe(search)
  fireEvent.keyDown(search, { key: 'ArrowDown' })
  expect(document.activeElement).not.toBe(search)
})
