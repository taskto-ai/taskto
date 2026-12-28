// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { EXPECTED_USER_HEADER } from '../api'
import { MAX_PREVIEW_BYTES } from '../knowledge/preview/bytes'
import { beginSession, endSession, resetSession } from '../session'
import { ChatTranscript } from './ChatTranscript'
import type { ChatMessage, ToolUse } from './transcript'

const penguin = readFileSync(join(__dirname, '../../e2e/testdata/penguin.svg'), 'utf8')
const PNG = Uint8Array.from(
  atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/iZk9HQAAAABJRU5ErkJggg=='),
  (c) => c.charCodeAt(0),
)
const commit = 'c'.repeat(40)
const version = 'd'.repeat(40)
const docs = '/api/workspaces/1/spaces/1/docs'
const at = (path: string) => `${docs}/${path}?raw=true&at=${commit}&version=${version}`
const now = (path: string) => `${docs}/${path}?raw=true&version=${version}`
const saved = (path: string) => ({ space: 1, path, outcome: 'saved' as const, commit, version })

type Served = { status?: number; body?: BodyInit; headers?: Record<string, string> }
let served: Record<string, Served>
let asked: { path: string; user: string | null }[]
let near: ((entries: { isIntersecting: boolean }[]) => void)[]

const paths = () => asked.map((a) => a.path)
const images = () => [...document.querySelectorAll('img')]
const drawAll = () => {
  for (const img of images()) fireEvent.load(img)
}

beforeEach(() => {
  served = {}
  asked = []
  near = []
  beginSession(7)
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input)
      if (path.endsWith('/spaces')) return Response.json({ spaces: [] })
      asked.push({ path, user: new Headers(init?.headers).get(EXPECTED_USER_HEADER) })
      const { status = 200, body, headers } = served[path] ?? { status: 404 }
      return status === 200
        ? new Response(body, { headers })
        : Response.json({ error: 'no', code: 'doc_not_found' }, { status })
    }),
  )
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:checked'), revokeObjectURL: vi.fn() }))
})

afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

const reply = (key: string, text: string, changes: unknown[] = []): ChatMessage => ({
  key,
  role: 'assistant',
  text,
  tools: changes.length
    ? [{ id: key, name: 'cli_turn', files: [{ changes, skipped: [], leftOut: [], more: 0 }] } as unknown as ToolUse]
    : [],
})

const chat = (...messages: ChatMessage[]) =>
  render(
    <ChatTranscript
      workspace={1}
      messages={messages}
      people={[]}
      started
      running={false}
      truncated={false}
      apps={new Set()}
      onLoadEarlier={() => {}}
      loadingEarlier={false}
      earlierError={null}
      base="/api/workspaces/1/conversations/7"
      onSent={() => {}}
    />,
  )

const group = () => screen.queryByRole('region', { name: 'Pictures saved in this reply' })

