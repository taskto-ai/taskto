// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerModels, ComputerNode, Me, Workspace } from '../api'
import { t } from '../i18n'
import { endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  computers: true,
}
const node: ComputerNode = {
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: '',
  install: 'user',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: true,
  last_seen_at: null,
  last_address: null,
  doctor: null,
}
const model = (id: string, over: object = {}) => ({
  id,
  name: id,
  context: 65536,
  context_max: 131072,
  tools: true,
  images: false,
  tools_off: '',
  ...over,
})
const words = (key: string, params = {}) =>
  t(`settings.computers.models.${key}` as Parameters<typeof t>[0], { name: 'Studio laptop', ...params })

let state: ComputerModels
let put: { status?: number; body?: object }
let refreshed: { status?: number; body?: object } | null
let calls: Call[]

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
  state = { on: false, computer: 'offered', program: 'ollama', models: [model('large')] }
  put = { status: 204 }
  refreshed = null
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

async function open(over: Partial<ComputerNode> = {}) {
  calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [{ ...node, ...over }], workspaces_off: [] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    'GET /api/me/nodes/7/model': () => ({ body: state }),
    'POST /api/me/nodes/7/model/refresh': () => refreshed ?? { body: state },
    'PUT /api/me/nodes/7/model': () => put,
    'DELETE /api/me/nodes/7/model': () => ({ status: 204 }),
  })
  render(<SettingsPage me={me} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Models Studio laptop' }))
  const dialog = await screen.findByRole('dialog', { name: words('title') })
  await within(dialog).findByText(words('atComputer'))
  await act(async () => {})
  return dialog
}
const changes = () => calls.filter((c) => c.method !== 'GET').map((c) => [c.method, c.path, c.body])
const button = (key: string) => screen.queryByRole<HTMLButtonElement>('button', { name: words(key) })
const password = () => screen.getByLabelText(new RegExp(t('settings.computers.password')))

test('turning it on says where the chats go and needs the password, which is sent once', async () => {
  const dialog = await open()
  for (const key of ['consentKept', 'consentProgram', 'askAgain']) expect(dialog.textContent).toContain(words(key))
  expect(button('turnOn')?.disabled).toBe(true)
  fireEvent.submit(dialog.querySelector('form') as HTMLFormElement)
  expect(changes()).toEqual([])
  fireEvent.change(password(), { target: { value: 'secret' } })
  state = { ...state, on: true }
  fireEvent.click(button('turnOn') as HTMLButtonElement)
  const off = await screen.findByRole('button', { name: words('turnOff') })
  await waitFor(() => expect(document.activeElement).toBe(off))
  expect(changes()).toEqual([['PUT', '/api/me/nodes/7/model', { password: 'secret' }]])
  expect(dialog.textContent).not.toContain(words('consentKept'))
})

test('a refusal is said, and nothing shows as on', async () => {
  put = { status: 409, body: { error: 'no', code: 'node_model_program' } }
  await open()
  fireEvent.change(password(), { target: { value: 'secret' } })
  fireEvent.click(button('turnOn') as HTMLButtonElement)
  expect(await screen.findByText(t('errors.node_model_program'))).toBeTruthy()
  expect(button('turnOff')).toBeNull()
})

test('turning it off needs no password', async () => {
  state = { ...state, on: true }
  await open()
  expect(screen.queryByLabelText(new RegExp(t('settings.computers.password')))).toBeNull()
  state = { ...state, on: false }
  fireEvent.click(button('turnOff') as HTMLButtonElement)
  await waitFor(() => expect(document.activeElement).toBe(password()))
  expect(changes()).toEqual([['DELETE', '/api/me/nodes/7/model', undefined]])
})

test.each([
  'offline',
  'unsupported',
  'paused',
  'unsafe',
  'program_unreachable',
  'program_key',
  'unknown',
  'something_new',
])('a computer that is %s says so in words, with no way to turn it on and no command', async (computer) => {
  state = { on: false, computer, program: '', models: [] }
  const dialog = await open()
  const key = computer === 'something_new' ? 'unknown' : computer
  expect(dialog.textContent).toContain(words(`state.${key}.text`))
  expect(dialog.textContent).toContain(words(`state.${key}.badge`))
  expect(button('turnOn')).toBeNull()
  expect(dialog.querySelector('code')).toBeNull()
})

