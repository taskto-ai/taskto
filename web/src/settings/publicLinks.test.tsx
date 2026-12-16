// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Publication } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { PublicLinksPanel, SpacePublications } from './PublicLinks'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const LIST = '/api/workspaces/1/publications'
const pub = (id: number, space: number, title: string): Publication => ({
  id,
  space_id: space,
  kind: 'document',
  subject: `${title.toLowerCase()}.md`,
  title,
  access: 'public',
  token_hint: 'abcd',
  created_by: 1,
  created_by_name: 'Ana',
  created_at: '2026-11-29T10:00:00Z',
  updated_at: '2026-11-29T10:00:00Z',
  views: 3,
  ended: false,
})
const LIMIT = 'Public form submissions per day'
async function typeLimit(value: string) {
  await screen.findByLabelText(LIMIT)
  await act(async () => {})
  fireEvent.change(screen.getByLabelText(LIMIT), { target: { value } })
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Save limit' }) as HTMLButtonElement).disabled).toBe(false),
  )
}
const reads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path === LIST).length

test('the switch shows what the server holds, and a change sends it and reads it back', async () => {
  const state = { links: 'off' }
  const calls = fakeFetch({
    [`GET ${LIST}`]: () => ({ body: { public_links: state.links, publications: [] } }),
    'PATCH /api/workspaces/1': (call) => {
      state.links = (call.body as { public_links: string }).public_links
      return { body: {} }
    },
  })
  render(<PublicLinksPanel workspace={1} />)
  const toggle = (await screen.findByRole('switch', { name: 'Allow public links' })) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ public_links: 'on' })
  expect(reads(calls)).toBe(2)
})

test('a refused change shows the refusal and the switch goes back to what the server holds', async () => {
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'off', publications: [] } },
    'PATCH /api/workspaces/1': { status: 403, body: { error: 'x', code: 'admin_only' } },
  })
  render(<PublicLinksPanel workspace={1} />)
  const toggle = (await screen.findByRole('switch', { name: 'Allow public links' })) as HTMLInputElement
  fireEvent.click(toggle)
  expect(await screen.findByText('Only a workspace admin can do this.')).toBeTruthy()
  await waitFor(() => expect(reads(calls)).toBe(2))
  expect(toggle.checked).toBe(false)
})

test('a change answered after the person left the tab or the session ended reads nothing', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'off', publications: [] } },
    'PATCH /api/workspaces/1': () => new Promise((resolve) => (release = () => resolve({ body: {} }))),
  })
  const { unmount } = render(<PublicLinksPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Allow public links' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  endSession()
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(reads(calls)).toBe(1)
  unmount()
})

test('a space lists its own publications only, and withdraws one after asking', async () => {
  const state = { all: [pub(1, 3, 'Plan'), pub(2, 4, 'Other space'), pub(3, 3, 'Notes')] }
  const calls = fakeFetch({
    [`GET ${LIST}`]: () => ({ body: { public_links: 'on', publications: state.all } }),
    [`DELETE ${LIST}/1`]: () => {
      state.all = state.all.filter((p) => p.id !== 1)
      return { status: 204 }
    },
  })
  render(<SpacePublications workspace={1} space={3} />)
  const rows = await screen.findAllByRole('listitem')
  expect(rows.map((r) => r.textContent)).toEqual([expect.stringContaining('Plan'), expect.stringContaining('Notes')])
  expect(screen.queryByText('Other space')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw Plan' }))
  const ask = await screen.findByRole('alertdialog')
  fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw Plan' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Withdraw' }))
  await waitFor(() => expect(screen.queryByText('Plan')).toBeNull())
  expect(screen.getByText('Notes')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('a space with nothing published says so', async () => {
  fakeFetch({ [`GET ${LIST}`]: { body: { public_links: 'on', publications: [pub(2, 4, 'Other')] } } })
  render(<SpacePublications workspace={1} space={3} />)
  expect(await screen.findByText('Nothing from this space is published.')).toBeTruthy()
})

test('a withdrawal asked in one session is not sent by the next person who signs in while the question is open', async () => {
  beginSession(1)
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', publications: [pub(1, 3, 'Plan')] } },
    [`DELETE ${LIST}/1`]: { status: 204 },
  })
  render(<SpacePublications workspace={1} space={3} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Withdraw Plan' }))
  const ask = await screen.findByRole('alertdialog')
  endSession()
  beginSession(2)
  fireEvent.click(within(ask).getByRole('button', { name: 'Withdraw' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
})

test('the daily limit of a form shows what the server holds, saves a whole number in range once and reads it back', async () => {
  const state = { cap: 500 }
  const calls = fakeFetch({
    [`GET ${LIST}`]: () => ({ body: { public_links: 'on', public_form_daily_cap: state.cap, publications: [] } }),
    'PATCH /api/workspaces/1': (call) => {
      state.cap = (call.body as { public_form_daily_cap: number }).public_form_daily_cap
      return { body: {} }
    },
  })
  render(<PublicLinksPanel workspace={1} />)
  const input = (await screen.findByLabelText('Public form submissions per day')) as HTMLInputElement
  const save = screen.getByRole('button', { name: 'Save limit' }) as HTMLButtonElement
  expect(input.value).toBe('500')
  expect(save.disabled).toBe(true)
  for (const bad of ['0', '10001', '2.5', '']) {
    fireEvent.change(input, { target: { value: bad } })
    expect(save.disabled).toBe(true)
  }
  await typeLimit('25')
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  fireEvent.click(save)
  await waitFor(() => expect(reads(calls)).toBe(2))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ public_form_daily_cap: 25 }])
  expect(input.value).toBe('25')
})

