// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { api, ME_CHANGED, type Me, nextPictureStamp } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { Shell } from '../shell/Shell'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'maria@example.com', name: 'Maria' },
  workspaces: [{ id: 1, name: 'Home', role: 'member' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const renamed: Me = { ...me, user: { ...me.user, name: 'Maria Silva' } }

const patches = (calls: Call[]) => calls.filter((c) => c.method === 'PATCH' && c.path === '/api/me')

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  resetSession()
  act(() => resetToasts())
  vi.unstubAllGlobals()
})

test('the profile tab saves the trimmed name, says so and tells the shell to read the account again', async () => {
  const calls = fakeFetch({ 'PATCH /api/me': { body: renamed } })
  const heard = vi.fn()
  window.addEventListener(ME_CHANGED, heard)
  render(
    <>
      <SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />
      <Toaster />
    </>,
  )
  const field = (await screen.findByLabelText(/Display name/)) as HTMLInputElement
  expect(field.value).toBe('Maria')
  const save = screen.getByRole('button', { name: 'Save the name' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)

  fireEvent.change(field, { target: { value: '  Maria Silva  ' } })
  fireEvent.click(save)

  await screen.findByText('Your name is saved.')
  expect(patches(calls).map((c) => c.body)).toEqual([{ name: 'Maria Silva' }])
  expect(heard).toHaveBeenCalledTimes(1)
  window.removeEventListener(ME_CHANGED, heard)
})

test('an empty name is never sent, and a refusal is shown in words with nothing announced', async () => {
  const calls = fakeFetch({
    'PATCH /api/me': { status: 400, body: { error: 'a name', code: 'name_length', params: { max: 100 } } },
  })
  const heard = vi.fn()
  window.addEventListener(ME_CHANGED, heard)
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = await screen.findByLabelText(/Display name/)
  const save = screen.getByRole('button', { name: 'Save the name' }) as HTMLButtonElement

  fireEvent.change(field, { target: { value: '   ' } })
  expect(save.disabled).toBe(true)
  fireEvent.submit(field.closest('form') as HTMLFormElement)
  await act(async () => {})
  expect(patches(calls)).toHaveLength(0)

  fireEvent.change(field, { target: { value: 'Maria S' } })
  fireEvent.click(save)
  await screen.findByText('A name needs 1 to 100 characters.')
  expect(heard).not.toHaveBeenCalled()
  expect(save.disabled).toBe(false)
  window.removeEventListener(ME_CHANGED, heard)
})

test('an answer that lands after the session ended or another account signed in announces and shows nothing', async () => {
  beginSession(1)
  let release: () => void = () => undefined
  const calls = fakeFetch({
    'PATCH /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: renamed }
    },
  })
  const heard = vi.fn()
  window.addEventListener(ME_CHANGED, heard)
  render(
    <>
      <SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />
      <Toaster />
    </>,
  )
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))

  beginSession(2)
  await act(async () => release())
  await act(async () => {})

  expect(heard).not.toHaveBeenCalled()
  expect(screen.queryByText('Your name is saved.')).toBeNull()
  window.removeEventListener(ME_CHANGED, heard)
})

function Holder({ first, onMe }: { first: Me; onMe: (me: Me) => void }) {
  const [current, setCurrent] = useState(first)
  return (
    <Shell
      me={current}
      onLogout={() => undefined}
      onMe={(next) => {
        onMe(next)
        setCurrent(next)
      }}
    />
  )
}

test('after the rename the account menu shows the new name from the saved reply, with no read of the account', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'PATCH /api/me': { body: renamed },
    'GET /api/me': { status: 500, body: { error: 'down' } },
  })
  const delivered = vi.fn()
  render(<Holder first={me} onMe={delivered} />)
  const field = await screen.findByLabelText(/Display name/)
  const menu = screen.getByRole('button', { name: /Account/ })
  expect(within(menu).getByText('Maria')).toBeTruthy()

  fireEvent.change(field, { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))

  await waitFor(() =>
    expect(within(screen.getByRole('button', { name: /Account/ })).getByText('Maria Silva')).toBeTruthy(),
  )
  expect(delivered).toHaveBeenCalledTimes(1)
  expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/me')).toHaveLength(1)
})

test('a saved account that is not the one the shell shows is ignored', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [] } } })
  const delivered = vi.fn()
  render(<Holder first={me} onMe={delivered} />)
  await screen.findByLabelText(/Display name/)

  act(() => {
    window.dispatchEvent(new CustomEvent(ME_CHANGED, { detail: { user: 2, name: 'Maria Silva', stamp: 1e9 } }))
  })

  expect(delivered).not.toHaveBeenCalled()
  expect(within(screen.getByRole('button', { name: /Account/ })).getByText('Maria')).toBeTruthy()
})

