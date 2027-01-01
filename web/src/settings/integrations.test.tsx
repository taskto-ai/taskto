// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'
import type { Integration, IntegrationRegistry, Me, Space, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { type Call, fakeFetch } from '../test/fakes'
import { chooseFromMenu } from '../test/ui'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

const registry = (over: Partial<IntegrationRegistry> = {}): IntegrationRegistry => ({
  providers: [
    {
      id: 'stripe',
      kinds: ['payments'],
      secrets: [
        { name: 'api_key', required: true },
        { name: 'webhook_secret', required: false },
      ],
      settings: [],
    },
    {
      id: 'square',
      kinds: ['payments'],
      secrets: [
        { name: 'api_key', required: true },
        { name: 'webhook_secret', required: false },
      ],
      settings: [
        { name: 'environment', kind: '', options: ['sandbox', 'production'], required: true },
        { name: 'location_id', kind: '', options: [], required: true },
      ],
    },
  ],
  currencies: ['COP', 'EUR', 'JPY', 'USD'],
  exponents: { COP: 2, EUR: 2, JPY: 0, USD: 2 },
  max_amount_minor: 1_000_000_000_000,
  webhooks_available: false,
  managed_sign_in: false,
  ...over,
})

const shop: Integration = {
  id: 7,
  provider: 'stripe',
  kind: 'payments',
  name: 'shop',
  display_name: 'Shop',
  mode: 'test',
  settings: {},
  max_amount_minor: 500000,
  currencies: ['EUR', 'JPY'],
  secrets: { api_key: 'set', webhook_secret: 'not set' },
  webhook_url: null,
  webhook_url_changed: false,
  disabled: false,
  disabled_at: null,
  spaces: [12],
  approval_spaces: [],
  other_spaces: 0,
  email_replies: false,
  created_at: '2026-11-24T10:00:00.000Z',
  updated_at: '2026-11-24T10:00:00.000Z',
  last_event_at: null,
}

const spaces: Space[] = [
  { id: 11, workspace_id: 1, kind: 'private', name: 'Private', archived_at: null, role: 'owner', access: 'write' },
  { id: 12, workspace_id: 1, kind: 'shared', name: 'Shop floor', archived_at: null, role: 'editor', access: 'write' },
  { id: 13, workspace_id: 1, kind: 'shared', name: 'Old', archived_at: '2026-01-01T00:00:00.000Z', access: 'none' },
]

const routes = (list: Integration[] = [shop], reg = registry()) => ({
  'GET /api/workspaces/1/integration-providers': { body: reg },
  'GET /api/workspaces/1/integrations': { body: { integrations: list } },
  'GET /api/workspaces/1/spaces?all=true': { body: { spaces } },
})

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: null })
})

const findRow = async (name: string) =>
  (await screen.findByText(name, { selector: '.ui-row-title' })).closest('li') as HTMLElement

const dialogOf = (form: HTMLElement) => form.closest('dialog') as HTMLElement

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).map((c) => c.body)

