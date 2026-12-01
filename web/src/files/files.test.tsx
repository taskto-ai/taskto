// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { FilesPage } from './FilesPage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const base = '/api/workspaces/1'
const sources = {
  [`GET ${base}/spaces`]: { body: { spaces: [{ id: 2 }] } },
  [`GET ${base}/spaces/2/integrations`]: {
    body: { integrations: [{ id: 7, display_name: 'Drive', kind: 'files', status: 'active' }] },
  },
}
const item = (id: string, name: string, kind: string) => ({
  id,
  name,
  kind,
  mimeType: 'text/plain',
  size: 100,
  modifiedAt: '',
  webURL: '',
})

test('offers a connection when the available source is not connected', async () => {
  fakeFetch({
    ...sources,
    [`GET ${base}/files/7/items`]: { status: 404, body: { code: 'files_not_connected', error: 'not found' } },
  })
  render(<FilesPage workspace={1} />)
  expect(await screen.findByRole('button', { name: 'Connect Google Drive' })).toBeTruthy()
})

test('browses folders, pages and searches, and sends a reference with the same request ID on retry', async () => {
  let attempts = 0
  const calls = fakeFetch({
    ...sources,
    [`GET ${base}/files/7/items?folder=root`]: { body: { items: [item('folder', 'Projects', 'folder')], next: '' } },
    [`GET ${base}/files/7/items?folder=folder`]: { body: { items: [item('a', 'Plan', 'doc')], next: 'next' } },
    [`GET ${base}/files/7/items?folder=folder&page=next`]: { body: { items: [item('b', 'Notes', 'doc')], next: '' } },
    [`GET ${base}/files/7/items/search?q=plan`]: { body: { items: [item('a', 'Plan', 'doc')], next: '' } },
    [`GET ${base}/files/7/items/a/content`]: { body: {} },
    [`GET ${base}/conversations`]: {
      body: {
        conversations: [
          { id: 9, title: 'Work', role: 'owner' },
          { id: 10, title: 'Shared with me', role: 'viewer' },
        ],
      },
    },
    [`POST ${base}/files/7/items/a/send`]: () =>
      ++attempts === 1 ? { status: 503, body: { error: 'unavailable' } } : { status: 202, body: {} },
  })
  render(<FilesPage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Projects' }))
  expect(await screen.findByRole('button', { name: 'Plan' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
  expect(await screen.findByRole('button', { name: 'Notes' })).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Search files'), { target: { value: 'plan' } })
  fireEvent.click(screen.getByRole('button', { name: 'Search files' }))
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/search?q=plan'))).toBe(true))
  fireEvent.click(await screen.findByRole('button', { name: 'Plan' }))
  await screen.findByRole('option', { name: 'Work' })
  expect(screen.queryByRole('option', { name: 'Shared with me' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Conversation'), { target: { value: '9' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send to chat' }))
  await screen.findByRole('alert')
  fireEvent.click(screen.getByRole('button', { name: 'Send to chat' }))
  await screen.findByText('Sent to chat.')
  const sends = calls.filter((c) => c.path.endsWith('/send'))
  expect(sends).toHaveLength(2)
  expect(sends[0].body).toEqual(sends[1].body)
})

test('renders text as text and aborts preview when it closes', async () => {
  fakeFetch({
    ...sources,
    [`GET ${base}/files/7/items`]: { body: { items: [item('a', 'Plan', 'doc')], next: '' } },
    [`GET ${base}/conversations`]: { body: { conversations: [] } },
  })
  const fallback = globalThis.fetch
  let signal: AbortSignal | null | undefined
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).endsWith('/items/a/content')) {
      signal = init?.signal
      return Promise.resolve(
        new Response('<img src=x onerror=alert(1)>', { headers: { 'Content-Type': 'text/plain' } }),
      )
    }
    return fallback(input, init)
  })
  render(<FilesPage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Plan' }))
  expect(await screen.findByText('<img src=x onerror=alert(1)>')).toBeTruthy()
  expect(document.querySelector('.files-preview img')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Close preview' }))
  expect(signal?.aborted).toBe(true)
})