test('a rename whose answer lands after the person left the Profile tab still updates the account menu', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  let release: () => void = () => undefined
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'PATCH /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: renamed }
    },
  })
  render(<Holder first={me} onMe={() => undefined} />)
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))

  fireEvent.click(screen.getByRole('link', { name: 'Security' }))
  await screen.findByLabelText('Current password')
  await act(async () => release())
  await act(async () => {})

  expect(within(screen.getByRole('button', { name: /Account/ })).getByText('Maria Silva')).toBeTruthy()
})

test('text typed while the save is pending stays in the field when the answer lands', async () => {
  let release: () => void = () => undefined
  const calls = fakeFetch({
    'PATCH /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: renamed }
    },
  })
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = (await screen.findByLabelText(/Display name/)) as HTMLInputElement
  fireEvent.change(field, { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))

  fireEvent.change(field, { target: { value: 'Maria Silva Santos' } })
  await act(async () => release())
  await act(async () => {})

  expect(field.value).toBe('Maria Silva Santos')
})

test('a draft typed after a save survives the account being read again with the saved name', async () => {
  const calls = fakeFetch({ 'PATCH /api/me': { body: renamed } })
  const view = render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = (await screen.findByLabelText(/Display name/)) as HTMLInputElement
  fireEvent.change(field, { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await screen.findByText('Your name is saved.')
  expect(patches(calls)).toHaveLength(1)

  fireEvent.change(field, { target: { value: 'Maria Silva Santos' } })
  view.rerender(<SettingsPage me={renamed} workspace={me.workspaces[0]} tab="profile" />)
  await act(async () => {})

  expect((screen.getByLabelText(/Display name/) as HTMLInputElement).value).toBe('Maria Silva Santos')
})

test('an untouched field follows the name the account is read with', async () => {
  fakeFetch({})
  const view = render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  await screen.findByLabelText(/Display name/)
  view.rerender(<SettingsPage me={renamed} workspace={me.workspaces[0]} tab="profile" />)
  await waitFor(() => expect((screen.getByLabelText(/Display name/) as HTMLInputElement).value).toBe('Maria Silva'))
})

test('the limit counts characters, not UTF-16 units: 100 emoji are accepted and 101 are refused before any request', async () => {
  const calls = fakeFetch({ 'PATCH /api/me': { body: renamed } })
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = await screen.findByLabelText(/Display name/)
  const save = screen.getByRole('button', { name: 'Save the name' }) as HTMLButtonElement

  fireEvent.change(field, { target: { value: '😀'.repeat(101) } })
  expect(save.disabled).toBe(true)
  expect(screen.getByText('A name needs 1 to 100 characters.')).toBeTruthy()
  fireEvent.submit(field.closest('form') as HTMLFormElement)
  await act(async () => {})
  expect(patches(calls)).toHaveLength(0)

  fireEvent.change(field, { target: { value: '😀'.repeat(100) } })
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
})

const signedIn: Me = { ...me, session: 'first' }
const signedInRenamed: Me = { ...renamed, session: 'first' }

test.each([
  ['the same account signs in again', 1],
  ['another account signs in', 2],
])('an answer that lands after %s in another tab announces and shows nothing', async (_, other) => {
  rememberLogin(1, 'first', 1)
  let release: () => void = () => undefined
  const calls = fakeFetch({
    'PATCH /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: signedInRenamed }
    },
  })
  const heard = vi.fn()
  window.addEventListener(ME_CHANGED, heard)
  render(
    <>
      <SettingsPage me={signedIn} workspace={signedIn.workspaces[0]} tab="profile" />
      <Toaster />
    </>,
  )
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))

  rememberLogin(other, 'second', 2)
  await act(async () => release())
  await act(async () => {})

  expect(heard).not.toHaveBeenCalled()
  expect(screen.queryByText('Your name is saved.')).toBeNull()
  window.removeEventListener(ME_CHANGED, heard)
})

test('a space typed to start the next word while the save is pending is kept', async () => {
  let release: () => void = () => undefined
  const calls = fakeFetch({
    'PATCH /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: renamed }
    },
  })
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = (await screen.findByLabelText(/Display name/)) as HTMLInputElement
  fireEvent.change(field, { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(1))

  fireEvent.change(field, { target: { value: 'Maria Silva ' } })
  await act(async () => release())
  await act(async () => {})

  expect(field.value).toBe('Maria Silva ')
})

