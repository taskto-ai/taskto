// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting, ServerSettingsProxyPreview, SSOProviderInfo, SSOProviderList } from '../api'
import { setPreferences } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ServerTab } from './ServerTab'
import { SETTING_GROUPS } from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'
const previewRoute = 'POST /api/workspaces/1/server-settings/preview/trusted-proxies'
const providersRoute = '/api/workspaces/1/server-settings/sso-providers'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'trusted_proxies',
  group: 'network',
  value: '',
  source: 'default',
  secret: false,
  editable: true,
  restart_required: true,
  pending_restart: false,
  saved_ignored: false,
  guarded: true,
  ...over,
})

const rowOf = (name: string) => {
  const row = screen.getByText(name, { selector: 'code' }).closest('li')
  if (!row) throw new Error(`no row for ${name}`)
  return row as HTMLElement
}
const edit = (name: string) => {
  const row = rowOf(name)
  fireEvent.click(within(row).getByRole('button', { name: /^Edit / }))
  return row
}
const typeInto = (row: HTMLElement, label: string, value: string) =>
  fireEvent.change(within(row).getByLabelText(label), { target: { value } })
const press = (row: HTMLElement, name: string) => fireEvent.click(within(row).getByRole('button', { name }))
const clickAdd = async (panel: HTMLElement) => {
  const add = (await within(panel).findByRole('button', { name: 'Add a provider' })) as HTMLButtonElement
  await waitFor(() => expect(add.disabled).toBe(false))
  fireEvent.click(add)
}
const bodies = (calls: { method: string; body: unknown }[], method = 'PATCH') =>
  calls.filter((c) => c.method === method).map((c) => c.body)

const preview = (over: Partial<ServerSettingsProxyPreview> = {}): ServerSettingsProxyPreview => ({
  peer: '10.0.0.5',
  address: '203.0.113.7',
  limit_key: 'key',
  forwarded: 'read',
  current_address: '10.0.0.5',
  widens: false,
  phrase: 'trust these addresses',
  ...over,
})

const openProxies = async (routes: Record<string, unknown>) => {
  const calls = fakeFetch({ [get]: { body: { settings: [setting()] } }, ...(routes as Record<string, never>) })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Trusted proxies')
  return { calls, row: edit('trusted_proxies') }
}

test('trusted proxies are checked first, then saved with the address the check showed', async () => {
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview() },
    [patch]: { body: { settings: [setting({ value: '10.0.0.0/8', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', ' 10.0.0.0/8 ')
  expect(within(row).queryByLabelText('Your password')).toBeNull()
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  typeInto(row, 'Your password', 'pass-one')
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ value: '10.0.0.0/8' }])
  expect(bodies(calls)).toEqual([])
  expect(within(row).getByText(/the server uses the visitor address it supplied/)).toBeTruthy()
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)).toEqual([
    {
      changes: [{ name: 'trusted_proxies', value: '10.0.0.0/8', expected: '' }],
      password: 'pass-one',
      confirm_address: '203.0.113.7',
    },
  ])
})

test('changing the list after the check drops it, and Save checks the new list before anything is sent', async () => {
  const { calls, row } = await openProxies({ [previewRoute]: { body: preview() } })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  typeInto(row, 'Trusted proxies', '10.0.0.0/16')
  expect(within(row).queryByText('203.0.113.7')).toBeNull()
  expect(within(row).queryByRole('button', { name: 'Save' })).toBeNull()
  press(row, 'Preview')
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(2))
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    { value: '10.0.0.0/8' },
    { value: '10.0.0.0/16' },
  ])
  expect(bodies(calls)).toEqual([])
})

test('a check answered after the list changed is dropped', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const { row } = await openProxies({
    [previewRoute]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  typeInto(row, 'Trusted proxies', '10.0.0.0/16')
  await act(async () => answer({ body: preview() }))
  await new Promise((r) => setTimeout(r, 20))
  expect(within(row).queryByText('203.0.113.7')).toBeNull()
  expect(within(row).getByRole('button', { name: 'Preview' })).toBeTruthy()
})

test('a check answered after the session ended shows nothing', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  beginSession(1)
  const { row } = await openProxies({
    [previewRoute]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  endSession()
  await act(async () => answer({ body: preview() }))
  await new Promise((r) => setTimeout(r, 20))
  expect(document.body.textContent).not.toContain('203.0.113.7')
})

test('a list that reads no address behind a listed proxy says so and cannot be saved', async () => {
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview({ forwarded: 'unusable', address: '10.0.0.5' }) },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByText(/Everyone would look like the proxy/)
  typeInto(row, 'Your password', 'pass-one')
  const save = within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  fireEvent.submit(row.querySelector('form') as HTMLFormElement)
  await new Promise((r) => setTimeout(r, 20))
  expect(bodies(calls)).toEqual([])
})

test('a list that trusts new addresses asks for the phrase the check names, and sends it', async () => {
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview({ widens: true }) },
    [patch]: { body: { settings: [setting({ value: '10.0.0.0/8', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByLabelText('Confirmation phrase')
  typeInto(row, 'Your password', 'pass-one')
  expect(within(row).getByText(/Type exactly: trust these addresses$/)).toBeTruthy()
  expect((within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  typeInto(row, 'Confirmation phrase', 'trust these addresses')
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)).toEqual([
    {
      changes: [{ name: 'trusted_proxies', value: '10.0.0.0/8', expected: '' }],
      password: 'pass-one',
      confirm: 'trust these addresses',
      confirm_address: '203.0.113.7',
    },
  ])
})

test('a list that trusts nothing new sends no phrase', async () => {
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview({ widens: false }) },
    [patch]: { body: { settings: [setting({ value: '10.0.0.0/8', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  typeInto(row, 'Your password', 'pass-one')
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(Object.keys(bodies(calls)[0] as object)).not.toContain('confirm')
})

test('going back to the default checks the address of an empty list first and sends it', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ value: '10.0.0.0/8', source: 'screen' })] } },
    [previewRoute]: { body: preview({ address: '198.51.100.9' }) },
    [patch]: { body: { settings: [setting({ pending_restart: true })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Trusted proxies')
  const row = edit('trusted_proxies')
  press(row, 'Use the default')
  await within(row).findByText('198.51.100.9')
  typeInto(row, 'Your password', 'pass-one')
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ value: '' }])
  expect(bodies(calls)).toEqual([])
  press(row, 'Use the default after this check')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)).toEqual([
    {
      changes: [{ name: 'trusted_proxies', value: null, expected: '10.0.0.0/8' }],
      password: 'pass-one',
      confirm_address: '198.51.100.9',
    },
  ])
})

test('an address that changed before the save needs a new check', async () => {
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview() },
    [patch]: { status: 400, body: { error: 'x', code: 'server_setting_confirmation', params: { reason: 'address' } } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  typeInto(row, 'Your password', 'pass-one')
  press(row, 'Save')
  await within(row).findByText(/The address the server would read for you changed/)
  expect(within(row).queryByLabelText('Your password')).toBeNull()
  expect(within(row).queryByText('203.0.113.7')).toBeNull()
  expect(within(row).getByRole('button', { name: 'Preview' })).toBeTruthy()
  expect(bodies(calls)).toHaveLength(1)
})

test('a list the server rejects is shown at the field in words', async () => {
  const { row } = await openProxies({
    [previewRoute]: {
      status: 400,
      body: { error: 'RAW', code: 'server_setting_invalid', params: { reason: 'rejected' } },
    },
  })
  typeInto(row, 'Trusted proxies', 'not a list')
  press(row, 'Preview')
  await waitFor(() => expect(row.querySelector('.ui-field-error')).not.toBeNull())
  expect(row.querySelector('.ui-field-error')?.textContent).toMatch(/isn’t valid for this setting/)
  expect(row.textContent).not.toContain('RAW')
})

const egress = setting({ name: 'provider_egress_workspace', value: 'public' })

test('editing an egress policy explains that widening reaches the private network, and narrowing sends no phrase', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [{ ...egress, value: 'any' }] } },
    [patch]: { body: { settings: [{ ...egress, value: 'public', source: 'screen', pending_restart: true }] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Where workspace AI services may connect')
  const row = edit('provider_egress_workspace')
  expect(within(row).getByText(/Other choices can allow access to private services/)).toBeTruthy()
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
  typeInto(row, 'Where workspace AI services may connect', 'public')
  typeInto(row, 'Your password', 'pass-one')
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)).toEqual([
    { changes: [{ name: 'provider_egress_workspace', value: 'public', expected: 'any' }], password: 'pass-one' },
  ])
})

