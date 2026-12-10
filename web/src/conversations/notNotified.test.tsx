// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { Composer } from './Composer'

afterEach(() => {
  cleanup()
  resetSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/conversations/7'

const member = (id: number, name: string) => ({
  id,
  email: `${name.toLowerCase()}@example.com`,
  name,
  role: 'member',
  joined_at: '2026-11-01T10:00:00.000Z',
})

const routes = (attached: boolean, notNotified: number[] = [99]) => ({
  [`POST ${base}/messages`]: { status: 202, body: { submission_id: 1, not_notified: notNotified } },
  [`GET ${base}/share-availability`]: { body: { private_attachments: attached } },
  [`GET ${base}/members`]: { body: { members: [] } },
  'GET /api/workspaces/1/members': { body: { members: [member(1, 'Ana'), member(99, 'Bea'), member(98, 'Cy')] } },
  [`PUT ${base}/members/99`]: { status: 204 },
  [`PUT ${base}/members/98`]: { status: 204 },
})

const send = async (owner: number | undefined, people: { id: number; name: string }[] = []) => {
  const view = render(
    <Composer
      workspace={1}
      base={base}
      archived={false}
      running={false}
      onSent={() => {}}
      people={people}
      sharingOwner={owner}
    />,
  )
  fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'hello @[Bea](user:99)' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  return view
}

const puts = (calls: Call[]) => calls.filter((c) => c.method === 'PUT')

test('the owner is told who was not notified and why, and sending shares nothing', async () => {
  const calls = fakeFetch(routes(false))
  await send(1)
  expect(await screen.findByText(/Bea can’t see this conversation, so they weren’t notified\./)).toBeTruthy()
  expect(screen.getByText(/Mentioning someone doesn’t share the conversation/)).toBeTruthy()
  expect(puts(calls)).toEqual([])
  await screen.findByRole('button', { name: 'Share with them' })
  expect(puts(calls)).toEqual([])
})

test('Share with them opens the share dialog with the mentioned people picked, and sharing waits for a confirmation', async () => {
  const calls = fakeFetch(routes(false, [99, 98]))
  await send(1)
  fireEvent.click(await screen.findByRole('button', { name: 'Share with them' }))
  const dialog = await screen.findByRole('dialog')
  expect(await within(dialog).findByText(/You mentioned Bea and Cy\./)).toBeTruthy()
  expect(puts(calls)).toEqual([])
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Share with them' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Share with them' }))
  await waitFor(() => expect(puts(calls).map((c) => c.path)).toEqual([`${base}/members/99`, `${base}/members/98`]))
  expect(puts(calls).map((c) => c.body)).toEqual([{ role: 'viewer' }, { role: 'viewer' }])
  await waitFor(() => expect(screen.queryByText(/can’t see this conversation/)).toBeNull())
})

test('a conversation with attached files says it cannot be shared instead of offering to', async () => {
  const calls = fakeFetch(routes(true))
  await send(1)
  expect(await screen.findByText(/this one has attached files, so it can’t be shared/)).toBeTruthy()
  await waitFor(() => expect(calls.some((c) => c.path === `${base}/share-availability`)).toBe(true))
  expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull()
  expect(puts(calls)).toEqual([])
})

test('no way to share is offered while the attachment check is unanswered or fails', async () => {
  fakeFetch({ ...routes(false), [`GET ${base}/share-availability`]: { status: 500, body: { error: 'x' } } })
  await send(1)
  expect(await screen.findByText(/Bea can’t see this conversation/)).toBeTruthy()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull()
})