test('a space typed after the save and before the account is read again is kept', async () => {
  fakeFetch({ 'PATCH /api/me': { body: renamed } })
  const view = render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = (await screen.findByLabelText(/Display name/)) as HTMLInputElement
  fireEvent.change(field, { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await screen.findByText('Your name is saved.')

  fireEvent.change(field, { target: { value: 'Maria Silva ' } })
  view.rerender(<SettingsPage me={renamed} workspace={me.workspaces[0]} tab="profile" />)
  await act(async () => {})

  expect((screen.getByLabelText(/Display name/) as HTMLInputElement).value).toBe('Maria Silva ')
})

test('whitespace is trimmed as the server trims it: U+0085 goes, U+FEFF stays, and the limit counts what is left', async () => {
  const calls = fakeFetch({ 'PATCH /api/me': { body: renamed } })
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = await screen.findByLabelText(/Display name/)
  const save = screen.getByRole('button', { name: 'Save the name' }) as HTMLButtonElement

  fireEvent.change(field, { target: { value: `\u0085${'a'.repeat(100)}` } })
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(patches(calls)[0].body).toEqual({ name: 'a'.repeat(100) })

  fireEvent.change(field, { target: { value: '\uFEFFMaria Silva' } })
  fireEvent.click(save)
  await waitFor(() => expect(patches(calls)).toHaveLength(2))
  expect(patches(calls)[1].body).toEqual({ name: '\uFEFFMaria Silva' })
})

test('submitting the name the account already has sends nothing', async () => {
  const calls = fakeFetch({ 'PATCH /api/me': { body: me } })
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const field = await screen.findByLabelText(/Display name/)
  fireEvent.submit(field.closest('form') as HTMLFormElement)
  await act(async () => {})
  expect(patches(calls)).toHaveLength(0)
})

const adminMe: Me = {
  user: { id: 1, email: 'maria@example.com', name: 'Maria' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const demotedMe: Me = { ...adminMe, workspaces: [{ id: 1, name: 'Home', role: 'member' }] }
const adminRenamed: Me = { ...adminMe, user: { ...adminMe.user, name: 'Maria Silva' } }
const quiet = { 'GET /api/workspaces/1/conversations': { body: { conversations: [] } } }
const refuseOnce = () => api('/api/workspaces/1/search/settings', { method: 'PUT', body: {} }).catch((e) => e)
const adminRefusal = { status: 403, body: { error: 'only admins', code: 'admin_only' } }
const lastDelivered = (fn: { mock: { calls: Me[][] } }): Me => fn.mock.calls[fn.mock.calls.length - 1][0]
const menuName = () => within(screen.getByRole('button', { name: /Account/ }))

test('an earlier answer that lands after a later save never brings the older name back', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  let release: () => void = () => undefined
  let calls = 0
  fakeFetch({
    ...quiet,
    'PATCH /api/me': async () => {
      calls += 1
      if (calls > 1) return { body: { ...me, user: { ...me.user, name: 'Maria Santos' } } }
      await new Promise<void>((resolve) => (release = resolve))
      return { body: renamed }
    },
  })
  render(<Holder first={me} onMe={() => undefined} />)
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(calls).toBe(1))

  fireEvent.click(screen.getByRole('link', { name: 'Security' }))
  await screen.findByLabelText('Current password')
  fireEvent.click(screen.getByRole('link', { name: 'Profile' }))
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Santos' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(menuName().getByText('Maria Santos')).toBeTruthy())

  await act(async () => release())
  await act(async () => {})

  expect(menuName().getByText('Maria Santos')).toBeTruthy()
})

test('an earlier account read updates the role without reverting a saved name or picture', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  let release: (() => void) | undefined
  const delivered = vi.fn()
  fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': adminRefusal,
    'GET /api/me': async ({ headers }) => {
      if (!headers['x-taskto-expected-user']) return { body: adminMe }
      await new Promise<void>((resolve) => (release = resolve))
      return { body: demotedMe }
    },
    'PATCH /api/me': { body: adminRenamed },
  })
  render(<Holder first={adminMe} onMe={delivered} />)
  const field = await screen.findByLabelText(/Display name/)
  await act(async () => {
    await refuseOnce()
  })
  await waitFor(() => expect(release).toBeDefined())

  fireEvent.change(field, { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(menuName().getByText('Maria Silva')).toBeTruthy())
  act(() => {
    const detail = { user: 1, picture: 'saved', stamp: nextPictureStamp() }
    window.dispatchEvent(new CustomEvent(ME_CHANGED, { detail }))
  })
  await act(async () => release?.())
  await waitFor(() => expect(lastDelivered(delivered).workspaces[0].role).toBe('member'))

  const last = lastDelivered(delivered)
  expect(last.user.name).toBe('Maria Silva')
  expect(last.user.picture).toBe('saved')
})