test('a refused daily limit shows the refusal and keeps what was typed', async () => {
  fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', public_form_daily_cap: 500, publications: [] } },
    'PATCH /api/workspaces/1': {
      status: 400,
      body: { error: 'x', code: 'public_form_cap_invalid', params: { min: 1, max: 10000 } },
    },
  })
  render(<PublicLinksPanel workspace={1} />)
  const input = (await screen.findByLabelText('Public form submissions per day')) as HTMLInputElement
  await typeLimit('25')
  fireEvent.click(screen.getByRole('button', { name: 'Save limit' }))
  expect(await screen.findByText('The daily limit is a whole number from 1 to 10,000.')).toBeTruthy()
  expect(input.value).toBe('25')
})

test('a daily limit answered after the session ended reads nothing', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', public_form_daily_cap: 500, publications: [] } },
    'PATCH /api/workspaces/1': () => new Promise((resolve) => (release = () => resolve({ body: {} }))),
  })
  const { unmount } = render(<PublicLinksPanel workspace={1} />)
  await typeLimit('25')
  fireEvent.click(screen.getByRole('button', { name: 'Save limit' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  endSession()
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(reads(calls)).toBe(1)
  unmount()
})

test('a limit typed for one workspace is gone when the page is of another, and saves only for the one shown', async () => {
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', public_form_daily_cap: 500, publications: [] } },
    'GET /api/workspaces/2/publications': {
      body: { public_links: 'on', public_form_daily_cap: 500, publications: [] },
    },
    'PATCH /api/workspaces/2': { body: {} },
  })
  const view = render(<PublicLinksPanel workspace={1} />)
  const first = (await screen.findByLabelText('Public form submissions per day')) as HTMLInputElement
  fireEvent.change(first, { target: { value: '25' } })
  view.rerender(<PublicLinksPanel workspace={2} />)
  await waitFor(() => expect(calls.some((c) => c.path === '/api/workspaces/2/publications')).toBe(true))
  const second = (await screen.findByLabelText('Public form submissions per day')) as HTMLInputElement
  await waitFor(() => expect(second.value).toBe('500'))
  expect((screen.getByRole('button', { name: 'Save limit' }) as HTMLButtonElement).disabled).toBe(true)
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
})

test('the limit cannot be edited while its save is pending, so the reload never replaces a newer edit', async () => {
  let release: () => void = () => {}
  fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', public_form_daily_cap: 500, publications: [] } },
    'PATCH /api/workspaces/1': () => new Promise((resolve) => (release = () => resolve({ body: {} }))),
  })
  render(<PublicLinksPanel workspace={1} />)
  const input = (await screen.findByLabelText('Public form submissions per day')) as HTMLInputElement
  await typeLimit('25')
  fireEvent.click(screen.getByRole('button', { name: 'Save limit' }))
  await waitFor(() => expect(input.disabled).toBe(true))
  release()
  await waitFor(() => expect(input.disabled).toBe(false))
})