test('a participant is told that only the owner can share, with no names they could not already see', async () => {
  const calls = fakeFetch(routes(false))
  await send(undefined)
  expect(await screen.findByText(/1 mentioned person can’t see this conversation/)).toBeTruthy()
  expect(screen.getByText(/only its owner can share it/)).toBeTruthy()
  expect(screen.queryByText(/Bea/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull()
  expect(calls.some((c) => c.path === '/api/workspaces/1/members' || c.path.endsWith('/share-availability'))).toBe(
    false,
  )
})

test('a participant sees the name of a person the conversation already lists', async () => {
  fakeFetch(routes(false))
  await send(undefined, [{ id: 99, name: 'Bea' }])
  expect(await screen.findByText(/Bea can’t see this conversation/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull()
})

test('a share that fails keeps the notice and says why', async () => {
  fakeFetch({
    ...routes(false),
    [`PUT ${base}/members/99`]: {
      status: 409,
      body: { error: 'cannot share', code: 'conversation_private_attachments' },
    },
  })
  await send(1)
  fireEvent.click(await screen.findByRole('button', { name: 'Share with them' }))
  const dialog = await screen.findByRole('dialog')
  await within(dialog).findByText(/You mentioned Bea\./)
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Share with them' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Share with them' }))
  expect(
    await within(dialog).findByText(
      /This conversation contains attached private transcripts or files and cannot be shared\./,
    ),
  ).toBeTruthy()
  expect(screen.getAllByText(/Bea can’t see this conversation/).length).toBeGreaterThan(0)
})

test('the notice does not follow the person to another conversation', async () => {
  fakeFetch(routes(false))
  const view = await send(1)
  expect(await screen.findByText(/Bea can’t see this conversation/)).toBeTruthy()
  view.rerender(
    <Composer
      workspace={1}
      base="/api/workspaces/1/conversations/8"
      archived={false}
      running={false}
      onSent={() => {}}
      sharingOwner={1}
    />,
  )
  expect(screen.queryByText(/can’t see this conversation/)).toBeNull()
})

const openShare = async () => {
  fireEvent.click(await screen.findByRole('button', { name: 'Share with them' }))
  const dialog = await screen.findByRole('dialog')
  const confirm = (await within(dialog).findByRole('button', { name: 'Share with them' })) as HTMLButtonElement
  return { dialog, confirm }
}

const held = <T,>() => {
  let release!: (value: T) => void
  const promise = new Promise<T>((resolve) => {
    release = resolve
  })
  return { promise, release }
}

const messagePosts = (calls: Call[]) => calls.filter((c) => c.method === 'POST' && c.path === `${base}/messages`)

test('submitting the share form does not also send the composer draft', async () => {
  const calls = fakeFetch(routes(false))
  await send(1)
  await screen.findByRole('button', { name: 'Share with them' })
  fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'unfinished draft' } })
  const { dialog } = await openShare()
  const select = within(dialog).getByRole('combobox')
  fireEvent.change(select, { target: { value: '99' } })
  await act(async () => {
    fireEvent.submit(select.closest('form') as HTMLFormElement)
  })
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
  expect(messagePosts(calls)).toHaveLength(1)
})

test('a replaced login stops the rest of the batch even when the view unmounts', async () => {
  beginSession(1)
  rememberLogin(1, 'old-login', 1)
  const first = held<{ status: number }>()
  const calls = fakeFetch({ ...routes(false, [99, 98]), [`PUT ${base}/members/99`]: () => first.promise })
  const view = await send(1)
  const { confirm } = await openShare()
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
  rememberLogin(1, 'new-login', 2)
  view.unmount()
  await act(async () => first.release({ status: 204 }))
  expect(puts(calls).map((c) => c.path)).toEqual([`${base}/members/99`])
})

test('a replaced login stops the rest of the batch while the dialog stays open', async () => {
  beginSession(1)
  rememberLogin(1, 'old-login', 1)
  const first = held<{ status: number }>()
  const calls = fakeFetch({ ...routes(false, [99, 98]), [`PUT ${base}/members/99`]: () => first.promise })
  await send(1)
  const { confirm } = await openShare()
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
  rememberLogin(1, 'new-login', 2)
  await act(async () => first.release({ status: 204 }))
  expect(puts(calls).map((c) => c.path)).toEqual([`${base}/members/99`])
})

