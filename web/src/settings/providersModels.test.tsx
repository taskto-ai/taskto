// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, ProviderAccount, ProviderModelList, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { chooseFromMenu } from '../test/ui'
import { SettingsPage } from './SettingsPage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const key = 'fake-provider-key-for-tests'

const catalogue: ProviderModelList = {
  models: [
    { id: 'alpha/small', name: 'alpha/small' },
    { id: 'zeta/big', name: 'Zeta: Big', context_window: 200000, max_tokens: 32768, images: true },
  ],
}

const saved: ProviderAccount = {
  id: 9,
  scope: 'user',
  provider: 'u1-gateway',
  name: 'gateway',
  display_name: 'Gateway',
  kind: 'openai-compatible',
  base_url: 'https://llm.example.com/v1',
  api_key: 'set',
  models: [{ id: 'alpha/small' }],
  created_at: '',
  updated_at: '',
}

function dialog() {
  return within(screen.getByRole('dialog'))
}

async function addOwnAccount() {
  const own = await screen.findByRole('region', { name: 'Your own AI services' })
  fireEvent.click(await within(own).findByRole('button', { name: 'Add an AI service' }))
  return within(await screen.findByRole('dialog'))
}

test('a new account finds its endpoint’s models, and a ticked one is saved with what the endpoint said of it', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': { body: catalogue },
    'POST /api/me/providers': { status: 201, body: saved },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  fireEvent.change(d.getByLabelText(/^Name/), { target: { value: 'gateway' } })
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.change(d.getByLabelText(/^API key/), { target: { value: key } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))

  const big = await d.findByRole('checkbox', { name: /zeta\/big/ })
  expect(d.getByText('200K context')).toBeTruthy()
  expect(calls.find((c) => c.path === '/api/me/providers/listed-models')?.body).toEqual({
    base_url: 'https://llm.example.com/v1',
    api_key: key,
  })
  fireEvent.change(d.getByRole('searchbox', { name: 'Search models' }), { target: { value: 'zeta' } })
  expect(d.queryByRole('checkbox', { name: /alpha\/small/ })).toBeNull()
  fireEvent.click(big)
  fireEvent.click(d.getByRole('button', { name: 'Add a model by ID' }))
  expect((d.getByLabelText(/^Models/) as HTMLTextAreaElement).value).toBe('zeta/big')
  expect(d.getByRole('status').textContent).toContain('1 of at most 100 offered')

  fireEvent.click(d.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/me/providers')).toBe(true))
  const created = calls.find((c) => c.method === 'POST' && c.path === '/api/me/providers')
  expect(created?.body).toMatchObject({
    models: [{ id: 'zeta/big', name: 'Zeta: Big', context_window: 200000, max_tokens: 32768, images: true }],
  })
})

test('a saved account shows its stored list, refreshes with its stored key, and an untick leaves the model out', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [saved] } },
    'GET /api/me/providers/9/listed-models': { body: { ...catalogue, fetched_at: '2026-12-06T12:00:00.000Z' } },
    'POST /api/me/providers/9/listed-models': { body: { models: [{ id: 'fresh', name: 'fresh' }] } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  await screen.findByText('Gateway')
  chooseFromMenu('More actions for Gateway', 'Edit')
  const d = dialog()
  const small = await d.findByRole('checkbox', { name: /alpha\/small/ })
  expect((small as HTMLInputElement).checked).toBe(true)
  fireEvent.click(small)
  expect((d.getByLabelText(/^Models/) as HTMLTextAreaElement).value).toBe('')

  fireEvent.click(d.getByRole('button', { name: 'Refresh' }))
  await d.findByRole('checkbox', { name: /fresh/ })
  const refresh = calls.find((c) => c.method === 'POST' && c.path === '/api/me/providers/9/listed-models')
  expect(refresh?.body).toBeUndefined()
  expect(calls.some((c) => c.path === '/api/me/providers/listed-models')).toBe(false)
})

