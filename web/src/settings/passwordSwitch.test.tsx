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
import { SETTING_GROUPS } from './serverSettings'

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
  revision: 'rev-okta-1',
}
const providerList = (over: Partial<SSOProviderList> = {}): SSOProviderList => ({
  providers: [okta],
  pinned_by: '',
  public_url_set: true,
  public_url: 'https://tt.example.org',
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
  render(<ServerTab workspace={1} session={session} groups={SETTING_GROUPS} />)
  await screen.findByText('Sign in with a password')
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

test.each([
  ['false', 'On', true],
  ['true', 'Off', false],
])('stored disabled value %s displays password sign-in %s', async (value, shown, checked) => {
  const { row: r } = await open(passwordSetting({ value }))
  expect(within(r).getByText(shown)).toBeTruthy()
  edit(r)
  expect(within(r).getByRole('switch')).toHaveProperty('checked', checked)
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
    { changes: [{ name: 'disable_password_login', value: 'true', expected: 'false' }], password: 'pass-one' },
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
  expect((within(r).getByRole('switch') as HTMLInputElement).checked).toBe(false)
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
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }], password: 'pass-one' },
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
  const list = held({ body: providerList() })
  const { row: r } = await open(passwordSetting())
  const calls = fakeFetch({
    [get]: { body: { settings: [passwordSetting()] } },
    [providersGet]: list.reply,
    [patch]: saved(),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  act(() => {
    submit(r)
    submit(r)
  })
  await act(async () => list.release({ body: providerList() }))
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
  ).toBe(2)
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
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }], password: '' },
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
    passwordSetting({ value: 'true', source: 'host', editable: false }),
    {},
    providerList({ pinned_by: 'file' }),
  )
  expect(within(r).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(within(r).getByText('Set on the host')).toBeTruthy()
  expect(within(r).queryByRole('switch')).toBeNull()
  expect(patches(calls)).toEqual([])
})

const closedText = (r: HTMLElement) => {
  const copy = r.cloneNode(true) as HTMLElement
  for (const d of copy.querySelectorAll('.ui-info-tip-panel')) d.remove()
  return copy.textContent ?? ''
}
const detailsText = (r: HTMLElement) => r.querySelector('.ui-info-tip-panel')?.textContent ?? ''

test('a switch the host pins through the providers keeps every flag behind its info button and names what changes it', async () => {
  const { row: r } = await open(
    passwordSetting({
      value: 'false',
      source: 'host',
      editable: false,
      host_source: 'flag',
      flag: 'sso-providers',
      env: 'TASKTO_SSO_PROVIDERS',
    }),
    {},
    providerList({ pinned_by: 'flag' }),
  )
  expect(closedText(r)).not.toMatch(/-disable-password-login|-sso-providers|TASKTO_/)
  const details = detailsText(r)
  expect(details).toContain('How to change it')
  expect(details).toContain('set TASKTO_DISABLE_PASSWORD_LOGIN or -disable-password-login')
  expect(details).toContain('stop setting TASKTO_SSO_PROVIDERS or -sso-providers')
  expect(details).not.toContain('Environment variable')
  expect(details).not.toContain('Config file key')
  expect(details).not.toMatch(/Change it where the server is started: set TASKTO_SSO_PROVIDERS/)
})

test('a switch the host sets itself shows its own flag only behind its info button', async () => {
  const { row: r } = await open(
    passwordSetting({
      value: 'true',
      source: 'host',
      editable: false,
      host_source: 'flag',
      flag: 'disable-password-login',
      env: 'TASKTO_DISABLE_PASSWORD_LOGIN',
    }),
    {},
    providerList({ pinned_by: 'file' }),
  )
  expect(closedText(r)).not.toMatch(/-disable-password-login|TASKTO_/)
  expect(detailsText(r)).toContain(
    'Change it where the server is started: set TASKTO_DISABLE_PASSWORD_LOGIN or -disable-password-login',
  )
  expect(detailsText(r)).not.toContain('stop setting')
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
  fireEvent.change(await within(r).findByLabelText(/^Second-step code/), { target: { value: ' 123456 ' } })
  save(r)
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map((c) => c.body)).toEqual([
    {
      changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }],
      password: 'pass-one',
      code: '123456',
    },
  ])
})

