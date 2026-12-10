// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { type Call, fakeFetch } from '../test/fakes'
import { Composer } from './Composer'

afterEach(() => {
  cleanup()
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
    [`PUT ${base}/members/99`]: { status: 409, body: { error: 'cannot share', code: 'conversation_files_shared' } },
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
    await within(dialog).findByText(/Files can't be attached to a conversation that other people can read/),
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
