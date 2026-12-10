// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting } from '../api'
import { setPreferences } from '../i18n'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ServerTab } from './ServerTab'
import {
  CHOICES,
  CONFIRMATION_REASONS,
  GALLERY_REASONS,
  INVALID_REASONS,
  REAUTH_CODES,
  SAVE_REFUSALS,
  SETTING_GROUPS,
  SETTING_NAMES,
  valueKind,
} from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'
const test_ = 'POST /api/workspaces/1/mail/test'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'smtp_host',
  group: 'email',
  value: '',
  source: 'default',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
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
const bodies = (calls: { method: string; body: unknown }[], method = 'PATCH') =>
  calls.filter((c) => c.method === method).map((c) => c.body)

test('a text setting is edited, saved with one change, and the list comes from the reply', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting(), setting({ name: 'smtp_from' })] } },
    [patch]: {
      body: {
        settings: [setting({ value: 'mail.example.org', source: 'screen' }), setting({ name: 'smtp_from' })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', ' mail.example.org ')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(bodies(calls)).toEqual([{ changes: [{ name: 'smtp_host', value: 'mail.example.org', expected: '' }] }])
  expect(shown('smtp_host')).toContain('mail.example.org')
  expect(within(rowOf('smtp_host')).queryByRole('textbox')).toBeNull()
  expect(document.activeElement).toBe(within(rowOf('smtp_host')).getByRole('button', { name: /^Edit / }))
})

test('focus is on the Edit button in the same commit that closes the editor', async () => {
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [patch]: { body: { settings: [setting({ value: 'a.example', source: 'screen' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'a.example')
  let focusWhenTheNoteAppeared: Element | null | undefined
  const watch = new MutationObserver(() => {
    if (focusWhenTheNoteAppeared === undefined && screen.queryByText('Saved. It is in use now.'))
      focusWhenTheNoteAppeared = document.activeElement
  })
  watch.observe(document.body, { childList: true, subtree: true })
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  watch.disconnect()
  expect(focusWhenTheNoteAppeared).toBe(within(rowOf('smtp_host')).getByRole('button', { name: /^Edit / }))
})

const shown = (name: string) => rowOf(name).querySelector('.server-setting-value')?.textContent

test('the kind of each setting picks the control: number, size, choice, switch, text', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'smtp_port', value: '587' }),
          setting({ name: 'storage_quota_workspace', group: 'retention' }),
          setting({ name: 'smtp_security', value: 'starttls' }),
          setting({ name: 'insecure_cookies', group: 'signin', value: 'false' }),
          setting({ name: 'push_contact', group: 'retention', value: 'https://a.example' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP port')
  const port = within(edit('smtp_port')).getByLabelText('SMTP port') as HTMLInputElement
  expect(port.type).toBe('number')
  expect(port.value).toBe('587')
  const quota = within(edit('storage_quota_workspace')).getByLabelText('Storage quota per workspace')
  fireEvent.change(quota, { target: { value: '2GiB' } })
  expect(within(rowOf('storage_quota_workspace')).queryByText(/A size such as/)).toBeNull()
  fireEvent.change(quota, { target: { value: 'lots' } })
  expect(within(rowOf('storage_quota_workspace')).getByText(/A size such as/)).toBeTruthy()
  const security = within(edit('smtp_security')).getByLabelText('SMTP security') as HTMLSelectElement
  expect(security.tagName).toBe('SELECT')
  expect([...security.options].map((o) => o.value)).toEqual(['starttls', 'tls', 'none'])
  const switchBox = within(edit('insecure_cookies')).getByRole('switch') as HTMLInputElement
  expect(switchBox.checked).toBe(false)
  const text = within(edit('push_contact')).getByLabelText('Push contact') as HTMLInputElement
  expect(text.type).toBe('text')
  expect(text.value).toBe('https://a.example')
})

test('a choice and a switch are sent as their words', async () => {
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'smtp_security', value: 'starttls' }),
          setting({ name: 'insecure_cookies', group: 'signin', value: 'false' }),
        ],
      },
    },
    [patch]: { body: { settings: [setting({ name: 'smtp_security', value: 'tls', source: 'screen' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP security')
  let row = edit('smtp_security')
  fireEvent.change(within(row).getByLabelText('SMTP security'), { target: { value: 'tls' } })
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'smtp_security', value: 'tls', expected: 'starttls' }] })
  cleanup()
  const again = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'insecure_cookies', group: 'signin', value: 'false' })] } },
    [patch]: { body: { settings: [] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Cookies over plain HTTP')
  row = edit('insecure_cookies')
  fireEvent.click(within(row).getByRole('switch'))
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(again)).toHaveLength(1))
  expect(bodies(again)[0]).toEqual({ changes: [{ name: 'insecure_cookies', value: 'true', expected: 'false' }] })
})