test('the integrations tab is the admin’s', async () => {
  fakeFetch(routes())
  render(<SettingsPage me={me} workspace={member} tab="integrations" />)
  expect(screen.queryByRole('link', { name: 'Outside services' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Outside services' })).toBeNull()
})

test('an integration is listed by what it is, with its secrets only said to be set', async () => {
  fakeFetch(routes())
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(row.textContent).toContain('Stripe, Payments, Test mode')
  expect(row.textContent).toContain('Secret key set, Webhook signing secret not set')
  expect(within(row).getByText(/€5,000\.00 and ¥500,000 per payment/)).toBeTruthy()
  expect(within(row).getByText('Allowed in: Shop floor')).toBeTruthy()
  expect(within(row).getByText(/taskto.ai checks for payment updates periodically/)).toBeTruthy()
  expect(screen.getByText('This server has no public address for receiving payment updates.')).toBeTruthy()
})

const filesProvider: IntegrationRegistry['providers'][number] = {
  id: 'files_test',
  kinds: ['files'],
  secrets: [{ name: 'client_secret', required: true }],
  settings: [{ name: 'client_id', kind: '', options: [], required: true }],
}

const drive: Integration = {
  id: 9,
  provider: 'files_test',
  kind: 'files',
  name: 'drive',
  display_name: 'Drive',
  mode: 'live',
  settings: { client_id: 'client-id-for-the-list' },
  secrets: { client_secret: 'set' },
  webhook_url: null,
  webhook_url_changed: false,
  disabled: false,
  disabled_at: null,
  spaces: [],
  approval_spaces: [],
  other_spaces: 0,
  email_replies: false,
  created_at: '2026-11-24T10:00:00.000Z',
  updated_at: '2026-11-24T10:00:00.000Z',
  last_event_at: null,
}

const withFiles = () => registry({ providers: [...registry().providers, filesProvider] })

test('an OAuth client is listed by its client secret only: no limits, no webhook address, no polling', async () => {
  fakeFetch(routes([drive], withFiles()))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Drive')
  expect(row.textContent).toContain('files_test, Files')
  expect(row.textContent).not.toContain('real money')
  expect(within(row).getByText('Client secret set')).toBeTruthy()
  expect(within(row).queryByText(/per payment/)).toBeNull()
  expect(within(row).queryByText(/webhooks are unavailable/)).toBeNull()
  expect(within(row).queryByText(/Webhook address/)).toBeNull()
})

test('the form of a provider that moves no money has no limits, and sends none', async () => {
  const calls = fakeFetch({
    ...routes([], withFiles()),
    'POST /api/workspaces/1/integrations': { status: 201, body: drive },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  expect(within(form).getByLabelText('Largest amount of one payment')).toBeTruthy()
  fireEvent.change(within(form).getByLabelText('Service'), { target: { value: 'files_test' } })
  expect(within(form).queryByLabelText('Largest amount of one payment')).toBeNull()
  expect(within(form).queryByRole('checkbox', { name: 'EUR' })).toBeNull()
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'drive' } })
  const id = `${'1234-'.repeat(20)}.apps.files.test`
  const clientId = within(form).getByLabelText('Client ID') as HTMLInputElement
  expect(clientId.maxLength).toBe(128)
  fireEvent.change(clientId, { target: { value: id } })
  fireEvent.change(within(form).getByLabelText('Client secret'), {
    target: { value: 'fake-client-secret-for-the-form' },
  })
  const add = within(dialogOf(form)).getByRole('button', { name: 'Add' }) as HTMLButtonElement
  expect(add.disabled).toBe(false)
  fireEvent.click(add)
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/integrations')).toHaveLength(1))
  expect(sent(calls, 'POST', '/api/workspaces/1/integrations')[0]).toEqual({
    provider: 'files_test',
    name: 'drive',
    display_name: '',
    settings: { client_id: id },
    secrets: { client_secret: 'fake-client-secret-for-the-form' },
  })
})

test('an amount is written with the server’s decimals, not the browser’s', async () => {
  fakeFetch(routes([{ ...shop, currencies: ['COP'], max_amount_minor: 500000 }]))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(within(row).getByText(/COP\s?5,000\.00 per payment/)).toBeTruthy()
})

test('a personal space of another admin is only counted, never named', async () => {
  fakeFetch(routes([{ ...shop, other_spaces: 2 }]))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(within(row).getByText(/Allowed in: Shop floor/).textContent).toContain(
    'And 2 personal spaces of other members',
  )
  cleanup()
  fakeFetch(routes([{ ...shop, spaces: [], other_spaces: 1 }]))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const only = await findRow('Shop')
  expect(within(only).getByText(/And 1 personal space of another member/)).toBeTruthy()
  expect(within(only).queryByText(/Not allowed in any space yet/)).toBeNull()
})

test('with a public URL the row shows the address to register', async () => {
  fakeFetch(
    routes(
      [{ ...shop, webhook_url: 'https://tasks.example.com/hooks/0123456789abcdef0123456789abcdef' }],
      registry({ webhooks_available: true }),
    ),
  )
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(within(row).getByText('https://tasks.example.com/hooks/0123456789abcdef0123456789abcdef')).toBeTruthy()
  expect(screen.queryByText(/This server has no public address for receiving payment updates/)).toBeNull()
})

test('a Square account says Square’s own names for its secrets, and that it signs the address', async () => {
  const square: Integration = {
    ...shop,
    id: 8,
    provider: 'square',
    name: 'counter',
    display_name: 'Counter',
    settings: { environment: 'sandbox', location_id: 'L123' },
    webhook_url: 'https://tasks.example.com/hooks/0123456789abcdef0123456789abcdef',
  }
  fakeFetch(routes([square], registry({ webhooks_available: true })))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Counter')
  expect(row.textContent).toContain('Access token set, Webhook signature key not set')
  expect(within(row).getByText(/Square signs each event over this exact address/)).toBeTruthy()
  expect(within(row).queryByText('Address changed')).toBeNull()
})

test('when the public URL changed since the signing secret was saved, the admin is told what to do', async () => {
  const moved: Integration = {
    ...shop,
    webhook_url: 'https://new.example.com/hooks/0123456789abcdef0123456789abcdef',
    webhook_url_changed: true,
  }
  fakeFetch(routes([moved], registry({ webhooks_available: true })))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(within(row).getByText('Address changed')).toBeTruthy()
  expect(
    within(row).getByText(
      'The server’s public URL changed after “Webhook signing secret” was saved, so the provider still sends events to the old address. Register the address above at the provider, then save “Webhook signing secret” again.',
    ),
  ).toBeTruthy()
})

test('an admin connects a Stripe account: the key is sent once and the form is cleared', async () => {
  const calls = fakeFetch({ ...routes([]), 'POST /api/workspaces/1/integrations': { status: 201, body: shop } })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'shop' } })
  fireEvent.change(within(form).getByLabelText('Secret key'), { target: { value: 'fake-key-for-the-form' } })
  fireEvent.change(within(form).getByLabelText('Largest amount of one payment'), { target: { value: '500000' } })
  const add = within(dialogOf(form)).getByRole('button', { name: 'Add' }) as HTMLButtonElement
  expect(add.disabled).toBe(true)
  expect(within(dialogOf(form)).getAllByText('Choose at least one currency.')).toHaveLength(1)
  fireEvent.click(within(form).getByRole('checkbox', { name: 'EUR' }))
  fireEvent.click(within(form).getByRole('checkbox', { name: 'JPY' }))
  expect(add.disabled).toBe(false)
  expect(within(dialogOf(form)).queryByText('Choose at least one currency.')).toBeNull()
  expect(within(form).getByText(/That is €5,000\.00 and ¥500,000/)).toBeTruthy()
  fireEvent.click(add)
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/integrations')).toHaveLength(1))
  expect(sent(calls, 'POST', '/api/workspaces/1/integrations')[0]).toEqual({
    provider: 'stripe',
    name: 'shop',
    display_name: '',
    settings: {},
    secrets: { api_key: 'fake-key-for-the-form' },
    max_amount_minor: 500000,
    currencies: ['EUR', 'JPY'],
  })
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Connect an outside service' })).toBeNull())
})

test('Square’s form asks for its environment and location, as the registry says', async () => {
  const calls = fakeFetch({ ...routes([]), 'POST /api/workspaces/1/integrations': { status: 201, body: shop } })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Service'), { target: { value: 'square' } })
  expect(within(form).queryByLabelText('Webhook signing secret')).toBeNull()
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'square-shop' } })
  fireEvent.change(within(form).getByLabelText('Environment'), { target: { value: 'sandbox' } })
  fireEvent.change(within(form).getByLabelText('Location ID'), { target: { value: 'L123' } })
  fireEvent.change(within(form).getByLabelText('Access token'), { target: { value: 'fake-square-token-for-the-form' } })
  fireEvent.change(within(form).getByLabelText('Largest amount of one payment'), { target: { value: '1000' } })
  fireEvent.click(within(form).getByRole('checkbox', { name: 'USD' }))
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/integrations')).toHaveLength(1))
  expect(sent(calls, 'POST', '/api/workspaces/1/integrations')[0]).toMatchObject({
    provider: 'square',
    settings: { environment: 'sandbox', location_id: 'L123' },
    secrets: { api_key: 'fake-square-token-for-the-form' },
  })
})