const held = (rest?: { body?: unknown; status?: number }) => {
  let release: (v: { body?: unknown; status?: number }) => void = () => {}
  let first = true
  const reply = () => {
    if (!first && rest) return Promise.resolve(rest)
    first = false
    return new Promise<{ body?: unknown; status?: number }>((done) => {
      release = done
    })
  }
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
  const list = held({ body: providerList() })
  const calls = fakeFetch({ [providersGet]: list.reply, [patch]: saved() })
  mountSwitch(passwordSetting())
  typeAndSave()
  await waitFor(() => expect(providerReads(calls)).toBe(1))
  fireEvent.change(screen.getByLabelText('Your password'), { target: { value: 'pass-two' } })
  await act(async () => list.release({ body: providerList() }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'true', expected: 'false' }], password: 'pass-two' },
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
    has_password: true,
    password_login: true,
    is_operator: true,
    computers: false,
    session: 'login-first',
  }
  render(<SettingsPage me={me} workspace={me.workspaces[0]} area="server" tab="signin" />)
  await screen.findByText('Sign in with a password')
  const r = row()
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(patches(calls).map(expectedSession)).toEqual(['login-first'])
})

test('a switch another tab moved is refused, says so, and the next save is made on what it is now', async () => {
  let first = true
  const { calls, row: r } = await open(passwordSetting({ value: 'true', source: 'screen' }), {
    [patch]: () => {
      if (!first) return saved({ value: 'false' })
      first = false
      return {
        status: 409,
        body: {
          error: 'changed',
          code: 'server_setting_changed',
          params: { setting: 'disable_password_login', current: 'false' },
        },
      }
    },
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await within(r).findByText(/changed somewhere else since you opened it/)
  typePassword(r, 'pass-two')
  save(r)
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }], password: 'pass-one' },
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'false' }], password: 'pass-two' },
  ])
})

const settingsReads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path.endsWith('/server-settings')).length

test('one save names both its login and the value it replaces, and a replaced login is refused without a re-read or a new expected value', async () => {
  beginSession(1)
  const server = { login: 'login-second' }
  const answer = (call: { headers?: Record<string, string> }) =>
    expectedSession(call) !== server.login
      ? { status: 409, body: { error: 'replaced', code: 'session_replaced' } }
      : saved({ value: 'false' })
  const { calls, row: r } = await open(
    passwordSetting({ value: 'true', source: 'screen' }),
    { [patch]: answer },
    providerList(),
    'login-first',
  )
  const readsBefore = settingsReads(calls)
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await within(r).findByText(/You signed in again in another tab/)
  expect(settingsReads(calls)).toBe(readsBefore)
  server.login = 'login-first'
  typePassword(r, 'pass-two')
  save(r)
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map(expectedSession)).toEqual(['login-first', 'login-first'])
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }], password: 'pass-one' },
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }], password: 'pass-two' },
  ])
})

test('a setting changed elsewhere under the same login is told apart from a replaced login and the next save expects the current value', async () => {
  beginSession(1)
  let first = true
  const { calls, row: r } = await open(
    passwordSetting({ value: 'true', source: 'screen' }),
    {
      [patch]: () => {
        if (!first) return saved({ value: 'false' })
        first = false
        return {
          status: 409,
          body: {
            error: 'changed',
            code: 'server_setting_changed',
            params: { setting: 'disable_password_login', current: 'false' },
          },
        }
      },
    },
    providerList(),
    'login-first',
  )
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await within(r).findByText(/changed somewhere else since you opened it/)
  expect(within(r).queryByText(/You signed in again in another tab/)).toBeNull()
  typePassword(r, 'pass-two')
  save(r)
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls).map(expectedSession)).toEqual(['login-first', 'login-first'])
  expect(patches(calls).map((c) => c.body)).toEqual([
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'true' }], password: 'pass-one' },
    { changes: [{ name: 'disable_password_login', value: 'false', expected: 'false' }], password: 'pass-two' },
  ])
})

test.each([
  [
    'its own flag',
    { host_source: 'flag', flag: 'disable-password-login' },
    'Set on the host with -disable-password-login',
  ],
  [
    'its own variable',
    { host_source: 'env', env: 'TASKTO_DISABLE_PASSWORD_LOGIN' },
    'Set on the host with TASKTO_DISABLE_PASSWORD_LOGIN',
  ],
  ['the providers flag', { host_source: 'flag', flag: 'sso-providers' }, 'Set on the host with -sso-providers'],
  [
    'the providers variable',
    { host_source: 'env', env: 'TASKTO_SSO_PROVIDERS' },
    'Set on the host with TASKTO_SSO_PROVIDERS',
  ],
  [
    'the providers in the config file',
    { host_source: 'file', flag: 'sso-providers' },
    'Set on the host in the config file as sso_providers',
  ],
  ['a host that names no flag', { host_source: 'host' }, 'Set on the host'],
])('the badge of a switch the host owns names %s', async (_name, source, text) => {
  const { row: r } = await open(passwordSetting({ value: 'true', source: 'host', editable: false, ...source }))
  expect(within(r).getByText(text)).toBeTruthy()
})