test('"Use the default" clears a saved value and is offered only for one', async () => {
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'smtp_from', value: 'a@example.com', source: 'screen' }),
          setting({ name: 'smtp_username', value: 'robot' }),
        ],
      },
    },
    [patch]: { body: { settings: [setting({ name: 'smtp_from' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Email sender')
  expect(within(edit('smtp_username')).queryByRole('button', { name: 'Use the default' })).toBeNull()
  const row = edit('smtp_from')
  fireEvent.click(within(row).getByRole('button', { name: 'Use the default' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'smtp_from', value: null, expected: 'a@example.com' }] })
})

test('a host-pinned or read-only setting gets no control and shows its source', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({
            editable: false,
            value: 'mail.example.com',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-host',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = rowOf('smtp_host')
  expect(within(row).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(row.querySelector('details')?.textContent).toContain('Set on the host with -smtp-host')
  expect(row.textContent).not.toContain("Can't be changed here")
})

test('after a save of a setting that needs a restart the row says so', async () => {
  fakeFetch({
    [get]: { body: { settings: [setting({ name: 'public_url', restart_required: true })] } },
    [patch]: {
      body: {
        settings: [
          setting({
            name: 'public_url',
            restart_required: true,
            pending_restart: true,
            source: 'screen',
            value: 'https://tasks.example.com',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Public address')
  const row = edit('public_url')
  typeInto(row, 'Public address', 'https://tasks.example.com')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Save the address' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
})

test('the public address asks first, and cancelling sends nothing', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'public_url', restart_required: true })] } },
    [patch]: { body: { settings: [setting({ name: 'public_url', value: 'https://a.example', source: 'screen' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Public address')
  const row = edit('public_url')
  typeInto(row, 'Public address', 'https://a.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toMatch(/links of the emails/)
  expect(dialog.textContent).toMatch(/sign-in sends people back/)
  expect(dialog.textContent).toMatch(/after the server restarts/)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(bodies(calls)).toEqual([])
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Save the address' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'public_url', value: 'https://a.example', expected: '' }] })
})

test('clearing the public address asks too', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'public_url', value: 'https://a.example', source: 'screen' })] } },
    [patch]: { body: { settings: [setting({ name: 'public_url' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Public address')
  fireEvent.click(within(edit('public_url')).getByRole('button', { name: 'Use the default' }))
  await screen.findByRole('alertdialog')
  expect(bodies(calls)).toEqual([])
})

const canary = 'canary-pass-9f3b2'

test('a secret is never shown or prefilled, and it is dropped from the screen the moment it is sent', async () => {
  let answer: (v: { status?: number; body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'smtp_password', secret: true, value: 'set', source: 'screen' })] } },
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP password')
  expect(rowOf('smtp_password').textContent).toContain('Set')
  const row = edit('smtp_password')
  const field = within(row).getByLabelText('SMTP password') as HTMLInputElement
  expect(field.type).toBe('password')
  expect(field.value).toBe('')
  expect(field.autocomplete).toBe('new-password')
  fireEvent.change(field, { target: { value: canary } })
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'smtp_password', value: canary, expected: 'set' }] })
  expect((within(row).getByLabelText('SMTP password') as HTMLInputElement).value).toBe('')
  await act(async () =>
    answer({
      status: 400,
      body: { error: 'x', code: 'server_setting_invalid', params: { setting: 'smtp_password', reason: 'combination' } },
    }),
  )
  await screen.findByText(/These settings don't work together/)
  expect((within(row).getByLabelText('SMTP password') as HTMLInputElement).value).toBe('')
  expect(document.body.innerHTML).not.toContain(canary)
})

test('a saved secret is replaced or removed and the screen only ever says Set or Not set', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'smtp_password', secret: true, value: 'set', source: 'screen' })] } },
    [patch]: { body: { settings: [setting({ name: 'smtp_password', secret: true, value: 'not set' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP password')
  const row = edit('smtp_password')
  fireEvent.click(within(row).getByRole('button', { name: 'Remove it' }))
  await screen.findByText('Saved. It is in use now.')
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'smtp_password', value: null, expected: 'set' }] })
  expect(shown('smtp_password')).toBe('Not set')
  expect(document.body.innerHTML).not.toContain(canary)
})