test('editing keeps a stored secret unless a new one is typed, and never shows it', async () => {
  const calls = fakeFetch({ ...routes(), 'PATCH /api/workspaces/1/integrations/7': { body: shop } })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Edit')
  const form = screen.getByRole('form', { name: 'Edit Shop' })
  const key = within(form).getByLabelText('New Secret key') as HTMLInputElement
  expect(key.value).toBe('')
  expect(key.required).toBe(false)
  expect(within(form).queryByLabelText('Name')).toBeNull()
  fireEvent.change(within(form).getByLabelText('Largest amount of one payment'), { target: { value: '90000' } })
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/workspaces/1/integrations/7')).toHaveLength(1))
  const body = sent(calls, 'PATCH', '/api/workspaces/1/integrations/7')[0] as Record<string, unknown>
  expect(body.secrets).toBeUndefined()
  expect(body.max_amount_minor).toBe(90000)
  expect(body.currencies).toEqual(['EUR', 'JPY'])
})

test('the largest-amount hint writes its example through the number format', async () => {
  fakeFetch(routes([]))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  expect(within(form).getByText(/so 5,000 means 50\.00\./)).toBeTruthy()
})

test('clearing the last currency while editing disables Save and brings the explanation back', async () => {
  fakeFetch(routes())
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Edit')
  const form = screen.getByRole('form', { name: 'Edit Shop' })
  const save = within(dialogOf(form)).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(false)
  expect(within(dialogOf(form)).queryByText('Choose at least one currency.')).toBeNull()
  fireEvent.click(within(form).getByRole('checkbox', { name: 'EUR' }))
  expect(save.disabled).toBe(false)
  fireEvent.click(within(form).getByRole('checkbox', { name: 'JPY' }))
  expect(save.disabled).toBe(true)
  expect(within(dialogOf(form)).getAllByText('Choose at least one currency.')).toHaveLength(1)
  fireEvent.click(within(form).getByRole('checkbox', { name: 'JPY' }))
  expect(save.disabled).toBe(false)
  expect(within(dialogOf(form)).queryByText('Choose at least one currency.')).toBeNull()
})

test('a check shows ok, or the code of what is wrong, never anything of the provider', async () => {
  let answer: unknown = { ok: true, remote: false }
  fakeFetch({ ...routes(), 'POST /api/workspaces/1/integrations/7/check': () => ({ body: answer }) })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Check settings for Shop' }))
  expect((await screen.findByText(/The saved credentials are readable/)).textContent).toContain(
    'The provider wasn’t contacted',
  )
  expect(screen.getByText('Settings OK')).toBeTruthy()
  expect(screen.queryByText('Answered')).toBeNull()
  answer = { ok: false, remote: false, code: 'integration_secret_unreadable', params: { secret: 'api_key' } }
  fireEvent.click(screen.getByRole('button', { name: 'Check settings for Shop' }))
  expect(await screen.findByText(/can’t be read, because the server’s key has changed/)).toBeTruthy()
})

test('an admin chooses the spaces, and only the ones that can be allowed are offered', async () => {
  const calls = fakeFetch({ ...routes(), 'PUT /api/workspaces/1/integrations/7/spaces': { body: shop } })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Where it can be used')
  const form = screen.getByRole('form', { name: 'Spaces of Shop' })
  expect(within(form).queryByRole('checkbox', { name: /Old/ })).toBeNull()
  expect((within(form).getByRole('checkbox', { name: 'Shop floor' }) as HTMLInputElement).checked).toBe(true)
  fireEvent.click(within(form).getByRole('checkbox', { name: 'Private (private)' }))
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')).toHaveLength(1))
  expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')[0]).toEqual({ spaces: [12, 11] })
})

test('an archived space the integration is still allowed in is listed, marked, and can be taken out', async () => {
  const calls = fakeFetch({
    ...routes([{ ...shop, spaces: [12, 13] }]),
    'PUT /api/workspaces/1/integrations/7/spaces': { body: shop },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(within(row).getByText('Allowed in: Shop floor and Old (archived)')).toBeTruthy()
  chooseFromMenu('More actions for Shop', 'Where it can be used')
  const form = screen.getByRole('form', { name: 'Spaces of Shop' })
  const old = within(form).getByRole('checkbox', { name: 'Old (archived)' }) as HTMLInputElement
  expect(old.checked).toBe(true)
  fireEvent.click(old)
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')).toHaveLength(1))
  expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')[0]).toEqual({ spaces: [12] })
})

test('a provider change drops what was typed for the last one, and a check says so only while it runs', async () => {
  const calls = fakeFetch({ ...routes([]), 'POST /api/workspaces/1/integrations': { status: 201, body: shop } })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Webhook signing secret'), {
    target: { value: 'fake-hook-for-the-form' },
  })
  fireEvent.change(within(form).getByLabelText('Service'), { target: { value: 'square' } })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'square-shop' } })
  fireEvent.change(within(form).getByLabelText('Environment'), { target: { value: 'sandbox' } })
  fireEvent.change(within(form).getByLabelText('Location ID'), { target: { value: 'L123' } })
  fireEvent.change(within(form).getByLabelText('Access token'), { target: { value: 'fake-square-token-for-the-form' } })
  fireEvent.change(within(form).getByLabelText('Largest amount of one payment'), { target: { value: '1000' } })
  fireEvent.click(within(form).getByRole('checkbox', { name: 'USD' }))
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/integrations')).toHaveLength(1))
  expect((sent(calls, 'POST', '/api/workspaces/1/integrations')[0] as { secrets: unknown }).secrets).toEqual({
    api_key: 'fake-square-token-for-the-form',
  })
})

test('"Checking…" is shown only for a check, not while switching off or removing', async () => {
  let release: () => void = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    ...routes(),
    'PATCH /api/workspaces/1/integrations/7': async () => {
      await gate
      return { body: { ...shop, disabled: true } }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Switch off')
  fireEvent.click(screen.getByRole('button', { name: 'Switch off' }))
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Check settings for Shop' }) as HTMLButtonElement).disabled).toBe(true),
  )
  expect(screen.queryByText('Checking…')).toBeNull()
  release()
})

