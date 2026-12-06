// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ME_CHANGED, type Me } from '../api'
import { beginSession, resetSession } from '../session'
import { Shell } from '../shell/Shell'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'maria@example.com', name: 'Maria' },
  workspaces: [{ id: 1, name: 'Home', role: 'member' }],
  can_create_workspace: false,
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

test('after the rename the account menu shows the new name from one read of the account', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'PATCH /api/me': { body: renamed },
    'GET /api/me': { body: renamed },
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