const gallery = [
  setting({ name: 'app_gallery_url', value: 'https://gallery.example.org/catalog.json', source: 'screen' }),
  setting({ name: 'app_gallery_key', value: 'RWQkey', source: 'screen' }),
  setting({ name: 'app_gallery_egress', value: 'public', source: 'screen' }),
]

const openGallery = async (routes: Record<string, unknown>) => {
  const calls = fakeFetch({ [get]: { body: { settings: gallery } }, ...(routes as Record<string, never>) })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('App gallery signing key')
  return { calls, row: edit('app_gallery_url') }
}

test('the gallery address, key and egress are one editor and one request, and the screen says the catalog is being checked', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const { calls, row } = await openGallery({
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  expect(within(row).getByLabelText('App gallery signing key')).toBeTruthy()
  expect(within(row).getByLabelText('Where the app gallery may connect')).toBeTruthy()
  typeInto(row, 'App gallery catalog', 'https://gallery.example.org/other.json')
  typeInto(row, 'App gallery signing key', 'RWQother')
  typeInto(row, 'Your password', 'pass-one')
  expect(within(row).queryByText(/fetching the catalog/)).toBeNull()
  press(row, 'Save')
  await within(row).findByText(/The server is fetching the catalog and checking its signature/)
  expect(bodies(calls)).toEqual([
    {
      changes: [
        {
          name: 'app_gallery_url',
          value: 'https://gallery.example.org/other.json',
          expected: 'https://gallery.example.org/catalog.json',
        },
        { name: 'app_gallery_key', value: 'RWQother', expected: 'RWQkey' },
      ],
      password: 'pass-one',
    },
  ])
  await act(async () =>
    answer({
      body: {
        settings: gallery.map((g) =>
          g.name === 'app_gallery_url'
            ? { ...g, value: 'https://gallery.example.org/other.json', pending_restart: true }
            : g,
        ),
      },
    }),
  )
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(screen.queryByText(/fetching the catalog/)).toBeNull()
})

test.each([
  ['fetch', /couldn’t fetch the catalog/],
  ['signature', /signature doesn’t match the key/],
  ['expired', /catalog has expired/],
  ['parse', /isn’t in the format/],
  ['app', /An app or skill in the catalog/],
  ['rollback', /older than the one this server already trusts/],
  ['changed', /settings changed while the catalog was checked/],
])('a catalog that does not verify (%s) is refused in words and can be tried again', async (reason, words) => {
  let refuse = true
  const { calls, row } = await openGallery({
    [patch]: () =>
      refuse
        ? { status: 400, body: { error: 'RAW', code: 'server_setting_gallery_unverified', params: { reason } } }
        : { body: { settings: gallery.map((g) => ({ ...g, pending_restart: true })) } },
  })
  typeInto(row, 'App gallery catalog', 'https://gallery.example.org/other.json')
  typeInto(row, 'Your password', 'pass-one')
  press(row, 'Save')
  await waitFor(() => expect(row.querySelector('.ui-field-error')).not.toBeNull())
  expect(row.querySelector('.ui-field-error')?.textContent).toMatch(words)
  expect(row.textContent).not.toContain('RAW')
  refuse = false
  typeInto(row, 'Your password', 'pass-two')
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)).toHaveLength(2)
})

test('turning the gallery off clears the address, the key and the egress in one request', async () => {
  const { calls, row } = await openGallery({ [patch]: { body: { settings: [] } } })
  typeInto(row, 'Your password', 'pass-one')
  press(row, 'Turn the gallery off')
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)).toEqual([
    {
      changes: [
        { name: 'app_gallery_url', value: null, expected: 'https://gallery.example.org/catalog.json' },
        { name: 'app_gallery_key', value: null, expected: 'RWQkey' },
        { name: 'app_gallery_egress', value: null, expected: 'public' },
      ],
      password: 'pass-one',
    },
  ])
})

const okta: SSOProviderInfo = {
  id: 'okta',
  name: 'Okta',
  issuer: 'https://login.example.org',
  client_id: 'client-1',
  scopes: ['openid', 'email'],
  trust_email: false,
  client_secret: 'set',
  callback_url: 'https://tt.example.org/api/sso/okta/callback',
  active: true,
  revision: 'rev-okta-1',
}
const providerList = (over: Partial<SSOProviderList> = {}): SSOProviderList => ({
  providers: [okta],
  pinned_by: '',
  public_url_set: true,
  public_url: 'https://tt.example.org',
  pending_restart: false,
  password_only_members: 0,
  ...over,
})
const signIn = setting({ name: 'sso_providers', group: 'signin', editable: false, guarded: false, value: '' })