const lists = (...counts: number[]) => {
  const answers = [counts[0], ...counts]
  let at = 0
  return () => ({ body: providerList({ password_only_members: answers[Math.min(at++, answers.length - 1)] }) })
}

const dialogText = () =>
  within(screen.getByRole('alertdialog')).getByText(/have a password and no provider linked|has a password/).textContent

test('a member re-enabled while the confirmation is open asks again with the new count before anything is sent', async () => {
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved(), [providersGet]: lists(3, 4, 4) })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await screen.findByRole('alertdialog')
  expect(dialogText()).toMatch(/^3 members/)
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await waitFor(() => expect(dialogText()).toMatch(/^4 members/))
  expect(patches(calls)).toEqual([])
  expect(asked.count).toBe(2)
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(patches(calls)).toHaveLength(1)
  expect(asked.count).toBe(2)
})

test('a count that is the same after the accept sends at once with one question', async () => {
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved(), [providersGet]: lists(3, 3) })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(asked.count).toBe(1)
  expect(patches(calls)).toHaveLength(1)
})

test('cancelling the second question sends nothing', async () => {
  const { calls, row: r } = await open(passwordSetting(), { [patch]: saved(), [providersGet]: lists(3, 4) })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await waitFor(() => expect(dialogText()).toMatch(/^4 members/))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(patches(calls)).toEqual([])
})

