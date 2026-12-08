// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { DocumentComments } from './DocumentComments'

const base = '/api/workspaces/1/spaces/3'
const thread = (id: number, author: number, resolved = false) => ({
  id,
  author_id: author,
  resolved,
  created_at: '2026-01-01T00:00:00Z',
  comments: [{ id, author_id: author, author_name: 'Ann', body: 'A comment', created_at: '2026-01-01T00:00:00Z' }],
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
function setup(canWrite = false, archived = false, routes: Parameters<typeof fakeFetch>[0] = {}) {
  beginSession(2)
  fakeFetch({
    [`GET ${base}/document-comments?path=notes%2Fone.md`]: { body: { threads: [thread(1, 2), thread(2, 3, true)] } },
    [`GET ${base}/members`]: {
      body: {
        members: [
          { id: 2, name: 'Ann' },
          { id: 3, name: 'Bo' },
        ],
      },
    },
    [`PATCH ${base}/document-comments/1?path=notes%2Fone.md`]: { status: 204 },
    ...routes,
  })
  return render(
    <DocumentComments
      base={base}
      path="notes/one.md"
      canWrite={canWrite}
      archived={archived}
      open
      onClose={() => {}}
    />,
  )
}

test('a successful send keeps newer text typed into the same composer', async () => {
  let complete: (value: { status: number; body: { id: number } }) => void = () => {}
  const pending = new Promise<{ status: number; body: { id: number } }>((resolve) => {
    complete = resolve
  })
  setup(false, false, { [`POST ${base}/document-comments?path=notes%2Fone.md`]: () => pending })
  const field = (await screen.findByRole('textbox', { name: 'New comment' })) as HTMLTextAreaElement
  const form = screen.getByRole('form', { name: 'New comment' })
  const send = within(form).getByRole('button', { name: 'Send' }) as HTMLButtonElement
  fireEvent.change(field, { target: { value: 'Sending now' } })
  fireEvent.click(send)
  await waitFor(() => expect(send.getAttribute('aria-busy')).toBe('true'))
  fireEvent.change(field, { target: { value: 'A new draft' } })
  complete({ status: 201, body: { id: 3 } })
  await waitFor(() => expect(send.getAttribute('aria-busy')).toBeNull())
  expect(field.value).toBe('A new draft')
})

test('readers can reply and resolve their own thread, but not another person’s', async () => {
  setup()
  const own = await screen.findByRole('region', { name: 'Open' })
  const other = screen.getByRole('region', { name: 'Resolved' })
  expect(within(own).getByRole('button', { name: 'Resolve' })).toBeTruthy()
  expect(within(other).queryByRole('button', { name: 'Reopen' })).toBeNull()
  expect(screen.getAllByRole('textbox', { name: 'Reply' })).toHaveLength(2)
  fireEvent.click(within(own).getByRole('button', { name: 'Resolve' }))
})
test('writers can reopen others’ threads; archived spaces cannot mutate', async () => {
  const view = setup(true)
  expect(await screen.findByRole('button', { name: 'Reopen' })).toBeTruthy()
  view.rerender(<DocumentComments base={base} path="notes/one.md" canWrite archived open onClose={() => {}} />)
  expect(screen.queryByRole('button', { name: 'Reopen' })).toBeNull()
  expect(screen.queryByRole('textbox', { name: 'New comment' })).toBeNull()
  expect(screen.getByText(/space is archived/)).toBeTruthy()
})
test('drawer keeps a draft when closed and reopened', async () => {
  const view = setup()
  const field = await screen.findByRole('textbox', { name: 'New comment' })
  fireEvent.change(field, { target: { value: 'A draft' } })
  view.rerender(
    <DocumentComments
      base={base}
      path="notes/one.md"
      canWrite={false}
      archived={false}
      open={false}
      onClose={() => {}}
    />,
  )
  view.rerender(
    <DocumentComments base={base} path="notes/one.md" canWrite={false} archived={false} open onClose={() => {}} />,
  )
  expect((screen.getByRole('textbox', { name: 'New comment' }) as HTMLTextAreaElement).value).toBe('A draft')
})
