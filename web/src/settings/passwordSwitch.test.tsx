// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, ServerSetting, SSOProviderInfo, SSOProviderList } from '../api'
import { setPreferences } from '../i18n'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { PasswordSwitch } from './PasswordSwitch'
import { ServerTab } from './ServerTab'
import { SettingsPage } from './SettingsPage'

const asked = vi.hoisted(() => ({ count: 0 }))

vi.mock('../ui/ConfirmDialog', async (original) => {
  const actual = await original<typeof import('../ui/ConfirmDialog')>()
  return {
    ...actual,
    useConfirm: () => {
      const [dialog, confirm, dismiss] = actual.useConfirm()
      return [
        dialog,
        (options: Parameters<typeof confirm>[0]) => {
          asked.count += 1
          return confirm(options)
        },
        dismiss,
      ] as ReturnType<typeof actual.useConfirm>
    },
  }
})

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'
const providersGet = 'GET /api/workspaces/1/server-settings/sso-providers'
const methodsGet = 'GET /api/login/methods'
const running = (...names: string[]) => ({
  body: { password: true, sso: names.map((name) => ({ id: name.toLowerCase(), name })) },
})

beforeEach(async () => {
  asked.count = 0
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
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
}
const providerList = (over: Partial<SSOProviderList> = {}): SSOProviderList => ({
  providers: [okta],
  pinned_by: '',
  public_url_set: true,
  pending_restart: false,
  password_only_members: 3,
  ...over,
})

const passwordSetting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'disable_password_login',
  group: 'signin',
  value: 'false',
  source: 'default',
  secret: false,
  editable: true,
  restart_required: true,
  pending_restart: false,
  saved_ignored: false,
  guarded: true,
  ...over,
})

const row = () => {
  const found = screen.getByText('disable_password_login', { selector: 'code' }).closest('li')
  if (!found) throw new Error('no row')
  return found as HTMLElement
}

const open = async (
  setting: ServerSetting,
  routes: Record<string, unknown> = {},
  list = providerList(),
  session?: string,
) => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting] } },
    [providersGet]: { body: list },
    [methodsGet]: running('Okta'),
    ...(routes as Record<string, never>),
  })
  render(<ServerTab workspace={1} session={session} />)
  await screen.findByText('Password login disabled')
  await screen.findByText('Okta')
  return { calls, row: row() }
}

const edit = (r: HTMLElement) => fireEvent.click(within(r).getByRole('button', { name: /^Edit / }))
const flip = (r: HTMLElement) => fireEvent.click(within(r).getByRole('switch'))
const typePassword = (r: HTMLElement, value: string) =>
  fireEvent.change(within(r).getByLabelText('Your password'), { target: { value } })
const save = (r: HTMLElement) => fireEvent.click(within(r).getByRole('button', { name: 'Save' }))
const patches = <T extends { method: string }>(calls: T[]) => calls.filter((c) => c.method === 'PATCH')
const providerReads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path.endsWith('/sso-providers')).length

const saved = (over: Partial<ServerSetting> = {}) => ({
  body: { settings: [passwordSetting({ value: 'true', source: 'screen', pending_restart: true, ...over })] },
})

test('turning passwords off shows how many members rely only on a password and sends nothing until it is confirmed', async () => {
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved() })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(/3 members have a password and no provider linked/)).toBeTruthy()
  expect(within(dialog).queryByLabelText(/phrase/i)).toBeNull()
  expect(patches(calls)).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn passwords off' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'true' }], password: 'pass-one' },
  ])
})

test('one member is counted in the singular and none says so', async () => {
  const one = await open(passwordSetting(), {}, providerList({ password_only_members: 1 }))
  edit(one.row)
  flip(one.row)
  typePassword(one.row, 'pass-one')
  save(one.row)
  expect(await screen.findByText(/^1 member has a password and no provider linked/)).toBeTruthy()
  cleanup()
  const none = await open(passwordSetting(), {}, providerList({ password_only_members: 0 }))
  edit(none.row)
  flip(none.row)
  typePassword(none.row, 'pass-one')
  save(none.row)
  expect(await screen.findByText('No member relies only on a password.')).toBeTruthy()
})