test('with no program set there it points to the app, gives the commands, and has no address to type', async () => {
  state = { on: false, computer: 'off', program: '', models: [] }
  const dialog = await open()
  expect(dialog.textContent).toContain(words('state.off.text'))
  expect([...dialog.querySelectorAll('code')].map((c) => c.textContent)).toEqual([
    '~/.local/share/taskto/node/bin/taskto node model set ollama',
    '~/.local/share/taskto/node/bin/taskto node model set lmstudio',
    '~/.local/share/taskto/node/bin/taskto node model set other --address 127.0.0.1:8080',
  ])
  expect(within(dialog).queryAllByRole('textbox')).toEqual([])
  expect(within(dialog).queryByRole('link')).toBeNull()
})

test('each model says whether it uses tools, and why not', async () => {
  state = {
    ...state,
    on: true,
    models: [
      model('large', { images: true }),
      model('plain', { tools: false, tools_off: 'unsupported' }),
      model('small', { context: 4096, tools_off: 'context_small' }),
      model('unseen', { context: null, tools_off: 'context_unknown' }),
    ],
  }
  const dialog = await open()
  const rows = within(within(dialog).getByRole('list', { name: words('list') })).getAllByRole('listitem')
  const min = { min: '32,000' }
  for (const [i, badge, detail] of [
    [0, 'tools', words('images')],
    [1, 'noTools', words('toolsOff.unsupported')],
    [2, 'noTools', words('toolsOff.context_small', min)],
    [3, 'noTools', words('toolsOff.context_unknown')],
  ] as const) {
    expect(rows[i].textContent).toContain(words(badge))
    expect(rows[i].textContent).toContain(detail)
  }
  expect(rows[2].textContent).toContain(words('context', { size: '4,096' }))
  expect(dialog.textContent).toContain(words('raise.ollama'))
  expect(dialog.textContent).not.toContain(words('link'))
})

test('a model that can never hold enough context gets no advice to raise it', async () => {
  state = { ...state, models: [model('tiny', { context: null, context_max: 8192, tools_off: 'context_small' })] }
  const dialog = await open()
  expect(dialog.textContent).toContain(words('context', { size: '8,192' }))
  expect(dialog.textContent).not.toContain(words('raise.ollama'))
})

test('LM Studio’s models come with the note about linked devices', async () => {
  state = { ...state, program: 'lmstudio' }
  expect((await open()).textContent).toContain(words('link'))
})

test('refresh reads the computer again, and a computer that went away is shown as such', async () => {
  state = { ...state, on: true }
  const dialog = await open()
  const refresh = within(dialog).getByRole('button', { name: t('settings.computers.refresh') })
  state = { ...state, models: [model('large'), model('newer')] }
  fireEvent.click(refresh)
  expect(await within(dialog).findByText('newer')).toBeTruthy()
  refreshed = { status: 409, body: { error: 'away', code: 'node_offline' } }
  state = { ...state, computer: 'offline', program: '' }
  fireEvent.click(refresh)
  expect(await within(dialog).findByText(words('state.offline.text'))).toBeTruthy()
  expect(within(dialog).getByText(words('last'))).toBeTruthy()
  expect(within(dialog).queryByRole('alert')).toBeNull()
  expect(changes()).toEqual([
    ['POST', '/api/me/nodes/7/model/refresh', {}],
    ['POST', '/api/me/nodes/7/model/refresh', {}],
  ])
})

test('a computer that serves no workspace says why no chat has its models', async () => {
  state = { ...state, on: true }
  expect((await open({ workspaces: [] })).textContent).toContain(words('noWorkspace'))
})

test('another program: what nobody stated is said with where to state it, and that it may use a cloud', async () => {
  const path = '/home/me/models/a-very-long-name-of-a-model-file.gguf'
  state = {
    ...state,
    program: 'other',
    models: [
      model(path, { tools: null, tools_off: 'unsupported' }),
      model('unsaid', { context: null, tools_off: 'context_unknown' }),
    ],
  }
  const dialog = await open()
  for (const key of ['toolsOffOther.unsupported', 'toolsOffOther.context_unknown', 'raise.other', 'cloud'])
    expect(dialog.textContent).toContain(words(key))
  expect(dialog.textContent).not.toContain(words('link'))
  expect(within(dialog).getByText(path).className).toBe('computers-name')
})