test('an endpoint that refuses the key says so, and the typed IDs still work', async () => {
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': {
      status: 502,
      body: { error: 'x', code: 'endpoint_key_refused', params: { status: 401 } },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  expect((d.getByRole('button', { name: 'Find models' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))
  expect(await d.findByText('The AI service answered 401: check the API key.')).toBeTruthy()
  expect(d.getByLabelText(/^Models/)).toBeTruthy()
})

test('a list belongs to the address and key it was asked with, even when it answers after they changed', async () => {
  let answer!: (reply: { body: ProviderModelList }) => void
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': () =>
      new Promise<{ body: ProviderModelList }>((resolve) => {
        answer = resolve
      }),
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  const url = d.getByLabelText(/^Address of the AI service/)
  fireEvent.change(url, { target: { value: 'https://a.example.com/v1' } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))
  fireEvent.change(url, { target: { value: 'https://b.example.com/v1' } })
  answer({ body: catalogue })
  await waitFor(() =>
    expect((d.getByRole('button', { name: 'Find models' }) as HTMLButtonElement).disabled).toBe(false),
  )
  expect(d.queryByRole('checkbox', { name: /zeta\/big/ })).toBeNull()

  fireEvent.change(url, { target: { value: 'https://a.example.com/v1' } })
  expect(await d.findByRole('checkbox', { name: /zeta\/big/ })).toBeTruthy()
  fireEvent.change(d.getByLabelText(/^API key/), { target: { value: key } })
  expect(d.queryByRole('checkbox', { name: /zeta\/big/ })).toBeNull()
})

test('an endpoint that lists no model says so', async () => {
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': { body: { models: [] } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))
  await waitFor(() => expect(d.getByRole('status').textContent).toContain('The service lists 0 models.'))
  expect(d.getByRole('button', { name: 'Refresh' })).toBeTruthy()
})

test('a ticked model keeps what the endpoint said of it when a later Refresh leaves it out', async () => {
  let lists = [catalogue, { models: [{ id: 'alpha/small', name: 'alpha/small' }] }]
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': () => {
      const [first, ...rest] = lists
      lists = rest
      return { body: first }
    },
    'POST /api/me/providers': { status: 201, body: saved },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  fireEvent.change(d.getByLabelText(/^Name/), { target: { value: 'gateway' } })
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))
  fireEvent.click(await d.findByRole('checkbox', { name: /zeta\/big/ }))
  fireEvent.click(d.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(d.queryByRole('checkbox', { name: /zeta\/big/ })).toBeNull())
  fireEvent.click(d.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/me/providers')).toBe(true))
  expect(calls.find((c) => c.method === 'POST' && c.path === '/api/me/providers')?.body).toMatchObject({
    models: [{ id: 'zeta/big', name: 'Zeta: Big', context_window: 200000, max_tokens: 32768 }],
  })
})

test('the preset keeps the typed name and models but sets its own address, and its hint follows the address', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers': { status: 201, body: saved },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  const address = d.getByLabelText(/^Address of the AI service/) as HTMLInputElement
  fireEvent.change(d.getByLabelText(/^Name/), { target: { value: 'Company AI' } })
  fireEvent.change(address, { target: { value: 'https://other.example.com/v1' } })
  fireEvent.change(d.getByLabelText(/^Models/), { target: { value: 'local-model' } })
  fireEvent.click(d.getByRole('button', { name: 'Use OpenCode Go' }))
  expect((d.getByLabelText(/^Name/) as HTMLInputElement).value).toBe('Company AI')
  expect(address.value).toBe('https://opencode.ai/inference/go/openai/v1')
  expect((d.getByLabelText(/^Models/) as HTMLTextAreaElement).value).toBe('local-model')
  expect(d.getByText(/covered by your OpenCode Go subscription/)).toBeTruthy()

  fireEvent.change(address, { target: { value: 'https://other.example.com/v1' } })
  expect(d.queryByText(/covered by your OpenCode Go subscription/)).toBeNull()

  fireEvent.change(address, { target: { value: 'https://opencode.ai/inference/go/openai/v1' } })
  expect(d.getByText(/covered by your OpenCode Go subscription/)).toBeTruthy()
  fireEvent.click(d.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/me/providers')).toBe(true))
  expect(calls.find((c) => c.method === 'POST' && c.path === '/api/me/providers')?.body).toMatchObject({
    name: expect.stringMatching(/^s-[a-f0-9]{32}$/),
    display_name: 'Company AI',
    base_url: 'https://opencode.ai/inference/go/openai/v1',
    models: [{ id: 'local-model' }],
  })
})

