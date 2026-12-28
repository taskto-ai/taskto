// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { parseRoute, usePath } from '../router'
import { type Call, fakeFetch } from '../test/fakes'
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
function RoutedFiles() {
  const path = usePath()
  return <FilesPage workspace={1} item={parseRoute(path)?.item} />
}
const openSource = async (name: string) => {
  window.history.replaceState(null, '', '/w/1/files')
  render(<RoutedFiles />)
  fireEvent.click(await screen.findByRole('link', { name }))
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

type Answer = { status?: number; body?: unknown }
const byBody = (answers: Record<string, Answer | (() => Answer)>) => (call: Call) => {
  const answer = answers[JSON.stringify(call.body)]
  if (answer === undefined) return { status: 404, body: { error: 'not found' } }
  return typeof answer === 'function' ? answer() : answer
}

test('points a disconnected member to Connections settings', async () => {
  fakeFetch({
    ...sources,
    [`POST ${base}/files/7/items`]: { status: 404, body: { code: 'files_not_connected', error: 'not found' } },
  })
  await openSource('Drive')
  expect((await screen.findByRole('link', { name: 'Connect Google Drive' })).getAttribute('href')).toBe(
    '/w/1/settings/connections',
  )
})

test('browses folders, pages and searches, and sends a reference with the same request ID on retry', async () => {
  let attempts = 0
  let pageAttempts = 0
  let sent!: (answer: { status: number; body: object }) => void
  const pendingSend = new Promise<{ status: number; body: object }>((resolve) => {
    sent = resolve
  })
  const calls = fakeFetch({
    ...sources,
    [`POST ${base}/files/7/items`]: byBody({
      '{"folder":"root"}': { body: { items: [item('folder', 'Projects', 'folder')], next: '' } },
      '{"folder":"folder"}': { body: { items: [item('a', 'Plan', 'doc')], next: 'next' } },
      '{"folder":"folder","page":"next"}': () =>
        ++pageAttempts === 1
          ? { status: 503, body: { error: 'page unavailable' } }
          : { body: { items: [item('b', 'Notes', 'doc')], next: '' } },
    }),
    [`POST ${base}/files/7/items/search`]: byBody({
      '{"q":"plan"}': { body: { items: [item('a', 'Plan', 'doc')], next: '' } },
    }),
    [`POST ${base}/files/7/items/a/content`]: { body: {} },
    [`GET ${base}/conversations`]: {
      body: {
        conversations: [
          { id: 9, title: 'Work', role: 'owner' },
          { id: 11, title: 'Personal', role: 'owner' },
          { id: 10, title: 'Shared with me', role: 'viewer' },
        ],
      },
    },
    [`POST ${base}/files/7/items/a/send`]: () =>
      ++attempts === 1 ? { status: 503, body: { error: 'unavailable' } } : pendingSend,
  })
  await openSource('Drive')
  const projects = await screen.findByRole('button', { name: 'Projects' })
  fireEvent.click(screen.getByRole('button', { name: 'My Drive' }))
  expect(screen.getByRole('button', { name: 'Projects' })).toBe(projects)
  fireEvent.click(projects)
  expect(await screen.findByRole('button', { name: 'Plan' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
  await screen.findByRole('alert')
  expect(screen.getByRole('button', { name: 'Plan' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
  expect(await screen.findByRole('button', { name: 'Notes' })).toBeTruthy()
  expect(pageAttempts).toBe(2)
  fireEvent.change(screen.getByLabelText('Search files'), { target: { value: 'plan' } })
  fireEvent.click(screen.getByRole('button', { name: 'Search files' }))
  await waitFor(() =>
    expect(
      calls.some((c) => c.method === 'POST' && c.path.endsWith('/search') && (c.body as { q?: string }).q === 'plan'),
    ).toBe(true),
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Plan' }))
  await screen.findByRole('option', { name: 'Work' })
  expect(screen.queryByRole('option', { name: 'My files' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Conversation'), { target: { value: '9' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send to a conversation' }))
  await screen.findByRole('alert')
  fireEvent.click(screen.getByRole('button', { name: 'Send to a conversation' }))
  await waitFor(() => expect(attempts).toBe(2))
  expect((screen.getByLabelText('Conversation') as HTMLSelectElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Close preview' }) as HTMLButtonElement).disabled).toBe(true)
  await act(async () => sent({ status: 202, body: {} }))
  expect((await screen.findByRole('link', { name: 'Open the conversation' })).getAttribute('href')).toBe(
    '/w/1/conversations/9',
  )
  const sends = calls.filter((c) => c.path.endsWith('/send'))
  expect(sends).toHaveLength(2)
  expect(sends[0].body).toEqual(sends[1].body)
  const reads = calls.filter((c) => c.path.includes('/files/7/items'))
  expect(reads.filter((c) => c.method === 'GET')).toEqual([])
  expect(reads.find((c) => c.path.endsWith('/a/content'))?.body).toEqual({})
})

test('renders text as text and aborts preview when it closes', async () => {
  fakeFetch({
    ...sources,
    [`POST ${base}/files/7/items`]: { body: { items: [item('a', 'Plan', 'doc')], next: '' } },
    [`GET ${base}/conversations`]: { body: { conversations: [] } },
  })
  const fallback = globalThis.fetch
  let signal: AbortSignal | null | undefined
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).endsWith('/items/a/content')) {
      expect(init?.method).toBe('POST')
      signal = init?.signal
      return Promise.resolve(
        new Response('<img src=x onerror=alert(1)>', { headers: { 'Content-Type': 'text/plain' } }),
      )
    }
    return fallback(input, init)
  })
  await openSource('Drive')
  fireEvent.click(await screen.findByRole('button', { name: 'Plan' }))
  expect(await screen.findByText('<img src=x onerror=alert(1)>')).toBeTruthy()
  expect(document.querySelector('.files-preview img')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Close preview' }))
  expect(signal?.aborted).toBe(true)
})

test('browses OneDrive and searches within a SharePoint library', async () => {
  const calls = fakeFetch({
    ...sources,
    [`GET ${base}/spaces/2/integrations`]: {
      body: {
        integrations: [
          { id: 7, display_name: 'Microsoft', provider: 'microsoft_files', kind: 'files', status: 'active' },
        ],
      },
    },
    [`POST ${base}/files/7/items`]: byBody({
      '{"folder":""}': {
        body: { items: [item('my-files', 'My files', 'folder'), item('sites', 'Sites', 'folder')], next: '' },
      },
      '{"folder":"my-files"}': { body: { items: [item('own', 'OneDrive plan', 'doc')], next: '' } },
      '{"folder":"sites"}': { body: { items: [item('drive:YWJj', 'Library', 'folder')], next: '' } },
      '{"folder":"drive:YWJj"}': { body: { items: [], next: '' } },
    }),
    [`POST ${base}/files/7/items/search`]: byBody({
      '{"q":"plan","scope":"drive:YWJj"}': { body: { items: [item('result', 'Plan', 'doc')], next: '' } },
    }),
  })
  await openSource('Microsoft')
  fireEvent.click(await screen.findByRole('button', { name: 'OneDrive' }))
  expect(await screen.findByRole('button', { name: 'OneDrive plan' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Microsoft Files' }))
  fireEvent.click(await screen.findByRole('button', { name: 'SharePoint libraries' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Library' }))
  fireEvent.change(screen.getByLabelText('Search files'), { target: { value: 'plan' } })
  fireEvent.click(screen.getByRole('button', { name: 'Search files' }))
  expect(await screen.findByRole('button', { name: 'Plan' })).toBeTruthy()
  expect(
    calls.some((c) => c.path.endsWith('/search') && JSON.stringify(c.body) === '{"q":"plan","scope":"drive:YWJj"}'),
  ).toBe(true)
})

test('My Files keeps connected sources and restores a provider folder from its address', async () => {
  fakeFetch({
    [`GET ${base}/spaces`]: { body: { spaces: [{ id: 2, kind: 'shared', name: 'Team', access: 'read' }] } },
    [`GET ${base}/spaces/2/integrations`]: {
      body: { integrations: [{ id: 7, display_name: 'Drive', kind: 'files', status: 'active' }] },
    },
    [`POST ${base}/files/7/items`]: byBody({
      '{"folder":"root"}': { body: { items: [item('folder', 'Projects', 'folder')], next: '' } },
      '{"folder":"folder"}': { body: { items: [item('a', 'Plan', 'doc')], next: '' } },
    }),
  })
  window.history.replaceState(null, '', '/w/1/files')
  const view = render(<RoutedFiles />)
  expect(await screen.findByRole('heading', { name: 'My files' })).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Team' })).toBeNull()
  fireEvent.click(await screen.findByRole('link', { name: 'Drive' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Projects' }))
  await screen.findByRole('button', { name: 'Plan' })
  const folderPath = window.location.pathname
  view.unmount()
  render(<FilesPage workspace={1} item={parseRoute(folderPath)?.item} />)
  expect(await screen.findByRole('button', { name: 'Plan' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Projects' })).toBeTruthy()
})

test('sending a file to a new conversation starts it with the person’s defaults', async () => {
  const calls = fakeFetch({
    ...sources,
    [`POST ${base}/files/7/items`]: { body: { items: [item('a', 'Plan', 'doc')], next: '' } },
    [`POST ${base}/files/7/items/a/content`]: { body: {} },
    [`GET ${base}/conversations`]: { body: { conversations: [] } },
    [`POST ${base}/conversations`]: { status: 201, body: { id: 12 } },
    [`POST ${base}/files/7/items/a/send`]: { status: 202, body: {} },
  })
  await openSource('Drive')
  fireEvent.click(await screen.findByRole('button', { name: 'Plan' }))
  await screen.findByLabelText('Conversation')
  fireEvent.change(screen.getByLabelText('Conversation'), { target: { value: 'new' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send to a conversation' }))
  await screen.findByRole('link', { name: 'Open the conversation' })
  expect(calls.find((c) => c.method === 'POST' && c.path === `${base}/conversations`)?.body).toEqual({
    defaults: 'all',
  })
})