test('a count that can not be read again after the accept sends nothing and says why', async () => {
  let reads = 0
  const { calls, row: r } = await open(passwordSetting(), {
    [patch]: saved(),
    [providersGet]: () =>
      ++reads <= 2 ? { body: providerList() } : { status: 500, body: { error: 'x', code: 'internal' } },
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await within(r).findByRole('alert')
  expect(patches(calls)).toEqual([])
})

test.each([
  ['the person signs out', () => endSession()],
  ['the same account signs in again', () => beginSession(1)],
  ['another account signs in', () => beginSession(2)],
])('%s while the count is read again after the accept: nothing is asked again or sent', async (_name, change) => {
  beginSession(1)
  const again = held()
  let reads = 0
  const { calls, row: r } = await open(passwordSetting(), {
    [patch]: saved(),
    [providersGet]: () => (++reads <= 2 ? { body: providerList() } : again.reply()),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await waitFor(() => expect(reads).toBe(3))
  change()
  await act(async () => again.release({ body: providerList({ password_only_members: 9 }) }))
  await new Promise((done) => setTimeout(done, 20))
  expect(asked.count).toBe(1)
  expect(patches(calls)).toEqual([])
})

test('leaving the editor while the count is read again after the accept sends nothing', async () => {
  const again = held()
  let reads = 0
  const calls = fakeFetch({
    [providersGet]: () => (++reads === 1 ? { body: providerList() } : again.reply()),
    [patch]: saved(),
  })
  const view = mountSwitch(passwordSetting())
  typeAndSave()
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn passwords off' }))
  await waitFor(() => expect(reads).toBe(2))
  view.unmount()
  await act(async () => again.release({ body: providerList() }))
  await new Promise((done) => setTimeout(done, 20))
  expect(patches(calls)).toEqual([])
})

const turnedOn = () => passwordSetting({ value: 'true', source: 'screen' })

const lost = {
  'the network drops': () => {
    throw new TypeError('Failed to fetch')
  },
  'the server answers with a failure': () => ({ status: 502, body: { error: 'x', code: 'internal' } }),
}

test.each(Object.entries(lost))(
  'a save that committed but whose answer was lost, because %s, shows the new value without a reload',
  async (_name, fail) => {
    let stored = turnedOn()
    const { calls, row: r } = await open(stored, {
      [patch]: () => {
        stored = passwordSetting({ value: 'false', source: 'screen', pending_restart: true })
        return fail()
      },
      [get]: () => ({ body: { settings: [stored] } }),
    })
    edit(r)
    flip(r)
    typePassword(r, 'pass-one')
    save(r)
    await screen.findByText('Saved. It takes effect after the server restarts.')
    expect(within(row()).queryByRole('alert')).toBeNull()
    expect(patches(calls)).toHaveLength(1)
    expect(within(row()).queryByRole('switch')).toBeNull()
  },
)

test.each(Object.entries(lost))(
  'a save that did not commit and whose answer was lost, because %s, keeps the failure and the editor',
  async (_name, fail) => {
    const { calls, row: r } = await open(turnedOn(), { [patch]: fail })
    edit(r)
    flip(r)
    typePassword(r, 'pass-one')
    save(r)
    await within(r).findByRole('alert')
    expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/workspaces/1/server-settings').length).toBe(2)
    expect(screen.queryByText('Saved. It takes effect after the server restarts.')).toBeNull()
    expect(within(r).getByRole('switch')).toBeTruthy()
    expect(within(r).getByRole('button', { name: 'Save' })).toHaveProperty('disabled', false)
  },
)

test('a refusal is final and reads nothing again', async () => {
  const { calls, row: r } = await open(turnedOn(), {
    [patch]: { status: 403, body: { error: 'RAW', code: 'wrong_password' } },
  })
  edit(r)
  flip(r)
  typePassword(r, 'nope')
  save(r)
  await within(r).findByRole('alert')
  expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/workspaces/1/server-settings').length).toBe(1)
})

test.each([
  ['the person signs out', () => endSession()],
  ['another account signs in', () => beginSession(2)],
])('%s while the settings are read again after a lost answer: the screen is not changed', async (_name, change) => {
  beginSession(1)
  const again = held()
  let reads = 0
  const { row: r } = await open(turnedOn(), {
    [patch]: () => {
      throw new TypeError('Failed to fetch')
    },
    [get]: () => (++reads === 1 ? { body: { settings: [turnedOn()] } } : again.reply()),
  })
  edit(r)
  flip(r)
  typePassword(r, 'pass-one')
  save(r)
  await waitFor(() => expect(reads).toBe(2))
  change()
  await act(async () =>
    again.release({
      body: { settings: [passwordSetting({ value: 'false', source: 'screen', pending_restart: true })] },
    }),
  )
  await new Promise((done) => setTimeout(done, 20))
  expect(screen.queryByText('Saved. It takes effect after the server restarts.')).toBeNull()
})

test('leaving the editor while the settings are read again after a lost answer reports nothing', async () => {
  const again = held()
  let reads = 0
  const calls = fakeFetch({
    [patch]: () => {
      throw new TypeError('Failed to fetch')
    },
    [get]: () => (++reads === 1 ? again.reply() : { body: { settings: [] } }),
  })
  const view = mountSwitch(turnedOn())
  typeAndSave()
  await waitFor(() => expect(reads).toBe(1))
  view.unmount()
  await act(async () => again.release({ body: { settings: [passwordSetting({ value: 'false', source: 'screen' })] } }))
  await new Promise((done) => setTimeout(done, 20))
  expect(view.onSaved).not.toHaveBeenCalled()
  expect(patches(calls)).toHaveLength(1)
})

test('a save whose answer was lost, and whose stored row is ignored, keeps the failure and the editor', async () => {
  const view = (() => {
    fakeFetch({
      [patch]: () => {
        throw new TypeError('Failed to fetch')
      },
      [get]: {
        body: { settings: [passwordSetting({ value: 'false', source: 'screen', saved_ignored: true })] },
      },
    })
    return mountSwitch(turnedOn())
  })()
  typeAndSave()
  await screen.findByRole('alert')
  await new Promise((done) => setTimeout(done, 20))
  expect(view.onSaved).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'Save' })).toHaveProperty('disabled', false)
  expect(screen.getByRole('switch')).toBeTruthy()
})

test('a read that never answers after a lost save is given up, and the editor is released', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    let reads = 0
    fakeFetch({
      [patch]: () => {
        throw new TypeError('Failed to fetch')
      },
      [get]: () => (++reads === 1 ? new Promise(() => {}) : { body: { settings: [] } }),
    })
    const view = mountSwitch(turnedOn())
    typeAndSave()
    await waitFor(() => expect(reads).toBe(1))
    expect(view.onBusy).toHaveBeenLastCalledWith(true)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(8100)
    })
    await waitFor(() => expect(view.onBusy).toHaveBeenLastCalledWith(false))
    expect(view.onSaved).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveProperty('disabled', false)
    expect(screen.getByRole('button', { name: 'Save' })).toHaveProperty('disabled', false)
  } finally {
    vi.useRealTimers()
  }
})

test('Cancel works while the settings are read again after a lost save, and ends that read', async () => {
  let reads = 0
  const calls = fakeFetch({
    [patch]: () => {
      throw new TypeError('Failed to fetch')
    },
    [get]: () => (++reads === 1 ? new Promise(() => {}) : { body: { settings: [] } }),
  })
  const view = mountSwitch(turnedOn())
  typeAndSave()
  await waitFor(() => expect(reads).toBe(1))
  const cancel = screen.getByRole('button', { name: 'Cancel' })
  expect(cancel).toHaveProperty('disabled', false)
  fireEvent.click(cancel)
  expect(view.onCancel).toHaveBeenCalledTimes(1)
  view.unmount()
  const read = calls.find((c) => `${c.method} ${c.path}` === get)
  expect((read as unknown as { signal?: AbortSignal }).signal?.aborted).toBe(true)
  await waitFor(() => expect(view.onBusy).toHaveBeenLastCalledWith(false))
})