test('a closed dialog stops the rest of the batch', async () => {
  const first = held<{ status: number }>()
  const calls = fakeFetch({ ...routes(false, [99, 98]), [`PUT ${base}/members/99`]: () => first.promise })
  await send(1)
  const { dialog, confirm } = await openShare()
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  await act(async () => first.release({ status: 204 }))
  expect(puts(calls).map((c) => c.path)).toEqual([`${base}/members/99`])
})

test('the shortcut waits for the roster and never changes a person who is already on it', async () => {
  const roster = held<{ body: unknown }>()
  const calls = fakeFetch({ ...routes(false), [`GET ${base}/members`]: () => roster.promise })
  await send(1)
  const { confirm } = await openShare()
  await waitFor(() => expect(calls.some((c) => c.path === `${base}/members`)).toBe(true))
  expect(confirm.disabled).toBe(true)
  fireEvent.click(confirm)
  await act(async () => roster.release({ body: { members: [{ user: { id: 99, name: 'Bea' }, role: 'participant' }] } }))
  expect(puts(calls)).toEqual([])
})

test('the shortcut reads the roster again when confirmed and skips someone who joined meanwhile', async () => {
  let joined = false
  const calls = fakeFetch({
    ...routes(false, [99, 98]),
    [`GET ${base}/members`]: () => ({
      body: { members: joined ? [{ user: { id: 99, name: 'Bea' }, role: 'participant' }] : [] },
    }),
  })
  await send(1)
  const { confirm } = await openShare()
  await waitFor(() => expect(confirm.disabled).toBe(false))
  joined = true
  fireEvent.click(confirm)
  await waitFor(() => expect(puts(calls).map((c) => c.path)).toEqual([`${base}/members/98`]))
})

test('sharing a skipped person through the picker clears them from the notice', async () => {
  const calls = fakeFetch(routes(false))
  await send(1)
  const { dialog } = await openShare()
  const select = within(dialog).getByRole('combobox')
  await waitFor(() => expect((select as HTMLSelectElement).disabled).toBe(false))
  fireEvent.change(select, { target: { value: '99' } })
  fireEvent.click(within(dialog).getByRole('button', { name: /^Share$/ }))
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
  await waitFor(() => expect(screen.queryByText(/Bea can’t see this conversation/)).toBeNull())
})

test('a participant sees the listed skipped names and a count of the others', async () => {
  fakeFetch(routes(false, [99, 98]))
  await send(undefined, [{ id: 99, name: 'Bea' }])
  const notice = await screen.findByText(/can’t see this conversation/)
  expect(notice.textContent).toContain('Bea and 1 other mentioned person')
  expect(notice.textContent).not.toContain('Cy')
})

test('no sharing shortcut is offered for a disabled member', async () => {
  fakeFetch({
    ...routes(false),
    'GET /api/workspaces/1/members': {
      body: { members: [member(1, 'Ana'), { ...member(99, 'Bea'), disabled: true }] },
    },
  })
  await send(1)
  expect(await screen.findByText(/Bea can’t see this conversation/)).toBeTruthy()
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull())
})

test('the shortcut is offered while any skipped person can be shared with', async () => {
  fakeFetch({
    ...routes(false, [99, 98]),
    'GET /api/workspaces/1/members': {
      body: { members: [member(1, 'Ana'), { ...member(99, 'Bea'), disabled: true }, member(98, 'Cy')] },
    },
  })
  await send(1)
  expect(await screen.findByRole('button', { name: 'Share with them' })).toBeTruthy()
})

test('attachments the dialog finds withdraw the notice offer when it closes', async () => {
  let attached = false
  fakeFetch({
    ...routes(false),
    [`GET ${base}/share-availability`]: () => ({ body: { private_attachments: attached } }),
  })
  await send(1)
  const shortcut = await screen.findByRole('button', { name: 'Share with them' })
  attached = true
  fireEvent.click(shortcut)
  const dialog = await screen.findByRole('dialog')
  await within(dialog).findByText(/contains attached private transcripts or files/)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull()
  expect(screen.getByText(/this one has attached files, so it can’t be shared/)).toBeTruthy()
})