test('a save answered after the account was read as demoted keeps the demotion', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  let release: () => void = () => undefined
  const delivered = vi.fn()
  fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': adminRefusal,
    'GET /api/me': { body: demotedMe },
    'PATCH /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: adminRenamed }
    },
  })
  render(<Holder first={adminMe} onMe={delivered} />)
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(release).not.toBe(undefined))
  await act(async () => {
    await refuseOnce()
  })
  await waitFor(() => expect(delivered).toHaveBeenCalled())
  expect(lastDelivered(delivered).workspaces[0].role).toBe('member')

  await act(async () => release())
  await act(async () => {})

  const last = lastDelivered(delivered)
  expect(last.workspaces[0].role).toBe('member')
  expect(last.user.name).toBe('Maria Silva')
})

test('a saved name for the same account but another login is ignored by the shell', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch(quiet)
  const delivered = vi.fn()
  render(<Holder first={signedIn} onMe={delivered} />)
  await screen.findByLabelText(/Display name/)

  act(() => {
    window.dispatchEvent(
      new CustomEvent(ME_CHANGED, { detail: { user: 1, session: 'other', name: 'Maria Silva', stamp: 1e9 } }),
    )
  })

  expect(delivered).not.toHaveBeenCalled()
  expect(menuName().getByText('Maria')).toBeTruthy()
})

test('an older answer held back until after a read showed the newer name does not bring the older name back', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const releases: (() => void)[] = []
  const names = ['Maria Silva', 'Maria Santos']
  let calls = 0
  fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': adminRefusal,
    'GET /api/me': { body: { ...demotedMe, user: { ...demotedMe.user, name: 'Maria Santos' } } },
    'PATCH /api/me': async () => {
      const mine = names[calls]
      calls += 1
      await new Promise<void>((resolve) => releases.push(resolve))
      return { body: { ...adminMe, user: { ...adminMe.user, name: mine } } }
    },
  })
  render(<Holder first={adminMe} onMe={() => undefined} />)
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(calls).toBe(1))
  fireEvent.click(screen.getByRole('link', { name: 'Security' }))
  await screen.findByLabelText('Current password')
  fireEvent.click(screen.getByRole('link', { name: 'Profile' }))
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Santos' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await waitFor(() => expect(calls).toBe(2))
  await act(async () => {
    await refuseOnce()
  })
  await waitFor(() => expect(menuName().getByText('Maria Santos')).toBeTruthy())

  await act(async () => releases[0]())
  await act(async () => {})

  expect(menuName().getByText('Maria Santos')).toBeTruthy()
})

test('a reply made under another login than the form was opened with is not applied to the shell', async () => {
  rememberLogin(1, 'first', 1)
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({ ...quiet, 'PATCH /api/me': { body: { ...signedInRenamed, session: 'replacement-login' } } })
  const delivered = vi.fn()
  render(<Holder first={signedIn} onMe={delivered} />)
  fireEvent.change(await screen.findByLabelText(/Display name/), { target: { value: 'Maria Silva' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the name' }))
  await screen.findByText('Your name is saved.')

  expect(delivered).not.toHaveBeenCalled()
  expect(menuName().getByText('Maria')).toBeTruthy()
})

test('saving the browser’s time zone leaves the focus on the time zone list, not on the button that went away', async () => {
  vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockReturnValue({
    timeZone: 'Asia/Tokyo',
  } as Intl.ResolvedDateTimeFormatOptions)
  const zoned: Me = { ...me, user: { ...me.user, time_zone: 'Europe/Lisbon' } }
  const tokyo: Me = { ...me, user: { ...me.user, time_zone: 'Asia/Tokyo' } }
  let current = zoned
  const calls = fakeFetch({
    'GET /api/me': () => ({ body: current }),
    'PATCH /api/me': () => {
      current = tokyo
      return { body: tokyo }
    },
  })
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const button = await screen.findByRole('button', { name: /Use this browser’s/ })
  button.focus()
  fireEvent.click(button)
  await screen.findByText('Your time zone is saved.')
  expect(patches(calls).map((c) => c.body)).toEqual([{ time_zone: 'Asia/Tokyo' }])
  expect(screen.queryByRole('button', { name: /Use this browser’s/ })).toBeNull()
  const list = screen.getByLabelText('Your time zone')
  await waitFor(() => expect(document.activeElement).toBe(list))
})

test('a long address with no break points wraps instead of running past the edge of a phone', () => {
  const css = readFileSync(resolve(__dirname, 'Settings.css'), 'utf8')
  const rule = /\.settings-text\s*\{([^}]*)\}/.exec(css)?.[1] ?? ''
  expect(rule).toMatch(/overflow-wrap:\s*anywhere/)
  const tab = readFileSync(resolve(__dirname, 'ProfileTab.tsx'), 'utf8')
  expect(tab).toMatch(/className="settings-text" dir="auto"/)
})

test('a successful picture survives later failures, older replies and unrelated logins', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [] } } })
  const delivered = vi.fn()
  render(<Holder first={{ ...me, session: 'mine' }} onMe={delivered} />)
  await screen.findByLabelText(/Display name/)
  const apply = (stamp: number, picture: string | undefined, session = 'mine') =>
    act(() => {
      window.dispatchEvent(new CustomEvent(ME_CHANGED, { detail: { user: 1, session, picture, stamp } }))
    })
  const first = nextPictureStamp()
  nextPictureStamp()
  apply(first, 'picture-a')
  const menu = screen.getByRole('button', { name: /Account/ })
  expect(menu.querySelector('img')?.getAttribute('src')).toBe('/api/me/picture/picture-a')
  const second = nextPictureStamp()
  apply(nextPictureStamp(), undefined)
  apply(second, 'picture-b')
  apply(nextPictureStamp(), 'picture-c', 'other')
  expect(menu.querySelector('img')).toBeNull()
  expect(delivered).toHaveBeenCalledTimes(2)
})