test('cancelling the confirmation sends nothing and keeps what was typed', async () => {
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved() })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(patches(calls)).toEqual([])
  expect((within(r).getByLabelText('Your password') as HTMLInputElement).value).toBe('pass-one')
  expect((within(r).getByRole('switch') as HTMLInputElement).checked).toBe(true)
})

test('turning passwords back on asks for no confirmation and reads no list', async () => {
  const { calls, row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: saved({ value: 'false' }),
  })
  const before = providerReads(calls)
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(
    providerReads(
      calls.slice(
        0,
        calls.findIndex((c) => c.method === 'PATCH'),
      ),
    ),
  ).toBe(before)
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'false' }], password: 'pass-one' },
  ])
})

test('a list that can not be read saves nothing and says why', async () => {
  const { row: r } = await open(passwordSetting())
  const calls = fakeFetch({
    [get]: { body: { settings: [passwordSetting()] } },
    [providersGet]: { status: 500, body: { error: 'x', code: 'internal' } },
    [patch]: saved(),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await within(r).findByRole('alert')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(patches(calls)).toEqual([])
})

const submit = (r: HTMLElement) => fireEvent.submit(r.querySelector('form') as HTMLFormElement)

test('a second press while the list loads makes one read and one save', async () => {
  let release: (v: { body: unknown }) => void = () => {}
  const { row: r } = await open(passwordSetting())
  const calls = fakeFetch({
    [get]: { body: { settings: [passwordSetting()] } },
    [providersGet]: () =>
      new Promise((done) => {
        release = done
      }),
    [patch]: saved(),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  act(() => {
    submit(r)
    submit(r)
  })
  await act(async () => release({ body: providerList() }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn passwords off' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(
    providerReads(
      calls.slice(
        0,
        calls.findIndex((c) => c.method === 'PATCH'),
      ),
    ),
  ).toBe(1)
  expect(patches(calls)).toHaveLength(1)
})

test('a sign-out while the list loads shows no confirmation and sends nothing', async () => {
  let release: (v: { body: unknown }) => void = () => {}
  beginSession(1)
  const { row: r } = await open(passwordSetting(), { [patch]: saved() })
  const calls = fakeFetch({
    [get]: { body: { settings: [passwordSetting()] } },
    [providersGet]: () =>
      new Promise((done) => {
        release = done
      }),
    [patch]: saved(),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  endSession()
  await act(async () => release({ body: providerList() }))
  await new Promise((done) => setTimeout(done, 20))
  expect(providerReads(calls)).toBe(1)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(patches(calls)).toEqual([])
})

test('a sign-out while the confirmation is open sends nothing when it is confirmed', async () => {
  beginSession(1)
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved() })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  const dialog = await screen.findByRole('alertdialog')
  endSession()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn passwords off' }))
  await new Promise((done) => setTimeout(done, 20))
  expect(patches(calls)).toEqual([])
})

test('a sign-out while the save runs shows no result of it', async () => {
  let release: (v: { body: unknown }) => void = () => {}
  beginSession(1)
  const { row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: () =>
      new Promise((done) => {
        release = done
      }),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  submit(r)
  await waitFor(() => expect(within(r).getByRole('switch')).toHaveProperty('disabled', true))
  endSession()
  await act(async () => release(saved({ value: 'false' })))
  await new Promise((done) => setTimeout(done, 20))
  expect(screen.queryByText('Saved. It takes effect after the server restarts.')).toBeNull()
})

const assign = vi.fn()
const stubLocation = () =>
  vi.stubGlobal('location', {
    pathname: '/w/1/settings/server',
    search: '',
    hash: '',
    href: 'https://tt.example.org/w/1/settings/server',
    assign,
  })

test('a refusal that asks for a provider sign-in is explained and starts that provider and comes back here', async () => {
  stubLocation()
  const { calls, row: r } = await open(passwordSetting(), {
    [patch]: {
      status: 400,
      body: { error: 'RAW', code: 'server_setting_invalid', params: { reason: 'provider_sign_in' } },
    },
    'POST /api/sso/okta/start': { body: { url: 'https://login.example.org/authorize?state=fake' } },
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  expect(await within(r).findByText(/Sign in with one of your providers in this session first/)).toBeTruthy()
  expect(within(r).queryByText('RAW')).toBeNull()
  fireEvent.click(await within(r).findByRole('button', { name: 'Continue with Okta' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('https://login.example.org/authorize?state=fake'))
  expect(calls.filter((c) => c.path === '/api/sso/okta/start').map((c) => c.body)).toEqual([
    { next: '/w/1/settings/server' },
  ])
})

test('a passwordless operator who needs a fresh sign-in is told so and can start it, with the password left empty', async () => {
  stubLocation()
  assign.mockClear()
  const { calls, row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: {
      status: 403,
      body: { error: 'RAW', code: 'reauth_sign_in_required' },
    },
    'POST /api/sso/okta/start': { body: { url: 'https://login.example.org/authorize?state=again' } },
  })
  edit(r)
  flip(r)
  save(r)
  expect(await within(r).findByText(/A sign-in from the last five minutes is needed/)).toBeTruthy()
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'false' }], password: '' },
  ])
  fireEvent.click(await within(r).findByRole('button', { name: 'Continue with Okta' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('https://login.example.org/authorize?state=again'))
})

test('a wrong password is shown at the prompt, with no sign-in button', async () => {
  const { row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: { status: 403, body: { error: 'RAW', code: 'wrong_password' } },
  })
  edit(r)
  flip(r)
  typePassword(r, 'nope')
  save(r)
  await within(r).findByRole('alert')
  expect(within(r).queryByRole('button', { name: 'Continue with Okta' })).toBeNull()
})

test('a switch the host owns is read-only, with its source and why', async () => {
  const { calls, row: r } = await open(
    passwordSetting({ value: 'true', source: 'host', host_source: 'file', editable: false }),
    {},
    providerList({ pinned_by: 'file' }),
  )
  expect(within(r).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(within(r).getByText('Set on the host')).toBeTruthy()
  expect(within(r).getByText(/The host sets this switch, or names the providers/)).toBeTruthy()
  expect(within(r).queryByRole('switch')).toBeNull()
  expect(patches(calls)).toEqual([])
})

test('a provider that still runs is offered for the sign-in although its saved row changed since', async () => {
  stubLocation()
  const changed = { ...okta, active: false }
  const { row: r } = await open(
    passwordSetting({ value: 'true', source: 'screen' }),
    {
      [patch]: { status: 403, body: { error: 'RAW', code: 'reauth_sign_in_required' } },
      [methodsGet]: running('Okta'),
    },
    providerList({ providers: [changed], pending_restart: true }),
  )
  edit(r)
  flip(r)
  save(r)
  expect(await within(r).findByRole('button', { name: 'Continue with Okta' })).toBeTruthy()
})

test('a refusal with no provider running says there is none to sign in with', async () => {
  const { row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: { status: 403, body: { error: 'RAW', code: 'reauth_sign_in_required' } },
    [methodsGet]: running(),
  })
  edit(r)
  flip(r)
  save(r)
  expect(await within(r).findByText(/No provider is in use yet/)).toBeTruthy()
  expect(within(r).queryByRole('button', { name: /^Continue with/ })).toBeNull()
})

test('the second-step code is sent with the password', async () => {
  const { calls, row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: saved({ value: 'false' }),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  fireEvent.change(within(r).getByLabelText(/^Second-step code/), { target: { value: ' 123456 ' } })
  save(r)
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'false' }], password: 'pass-one', code: '123456' },
  ])
})

const held = () => {
  let release: (v: { body?: unknown; status?: number }) => void = () => {}
  const reply = () =>
    new Promise<{ body?: unknown; status?: number }>((done) => {
      release = done
    })
  return { reply, release: (v: { body?: unknown; status?: number }) => release(v) }
}

const mountSwitch = (setting: ServerSetting) => {
  const props = { onBusy: vi.fn(), onSaved: vi.fn(), onCancel: vi.fn() }
  const view = render(<PasswordSwitch setting={setting} workspace={1} locked={false} {...props} />)
  return { ...props, ...view }
}

const typeAndSave = () => {
  fireEvent.click(screen.getByRole('switch'))
  fireEvent.change(screen.getByLabelText('Your password'), { target: { value: 'pass-one' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
}

test('leaving the editor while the list loads opens no confirmation and saves nothing', async () => {
  const list = held()
  const calls = fakeFetch({ [providersGet]: list.reply, [patch]: saved() })
  const view = mountSwitch(passwordSetting())
  typeAndSave()
  await waitFor(() => expect(providerReads(calls)).toBe(1))
  view.unmount()
  await act(async () => list.release({ body: providerList() }))
  await new Promise((done) => setTimeout(done, 20))
  expect(asked.count).toBe(0)
  expect(patches(calls)).toEqual([])
})

test('leaving the editor while the save runs reports nothing to the screen', async () => {
  const send = held()
  const calls = fakeFetch({ [patch]: send.reply })
  const view = mountSwitch(passwordSetting({ value: 'true', source: 'screen' }))
  typeAndSave()
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  view.unmount()
  await act(async () => send.release(saved({ value: 'false' })))
  await new Promise((done) => setTimeout(done, 20))
  expect(view.onSaved).not.toHaveBeenCalled()
})

const refused = { status: 403, body: { error: 'RAW', code: 'reauth_sign_in_required' } }

test.each([
  ['the editor is closed', (r: HTMLElement) => fireEvent.click(within(r).getByRole('button', { name: 'Cancel' }))],
  ['the person signs out', () => endSession()],
  ['the same account signs in again', () => beginSession(1)],
  ['another account signs in', () => beginSession(2)],
])('a provider sign-in that was started does not leave the page when %s before it answers', async (_name, change) => {
  stubLocation()
  assign.mockClear()
  beginSession(1)
  const start = held()
  const { calls, row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: refused,
    'POST /api/sso/okta/start': start.reply,
  })
  edit(r)
  flip(r)
  save(r)
  fireEvent.click(await within(r).findByRole('button', { name: 'Continue with Okta' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/sso/okta/start')).toBe(true))
  change(r)
  await act(async () => start.release({ body: { url: 'https://login.example.org/authorize?state=late' } }))
  await new Promise((done) => setTimeout(done, 20))
  expect(assign).not.toHaveBeenCalled()
})

test('leaving the editor while the confirmation is open sends nothing', async () => {
  const calls = fakeFetch({ [providersGet]: { body: providerList() }, [patch]: saved() })
  const view = mountSwitch(passwordSetting())
  typeAndSave()
  await screen.findByRole('alertdialog')
  view.unmount()
  await new Promise((done) => setTimeout(done, 20))
  expect(patches(calls)).toEqual([])
})

const startedAndSuperseded = async () => {
  stubLocation()
  assign.mockClear()
  beginSession(1)
  const start = held()
  const { calls, row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: refused,
    'POST /api/sso/okta/start': start.reply,
  })
  edit(r)
  flip(r)
  save(r)
  fireEvent.click(await within(r).findByRole('button', { name: 'Continue with Okta' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/sso/okta/start')).toBe(true))
  return { r, start }
}

test('a provider sign-in that was dropped as stale leaves its button ready to try again', async () => {
  const { r, start } = await startedAndSuperseded()
  beginSession(1)
  await act(async () => start.release({ body: { url: 'https://login.example.org/authorize?state=late' } }))
  await new Promise((done) => setTimeout(done, 20))
  const button = within(r).getByRole('button', { name: 'Continue with Okta' })
  expect(button.getAttribute('aria-busy')).not.toBe('true')
  expect(button).toHaveProperty('disabled', false)
  expect(assign).not.toHaveBeenCalled()
})

test('a provider sign-in started after the same account signed in again still leaves for the provider', async () => {
  stubLocation()
  assign.mockClear()
  beginSession(1)
  const { row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: refused,
    'POST /api/sso/okta/start': { body: { url: 'https://login.example.org/authorize?state=fresh' } },
  })
  edit(r)
  flip(r)
  save(r)
  const button = await within(r).findByRole('button', { name: 'Continue with Okta' })
  beginSession(1)
  fireEvent.click(button)
  await waitFor(() => expect(assign).toHaveBeenCalledWith('https://login.example.org/authorize?state=fresh'))
})

test('a password typed while the provider list loads is the one that is sent', async () => {
  const list = held()
  const calls = fakeFetch({ [providersGet]: list.reply, [patch]: saved() })
  mountSwitch(passwordSetting())
  typeAndSave()
  await waitFor(() => expect(providerReads(calls)).toBe(1))
  fireEvent.change(screen.getByLabelText('Your password'), { target: { value: 'pass-two' } })
  await act(async () => list.release({ body: providerList() }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'true' }], password: 'pass-two' },
  ])
})

test('cancelling the confirmation keeps what was typed', async () => {
  fakeFetch({ [providersGet]: { body: providerList() }, [patch]: saved() })
  mountSwitch(passwordSetting())
  typeAndSave()
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect((screen.getByLabelText('Your password') as HTMLInputElement).value).toBe('pass-one')
})

const expectedSession = (call: { headers?: Record<string, string> }) => call.headers?.['x-taskto-expected-session']

test('a confirmation sent after the same account signed in again in another tab names the login it was made under and changes nothing', async () => {
  beginSession(1)
  const server = { login: 'login-first', stored: false }
  const answer = (call: { headers?: Record<string, string> }) => {
    const named = expectedSession(call)
    if (named !== undefined && named !== server.login)
      return { status: 409, body: { error: 'replaced', code: 'session_replaced' } }
    server.stored = true
    return saved()
  }
  const { calls, row: r } = await open(passwordSetting(), { [patch]: answer }, providerList(), 'login-first')
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  const dialog = await screen.findByRole('alertdialog')
  server.login = 'login-second'
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn passwords off' }))
  await within(r).findByText(/You signed in again in another tab/)
  expect(server.stored).toBe(false)
  expect(patches(calls).map(expectedSession)).toEqual(['login-first'])
  expect(screen.queryByText('Saved. It takes effect after the server restarts.')).toBeNull()
  expect(within(r).getByRole('button', { name: 'Save' })).toBeTruthy()
})

test('a confirmation under the login the server still has is sent and saved', async () => {
  beginSession(1)
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved() }, providerList(), 'login-first')
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map(expectedSession)).toEqual(['login-first'])
})

test('turning passwords back on also names the login it was made under', async () => {
  beginSession(1)
  const { calls, row: r } = await open(
    passwordSetting({ value: 'true', source: 'screen' }),
    { [patch]: { body: { settings: [passwordSetting()] } } },
    providerList(),
    'login-first',
  )
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(patches(calls).map(expectedSession)).toEqual(['login-first'])
})

test('the Server screen of the settings page hands the login the page was loaded under to the switch', async () => {
  beginSession(1)
  const calls = fakeFetch({
    [get]: { body: { settings: [passwordSetting({ value: 'true', source: 'screen' })] } },
    [providersGet]: { body: providerList() },
    [methodsGet]: running('Okta'),
    [patch]: { body: { settings: [passwordSetting()] } },
  })
  const me: Me = {
    user: { id: 1, email: 'owner@example.com', name: 'Owner' },
    workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
    can_create_workspace: false,
    is_operator: true,
    computers: false,
    session: 'login-first',
  }
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="server" />)
  await screen.findByText('Password login disabled')
  const r = row()
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(patches(calls).map(expectedSession)).toEqual(['login-first'])
})