test('a name of only spaces is refused with a message and nothing is sent', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers': { status: 201, body: saved },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  const name = d.getByLabelText(/^Name/) as HTMLInputElement
  fireEvent.change(name, { target: { value: '   ' } })
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.change(d.getByLabelText(/^Models/), { target: { value: 'alpha/small' } })
  fireEvent.click(d.getByRole('button', { name: 'Add' }))
  expect(await d.findByText('Enter a name for this AI service.')).toBeTruthy()
  expect(document.activeElement).toBe(name)
  expect(calls.some((c) => c.method === 'POST' && c.path === '/api/me/providers')).toBe(false)

  fireEvent.change(name, { target: { value: 'Gateway' } })
  expect(d.queryByText('Enter a name for this AI service.')).toBeNull()
})

test('opening the model ID box moves the keyboard into it', async () => {
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers/listed-models': { body: catalogue },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  const d = await addOwnAccount()
  fireEvent.change(d.getByLabelText(/^Address of the AI service/), { target: { value: 'https://llm.example.com/v1' } })
  fireEvent.click(d.getByRole('button', { name: 'Find models' }))
  fireEvent.click(await d.findByRole('checkbox', { name: /zeta\/big/ }))
  fireEvent.click(d.getByRole('button', { name: 'Add a model by ID' }))
  const box = d.getByLabelText(/^Models/)
  await waitFor(() => expect(document.activeElement).toBe(box))
})

test('a saved model the service no longer lists stays visible in the form', async () => {
  const gone: ProviderAccount = { ...saved, models: [{ id: 'alpha/small' }, { id: 'hand-typed' }] }
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [gone] } },
    'GET /api/me/providers/9/listed-models': { body: { ...catalogue, fetched_at: '2026-12-06T12:00:00.000Z' } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="providers" />)
  await screen.findByText('Gateway')
  chooseFromMenu('More actions for Gateway', 'Edit')
  const d = dialog()
  await d.findByRole('checkbox', { name: /alpha\/small/ })
  expect((d.getByLabelText(/^Models/) as HTMLTextAreaElement).value).toBe('alpha/small\nhand-typed')
  expect(d.queryByRole('button', { name: 'Add a model by ID' })).toBeNull()
})

test('the form and preset are available in Brazilian Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    fakeFetch({
      'GET /api/workspaces/1/providers': { body: { providers: [] } },
      'GET /api/me/providers': { body: { providers: [] } },
    })
    render(<SettingsPage me={me} workspace={admin} tab="providers" />)
    const own = await screen.findByRole('region', { name: 'Seus próprios serviços de IA' })
    fireEvent.click(within(own).getByRole('button', { name: 'Adicionar um serviço de IA' }))
    const d = within(await screen.findByRole('dialog'))
    fireEvent.click(d.getByRole('button', { name: 'Usar OpenCode Go' }))
    expect((d.getByLabelText(/^Nome/) as HTMLInputElement).value).toBe('OpenCode Go')
    expect((d.getByLabelText(/^Endereço do serviço de IA/) as HTMLInputElement).value).toContain('opencode.ai')
    expect(d.getByText(/assinatura OpenCode Go/)).toBeTruthy()
  } finally {
    cleanup()
    await act(() => setPreferences({ user: 'en' }))
  }
})