const openProviders = async (list: SSOProviderList, routes: Record<string, unknown> = {}) => {
  const calls = fakeFetch({
    [get]: { body: { settings: [signIn] } },
    [`GET ${providersRoute}`]: async () => {
      await new Promise((resolve) => setTimeout(resolve, 25))
      return { body: list }
    },
    ...(routes as Record<string, never>),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  const panel = (await screen.findByText('Sign-in providers')).closest('.server-providers') as HTMLElement
  return { calls, panel }
}

const hiddenSecret = 'client-secret-for-tests'

test('the providers are listed with their issuer, client id, redirect address and the state of the secret, never its value', async () => {
  const unusable: SSOProviderInfo = {
    ...okta,
    id: 'other',
    name: 'Other',
    issuer: 'https://other.example.org',
    client_id: 'client-2',
    callback_url: 'https://tt.example.org/api/sso/other/callback',
    client_secret: 'unusable',
    active: false,
  }
  const { panel } = await openProviders(providerList({ providers: [okta, unusable], pending_restart: true }))
  await within(panel).findByText('Okta')
  expect(within(panel).getByText('https://login.example.org', { selector: 'code' })).toBeTruthy()
  expect(within(panel).getByText('client-1', { selector: 'code' })).toBeTruthy()
  expect(within(panel).getByText('https://tt.example.org/api/sso/okta/callback')).toBeTruthy()
  expect(within(panel).getByText('Secret set')).toBeTruthy()
  expect(within(panel).getByText('Secret unusable: enter it again')).toBeTruthy()
  expect(within(panel).getByText('A saved change waits for a restart')).toBeTruthy()
  expect(panel.querySelectorAll('input').length).toBe(0)
})

test('a provider is added with the password, and its secret leaves the screen the moment it is sent', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const added: SSOProviderInfo = { ...okta, id: 'google', name: 'Google', client_id: 'new-client', active: false }
  const { calls, panel } = await openProviders(providerList({ providers: [] }), {
    [`PUT ${providersRoute}/google`]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  await clickAdd(panel)
  typeInto(panel, 'Short name', 'google')
  expect((within(panel).getByLabelText('Redirect address to give the provider') as HTMLInputElement).value).toBe(
    'https://tt.example.org/api/sso/google/callback',
  )
  typeInto(panel, 'Name people see', 'Google')
  typeInto(panel, 'Provider’s address', ' https://accounts.example.org ')
  typeInto(panel, 'Client ID', 'new-client')
  const save = within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  typeInto(panel, 'Client secret', hiddenSecret)
  expect(save.disabled).toBe(true)
  typeInto(panel, 'Your password', 'pass-one')
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  expect((within(panel).getByLabelText('Client secret') as HTMLInputElement).value).toBe('')
  expect(calls.filter((c) => c.method === 'PUT')[0]?.body).toEqual({
    name: 'Google',
    issuer: 'https://accounts.example.org',
    client_id: 'new-client',
    trust_email: false,
    password: 'pass-one',
    revision: '',
    client_secret: hiddenSecret,
  })
  await act(async () => answer({ body: providerList({ providers: [added], pending_restart: true }) }))
  await within(panel).findByText('Google')
  expect(within(panel).queryByLabelText('Client secret')).toBeNull()
  expect(document.body.textContent).not.toContain(hiddenSecret)
  expect(document.body.innerHTML).not.toContain(hiddenSecret)
  expect(JSON.stringify(calls.filter((c) => c.method !== 'PUT'))).not.toContain(hiddenSecret)
  expect(document.activeElement).toBe(within(panel).getByRole('button', { name: 'Edit Google' }))
})

test('a refused provider save keeps the form, shows the reason in words and never gets the secret back', async () => {
  let refuse = true
  let answer: (v: { body: unknown }) => void = () => {}
  const { calls, panel } = await openProviders(providerList({ providers: [] }), {
    [`PUT ${providersRoute}/google`]: () =>
      refuse
        ? { status: 400, body: { error: 'RAW', code: 'server_setting_invalid', params: { reason: 'public_url' } } }
        : new Promise((done) => {
            answer = done
          }),
  })
  await clickAdd(panel)
  typeInto(panel, 'Short name', 'google')
  typeInto(panel, 'Name people see', 'Google')
  typeInto(panel, 'Provider’s address', 'https://accounts.example.org')
  typeInto(panel, 'Client ID', 'new-client')
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText(/Set the public address first: the sign-in links point back to it\. Nothing/)
  expect(panel.textContent).not.toContain('RAW')
  expect((within(panel).getByLabelText('Client secret') as HTMLInputElement).value).toBe('')
  expect((within(panel).getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  expect((within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  refuse = false
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-two')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
  expect(within(panel).queryByText(/Set the public address first: the sign-in links/)).toBeNull()
  await act(async () => answer({ body: providerList() }))
  await within(panel).findByText('Okta')
})

test('changing the issuer or the client id needs the secret again, and a change of the name alone keeps it', async () => {
  const { calls, panel } = await openProviders(providerList(), {
    [`PUT ${providersRoute}/okta`]: { body: providerList() },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  expect(within(panel).queryByLabelText('Short name')).toBeNull()
  typeInto(panel, 'Your password', 'pass-one')
  const save = within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  typeInto(panel, 'Name people see', 'Okta SSO')
  expect(save.disabled).toBe(false)
  typeInto(panel, 'Provider’s address', 'https://other.example.org')
  expect(save.disabled).toBe(true)
  expect(within(panel).getByText(/Required\. It is sealed on the server/)).toBeTruthy()
  typeInto(panel, 'Provider’s address', 'https://login.example.org')
  typeInto(panel, 'Client ID', 'client-2')
  expect(save.disabled).toBe(true)
  typeInto(panel, 'Client ID', 'client-1')
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  expect(calls.filter((c) => c.method === 'PUT')[0]?.body).toEqual({
    name: 'Okta SSO',
    issuer: 'https://login.example.org',
    client_id: 'client-1',
    trust_email: false,
    password: 'pass-one',
    revision: 'rev-okta-1',
    scopes: ['openid', 'email'],
  })
})

test('a provider whose secret cannot be opened needs it typed again even when nothing else changed', async () => {
  const broken: SSOProviderInfo = { ...okta, client_secret: 'unusable' }
  const { panel } = await openProviders(providerList({ providers: [broken] }))
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Your password', 'pass-one')
  typeInto(panel, 'Name people see', 'Okta SSO')
  const save = within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  typeInto(panel, 'Client secret', hiddenSecret)
  expect(save.disabled).toBe(false)
})

test('a provider is removed only with the password, and Cancel sends nothing', async () => {
  const { calls, panel } = await openProviders(providerList(), {
    [`DELETE ${providersRoute}/okta`]: { body: providerList({ providers: [], pending_restart: true }) },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Remove Okta' }))
  await within(panel).findByText('Remove Okta?')
  fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
  expect(calls.filter((c) => c.method === 'DELETE')).toEqual([])
  expect(document.activeElement).toBe(within(panel).getByRole('button', { name: 'Edit Okta' }))
  fireEvent.click(within(panel).getByRole('button', { name: 'Remove Okta' }))
  const remove = within(panel).getByRole('button', { name: 'Remove' }) as HTMLButtonElement
  expect(remove.disabled).toBe(true)
  typeInto(panel, 'Your password', 'pass-one')
  await within(panel).findByLabelText('Second-step code')
  typeInto(panel, 'Second-step code', ' 123456 ')
  fireEvent.click(remove)
  await within(panel).findByText('No provider is saved on this screen.')
  expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.body)).toEqual([
    { password: 'pass-one', revision: 'rev-okta-1', code: '123456' },
  ])
  expect(document.activeElement).toBe(within(panel).getByRole('button', { name: 'Add a provider' }))
})

test('a removal the server refuses leaves the list as it was', async () => {
  const { panel } = await openProviders(providerList(), {
    [`DELETE ${providersRoute}/okta`]: {
      status: 400,
      body: { error: 'RAW', code: 'server_setting_invalid', params: { reason: 'last_provider' } },
    },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Remove Okta' }))
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Remove' }))
  await within(panel).findByText(/no provider to sign in with/)
  expect(within(panel).getByText('Remove Okta?')).toBeTruthy()
  fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
  expect(within(panel).getByText('Okta')).toBeTruthy()
})

test('a removal refused because the provider changed elsewhere reloads the list, and a retry sends the current revision', async () => {
  let server = providerList()
  let refuse = true
  const { calls, panel } = await openProviders(providerList(), {
    [`GET ${providersRoute}`]: () => ({ body: server }),
    [`DELETE ${providersRoute}/okta`]: () => {
      if (!refuse) return { body: providerList({ providers: [] }) }
      refuse = false
      server = providerList({ providers: [{ ...okta, revision: 'rev-okta-2' }] })
      return {
        status: 409,
        body: { error: 'changed', code: 'server_setting_changed', params: { setting: 'sso_providers' } },
      }
    },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Remove Okta' }))
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Remove' }))
  await within(panel).findByText(/Okta was changed somewhere else\. Nothing was saved/)
  typeInto(panel, 'Your password', 'pass-two')
  fireEvent.click(within(panel).getByRole('button', { name: 'Remove' }))
  await within(panel).findByText('No provider is saved on this screen.')
  expect(calls.filter((c) => c.method === 'DELETE').map((c) => (c.body as { revision?: string }).revision)).toEqual([
    'rev-okta-1',
    'rev-okta-2',
  ])
})

test('providers the host sets are read-only and say where they come from', async () => {
  const { panel } = await openProviders(providerList({ pinned_by: 'file' }))
  await within(panel).findByText('Okta')
  expect(within(panel).getByText(/The host sets the providers \(the config file\)/)).toBeTruthy()
  expect(within(panel).queryByRole('button', { name: 'Add a provider' })).toBeNull()
  expect(within(panel).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(within(panel).queryByRole('button', { name: /^Remove / })).toBeNull()
})

test('without a public address a provider can not be added, and the screen says why', async () => {
  const { panel } = await openProviders(providerList({ providers: [], public_url_set: false }))
  expect((await within(panel).findByRole('link', { name: 'Set the public address first' })).getAttribute('href')).toBe(
    '/w/1/server/email',
  )
  expect((within(panel).getByRole('button', { name: 'Add a provider' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a saved public address awaiting restart is explained beside providers', async () => {
  const { panel } = await openProviders(providerList(), {
    [get]: {
      body: {
        settings: [
          signIn,
          { ...setting(), name: 'public_url', group: 'email', value: 'https://example.test', pending_restart: true },
        ],
      },
    },
  })
  expect(
    await within(panel).findByText('The saved public address will be used after the server restarts.'),
  ).toBeTruthy()
})

test('a provider save answered after the session ended changes nothing on the screen', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  beginSession(1)
  const { panel } = await openProviders(providerList(), {
    [`PUT ${providersRoute}/okta`]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Renamed')
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  endSession()
  await act(async () => answer({ body: providerList({ providers: [{ ...okta, name: 'Renamed' }] }) }))
  await new Promise((r) => setTimeout(r, 20))
  expect(document.body.textContent).not.toContain('Renamed Okta')
  expect(within(panel).queryByText('Renamed')).toBeNull()
})

test('editing the list back to the checked text does not bring the check or its phrase back', async () => {
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview({ widens: true }) },
    [patch]: { body: { settings: [setting({ value: '10.0.0.0/8', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByLabelText('Confirmation phrase')
  typeInto(row, 'Your password', 'pass-one')
  typeInto(row, 'Confirmation phrase', 'trust these addresses')
  typeInto(row, 'Trusted proxies', '10.0.0.0/9')
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  expect(within(row).queryByText('203.0.113.7')).toBeNull()
  expect(within(row).queryByRole('button', { name: 'Save' })).toBeNull()
  press(row, 'Preview')
  await within(row).findByLabelText('Confirmation phrase')
  expect((within(row).getByLabelText('Confirmation phrase') as HTMLInputElement).value).toBe('')
  expect((within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  expect(bodies(calls)).toEqual([])
})

test('a phrase typed for one check is not sent with the next check that needs none', async () => {
  let widens = true
  const { calls, row } = await openProxies({
    [previewRoute]: () => ({ body: preview({ widens }) }),
    [patch]: { body: { settings: [setting({ value: '10.0.0.0/16', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByLabelText('Confirmation phrase')
  typeInto(row, 'Your password', 'pass-one')
  typeInto(row, 'Confirmation phrase', 'trust these addresses')
  widens = false
  typeInto(row, 'Trusted proxies', '10.0.0.0/16')
  press(row, 'Preview')
  await waitFor(() => expect(within(row).getByRole('button', { name: 'Save' })).toBeTruthy())
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(Object.keys(bodies(calls)[0] as object)).not.toContain('confirm')
})

test('a phrase the server asks for after a check that said none was needed makes the check again', async () => {
  let widens = false
  let refuse = true
  const { calls, row } = await openProxies({
    [previewRoute]: () => ({ body: preview({ widens }) }),
    [patch]: () =>
      refuse
        ? { status: 400, body: { error: 'x', code: 'server_setting_confirmation', params: { reason: 'phrase' } } }
        : { body: { settings: [setting({ value: '10.0.0.0/16', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/16')
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  typeInto(row, 'Your password', 'pass-one')
  press(row, 'Save')
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  widens = true
  refuse = false
  await within(row).findByRole('button', { name: 'Preview' })
  expect(within(row).queryByText(/allow private network/)).toBeNull()
  press(row, 'Preview')
  await within(row).findByText(/Type exactly: trust these addresses$/)
  typeInto(row, 'Your password', 'pass-two')
  typeInto(row, 'Confirmation phrase', 'trust these addresses')
  press(row, 'Save')
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)[1]).toMatchObject({ confirm: 'trust these addresses' })
})

test('a provider short name that is already listed can not be added again', async () => {
  const { calls, panel } = await openProviders(providerList())
  await clickAdd(panel)
  typeInto(panel, 'Short name', 'okta')
  typeInto(panel, 'Name people see', 'Other')
  typeInto(panel, 'Provider’s address', 'https://other.example.org')
  typeInto(panel, 'Client ID', 'client-9')
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-one')
  expect(within(panel).getByText(/already used by another provider/)).toBeTruthy()
  const save = within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  fireEvent.submit(panel.querySelector('form') as HTMLFormElement)
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  typeInto(panel, 'Short name', 'okta-2')
  expect(save.disabled).toBe(false)
})

test('a name-only edit sends the saved scopes exactly as they were, commas and all', async () => {
  const odd: SSOProviderInfo = { ...okta, scopes: ['openid', 'resource,read'] }
  const { calls, panel } = await openProviders(providerList({ providers: [odd] }), {
    [`PUT ${providersRoute}/okta`]: { body: providerList({ providers: [odd] }) },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Your password', 'pass-one')
  typeInto(panel, 'Name people see', 'Okta SSO')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  expect(calls.filter((c) => c.method === 'PUT')[0]?.body).toMatchObject({ scopes: ['openid', 'resource,read'] })
})

test('the providers are loaded again after the public address is saved, so Add opens', async () => {
  let urlSet = false
  const calls = fakeFetch({
    [get]: {
      body: { settings: [signIn, setting({ name: 'public_url', group: 'signin', guarded: false, value: '' })] },
    },
    [`GET ${providersRoute}`]: () => ({ body: providerList({ providers: [], public_url_set: urlSet }) }),
    [patch]: () => {
      urlSet = true
      return {
        body: {
          settings: [
            signIn,
            setting({ name: 'public_url', group: 'signin', guarded: false, value: 'https://tt.example.org' }),
          ],
        },
      }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  const panel = (await screen.findByText('Sign-in providers')).closest('.server-providers') as HTMLElement
  await within(panel).findByText(/Set the public address first/)
  const row = edit('public_url')
  typeInto(row, 'Public address', 'https://tt.example.org')
  press(row, 'Save')
  fireEvent.click(await screen.findByRole('button', { name: 'Save the address' }))
  await waitFor(() =>
    expect((within(panel).getByRole('button', { name: 'Add a provider' }) as HTMLButtonElement).disabled).toBe(false),
  )
  expect(within(panel).queryByText(/Set the public address first/)).toBeNull()
  expect(calls.filter((c) => c.method === 'GET' && c.path.includes('sso-providers')).length).toBeGreaterThan(1)
})

test('a provider list that failed to load can be asked for again on the screen', async () => {
  let fail = true
  const { panel } = await openProviders(providerList(), {
    [`GET ${providersRoute}`]: () =>
      fail ? { status: 500, body: { error: 'x', code: 'internal' } } : { body: providerList() },
  })
  const retry = await within(panel).findByRole('button', { name: 'Try again' })
  fail = false
  fireEvent.click(retry)
  await within(panel).findByText('Okta')
  expect(within(panel).queryByRole('button', { name: 'Try again' })).toBeNull()
})

test('with the address and key set by the host, the gallery is not offered as turned off by clearing only the egress', async () => {
  const hostSet = [
    setting({
      name: 'app_gallery_url',
      value: 'https://gallery.example.org/catalog.json',
      source: 'host',
      editable: false,
    }),
    setting({ name: 'app_gallery_key', value: 'RWQkey', source: 'host', editable: false }),
    setting({ name: 'app_gallery_egress', value: 'any', source: 'screen' }),
  ]
  fakeFetch({ [get]: { body: { settings: hostSet } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Where the app gallery may connect')
  const row = edit('app_gallery_egress')
  expect(within(row).queryByRole('button', { name: 'Turn the gallery off' })).toBeNull()
  expect(within(row).getByRole('button', { name: 'Use the default' })).toBeTruthy()
})

test.each([
  ['the key', 'app_gallery_key', 'App gallery signing key', 'RWQother', 'app_gallery_key'],
  ['the egress policy', 'app_gallery_egress', 'Where the app gallery may connect', 'any', 'app_gallery_egress'],
])('the gallery is one editor and one request when it is opened from %s', async (_what, name, label, value) => {
  const calls = fakeFetch({ [get]: { body: { settings: gallery } }, [patch]: { body: { settings: gallery } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('App gallery signing key')
  const row = edit(name)
  expect(within(row).getByLabelText('App gallery catalog')).toBeTruthy()
  expect(within(row).getByLabelText('App gallery signing key')).toBeTruthy()
  expect(within(row).getByLabelText('Where the app gallery may connect')).toBeTruthy()
  typeInto(row, label, value)
  typeInto(row, 'Your password', 'pass-one')
  press(row, 'Save')
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect((bodies(calls)[0] as { changes: { name: string }[] }).changes.map((c) => c.name)).toEqual([name])
})

test('a provider form submitted before the password is typed sends nothing', async () => {
  const { calls, panel } = await openProviders(providerList({ providers: [] }))
  await clickAdd(panel)
  typeInto(panel, 'Short name', 'google')
  typeInto(panel, 'Name people see', 'Google')
  typeInto(panel, 'Provider’s address', 'https://accounts.example.org')
  typeInto(panel, 'Client ID', 'new-client')
  typeInto(panel, 'Client secret', hiddenSecret)
  fireEvent.submit(panel.querySelector('form') as HTMLFormElement)
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  expect((within(panel).getByLabelText('Client secret') as HTMLInputElement).value).toBe(hiddenSecret)
})

test('a provider removal submitted before the password is typed sends nothing', async () => {
  const { calls, panel } = await openProviders(providerList())
  fireEvent.click(await within(panel).findByRole('button', { name: 'Remove Okta' }))
  await within(panel).findByText('Remove Okta?')
  fireEvent.submit(panel.querySelector('form') as HTMLFormElement)
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.method === 'DELETE')).toEqual([])
})

test('a check answered after another login of the same account began in this browser shows nothing', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  beginSession(1)
  rememberLogin(1, 's1', Date.now())
  const { row } = await openProxies({
    [previewRoute]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  rememberLogin(1, 's2', Date.now() + 1)
  await act(async () => answer({ body: preview() }))
  await new Promise((r) => setTimeout(r, 20))
  expect(document.body.textContent).not.toContain('203.0.113.7')
})

test('a provider save answered after another login of the same account began in this browser changes nothing', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  beginSession(1)
  rememberLogin(1, 's1', Date.now())
  const { panel } = await openProviders(providerList(), {
    [`PUT ${providersRoute}/okta`]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Renamed')
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  rememberLogin(1, 's2', Date.now() + 1)
  await act(async () => answer({ body: providerList({ providers: [{ ...okta, name: 'Renamed' }] }) }))
  await new Promise((r) => setTimeout(r, 20))
  expect(within(panel).queryByText('Renamed')).toBeNull()
})

test('a check still on its way when the list is edited away and back shows nothing when it arrives', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const { row } = await openProxies({
    [previewRoute]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  typeInto(row, 'Trusted proxies', '10.0.0.0/9')
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  await act(async () => answer({ body: preview() }))
  await new Promise((r) => setTimeout(r, 20))
  expect(within(row).queryByText('203.0.113.7')).toBeNull()
  expect(within(row).getByRole('button', { name: 'Preview' })).toBeTruthy()
})

test('a refused widening leaves no phrase to ask for on a later list that trusts nothing new', async () => {
  let widens = true
  const { row } = await openProxies({
    [previewRoute]: () => ({ body: preview({ widens }) }),
    [patch]: { status: 400, body: { error: 'x', code: 'server_setting_confirmation', params: { reason: 'phrase' } } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByLabelText('Confirmation phrase')
  typeInto(row, 'Your password', 'pass-one')
  typeInto(row, 'Confirmation phrase', 'wrong words')
  press(row, 'Save')
  await within(row).findByText('Type the confirmation phrase exactly as shown.')
  widens = false
  typeInto(row, 'Trusted proxies', '10.0.0.0/24')
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
  expect(row.textContent).not.toContain('allow private network')
})

const openWithPublicUrl = async (routes: Record<string, unknown>) => {
  const calls = fakeFetch({
    [get]: {
      body: { settings: [signIn, setting({ name: 'public_url', group: 'signin', guarded: false, value: '' })] },
    },
    [patch]: {
      body: {
        settings: [
          signIn,
          setting({ name: 'public_url', group: 'signin', guarded: false, value: 'https://tt.example.org' }),
        ],
      },
    },
    ...(routes as Record<string, never>),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  const panel = (await screen.findByText('Sign-in providers')).closest('.server-providers') as HTMLElement
  return { calls, panel }
}

const savePublicAddress = async () => {
  const row = edit('public_url')
  typeInto(row, 'Public address', 'https://tt.example.org')
  press(row, 'Save')
  fireEvent.click(await screen.findByRole('button', { name: 'Save the address' }))
  await waitFor(() => expect(within(row).getByRole('button', { name: /^Edit / })).toBeTruthy())
}

test('while the providers are loaded again after a save, Add still knows the names that are listed', async () => {
  let reload = false
  let release: (v: { body: unknown }) => void = () => {}
  const { calls, panel } = await openWithPublicUrl({
    [`GET ${providersRoute}`]: () =>
      reload
        ? new Promise((done) => {
            release = done
          })
        : { body: providerList() },
  })
  await clickAdd(panel)
  typeInto(panel, 'Short name', 'okta')
  typeInto(panel, 'Name people see', 'Other')
  typeInto(panel, 'Provider’s address', 'https://other.example.org')
  typeInto(panel, 'Client ID', 'client-9')
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-one')
  const save = within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  reload = true
  await savePublicAddress()
  await waitFor(() => expect(calls.filter((c) => c.path.includes('sso-providers')).length).toBeGreaterThan(1))
  expect(save.disabled).toBe(true)
  fireEvent.submit(panel.querySelector('form') as HTMLFormElement)
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  await act(async () => release({ body: providerList() }))
})

test('a provider edit that is open keeps what was typed when the providers are loaded again after a save', async () => {
  let reload = false
  let release: (v: { body: unknown }) => void = () => {}
  const { panel } = await openWithPublicUrl({
    [`GET ${providersRoute}`]: () =>
      reload
        ? new Promise((done) => {
            release = done
          })
        : { body: providerList() },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Unsaved Okta')
  reload = true
  await savePublicAddress()
  await act(async () => release({ body: providerList() }))
  await new Promise((r) => setTimeout(r, 20))
  expect((within(panel).getByLabelText('Name people see') as HTMLInputElement).value).toBe('Unsaved Okta')
})

test('a provider answer kept from before a settings save does not hide the list loaded after it', async () => {
  let urlSet = false
  const calls = fakeFetch({
    [get]: {
      body: { settings: [signIn, setting({ name: 'public_url', group: 'signin', guarded: false, value: '' })] },
    },
    [`GET ${providersRoute}`]: () => ({
      body: providerList({
        providers: [{ ...okta, callback_url: urlSet ? 'https://new.example.org/cb' : 'https://old.example.org/cb' }],
      }),
    }),
    [`PUT ${providersRoute}/okta`]: {
      body: providerList({ providers: [{ ...okta, name: 'Renamed', callback_url: 'https://old.example.org/cb' }] }),
    },
    [patch]: () => {
      urlSet = true
      return {
        body: {
          settings: [
            signIn,
            setting({ name: 'public_url', group: 'signin', guarded: false, value: 'https://tt.example.org' }),
          ],
        },
      }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  const panel = (await screen.findByText('Sign-in providers')).closest('.server-providers') as HTMLElement
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Renamed')
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText('Renamed')
  expect(within(panel).getByText('https://old.example.org/cb')).toBeTruthy()
  await savePublicAddress()
  await within(panel).findByText('https://new.example.org/cb')
  expect(within(panel).queryByText('https://old.example.org/cb')).toBeNull()
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
})

const addedList = providerList({ providers: [okta], pending_restart: true })

const openAfterAnAdd = async (reloads: () => Promise<{ body: unknown }> | { body: unknown; status?: number }) => {
  let added = false
  const { calls, panel } = await openWithPublicUrl({
    [`GET ${providersRoute}`]: () => (added ? reloads() : { body: providerList({ providers: [] }) }),
    [`PUT ${providersRoute}/okta`]: () => {
      added = true
      return { body: addedList }
    },
  })
  await clickAdd(panel)
  typeInto(panel, 'Short name', 'okta')
  typeInto(panel, 'Name people see', 'Okta')
  typeInto(panel, 'Provider’s address', 'https://login.example.org')
  typeInto(panel, 'Client ID', 'client-1')
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText('Okta')
  return { calls, panel }
}

test('a provider added here is still known to Add while the providers are loaded again after a save', async () => {
  let release: (v: { body: unknown }) => void = () => {}
  const { calls, panel } = await openAfterAnAdd(
    () =>
      new Promise((done) => {
        release = done
      }),
  )
  fireEvent.click(within(panel).getByRole('button', { name: 'Add a provider' }))
  typeInto(panel, 'Short name', 'okta')
  typeInto(panel, 'Name people see', 'Other')
  typeInto(panel, 'Provider’s address', 'https://other.example.org')
  typeInto(panel, 'Client ID', 'client-9')
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-two')
  await savePublicAddress()
  const forms = panel.querySelectorAll('form')
  fireEvent.submit(forms[0] as HTMLFormElement)
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
  await act(async () => release({ body: addedList }))
})

test('an edit of a provider added here keeps what was typed when the providers are loaded again after a save', async () => {
  let release: (v: { body: unknown }) => void = () => {}
  const { panel } = await openAfterAnAdd(
    () =>
      new Promise((done) => {
        release = done
      }),
  )
  fireEvent.click(within(panel).getByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Unsaved Okta')
  await savePublicAddress()
  await act(async () => release({ body: addedList }))
  await new Promise((r) => setTimeout(r, 20))
  expect((within(panel).getByLabelText('Name people see') as HTMLInputElement).value).toBe('Unsaved Okta')
})

test('when the providers can not be loaded again after a save, Add waits for the retry', async () => {
  let fail = true
  let saved = false
  const { panel } = await openWithPublicUrl({
    [`GET ${providersRoute}`]: () =>
      fail && saved
        ? { status: 500, body: { error: 'x', code: 'internal' } }
        : { body: providerList({ providers: [] }) },
    [patch]: () => {
      saved = true
      return {
        body: {
          settings: [
            signIn,
            setting({ name: 'public_url', group: 'signin', guarded: false, value: 'https://tt.example.org' }),
          ],
        },
      }
    },
  })
  const add = await within(panel).findByRole('button', { name: 'Add a provider' })
  await waitFor(() => expect((add as HTMLButtonElement).disabled).toBe(false))
  await savePublicAddress()
  const retry = await within(panel).findByRole('button', { name: 'Try again' })
  expect((within(panel).getByRole('button', { name: 'Add a provider' }) as HTMLButtonElement).disabled).toBe(true)
  fail = false
  fireEvent.click(retry)
  await waitFor(() =>
    expect((within(panel).getByRole('button', { name: 'Add a provider' }) as HTMLButtonElement).disabled).toBe(false),
  )
})

test('a check that is overtaken by a newer one does not end the newer one when its answer arrives', async () => {
  const answers: ((v: { body: unknown }) => void)[] = []
  const { row } = await openProxies({
    [previewRoute]: () =>
      new Promise((done) => {
        answers.push(done)
      }),
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  typeInto(row, 'Trusted proxies', '10.0.0.0/16')
  press(row, 'Preview')
  await waitFor(() => expect(answers).toHaveLength(2))
  await act(async () => (answers[0] as (v: { body: unknown }) => void)({ body: preview({ address: '198.51.100.1' }) }))
  const busy = within(row).getByRole('button', { name: /Preview/ })
  expect(busy.getAttribute('aria-busy')).toBe('true')
  await act(async () => (answers[1] as (v: { body: unknown }) => void)({ body: preview() }))
  await within(row).findByText('203.0.113.7')
  expect(within(row).queryByText('198.51.100.1')).toBeNull()
})

const refusedWidening = async () => {
  const { row } = await openProxies({
    [get]: { body: { settings: [setting({ value: '10.0.0.0/16', source: 'screen' })] } },
    [previewRoute]: (call: { body: unknown }) => ({
      body: preview({ widens: (call.body as { value: string }).value === '10.0.0.0/8' }),
    }),
    [patch]: { status: 400, body: { error: 'x', code: 'server_setting_confirmation', params: { reason: 'phrase' } } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByLabelText('Confirmation phrase')
  typeInto(row, 'Your password', 'pass-one')
  typeInto(row, 'Confirmation phrase', 'wrong words')
  press(row, 'Save')
  await within(row).findByText('Type the confirmation phrase exactly as shown.')
  return row
}

test('editing the list after a refused widening takes the phrase box away at once', async () => {
  const row = await refusedWidening()
  typeInto(row, 'Trusted proxies', '10.0.0.0/24')
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
})

test('checking the default after a refused widening does not ask for the old phrase', async () => {
  const row = await refusedWidening()
  press(row, 'Use the default')
  await within(row).findByText('203.0.113.7')
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
  expect(row.textContent).not.toContain('allow private network')
})

test('a check kept from before another login of the same account began is made again before anything is sent', async () => {
  beginSession(1)
  rememberLogin(1, 's1', Date.now())
  const { calls, row } = await openProxies({
    [previewRoute]: { body: preview() },
    [patch]: { body: { settings: [setting({ value: '10.0.0.0/8', source: 'screen', pending_restart: true })] } },
  })
  typeInto(row, 'Trusted proxies', '10.0.0.0/8')
  press(row, 'Preview')
  await within(row).findByText('203.0.113.7')
  typeInto(row, 'Your password', 'pass-one')
  rememberLogin(1, 's2', Date.now() + 1)
  typeInto(row, 'Your password', 'pass-two')
  press(row, 'Save')
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(2))
  expect(bodies(calls)).toEqual([])
})

test('adding a scope to a list that has a scope with a comma in it keeps that scope whole', async () => {
  const odd: SSOProviderInfo = { ...okta, scopes: ['openid', 'resource,read'] }
  const { calls, panel } = await openProviders(providerList({ providers: [odd] }), {
    [`PUT ${providersRoute}/okta`]: { body: providerList({ providers: [odd] }) },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Your password', 'pass-one')
  typeInto(panel, 'Scopes', 'openid resource,read profile')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  expect(calls.filter((c) => c.method === 'PUT')[0]?.body).toMatchObject({
    scopes: ['openid', 'resource,read', 'profile'],
  })
})

const renameOkta = async (panel: HTMLElement) => {
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Renamed')
  typeInto(panel, 'Your password', 'pass-one')
}

const renamed = providerList({ providers: [{ ...okta, name: 'Renamed' }] })

test('a list that was asked for before a save and answers after it does not replace the saved list', async () => {
  let reload = false
  let held = false
  let release: (v: { body: unknown }) => void = () => {}
  const { panel } = await openWithPublicUrl({
    [`GET ${providersRoute}`]: () => {
      if (!reload) return { body: providerList() }
      reload = false
      held = true
      return new Promise((done) => {
        release = done
      })
    },
    [`PUT ${providersRoute}/okta`]: { body: renamed },
  })
  await renameOkta(panel)
  reload = true
  await savePublicAddress()
  await waitFor(() => expect(held).toBe(true))
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText('Renamed')
  await act(async () => release({ body: providerList() }))
  await new Promise((r) => setTimeout(r, 20))
  expect(within(panel).getByText('Renamed')).toBeTruthy()
  expect(within(panel).queryByText('Okta')).toBeNull()
})

test('a list that can not be loaded again after a save leaves the saved list on the screen', async () => {
  let fail = false
  const { panel } = await openWithPublicUrl({
    [`GET ${providersRoute}`]: () =>
      fail ? { status: 500, body: { error: 'x', code: 'internal' } } : { body: providerList() },
    [`PUT ${providersRoute}/okta`]: { body: renamed },
  })
  await renameOkta(panel)
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText('Renamed')
  fail = true
  await savePublicAddress()
  await within(panel).findByRole('button', { name: 'Try again' })
  expect(within(panel).getByText('Renamed')).toBeTruthy()
})

test('a secret typed for a save that was refused has to be typed again, even when the name is also changed', async () => {
  let refuse = true
  const { calls, panel } = await openProviders(providerList(), {
    [`PUT ${providersRoute}/okta`]: () =>
      refuse
        ? { status: 400, body: { error: 'x', code: 'server_setting_invalid', params: { reason: 'public_url' } } }
        : { body: renamed },
  })
  fireEvent.click(await within(panel).findByRole('button', { name: 'Edit Okta' }))
  typeInto(panel, 'Name people see', 'Renamed')
  typeInto(panel, 'Client secret', hiddenSecret)
  typeInto(panel, 'Your password', 'pass-one')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText(/Set the public address first/)
  refuse = false
  typeInto(panel, 'Your password', 'pass-two')
  const save = within(panel).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  typeInto(panel, 'Client secret', hiddenSecret)
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
  expect(calls.filter((c) => c.method === 'PUT')[1]?.body).toMatchObject({ client_secret: hiddenSecret })
})

test('a provider changed elsewhere since its form opened is not saved over, and the list shows what it is now', async () => {
  let server = providerList()
  const { calls, panel } = await openProviders(providerList(), {
    [`GET ${providersRoute}`]: () => ({ body: server }),
    [`PUT ${providersRoute}/okta`]: { body: renamed },
  })
  await renameOkta(panel)
  server = providerList({ providers: [{ ...okta, trust_email: true, callback_url: 'https://tt.example.org/new' }] })
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText(/Okta was changed somewhere else\. Nothing was saved/)
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  typeInto(panel, 'Your password', 'pass-two')
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
  expect(within(panel).getByText('https://tt.example.org/new')).toBeTruthy()
})

test('a provider that did not change since its form opened is saved after the check', async () => {
  const { calls, panel } = await openProviders(providerList(), {
    [`PUT ${providersRoute}/okta`]: { body: renamed },
  })
  await renameOkta(panel)
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText('Renamed')
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
})

test('a provider changed between the last read and the save is refused by the server, and the list shows what it is now', async () => {
  let server = providerList()
  const { calls, panel } = await openProviders(providerList(), {
    [`GET ${providersRoute}`]: () => ({ body: server }),
    [`PUT ${providersRoute}/okta`]: () => {
      server = providerList({
        providers: [{ ...okta, revision: 'rev-okta-2', callback_url: 'https://tt.example.org/moved' }],
      })
      return {
        status: 409,
        body: { error: 'changed', code: 'server_setting_changed', params: { setting: 'sso_providers' } },
      }
    },
  })
  await renameOkta(panel)
  fireEvent.click(within(panel).getByRole('button', { name: 'Save' }))
  await within(panel).findByText(/Okta was changed somewhere else\. Nothing was saved/)
  expect(calls.filter((c) => c.method === 'PUT').map((c) => (c.body as { revision?: string }).revision)).toEqual([
    'rev-okta-1',
  ])
  fireEvent.click(within(panel).getByRole('button', { name: 'Cancel' }))
  expect(within(panel).getByText('https://tt.example.org/moved')).toBeTruthy()
})

test('opening Edit puts the focus on the first editable field, not on the read-only redirect address', async () => {
  const { panel } = await openProviders(providerList())
  await within(panel).findByText('Okta')
  fireEvent.click(within(panel).getByRole('button', { name: 'Edit Okta' }))
  const redirect = within(panel).getByLabelText('Redirect address to give the provider') as HTMLInputElement
  expect(redirect.readOnly).toBe(true)
  expect(document.activeElement).toBe(within(panel).getByLabelText('Name people see'))
  expect(document.activeElement).not.toBe(redirect)
})

test('the trust-email explanation is the description of its switch', async () => {
  const { panel } = await openProviders(providerList())
  await within(panel).findByText('Okta')
  fireEvent.click(within(panel).getByRole('button', { name: 'Edit Okta' }))
  const switchEl = within(panel).getAllByRole('switch')[0] as HTMLElement
  const described = switchEl.getAttribute('aria-describedby')
  expect(described).toBeTruthy()
  const hint = document.getElementById(described as string)
  expect(hint?.textContent).toBeTruthy()
  expect(panel.contains(hint)).toBe(true)
})

test('the links of two mounted sign-in panels each reach their own panel', async () => {
  const scrolled: Element[] = []
  Object.defineProperty(Element.prototype, 'scrollIntoView', {
    value(this: Element) {
      scrolled.push(this)
    },
    configurable: true,
  })
  try {
    fakeFetch({
      [get]: { body: { settings: [signIn] } },
      [`GET ${providersRoute}`]: { body: providerList() },
    })
    render(
      <>
        <section data-pane="first">
          <ServerTab workspace={1} groups={SETTING_GROUPS} />
        </section>
        <section data-pane="second">
          <ServerTab workspace={1} groups={SETTING_GROUPS} />
        </section>
      </>,
    )
    const pane = (name: string) => document.querySelector<HTMLElement>(`[data-pane="${name}"]`) as HTMLElement
    await waitFor(() => expect(pane('second').querySelector('.server-providers')).toBeTruthy())
    const ids = Array.from(document.querySelectorAll('.server-providers, li[id]')).map((el) => el.id)
    expect(ids).toHaveLength(4)
    expect(new Set(ids).size).toBe(4)
    for (const name of ['first', 'second']) {
      scrolled.length = 0
      fireEvent.click(within(pane(name)).getByRole('link', { name: 'Manage sign-in providers below' }))
      expect(scrolled).toEqual([pane(name).querySelector('.server-providers')])
      scrolled.length = 0
      fireEvent.click(within(pane(name)).getByRole('link', { name: 'View providers file setting' }))
      expect(scrolled).toEqual([pane(name).querySelector('li[id]')])
    }
  } finally {
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  }
})