const guarded = setting({
  name: 'provider_egress_personal',
  group: 'network',
  value: 'any',
  guarded: true,
  restart_required: true,
})

test('a guarded setting is saved with the password and the second-step code, and asks again after a refusal', async () => {
  let wrong = true
  const calls = fakeFetch({
    [get]: { body: { settings: [guarded] } },
    [patch]: () =>
      wrong
        ? { status: 403, body: { error: 'x', code: 'wrong_password' } }
        : { body: { settings: [{ ...guarded, value: 'public', source: 'screen', pending_restart: true }] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Where personal provider accounts may connect')
  const row = edit('provider_egress_personal')
  typeInto(row, 'Where personal provider accounts may connect', 'public')
  const save = within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  typeInto(row, 'Your password', 'wrong-pass')
  typeInto(row, 'Second-step code', ' 123456 ')
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await within(row).findByText('The current password is wrong.')
  expect(bodies(calls)[0]).toEqual({
    changes: [{ name: 'provider_egress_personal', value: 'public', expected: 'any' }],
    password: 'wrong-pass',
    code: '123456',
  })
  expect((within(row).getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  expect((within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  wrong = false
  typeInto(row, 'Your password', 'right-pass')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)[1]).toEqual({
    changes: [{ name: 'provider_egress_personal', value: 'public', expected: 'any' }],
    password: 'right-pass',
  })
  expect(document.body.innerHTML).not.toContain('right-pass')
})

test('a setting that is not guarded sends no password', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [patch]: { body: { settings: [setting({ value: 'a.example' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  expect(within(row).queryByLabelText('Your password')).toBeNull()
  typeInto(row, 'SMTP server', 'a.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'smtp_host', value: 'a.example', expected: '' }] })
})

test('a change the server says widens access asks for its typed phrase and sends it with the next save', async () => {
  let asked = true
  const wide = { ...guarded, name: 'provider_egress_workspace' }
  const calls = fakeFetch({
    [get]: { body: { settings: [{ ...wide, value: 'public' }] } },
    [patch]: () =>
      asked
        ? {
            status: 400,
            body: {
              error: 'x',
              code: 'server_setting_confirmation',
              params: { reason: 'phrase', setting: 'provider_egress_workspace' },
            },
          }
        : { body: { settings: [{ ...wide, value: 'any', source: 'screen', pending_restart: true }] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Where workspace provider accounts may connect')
  const row = edit('provider_egress_workspace')
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
  typeInto(row, 'Where workspace provider accounts may connect', 'any')
  typeInto(row, 'Your password', 'pass-one')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await within(row).findByText('Type the confirmation phrase exactly as shown.')
  expect(within(row).getByText(/Type exactly: allow private network$/)).toBeTruthy()
  asked = false
  typeInto(row, 'Confirmation phrase', 'allow private network')
  typeInto(row, 'Your password', 'pass-two')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It takes effect after the server restarts.')
  expect(bodies(calls)[1]).toEqual({
    changes: [{ name: 'provider_egress_workspace', value: 'any', expected: 'public' }],
    password: 'pass-two',
    confirm: 'allow private network',
  })
})

test('an address or chain refusal shows its words and no phrase box, which could not settle it', async () => {
  fakeFetch({
    [get]: { body: { settings: [guarded] } },
    [patch]: { status: 400, body: { error: 'x', code: 'server_setting_confirmation', params: { reason: 'address' } } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Where personal provider accounts may connect')
  const row = edit('provider_egress_personal')
  typeInto(row, 'Where personal provider accounts may connect', 'public')
  typeInto(row, 'Your password', 'p')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByRole('alert')
  expect(row.textContent).toContain('The address the server would read for you changed')
  expect(within(row).queryByLabelText('Confirmation phrase')).toBeNull()
})

test('the password switch opens its own editor, not the generic one', async () => {
  fakeFetch({ [get]: { body: { settings: [{ ...guarded, name: 'disable_password_login', value: 'false' }] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Sign in with a password')
  const row = rowOf('disable_password_login')
  fireEvent.click(within(row).getByRole('button', { name: /^Edit / }))
  expect(within(row).getByRole('switch')).toBeTruthy()
  expect(
    within(row).getByText(
      /Turn this off to require a sign-in provider.*must still work with the settings the server starts with/,
    ),
  ).toBeTruthy()
})

test('a retention has an Edit button, and a retention the host pins has none', async () => {
  const names = ['audit_retention', 'app_deleted_retention', 'account_deletion_days']
  fakeFetch({
    [get]: {
      body: {
        settings: [
          ...names.slice(0, 2).map((name) => setting({ name, group: 'retention', value: '365' })),
          setting({ name: names[2], group: 'retention', value: '30', source: 'host', editable: false }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('account_deletion_days', { selector: 'code' })
  for (const name of names.slice(0, 2)) {
    expect(within(rowOf(name)).getByRole('button', { name: /^Edit / })).toBeTruthy()
  }
  expect(within(rowOf(names[2] as string)).queryByRole('button', { name: /^Edit / })).toBeNull()
})

test('an egress policy asks for its own phrase', async () => {
  fakeFetch({
    [get]: { body: { settings: [guarded] } },
    [patch]: { status: 400, body: { error: 'x', code: 'server_setting_confirmation', params: { reason: 'phrase' } } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Where personal provider accounts may connect')
  const row = edit('provider_egress_personal')
  typeInto(row, 'Where personal provider accounts may connect', '10.0.0.0/8')
  typeInto(row, 'Your password', 'p')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await within(row).findByText(/allows provider accounts and integrations to reach private services/)
})

const refusals: [number, string, Record<string, string>, RegExp][] = [
  [409, 'server_setting_pinned', { setting: 'smtp_host' }, /The host sets this value/],
  [409, 'server_setting_not_editable', { setting: 'smtp_host' }, /can't be changed from the screen/],
  [404, 'server_setting_unknown', {}, /no such setting/],
  [400, 'server_setting_invalid', { reason: 'rejected' }, /isn't valid for this setting/],
  [400, 'server_setting_invalid', { reason: 'too_big' }, /1 PiB/],
  [403, 'operator_only', {}, /Only the people who run this server/],
  [400, 'invalid_json', {}, /./],
]

test.each(refusals)(
  'a refusal %i %s is shown at the field in words, never as the raw error',
  async (status, code, params, words) => {
    fakeFetch({
      [get]: { body: { settings: [setting()] } },
      [patch]: { status, body: { error: 'RAW SERVER WORDS', code, params } },
    })
    render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
    await screen.findByText('SMTP server')
    const row = edit('smtp_host')
    typeInto(row, 'SMTP server', 'x.example')
    fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(row.querySelector('.ui-field-error')).not.toBeNull())
    expect(row.querySelector('.ui-field-error')?.textContent).toMatch(words)
    expect(row.textContent).not.toContain('RAW SERVER WORDS')
    expect(within(row).getByLabelText('SMTP server').getAttribute('aria-invalid')).toBe('true')
  },
)

const messages = (tag: string) => {
  const file = resolve(__dirname, `../i18n/locales/${tag}.json`)
  return JSON.parse(readFileSync(file, 'utf8')) as {
    errors: Record<string, unknown>
    settings: { server: { choice: Record<string, string> } }
  }
}

test.each(['en', 'pt-BR'])('every refusal and every reason of the save route has its words in %s', (tag) => {
  const { errors } = messages(tag)
  for (const code of SAVE_REFUSALS) expect(typeof errors[code], code).toBe('string')
  const invalid = errors.server_setting_invalid_reason as Record<string, string>
  for (const reason of INVALID_REASONS) expect(typeof invalid[reason], reason).toBe('string')
  const confirmation = errors.server_setting_confirmation_reason as Record<string, string>
  for (const reason of CONFIRMATION_REASONS) expect(typeof confirmation[reason], reason).toBe('string')
  const unverified = errors.server_setting_gallery_unverified_reason as Record<string, string>
  for (const reason of GALLERY_REASONS) expect(typeof unverified[reason], reason).toBe('string')
  for (const code of [
    'mail_not_configured',
    'mail_connect_failed',
    'mail_tls_failed',
    'mail_auth_failed',
    'mail_rejected',
    'mail_failed',
    'mail_test_rate_limited',
    'egress_refused',
  ])
    expect(typeof errors[code], code).toBe('string')
  const { choice } = messages(tag).settings.server
  for (const values of Object.values(CHOICES)) for (const v of values) expect(typeof choice[v], v).toBe('string')
})

test('the re-authentication codes are the ones the route answers', () => {
  expect([...REAUTH_CODES].sort()).toEqual(
    [
      'current_password_required',
      'password_changed',
      'reauth_unavailable',
      'too_many_passwords',
      'too_many_two_factor_codes',
      'wrong_password',
      'wrong_two_factor_code',
    ].sort(),
  )
})

test('every editable kind is known for every setting name', () => {
  for (const name of SETTING_NAMES)
    expect(['size', 'days', 'switch', 'number', 'choice', 'model', 'text']).toContain(valueKind(name))
})

test('Save pressed twice with the first reply held sends one request', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'a.example')
  const form = row.querySelector('form') as HTMLFormElement
  act(() => {
    fireEvent.submit(form)
    fireEvent.submit(form)
  })
  expect(bodies(calls)).toHaveLength(1)
  await act(async () => answer({ body: { settings: [setting({ value: 'a.example' })] } }))
})

test('a saved user with a trailing space is not rewritten when only the password is replaced', async () => {
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'smtp_username', value: 'robot ', source: 'screen' }),
          setting({ name: 'smtp_password', secret: true, value: 'set', source: 'screen' }),
        ],
      },
    },
    [patch]: { body: { settings: [] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP user')
  const row = edit('smtp_username')
  typeInto(row, 'SMTP password', canary)
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({ changes: [{ name: 'smtp_password', value: canary, expected: 'set' }] })
})

test('an SMTP user and password the server ignores can be cleared together', async () => {
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'smtp_username', saved_ignored: true }),
          setting({ name: 'smtp_password', secret: true, value: 'not set', saved_ignored: true }),
        ],
      },
    },
    [patch]: { body: { settings: [] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP user')
  const row = edit('smtp_username')
  fireEvent.click(within(row).getByRole('button', { name: 'Remove it' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({
    changes: [
      { name: 'smtp_username', value: null, expected: '' },
      { name: 'smtp_password', value: null, expected: 'not set' },
    ],
  })
})

test('padding a value with spaces is not a change when the server already has that value', async () => {
  const calls = fakeFetch({ [get]: { body: { settings: [setting({ value: '2GiB' })] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', ' 2GiB ')
  expect((within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  expect(bodies(calls)).toHaveLength(0)
})

test('ignored saved email settings are removed together, whichever row clears them', async () => {
  const ignored = () => ({
    settings: [
      setting({ name: 'smtp_username', saved_ignored: true }),
      setting({ name: 'smtp_password', secret: true, value: 'not set', saved_ignored: true }),
      setting({ name: 'smtp_port', saved_ignored: true }),
      setting({ name: 'smtp_egress', group: 'network', saved_ignored: true }),
      setting({ name: 'public_url', saved_ignored: true }),
    ],
  })
  for (const [name, button] of [
    ['smtp_username', 'Remove it'],
    ['smtp_port', 'Use the default'],
    ['smtp_egress', 'Use the default'],
  ] as const) {
    const calls = fakeFetch({ [get]: { body: ignored() }, [patch]: { body: { settings: [] } } })
    render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
    await screen.findByText('SMTP user')
    const row = edit(name)
    expect(within(row).getByText(/removed together/)).toBeTruthy()
    fireEvent.click(within(row).getByRole('button', { name: button }))
    await waitFor(() => expect(bodies(calls)).toHaveLength(1))
    const cleared = (bodies(calls)[0] as { changes: { name: string; value: null }[] }).changes
    expect(cleared.map((c) => c.name).sort()).toEqual(['smtp_egress', 'smtp_password', 'smtp_port', 'smtp_username'])
    expect(cleared.every((c) => c.value === null)).toBe(true)
    cleanup()
  }
})

test('while one save is in flight no other row can start one', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  fakeFetch({
    [get]: { body: { settings: [setting(), setting({ name: 'smtp_from' })] } },
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'a.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect((within(rowOf('smtp_from')).getByRole('button', { name: /^Edit / }) as HTMLButtonElement).disabled).toBe(
      true,
    ),
  )
  await act(async () =>
    answer({ body: { settings: [setting({ value: 'a.example' }), setting({ name: 'smtp_from' })] } }),
  )
  await waitFor(() =>
    expect((within(rowOf('smtp_from')).getByRole('button', { name: /^Edit / }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
})

test('a save answered after the session ended changes nothing on the screen', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'a.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  endSession()
  await act(async () => answer({ body: { settings: [setting({ value: 'a.example', source: 'screen' })] } }))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('Saved. It is in use now.')).toBeNull()
  expect(document.body.textContent).not.toContain('a.example')
})

test('a refusal that arrives after the session ended is not shown', async () => {
  let answer: (v: { status: number; body: unknown }) => void = () => {}
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'a.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  endSession()
  await act(async () => answer({ status: 409, body: { error: 'x', code: 'server_setting_pinned' } }))
  await new Promise((r) => setTimeout(r, 20))
  expect(document.body.textContent).not.toMatch(/The host sets this value/)
})

test('Cancel closes the editor and sends nothing, and focus returns to Edit', async () => {
  const calls = fakeFetch({ [get]: { body: { settings: [setting()] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  fireEvent.click(within(row).getByRole('button', { name: 'Cancel' }))
  expect(bodies(calls)).toEqual([])
  expect(within(row).queryByRole('textbox')).toBeNull()
  expect(document.activeElement).toBe(within(row).getByRole('button', { name: /^Edit / }))
})

test('Send a test email posts once, says where it went, and is cleared when a setting is saved', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [setting({ value: 'mail.example.org' }), setting({ name: 'smtp_from', value: 'sender@example.com' })],
      },
    },
    [test_]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: {
      body: {
        settings: [setting({ value: 'mail.example.org' }), setting({ name: 'smtp_from', value: 'a@b.example' })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  const button = (await screen.findByRole('button', { name: 'Send a test email' })) as HTMLButtonElement
  act(() => {
    button.click()
    button.click()
  })
  expect(bodies(calls, 'POST')).toEqual([{}])
  await act(async () => answer({ body: { sent_to: 'owner@example.com' } }))
  await screen.findByText(/Test email sent to owner@example.com/)
  const row = edit('smtp_from')
  typeInto(row, 'Email sender', 'a@b.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(screen.queryByText(/Test email sent to/)).toBeNull()
})

test('a failed test email is shown in words with the host it tried', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [setting({ value: 'mail.example.org' }), setting({ name: 'smtp_from', value: 'sender@example.com' })],
      },
    },
    [test_]: {
      status: 502,
      body: { error: 'RAW', code: 'mail_connect_failed', params: { host: 'mail.example.org' } },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  await screen.findByText(/The SMTP server at mail.example.org didn't answer/)
  expect(document.body.textContent).not.toContain('RAW')
})

test('the server’s limit on test emails is shown as its own words', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [setting({ value: 'mail.example.org' }), setting({ name: 'smtp_from', value: 'sender@example.com' })],
      },
    },
    [test_]: { status: 429, body: { error: 'RAW', code: 'mail_test_rate_limited' } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  await screen.findByText(/You sent a test email a moment ago/)
})

test('without an SMTP server the test button waits and sends nothing', async () => {
  const calls = fakeFetch({ [get]: { body: { settings: [setting()] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  const button = (await screen.findByRole('button', { name: 'Send a test email' })) as HTMLButtonElement
  expect(button.disabled).toBe(true)
  expect(screen.getByText('Set an SMTP server first.')).toBeTruthy()
  fireEvent.click(button)
  expect(bodies(calls, 'POST')).toEqual([])
})

test('a test email answered after the session ended is not said', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [setting({ value: 'mail.example.org' }), setting({ name: 'smtp_from', value: 'sender@example.com' })],
      },
    },
    [test_]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  expect(bodies(calls, 'POST')).toEqual([{}])
  endSession()
  await act(async () => answer({ body: { sent_to: 'owner@example.com' } }))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText(/Test email sent to/)).toBeNull()
})

test('the SMTP server and its sender are saved together, so a host never goes without a sender', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting(), setting({ name: 'smtp_from' })] } },
    [patch]: {
      body: {
        settings: [setting({ value: 'mail.example.org' }), setting({ name: 'smtp_from', value: 'a@b.example' })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'mail.example.org')
  typeInto(row, 'Email sender', 'a@b.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({
    changes: [
      { name: 'smtp_host', value: 'mail.example.org', expected: '' },
      { name: 'smtp_from', value: 'a@b.example', expected: '' },
    ],
  })
})

test('the SMTP user and password are saved together, and the password never stays on the screen', async () => {
  const calls = fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'smtp_username' }),
          setting({ name: 'smtp_password', secret: true, value: 'not set' }),
        ],
      },
    },
    [patch]: {
      status: 400,
      body: {
        error: 'x',
        code: 'server_setting_invalid',
        params: { setting: 'smtp_password', reason: 'secret_unusable' },
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP user')
  const row = edit('smtp_username')
  typeInto(row, 'SMTP user', 'robot')
  typeInto(row, 'SMTP password', canary)
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect(bodies(calls)[0]).toEqual({
    changes: [
      { name: 'smtp_username', value: 'robot', expected: '' },
      { name: 'smtp_password', value: canary, expected: 'not set' },
    ],
  })
  const secret = within(row).getByLabelText('SMTP password')
  await waitFor(() => expect(secret.closest('.ui-field')?.querySelector('.ui-field-error')).not.toBeNull())
  expect((secret as HTMLInputElement).value).toBe('')
  expect(within(row).getByLabelText('SMTP user').closest('.ui-field')?.querySelector('.ui-field-error')).toBeNull()
  expect(document.body.innerHTML).not.toContain(canary)
})

test('a companion the host pins is not offered', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [setting(), setting({ name: 'smtp_from', editable: false, source: 'host', value: 'a@b.example' })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  expect(within(row).queryByLabelText('Email sender')).toBeNull()
})

test('a companion another save changed is not written back from an editor opened before it', async () => {
  const calls = fakeFetch({
    [get]: {
      body: { settings: [setting({ value: 'old.example.org' }), setting({ name: 'smtp_from', value: 'a@b.example' })] },
    },
    [patch]: (call) => {
      const first = (call.body as { changes: { name: string }[] }).changes[0]?.name === 'smtp_host'
      return {
        body: {
          settings: [
            setting({ value: 'new.example.org', source: 'screen' }),
            setting({ name: 'smtp_from', value: first ? 'a@b.example' : 'c@d.example', source: 'screen' }),
          ],
        },
      }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const hostRow = edit('smtp_host')
  const fromRow = edit('smtp_from')
  typeInto(hostRow, 'SMTP server', 'new.example.org')
  fireEvent.click(within(hostRow).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  typeInto(fromRow, 'Email sender', 'c@d.example')
  fireEvent.click(within(fromRow).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(2))
  expect(bodies(calls)[1]).toEqual({ changes: [{ name: 'smtp_from', value: 'c@d.example', expected: 'a@b.example' }] })
})

test('while one save is in flight an editor that was already open cannot save or clear', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting(), setting({ name: 'smtp_port', value: '587', source: 'screen' })] } },
    [patch]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const hostRow = edit('smtp_host')
  const portRow = edit('smtp_port')
  typeInto(hostRow, 'SMTP server', 'a.example')
  typeInto(portRow, 'SMTP port', '465')
  fireEvent.click(within(hostRow).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(bodies(calls)).toHaveLength(1))
  expect((within(portRow).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  expect((within(portRow).getByRole('button', { name: 'Use the default' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.submit(portRow.querySelector('form') as HTMLFormElement)
  expect(bodies(calls)).toHaveLength(1)
  await act(async () => answer({ body: { settings: [setting({ value: 'a.example' })] } }))
})

test('a save the server refuses because the setting moved shows the current value, keeps the draft and asks again on it', async () => {
  let first = true
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ value: 'old.example', source: 'screen' })] } },
    [patch]: () => {
      if (first) {
        first = false
        return {
          status: 409,
          body: {
            error: 'changed',
            code: 'server_setting_changed',
            params: { setting: 'smtp_host', current: 'other.example' },
          },
        }
      }
      return { body: { settings: [setting({ value: 'mine.example', source: 'screen' })] } }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  const row = edit('smtp_host')
  typeInto(row, 'SMTP server', 'mine.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await within(row).findByText(/SMTP server was changed somewhere else since you opened it and is now other\.example/)
  expect((within(row).getByLabelText('SMTP server') as HTMLInputElement).value).toBe('mine.example')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(bodies(calls)).toEqual([
    { changes: [{ name: 'smtp_host', value: 'mine.example', expected: 'old.example' }] },
    { changes: [{ name: 'smtp_host', value: 'mine.example', expected: 'other.example' }] },
  ])
})