test('switching off and removing ask the server, and removing asks first', async () => {
  const calls = fakeFetch({
    ...routes(),
    'PATCH /api/workspaces/1/integrations/7': { body: { ...shop, disabled: true } },
    'DELETE /api/workspaces/1/integrations/7': { status: 204 },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Switch off')
  fireEvent.click(screen.getByRole('button', { name: 'Switch off' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/workspaces/1/integrations/7')).toEqual([{ disabled: true }]))

  chooseFromMenu('More actions for Shop', 'Remove')
  expect(sent(calls, 'DELETE', '/api/workspaces/1/integrations/7')).toHaveLength(0)
  expect(screen.getByText(/Its credentials will be deleted/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Yes, remove' }))
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/workspaces/1/integrations/7')).toHaveLength(1))
})

test('cancelling the switch-off sends nothing and leaves the account on', async () => {
  const calls = fakeFetch({
    ...routes(),
    'PATCH /api/workspaces/1/integrations/7': { body: { ...shop, disabled: true } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Switch off')
  const dialog = screen.getByRole('alertdialog', { name: 'Switch off Shop?' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent(calls, 'PATCH', '/api/workspaces/1/integrations/7')).toHaveLength(0)
})

test('the switch-off confirmation for payments says no new links and that updates may be missed, without promising a resume', async () => {
  fakeFetch(routes())
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Switch off')
  const dialog = screen.getByRole('alertdialog', { name: 'Switch off Shop?' })
  expect(dialog.getAttribute('aria-describedby')).toBeTruthy()
  const text = document.getElementById(dialog.getAttribute('aria-describedby') ?? '')?.textContent ?? ''
  expect(text).toContain('no new payment links can be created')
  expect(text).toContain('some may be missed or fail')
  expect(text).not.toMatch(/pause|resume/i)
})

test('the switch-off confirmation for a files account speaks of browsing files, not payments', async () => {
  fakeFetch(routes([drive], withFiles()))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Drive')
  chooseFromMenu('More actions for Drive', 'Switch off')
  const dialog = screen.getByRole('alertdialog', { name: 'Switch off Drive?' })
  const text = document.getElementById(dialog.getAttribute('aria-describedby') ?? '')?.textContent ?? ''
  expect(text).toContain('members can’t browse files through it')
  expect(text).toContain('accounts they already connected')
  expect(text).not.toMatch(/payment/i)
})

test('the switch-off confirmation for a mailbox speaks of incoming messages, not payments', async () => {
  const provider: IntegrationRegistry['providers'][number] = {
    id: 'email_imap',
    kinds: ['messages'],
    secrets: [{ name: 'password', required: true }],
    settings: [{ name: 'host', kind: 'host', required: true, options: [] }],
  }
  const mailbox: Integration = {
    ...drive,
    id: 10,
    provider: 'email_imap',
    kind: 'messages',
    display_name: 'Mailbox',
    secrets: { password: 'set' },
  }
  fakeFetch(routes([mailbox], registry({ providers: [...registry().providers, provider] })))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Mailbox')
  chooseFromMenu('More actions for Mailbox', 'Switch off')
  const dialog = screen.getByRole('alertdialog', { name: 'Switch off Mailbox?' })
  const text = document.getElementById(dialog.getAttribute('aria-describedby') ?? '')?.textContent ?? ''
  expect(text).toContain('incoming messages aren’t received')
  expect(text).not.toMatch(/payment/i)
})

test('an error of the server is shown in words, from its code', async () => {
  fakeFetch({
    ...routes(),
    'DELETE /api/workspaces/1/integrations/7': {
      status: 409,
      body: { error: 'the integration is in use', code: 'integration_in_use' },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Remove')
  fireEvent.click(screen.getByRole('button', { name: 'Yes, remove' }))
  expect(await screen.findByText(/An app still uses this integration/)).toBeTruthy()
})

test('a space an approval allowed is marked, and saving the list does not keep it', async () => {
  const calls = fakeFetch({
    ...routes([{ ...shop, spaces: [12], approval_spaces: [12] }]),
    'PUT /api/workspaces/1/integrations/7/spaces': { body: shop },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  expect(within(row).getByText('Allowed in: Shop floor (added by an app approval)')).toBeTruthy()
  chooseFromMenu('More actions for Shop', 'Where it can be used')
  const form = screen.getByRole('form', { name: 'Spaces of Shop' })
  expect(within(form).getByText(/removed when the last approval that needs it in this space ends/)).toBeTruthy()
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')).toHaveLength(1))
  expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')[0]).toEqual({ spaces: [12] })
})

test('keeping an approval’s space after the approval ends is asked for by name', async () => {
  const calls = fakeFetch({
    ...routes([{ ...shop, spaces: [12], approval_spaces: [12] }]),
    'PUT /api/workspaces/1/integrations/7/spaces': { body: shop },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Where it can be used')
  const form = screen.getByRole('form', { name: 'Spaces of Shop' })
  fireEvent.click(within(form).getByLabelText('Keep Shop floor after the approval ends'))
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')).toHaveLength(1))
  expect(sent(calls, 'PUT', '/api/workspaces/1/integrations/7/spaces')[0]).toEqual({ spaces: [12], keep: [12] })
})

test('the tab reads like the other tabs: the page heading, a section of accounts, and no old class', async () => {
  fakeFetch(routes())
  const { container } = render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  expect(screen.getByRole('heading', { level: 1, name: 'Outside services' })).toBeTruthy()
  expect(await screen.findByRole('heading', { level: 2, name: 'Connected services' })).toBeTruthy()
  await findRow('Shop')
  expect(container.querySelector('[class*="tt-"]')).toBeNull()
})

test('with nothing connected, the empty state offers to connect an account', async () => {
  fakeFetch(routes([]))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  expect(
    await screen.findByText('No services connected yet. Connect one for payments, messages or files.'),
  ).toBeTruthy()
  expect(screen.getAllByRole('button', { name: 'Connect a service' })).toHaveLength(1)
})

test('a save the server refuses keeps the dialog and what was typed, and the error takes the focus', async () => {
  fakeFetch({
    ...routes([]),
    'POST /api/workspaces/1/integrations': {
      status: 400,
      body: {
        error: 'the secret is not the provider’s shape',
        code: 'integration_secret_invalid',
        params: { secret: 'api_key' },
      },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'shop' } })
  fireEvent.change(within(form).getByLabelText('Secret key'), { target: { value: 'not-a-key' } })
  fireEvent.change(within(form).getByLabelText('Largest amount of one payment'), { target: { value: '500' } })
  fireEvent.click(within(form).getByRole('checkbox', { name: 'EUR' }))
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Add' }))
  const alert = await within(form).findByRole('alert')
  expect(alert.textContent).toContain('The Secret key doesn’t look like this provider’s')
  await waitFor(() => expect(alert.closest('.settings-form-error')).toBe(document.activeElement))
  expect(screen.getByRole('form', { name: 'Connect an outside service' })).toBe(form)
  const key = within(form).getByLabelText('Secret key') as HTMLInputElement
  expect(key.type).toBe('password')
  expect(key.value).toBe('not-a-key')
  expect((within(form).getByRole('checkbox', { name: 'EUR' }) as HTMLInputElement).checked).toBe(true)
})

test('the currencies are a bounded box of several columns, with how many are chosen', async () => {
  fakeFetch(routes([]))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  const group = within(form).getByRole('group', { name: /Currencies a payment may ask for: 0 chosen/ })
  expect(group.querySelector('.settings-many-choices')?.querySelectorAll('input[type="checkbox"]')).toHaveLength(4)
  fireEvent.click(within(group).getByRole('checkbox', { name: 'USD' }))
  fireEvent.click(within(group).getByRole('checkbox', { name: 'EUR' }))
  expect(within(form).getByRole('group', { name: /: 2 chosen/ })).toBe(group)
})

test('while it saves, the dialog can’t be closed: Escape and Cancel do nothing', async () => {
  let release: () => void = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    ...routes(),
    'PATCH /api/workspaces/1/integrations/7': async () => {
      await gate
      return { body: shop }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Edit')
  const form = screen.getByRole('form', { name: 'Edit Shop' })
  const dialog = dialogOf(form)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  const cancel = within(dialog).getByRole('button', { name: 'Cancel' }) as HTMLButtonElement
  await waitFor(() => expect(cancel.disabled).toBe(true))
  dialog.dispatchEvent(new Event('cancel', { cancelable: true }))
  fireEvent.keyDown(dialog, { key: 'Escape' })
  fireEvent.click(cancel)
  expect(screen.getByRole('form', { name: 'Edit Shop' })).toBe(form)
  release()
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Edit Shop' })).toBeNull())
})

test('after a removal, and after the first account is in, the keyboard goes to the section’s title', async () => {
  let list: Integration[] = [shop]
  fakeFetch({
    ...routes(),
    'GET /api/workspaces/1/integrations': () => ({ body: { integrations: list } }),
    'DELETE /api/workspaces/1/integrations/7': () => {
      list = []
      return { status: 204 }
    },
    'POST /api/workspaces/1/integrations': () => {
      list = [shop]
      return { status: 201, body: shop }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Shop')
  chooseFromMenu('More actions for Shop', 'Remove')
  fireEvent.click(screen.getByRole('button', { name: 'Yes, remove' }))
  const heading = screen.getByRole('heading', { level: 2, name: 'Connected services' })
  await waitFor(() => expect(document.activeElement).toBe(heading))

  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'shop' } })
  fireEvent.change(within(form).getByLabelText('Secret key'), { target: { value: 'fake-key-for-the-form' } })
  fireEvent.change(within(form).getByLabelText('Largest amount of one payment'), { target: { value: '500' } })
  fireEvent.click(within(form).getByRole('checkbox', { name: 'EUR' }))
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Add' }))
  await findRow('Shop')
  await waitFor(() => expect(document.activeElement).toBe(heading))
})

test('a check’s outcome is said in a live region that is there before it arrives, "Checking…" too', async () => {
  let release: () => void = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    ...routes(),
    'POST /api/workspaces/1/integrations/7/check': async () => {
      await gate
      return { body: { ok: true } }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  const live = row.querySelector('.settings-check-status') as HTMLElement
  expect(live.getAttribute('role')).toBe('status')
  expect(live.textContent).toBe('')
  fireEvent.click(within(row).getByRole('button', { name: 'Check settings for Shop' }))
  await waitFor(() => expect(live.textContent).toBe('Checking…'))
  release()
  await waitFor(() => expect(live.textContent).toMatch(/The saved credentials are readable/))
  expect(row.querySelector('.settings-check-status')).toBe(live)
})

test('the empty live region stays in the accessibility tree: out of sight, never display: none', () => {
  const css = readFileSync(join(__dirname, 'Settings.css'), 'utf8')
  const rule = css.match(/\.settings-check-status:empty\s*\{([^}]*)\}/)?.[1] ?? ''
  expect(rule).toMatch(/clip-path:\s*inset\(50%\)/)
  expect(rule).not.toMatch(/display:\s*none|visibility:\s*hidden/)
})

test('mailbox setup explains which mail an app gets and reports a remote check', async () => {
  const provider: IntegrationRegistry['providers'][number] = {
    id: 'email_imap',
    kinds: ['messages'],
    secrets: [{ name: 'password', required: true }],
    settings: [
      { name: 'host', kind: 'host', required: true, options: [] },
      { name: 'port', kind: '', required: true, options: ['993'] },
      { name: 'username', kind: 'login', required: true, options: [] },
      { name: 'folder', kind: 'folder', required: true, options: [] },
    ],
  }
  const mailbox: Integration = {
    ...drive,
    id: 10,
    provider: 'email_imap',
    kind: 'messages',
    display_name: 'Mailbox',
    secrets: { password: 'set' },
  }
  let answer: unknown = { ok: true, remote: true }
  fakeFetch({
    ...routes([mailbox], registry({ providers: [...registry().providers, provider] })),
    'POST /api/workspaces/1/integrations/10/check': () => ({ body: answer }),
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Test connection for Mailbox' }))
  expect(await screen.findByText(/opened the folder read-only/)).toBeTruthy()
  expect(screen.getByText('Connection OK')).toBeTruthy()
  expect(screen.queryByText('Settings OK')).toBeNull()
  answer = { ok: false, remote: true, code: 'integration_credentials_refused' }
  fireEvent.click(screen.getByRole('button', { name: 'Test connection for Mailbox' }))
  expect(await screen.findByText(/refused the username or app password/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Service'), { target: { value: 'email_imap' } })
  expect(
    within(form).getByText(/published app gets the mail that arrives from its approval on.*older mail is not imported/),
  ).toBeTruthy()
  const late = {
    en: /another app already reads this mailbox, mail read before the new app is published is not delivered to the new app/,
    'pt-BR':
      /outro app já lê esta caixa de e-mail, os e-mails lidos antes da publicação do novo app não são entregues a ele/,
  }
  expect(within(form).getByText(late.en)).toBeTruthy()
  expect((within(form).getByLabelText('Port') as HTMLSelectElement).value).toBe('993')
  expect((within(form).getByLabelText('Folder') as HTMLInputElement).value).toBe('INBOX')
  expect((within(form).getByLabelText('Username') as HTMLInputElement).maxLength).toBe(320)
  await act(() => setPreferences({ user: 'pt-BR' }))
  expect(within(form).getByText(late['pt-BR'])).toBeTruthy()
})

test('a Meta form has an access token and an optional Instagram access token, each in its own field', async () => {
  const provider: IntegrationRegistry['providers'][number] = {
    id: 'meta',
    kinds: ['messages'],
    secrets: [
      { name: 'access_token', required: true },
      { name: 'webhook_secret', required: true },
      { name: 'instagram_access_token', required: false },
    ],
    settings: [
      { name: 'whatsapp_phone_number_id', kind: '', required: false, options: [] },
      { name: 'instagram_account_id', kind: '', required: false, options: [] },
      { name: 'graph_version', kind: '', required: true, options: ['v27.0'] },
    ],
  }
  const calls = fakeFetch({
    ...routes([], registry({ providers: [...registry().providers, provider] })),
    'POST /api/workspaces/1/integrations': { status: 201, body: shop },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Service'), { target: { value: 'meta' } })
  expect(within(form).getByText(/also give the Instagram access token so replies work on both/)).toBeTruthy()
  const instagram = within(form).getByLabelText('Instagram access token') as HTMLInputElement
  expect(instagram.type).toBe('password')
  expect(instagram.required).toBe(false)
  expect((within(form).getByLabelText(/^Access token/) as HTMLInputElement).required).toBe(true)
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'inbox' } })
  fireEvent.change(within(form).getByLabelText('WhatsApp phone number ID'), { target: { value: '12345' } })
  fireEvent.change(within(form).getByLabelText('Instagram account ID'), { target: { value: '67890' } })
  fireEvent.change(within(form).getByLabelText('Graph API version'), { target: { value: 'v27.0' } })
  fireEvent.change(within(form).getByLabelText(/^Access token/), { target: { value: 'w'.repeat(50) } })
  fireEvent.change(within(form).getByLabelText('App secret'), { target: { value: '0'.repeat(32) } })
  fireEvent.change(instagram, { target: { value: 'i'.repeat(50) } })
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/integrations')).toHaveLength(1))
  expect(
    (sent(calls, 'POST', '/api/workspaces/1/integrations')[0] as { secrets: Record<string, string> }).secrets,
  ).toEqual({
    access_token: 'w'.repeat(50),
    webhook_secret: '0'.repeat(32),
    instagram_access_token: 'i'.repeat(50),
  })
})

const googleDrive: IntegrationRegistry['providers'][number] = {
  id: 'google_drive',
  kinds: ['files'],
  secrets: [{ name: 'client_secret', required: true }],
  settings: [
    { name: 'client_id', kind: '', options: [], required: true },
    { name: 'hosted_domain', kind: '', options: [], required: false },
  ],
}

const googleRegistry = (managed: boolean) =>
  registry({ providers: [googleDrive], managed_sign_in: managed, webhooks_available: true })

const openGoogleForm = async (managed: boolean, calls?: Record<string, unknown>) => {
  const sentCalls = fakeFetch({
    ...routes([], googleRegistry(managed)),
    'POST /api/workspaces/1/integrations': { status: 201, body: { ...drive, provider: 'google_drive' } },
    ...calls,
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'drive' } })
  return { form, sentCalls }
}

test('with managed sign-in on, a Google Drive needs no client of its own, and sends none', async () => {
  const { form, sentCalls } = await openGoogleForm(true)
  expect(within(form).getByText(/Leave the client ID and secret empty/)).toBeTruthy()
  const clientId = within(form).getByLabelText('Client ID') as HTMLInputElement
  const secret = within(form).getByLabelText('Client secret') as HTMLInputElement
  expect(clientId.required).toBe(false)
  expect(secret.required).toBe(false)
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent(sentCalls, 'POST', '/api/workspaces/1/integrations')).toHaveLength(1))
  expect(sent(sentCalls, 'POST', '/api/workspaces/1/integrations')[0]).toEqual({
    provider: 'google_drive',
    name: 'drive',
    display_name: '',
    settings: {},
    secrets: {},
  })
})

test('with managed sign-in on, typing a client ID or a secret makes the other required', async () => {
  const { form } = await openGoogleForm(true)
  const clientId = within(form).getByLabelText('Client ID') as HTMLInputElement
  const secret = within(form).getByLabelText('Client secret') as HTMLInputElement
  fireEvent.change(clientId, { target: { value: 'client-id-typed' } })
  expect(secret.required).toBe(true)
  fireEvent.change(clientId, { target: { value: '' } })
  expect(secret.required).toBe(false)
  fireEvent.change(secret, { target: { value: 'fake-client-secret-for-the-form' } })
  expect(clientId.required).toBe(true)
})

test('without managed sign-in, a Google Drive still needs its own client', async () => {
  const { form } = await openGoogleForm(false)
  expect(within(form).queryByText(/Leave the client ID and secret empty/)).toBeNull()
  expect((within(form).getByLabelText('Client ID') as HTMLInputElement).required).toBe(true)
  expect((within(form).getByLabelText('Client secret') as HTMLInputElement).required).toBe(true)
})

test('managed sign-in changes nothing for another provider', async () => {
  fakeFetch(routes([], registry({ managed_sign_in: true })))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  expect(within(form).queryByText(/Leave the client ID and secret empty/)).toBeNull()
  expect(within(form).getByLabelText('Service')).toBeTruthy()
})

const clientlessDrive: Integration = {
  ...drive,
  id: 10,
  provider: 'google_drive',
  name: 'gdrive',
  display_name: 'Google Drive',
  settings: {},
  secrets: { client_secret: 'not set' },
}

test.each([
  [true, clientlessDrive, 'Managed Google sign-in'],
  [false, clientlessDrive, 'Managed Google sign-in unavailable'],
  [true, { ...clientlessDrive, settings: { hosted_domain: 'example.com' } }, 'Managed Google sign-in unavailable'],
  [true, { ...clientlessDrive, secrets: { client_secret: 'set' } }, 'Managed Google sign-in unavailable'],
  [true, { ...drive, provider: 'google_drive' }, 'Workspace Google app'],
] as const)(
  'Drive shows its sign-in source and requested scopes with managed sign-in %s',
  async (managed, service, source) => {
    fakeFetch(routes([service], googleRegistry(managed)))
    render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
    const row = await findRow(service.display_name)
    expect(row.textContent).toContain(source)
    expect(row.textContent).toContain(
      'read-only access to Drive files (drive.readonly), Google identity (openid) and email address (email)',
    )
    expect(row.textContent).not.toContain('real money')
    expect(row.textContent).not.toContain('client-id-for-the-list')
  },
)

const openClientlessEdit = async (managed: boolean) => {
  const calls = fakeFetch({
    ...routes([clientlessDrive], googleRegistry(managed)),
    'PATCH /api/workspaces/1/integrations/10': { body: clientlessDrive },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Google Drive')
  chooseFromMenu('More actions for Google Drive', 'Edit')
  return { form: screen.getByRole('form', { name: 'Edit Google Drive' }), calls }
}

test('a Google Drive with no client can be renamed with managed sign-in off, and the edit sends no settings', async () => {
  const { form, calls } = await openClientlessEdit(false)
  expect((within(form).getByLabelText('Client ID') as HTMLInputElement).required).toBe(false)
  expect((within(form).getByLabelText('Client secret') as HTMLInputElement).required).toBe(false)
  fireEvent.change(within(form).getByLabelText('Display name'), { target: { value: 'Renamed' } })
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/workspaces/1/integrations/10')).toHaveLength(1))
  const body = sent(calls, 'PATCH', '/api/workspaces/1/integrations/10')[0] as Record<string, unknown>
  expect(body.display_name).toBe('Renamed')
  expect(body.settings).toBeUndefined()
  expect(body.secrets).toBeUndefined()
})

test('a Google Drive with a client still sends its settings on every edit', async () => {
  const withClient: Integration = {
    ...clientlessDrive,
    settings: { client_id: 'client-id-held' },
    secrets: { client_secret: 'set' },
  }
  const calls = fakeFetch({
    ...routes([withClient], googleRegistry(false)),
    'PATCH /api/workspaces/1/integrations/10': { body: withClient },
  })
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  await findRow('Google Drive')
  chooseFromMenu('More actions for Google Drive', 'Edit')
  const form = screen.getByRole('form', { name: 'Edit Google Drive' })
  expect((within(form).getByLabelText('Client ID') as HTMLInputElement).required).toBe(true)
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/workspaces/1/integrations/10')).toHaveLength(1))
  const body = sent(calls, 'PATCH', '/api/workspaces/1/integrations/10')[0] as Record<string, unknown>
  expect(body.settings).toEqual({ client_id: 'client-id-held' })
})

test('typing a domain restriction makes the client ID and secret required, with managed sign-in on', async () => {
  const { form } = await openGoogleForm(true)
  const clientId = within(form).getByLabelText('Client ID') as HTMLInputElement
  const secret = within(form).getByLabelText('Client secret') as HTMLInputElement
  const domain = within(form).getByLabelText('Google Workspace domain') as HTMLInputElement
  expect(clientId.required).toBe(false)
  fireEvent.change(domain, { target: { value: 'example.com' } })
  expect(clientId.required).toBe(true)
  expect(secret.required).toBe(true)
  fireEvent.change(domain, { target: { value: '' } })
  expect(clientId.required).toBe(false)
  expect(secret.required).toBe(false)
})

test('a Google Drive with no client that is given one sends both the client ID and the secret', async () => {
  const { form, calls } = await openClientlessEdit(true)
  fireEvent.change(within(form).getByLabelText('Client ID'), { target: { value: 'client-id-typed' } })
  fireEvent.change(within(form).getByLabelText('Client secret'), {
    target: { value: 'fake-client-secret-for-the-form' },
  })
  fireEvent.click(within(dialogOf(form)).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/workspaces/1/integrations/10')).toHaveLength(1))
  const body = sent(calls, 'PATCH', '/api/workspaces/1/integrations/10')[0] as Record<string, unknown>
  expect(body.settings).toEqual({ client_id: 'client-id-typed' })
  expect(body.secrets).toEqual({ client_secret: 'fake-client-secret-for-the-form' })
})

describe('a mailbox says whether apps can reply through it', () => {
  const provider: IntegrationRegistry['providers'][number] = {
    id: 'email_imap',
    kinds: ['messages'],
    secrets: [{ name: 'password', required: true }],
    settings: [{ name: 'host', kind: 'host', required: true, options: [] }],
  }
  const mailbox = (over: Partial<Integration>): Integration => ({
    ...drive,
    id: 10,
    provider: 'email_imap',
    kind: 'messages',
    display_name: 'Mailbox',
    secrets: { password: 'set' },
    ...over,
  })
  const show = async (box: Integration) => {
    fakeFetch(routes([box], registry({ providers: [...registry().providers, provider] })))
    render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
    return findRow('Mailbox')
  }

  test('complete outgoing settings: it can send replies, from which address, and an app still needs approval', async () => {
    const row = await show(mailbox({ email_replies: true, settings: { from_address: 'support@example.com' } }))
    expect(within(row).getByText(/Can send replies from support@example.com/).textContent).toContain(
      'still needs an admin’s approval',
    )
    expect(within(row).queryByText(/Receives only/)).toBeNull()
  })

  test('without them it says it only receives and what to add', async () => {
    const row = await show(mailbox({ email_replies: false }))
    expect(within(row).getByText(/Receives only: add an outgoing server/)).toBeTruthy()
    expect(within(row).queryByText(/Can send replies/)).toBeNull()
  })

  test('a switched off mailbox claims neither', async () => {
    const row = await show(mailbox({ email_replies: false, disabled: true }))
    expect(within(row).queryByText(/Receives only|Can send replies/)).toBeNull()
  })

  test('another kind of integration never gets the mailbox line', async () => {
    fakeFetch(routes([{ ...shop, email_replies: false }]))
    render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
    const row = await findRow('Shop')
    expect(within(row).queryByText(/Receives only|Can send replies/)).toBeNull()
  })
})

test.each([false, true])(
  'a remote mailbox check refused by the egress policy gives the right next step for operator=%s',
  async (operator) => {
    const provider: IntegrationRegistry['providers'][number] = {
      id: 'email_imap',
      kinds: ['messages'],
      secrets: [{ name: 'password', required: true }],
      settings: [
        { name: 'host', kind: 'host', required: true, options: [] },
        { name: 'port', kind: '', required: true, options: ['993'] },
        { name: 'username', kind: 'login', required: true, options: [] },
        { name: 'folder', kind: 'folder', required: true, options: [] },
      ],
    }
    const mailbox: Integration = {
      ...drive,
      id: 10,
      provider: 'email_imap',
      kind: 'messages',
      display_name: 'Mailbox',
      secrets: { password: 'set' },
    }
    fakeFetch({
      ...routes([mailbox], registry({ providers: [...registry().providers, provider] })),
      'POST /api/workspaces/1/integrations/10/check': { body: { ok: false, remote: true, code: 'egress_refused' } },
    })
    render(
      <SettingsPage me={{ ...me, workspaces: [admin], is_operator: operator }} workspace={admin} tab="integrations" />,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'Test connection for Mailbox' }))
    const message = await screen.findByText(/The server refused to connect/)
    expect(screen.queryByText(/could not be reached/)).toBeNull()
    if (operator) {
      expect(
        within(message)
          .getByRole('link', { name: /Server admin → Network/ })
          .getAttribute('href'),
      ).toContain('/server/network')
    } else {
      expect(message.textContent).toContain('Ask the server operator')
      expect(within(message).queryByRole('link')).toBeNull()
    }
  },
)

test('payment notification instructions follow the selected provider and address availability', async () => {
  fakeFetch(routes([], registry({ webhooks_available: true })))
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect a service' }))
  const form = screen.getByRole('form', { name: 'Connect an outside service' })
  fireEvent.click(within(form).getByRole('button', { name: 'Set up payment notifications' }))
  expect(within(form).getByText(/Save this account first/)).toBeTruthy()
  fireEvent.change(within(form).getByLabelText('Service'), { target: { value: 'square' } })
  expect(within(form).getByText(/Save this account first/)).toBeTruthy()
  cleanup()
  fakeFetch(routes())
  render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
  const row = await findRow('Shop')
  fireEvent.click(within(row).getByRole('button', { name: 'Set up payment notifications' }))
  expect(
    within(row).getByText(/Ask the server operator to set one before setting up payment notifications/),
  ).toBeTruthy()
})

test.each(['stripe', 'square'])(
  '%s notification instructions use the integration address and supported events',
  async (provider) => {
    const url = 'https://tasks.example.com/hooks/0123456789abcdef0123456789abcdef'
    fakeFetch(routes([{ ...shop, provider, webhook_url: url }], registry({ webhooks_available: true })))
    render(<SettingsPage me={me} workspace={admin} tab="integrations" />)
    const row = await findRow('Shop')
    const summary = within(row).getByRole('button', { name: 'Set up payment notifications' })
    const details = summary.closest('.ui-disclosure') as HTMLElement
    expect(summary.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(summary)
    expect(summary.getAttribute('aria-expanded')).toBe('true')
    const field = within(details).getByLabelText('Notification URL') as HTMLInputElement
    expect(field.value).toBe(url)
    expect(field.readOnly).toBe(true)
    expect(within(details).getByText(/must be able to reach this HTTPS address/)).toBeTruthy()
    expect(within(details).getByText(/forward POST \/hooks\/\*/)).toBeTruthy()
    if (provider === 'stripe')
      expect(within(details).getByText(/Choose the Snapshot payload style, not Thin/)).toBeTruthy()
    else expect(within(details).queryByText(/Snapshot/)).toBeNull()
    expect(
      within(details).getByText(
        provider === 'stripe' ? /checkout.session.async_payment_failed/ : /payment.created and payment.updated/,
      ),
    ).toBeTruthy()
    expect(
      within(details).getByText(provider === 'stripe' ? /reveal its signing secret/ : /copy its signature key/),
    ).toBeTruthy()
  },
)

test('payment notices distinguish polling and incoming notifications, with an operator link', async () => {
  const square = { ...shop, id: 8, provider: 'square', display_name: 'Counter' }
  fakeFetch(routes([shop, square]))
  render(<SettingsPage me={{ ...me, is_operator: true }} workspace={admin} tab="integrations" />)
  expect(within(await findRow('Shop')).getByText(/checks for payment updates periodically/)).toBeTruthy()
  expect(within(await findRow('Counter')).getByText(/Square needs a server address/)).toBeTruthy()
  expect(screen.getByRole('link', { name: /Set the public address/ }).getAttribute('href')).toBe('/w/1/server/email')
})