test('a saved SVG is drawn above the closed list, from the turn’s version and with the reader’s own account', async () => {
  served[at('art/penguin.svg')] = { body: penguin }
  const { container } = chat(reply('a', 'Done.', [saved('art/penguin.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  expect(screen.getByText('Loading a picture')).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Open penguin.svg in Files & Docs' })).toBeNull()
  drawAll()
  expect(screen.getByRole('img', { name: 'Picture penguin.svg' }).getAttribute('src')).toMatch(/^data:image\/svg\+xml/)
  expect(screen.getByRole('link', { name: 'Open penguin.svg in Files & Docs' }).getAttribute('href')).toBe(
    `/w/1/knowledge/${encodeURIComponent('1:art/penguin.svg')}`,
  )
  expect(asked).toEqual([{ path: at('art/penguin.svg'), user: '7' }])
  const list = container.querySelector('details.ui-chat-changes, .ui-chat-changes details')
  expect(list?.contains(images()[0])).toBe(false)
  expect((group() as HTMLElement).compareDocumentPosition(list as Node) & 4).toBe(4)
})

test('a checked PNG is drawn from its bytes, and bytes that are no picture never reach an image', async () => {
  served[at('a.png')] = { body: PNG }
  served[at('b.png')] = { body: '<html>not a picture</html>' }
  served[at('c.svg')] = { body: '<svg' }
  chat(reply('a', '', [saved('a.png'), saved('b.png'), saved('c.svg')]))
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-picture')).toHaveLength(1))
  await waitFor(() => expect(images().map((i) => i.getAttribute('src'))).toEqual(['blob:checked']))
  expect(URL.createObjectURL).toHaveBeenCalledTimes(1)
})

test('after a rewrite of the history the same version is asked for without its commit, once', async () => {
  served[now('a.svg')] = { body: penguin }
  chat(reply('a', '', [saved('a.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  expect(paths()).toEqual([at('a.svg'), now('a.svg')])
})

test.each([
  ['no access or no file', 404, undefined, 2],
  ['another version now', 404, 409, 2],
  ['bytes no longer kept', 410, undefined, 1],
])('%s: no picture, no name outside the closed list and no error', async (_, first, second, requests) => {
  served[at('secret.svg')] = { status: first }
  if (second) served[now('secret.svg')] = { status: second }
  chat(reply('a', '', [saved('secret.svg')]))
  expect(screen.getByText('Loading a picture')).toBeTruthy()
  expect(group()?.textContent).not.toContain('secret')
  await waitFor(() => expect(group()).toBeNull())
  expect(asked).toHaveLength(requests)
  expect(images()).toHaveLength(0)
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.getAllByText('secret.svg')).toHaveLength(1)
})

test('a picture over the limit is not read, and one the browser can’t decode goes away', async () => {
  served[at('big.png')] = { body: PNG, headers: { 'Content-Length': String(MAX_PREVIEW_BYTES + 1) } }
  served[at('odd.png')] = { body: PNG }
  chat(reply('a', '', [saved('big.png'), saved('odd.png')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-picture')).toHaveLength(1))
  fireEvent.error(images()[0])
  expect(group()).toBeNull()
})

test('four pictures are shown and the others are fetched only after "show more"', async () => {
  const names = Array.from({ length: 6 }, (_, i) => `${i}.svg`)
  for (const name of names) served[at(name)] = { body: penguin }
  chat(reply('a', '', names.map(saved)))
  await waitFor(() => expect(images()).toHaveLength(4))
  expect(paths()).toEqual(names.slice(0, 4).map(at))
  const more = screen.getByRole('button', { name: 'Show 2 more pictures' })
  expect(more.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(more)
  await waitFor(() => expect(images()).toHaveLength(6))
  expect(paths()).toEqual(names.map(at))
  fireEvent.click(screen.getByRole('button', { name: 'Show fewer pictures' }))
  expect(images()).toHaveLength(4)
})

test('a picture far from the screen is not fetched until it comes near', async () => {
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(callback: (entries: { isIntersecting: boolean }[]) => void) {
        near.push(callback)
      }
      observe() {}
      disconnect() {}
    },
  )
  served[at('a.svg')] = { body: penguin }
  chat(reply('a', '', [saved('a.svg')]))
  act(() => near[0]([{ isIntersecting: false }]))
  await act(async () => {})
  expect(asked).toEqual([])
  act(() => near[0]([{ isIntersecting: true }]))
  await waitFor(() => expect(images()).toHaveLength(1))
})

test('someone who receives no version sees the list alone and asks for nothing', async () => {
  chat(reply('a', '', [{ space: 1, path: 'a.svg', outcome: 'saved' }]))
  await act(async () => {})
  expect(group()).toBeNull()
  expect(asked).toEqual([])
})

test('an image in the reply that names a saved file is drawn in its place, once', async () => {
  served[at('art/penguin.svg')] = { body: penguin }
  chat(reply('a', 'Here: ![A happy penguin](penguin.svg)'), reply('b', 'Saved.', [saved('art/penguin.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  drawAll()
  const image = screen.getByRole('img', { name: 'A happy penguin' })
  expect(image.closest('.ui-chat-markdown')).toBeTruthy()
  expect(group()).toBeNull()
  expect(paths()).toEqual([at('art/penguin.svg')])
})

test('an image that can’t be shown stays the text it was', async () => {
  chat(reply('a', '![A happy penguin](penguin.svg)', [saved('penguin.svg')]))
  await waitFor(() => expect(screen.getByText('A happy penguin')).toBeTruthy())
  expect(images()).toHaveLength(0)
  expect(group()).toBeNull()
})

test('an image on another site stays a link, and one inside a link stays text', async () => {
  served[at('penguin.svg')] = { body: penguin }
  const text = '![Theirs](https://example.com/penguin.svg) [![Ours](penguin.svg)](https://example.com/)'
  chat(reply('a', text, [saved('penguin.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  expect(screen.getByRole('link', { name: 'Theirs' }).getAttribute('href')).toBe('https://example.com/penguin.svg')
  expect(images()[0].closest('.ui-chat-markdown')).toBeNull()
  expect(paths()).toEqual([at('penguin.svg')])
})

test('signing out takes the picture away', async () => {
  served[at('a.svg')] = { body: penguin }
  chat(reply('a', '', [saved('a.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  act(() => endSession())
  expect(images()).toHaveLength(0)
})

test('with reduced motion an animated drawing is drawn still', async () => {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query === '(prefers-reduced-motion: reduce)',
    addEventListener() {},
    removeEventListener() {},
  }))
  served[at('a.svg')] = {
    body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"><rect width="9" height="9"><animate attributeName="x" to="9" dur="1s"/></rect></svg>',
  }
  chat(reply('a', '', [saved('a.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  const drawn = atob((images()[0].getAttribute('src') ?? '').split(',')[1])
  expect(drawn).not.toContain('<animate')
  expect(drawn).toContain('animation:none!important')
})