test('a rejected replacement cancels removal and a normal text paste is left alone', async () => {
  const calls = fakeFetch({})
  render(
    <SettingsPage me={{ ...me, user: { ...me.user, picture: 'first' } }} workspace={me.workspaces[0]} tab="profile" />,
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Remove' }))
  const remove = screen.getByRole('button', { name: 'Remove picture' })
  expect(fireEvent.paste(screen.getByLabelText(/Display name/), { clipboardData: { files: [] } })).toBe(true)
  fireEvent.paste(remove, { clipboardData: { files: [new File(['text'], 'notes.txt', { type: 'text/plain' })] } })
  await screen.findByText(/Choose a JPEG/)
  expect(screen.queryByRole('button', { name: 'Remove picture' })).toBeNull()
  expect(document.querySelector('.profile-picture img')?.getAttribute('src')).toBe('/api/me/picture/first')
  expect(calls.some((c) => c.path === '/api/me/picture')).toBe(false)
})

test('picture removal is bound to the original login and ignores a reply after switching accounts', async () => {
  beginSession(1)
  let release = () => {}
  const calls = fakeFetch({
    'DELETE /api/me/picture': async () => {
      await new Promise<void>((resolve) => {
        release = resolve
      })
      return { body: { ...me, session: 'mine' } }
    },
  })
  const heard = vi.fn()
  window.addEventListener(ME_CHANGED, heard)
  render(
    <SettingsPage
      me={{ ...me, session: 'mine', user: { ...me.user, picture: 'first' } }}
      workspace={me.workspaces[0]}
      tab="profile"
    />,
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Remove' }))
  fireEvent.click(screen.getByRole('button', { name: 'Remove picture' }))
  const change = calls.find((c) => c.path === '/api/me/picture')
  expect(change?.headers['x-taskto-expected-user']).toBe('1')
  expect(change?.headers['x-taskto-expected-session']).toBe('mine')
  beginSession(2)
  await act(async () => release())
  expect(heard).not.toHaveBeenCalled()
  window.removeEventListener(ME_CHANGED, heard)
})

test('the picture is one drop zone: a click opens the file browser and a dropped file is read, with no paste button', async () => {
  fakeFetch({})
  render(<SettingsPage me={me} workspace={me.workspaces[0]} tab="profile" />)
  const zone = await screen.findByRole('button', { name: 'Choose a picture' })
  expect(zone.getAttribute('aria-describedby')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Paste/ })).toBeNull()
  const input = document.querySelector('.profile-picture input[type=file]') as HTMLInputElement
  const opened = vi.fn()
  input.addEventListener('click', opened)
  fireEvent.click(zone)
  expect(opened).toHaveBeenCalledTimes(1)
  fireEvent.drop(zone, { dataTransfer: { files: [new File(['text'], 'notes.txt', { type: 'text/plain' })] } })
  await screen.findByText(/Choose a JPEG/)
})