test('the limit and its button stay shut until the read-back answers, so a newer edit is never replaced and nothing is sent twice', async () => {
  let release: () => void = () => {}
  let readBack = false
  const calls = fakeFetch({
    [`GET ${LIST}`]: () =>
      readBack
        ? new Promise((resolve) => {
            release = () => resolve({ body: { public_links: 'on', public_form_daily_cap: 25, publications: [] } })
          })
        : { body: { public_links: 'on', public_form_daily_cap: 500, publications: [] } },
    'PATCH /api/workspaces/1': () => {
      readBack = true
      return { body: {} }
    },
  })
  render(<PublicLinksPanel workspace={1} />)
  const input = (await screen.findByLabelText('Public form submissions per day')) as HTMLInputElement
  const save = screen.getByRole('button', { name: 'Save limit' }) as HTMLButtonElement
  await typeLimit('25')
  fireEvent.click(save)
  await waitFor(() => expect(reads(calls)).toBe(2))
  expect(input.disabled).toBe(true)
  expect(save.disabled).toBe(true)
  fireEvent.click(save)
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  release()
  await waitFor(() => expect(input.disabled).toBe(false))
  expect(input.value).toBe('25')
})

test('a daily limit answered after the same account signed in again elsewhere reads nothing', async () => {
  rememberLogin(1, 'first', 1)
  let release: () => void = () => {}
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', public_form_daily_cap: 500, publications: [] } },
    'PATCH /api/workspaces/1': () => new Promise((resolve) => (release = () => resolve({ body: {} }))),
  })
  render(<PublicLinksPanel workspace={1} />)
  await typeLimit('25')
  fireEvent.click(screen.getByRole('button', { name: 'Save limit' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  rememberLogin(1, 'second', 2)
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(reads(calls)).toBe(1)
})

test('address guidance follows availability and the operator role', async () => {
  fakeFetch({ [`GET ${LIST}`]: { body: { public_links: 'off', available: false, publications: [] } } })
  const view = render(<PublicLinksPanel workspace={1} />)
  expect(await screen.findByText(/Ask the server’s operator to set it/)).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Set the public address in Server admin → Address and email.' })).toBeNull()
  view.rerender(<PublicLinksPanel workspace={1} operator />)
  expect(
    screen
      .getByRole('link', { name: 'Set the public address in Server admin → Address and email.' })
      .getAttribute('href'),
  ).toBe('/w/1/server/email')
})

test('turning off explains which links stop opening and when they can return', async () => {
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { public_links: 'on', available: true, publications: [] } },
    'PATCH /api/workspaces/1': { body: {} },
  })
  render(<PublicLinksPanel workspace={1} />)
  const toggle = await screen.findByRole('switch', { name: 'Allow public links' })
  expect(screen.queryByText(/The server has no public address/)).toBeNull()
  fireEvent.click(toggle)
  let dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(/Public and password-protected links .* will stop opening/)).toBeTruthy()
  expect(within(dialog).getByText(/Workspace members can still use workspace links/)).toBeTruthy()
  expect(within(dialog).getByText(/links that are still published can open again/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
  fireEvent.click(toggle)
  dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn off public links' }))
  await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ public_links: 'off' }))
})

test('published pages show audience, publisher and recorded opens, separating ended links from paused ones', async () => {
  const publications = [
    { ...pub(1, 3, 'Plan'), access: 'team', last_opened_at: '2026-11-30T12:00:00Z' },
    { ...pub(2, 3, 'Notes'), ended: true },
    { ...pub(3, 3, ''), kind: 'app_form', access: 'password', subject: '', token_hint: '' },
  ]
  const calls = fakeFetch({ [`GET ${LIST}`]: { body: { public_links: 'off', publications } } })
  render(<SpacePublications workspace={1} space={3} />)
  const [team, ended, locked] = await screen.findAllByRole('listitem')
  expect(team.textContent).toContain('Document')
  expect(team.textContent).toContain('Published by Ana')
  expect(team.textContent).toContain('Signed-in members')
  expect(team.textContent).toContain('Last opened Nov 30, 2026')
  expect(team.textContent).not.toContain('Public links off')
  expect(ended.textContent).toContain('Anyone')
  expect(ended.textContent).toContain('Link ended')
  expect(ended.textContent).not.toContain('Public links off')
  expect(locked.textContent).toContain('A form of an app you can’t view')
  expect(locked.textContent).toContain('With password')
  expect(locked.textContent).toContain('Public links off')
  expect(locked.textContent).not.toContain('Last opened')
  expect(calls.map((c) => c.path)).toEqual([LIST])
})
