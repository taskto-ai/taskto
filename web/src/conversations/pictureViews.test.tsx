// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { EXPECTED_USER_HEADER } from '../api'
import { MAX_PREVIEW_BYTES } from '../knowledge/preview/bytes'
import { beginSession, endSession, resetSession } from '../session'
import { toggle } from '../test/disclosure'
import { ChatTranscript } from './ChatTranscript'
import type { ChatMessage, ToolUse } from './transcript'

const penguin = readFileSync(join(__dirname, '../../e2e/testdata/penguin.svg'), 'utf8')
const fromBase64 = (data: string) => Uint8Array.from(atob(data), (c) => c.charCodeAt(0))
const PNG = fromBase64(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/iZk9HQAAAABJRU5ErkJggg==',
)
const MOVING_GIF = fromBase64(
  'R0lGODlhMAAgAPAAAP8AAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAAMAAgAAACJoSPqcvtD6OctNqLs968+w+G4kiW5omm6sq27gvH8kzX9o3n+l0AACH5BAAKAAAALAAAAAAwACAAgAAA/wAAAAImhI+py+0Po5y02ouz3rz7D4biSJbmiabqyrbuC8fyTNf2jef6XQAAOw==',
)
const MOVING_WEBP = fromBase64(
  'UklGRoQAAABXRUJQVlA4WAoAAAACAAAALwAAHwAAQU5JTQYAAAD/////AABBTk1GKAAAAAAAAAAAAC8AAB8AAGQAAAJWUDhMDwAAAC8vwAcABxD9j/4HIqL/AQBBTk1GKAAAAAAAAAAAAC8AAB8AAGQAAABWUDhMDwAAAC8vwAcABxDR//4HIqL/AQA=',
)
const commit = 'c'.repeat(40)
const version = 'd'.repeat(40)
const docs = '/api/workspaces/1/spaces/1/docs'
const at = (path: string) => `${docs}/${path}?raw=true&at=${commit}&version=${version}`
const now = (path: string) => `${docs}/${path}?raw=true&version=${version}`
const saved = (path: string) => ({ space: 1, path, outcome: 'saved' as const, commit, version })

type Served = { wait?: Promise<void>; status?: number; body?: BodyInit; headers?: Record<string, string> }
let served: Record<string, Served>
let asked: { path: string; user: string | null }[]
let signals: (AbortSignal | null | undefined)[]
let made: Blob[]
let watched: { tell: (near: boolean) => void; on: boolean }[]

const paths = () => asked.map((a) => a.path)
const images = () => [...document.querySelectorAll('img')]
const drawAll = () => {
  for (const img of images()) fireEvent.load(img)
}

beforeEach(() => {
  served = {}
  asked = []
  signals = []
  made = []
  watched = []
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
      signals.push(init?.signal)
      const { wait, status = 200, body, headers } = served[path] ?? { status: 404 }
      await wait
      return status === 200
        ? new Response(body, { headers })
        : Response.json({ error: 'no', code: 'doc_not_found' }, { status })
    }),
  )
  vi.stubGlobal(
    'URL',
    Object.assign(URL, {
      createObjectURL: vi.fn((file: Blob) => `blob:${made.push(file)}`),
      revokeObjectURL: vi.fn(),
    }),
  )
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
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

const transcript = (...messages: ChatMessage[]) => (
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
  />
)

const chat = (...messages: ChatMessage[]) => render(transcript(...messages))

function watchTheScreen() {
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      seen: (typeof watched)[number]
      constructor(callback: (entries: { isIntersecting: boolean }[]) => void) {
        this.seen = { on: true, tell: (isIntersecting) => callback([{ isIntersecting }]) }
        watched.push(this.seen)
      }
      observe() {}
      disconnect() {
        this.seen.on = false
      }
    },
  )
}

const move = (near: boolean) =>
  act(async () => {
    for (const one of watched.filter((w) => w.on)) one.tell(near)
  })

const revoked = () => vi.mocked(URL.revokeObjectURL).mock.calls.flat()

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
  const list = container.querySelector('.ui-chat-files')
  expect(list).not.toBeNull()
  expect(list?.contains(images()[0])).toBe(false)
  expect((group() as HTMLElement).compareDocumentPosition(list as Node) & 4).toBe(4)
})

test('a checked PNG is drawn from its bytes, and bytes that are no picture never reach an image', async () => {
  served[at('a.png')] = { body: PNG }
  served[at('b.png')] = { body: '<html>not a picture</html>' }
  served[at('c.svg')] = { body: '<svg' }
  chat(reply('a', '', [saved('a.png'), saved('b.png'), saved('c.svg')]))
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-picture')).toHaveLength(1))
  await waitFor(() => expect(images().map((i) => i.getAttribute('src'))).toEqual(['blob:1']))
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
  expect(screen.queryByText('secret.svg')).toBeNull()
  toggle(document.querySelector('.ui-chat-files'))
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
  watchTheScreen()
  served[at('a.svg')] = { body: penguin }
  chat(reply('a', '', [saved('a.svg')]))
  await move(false)
  await act(async () => {})
  expect(asked).toEqual([])
  await move(true)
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

test('an image on another site waits for a click, and one inside a link stays text', async () => {
  served[at('penguin.svg')] = { body: penguin }
  const text = '![Theirs](https://example.com/penguin.svg) [![Ours](penguin.svg)](https://example.com/)'
  chat(reply('a', text, [saved('penguin.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  expect(screen.getByRole('button', { name: /example\.com/ })).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Theirs' })).toBeNull()
  expect(images()[0].closest('.ui-chat-markdown')).toBeNull()
  expect(paths()).toEqual([at('penguin.svg')])
})

test('a link alone on a line of what a person wrote offers a card, and nothing is asked before the click', () => {
  chat({ ...reply('a', 'Look:\nhttps://example.com/goose\nand https://example.net/x too'), role: 'user' })
  const buttons = screen.getAllByRole('button', { name: /example\./ })
  expect(buttons).toHaveLength(1)
  expect(buttons[0].textContent).toContain('example.com')
  expect(paths()).toEqual([])
  fireEvent.click(buttons[0])
  expect(paths()).toEqual([`/api/workspaces/1/link-preview?url=${encodeURIComponent('https://example.com/goose')}`])
})

test('signing out takes the picture away', async () => {
  served[at('a.svg')] = { body: penguin }
  chat(reply('a', '', [saved('a.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  act(() => endSession())
  expect(images()).toHaveLength(0)
})

function reduceMotion(startsReduced: boolean) {
  let reduced = startsReduced
  const listeners = new Set<() => void>()
  vi.stubGlobal('matchMedia', (query: string) => ({
    get matches() {
      return reduced && query === '(prefers-reduced-motion: reduce)'
    },
    addEventListener: (_: string, listener: () => void) => listeners.add(listener),
    removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
  }))
  return (next: boolean) =>
    act(async () => {
      reduced = next
      for (const listener of [...listeners]) listener()
    })
}

test('with reduced motion an animated drawing is drawn still', async () => {
  reduceMotion(true)
  served[at('a.svg')] = {
    body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"><rect style="animation:fade 1s infinite!important" width="9" height="9"><animate attributeName="x" to="9" dur="1s"/></rect></svg>',
  }
  chat(reply('a', '', [saved('a.svg')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  const drawn = atob((images()[0].getAttribute('src') ?? '').split(',')[1])
  expect(drawn).toContain('<rect')
  expect(drawn).not.toMatch(/anima/)
})

test('a GIF and a WebP play, and follow the reduced motion setting from one download', async () => {
  const setReduced = reduceMotion(false)
  vi.stubGlobal(
    'createImageBitmap',
    vi.fn(async () => ({ width: 48, height: 32, close() {} })),
  )
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
    drawImage() {},
  } as unknown as RenderingContext)
  vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation((done) =>
    done(new Blob(['first frame'], { type: 'image/png' })),
  )
  served[at('a.gif')] = { body: MOVING_GIF }
  served[at('b.webp')] = { body: MOVING_WEBP }
  chat(reply('a', '', [saved('a.gif'), saved('b.webp')]))
  await waitFor(() => expect(images()).toHaveLength(2))
  expect(made.map((file) => file.type).sort()).toEqual(['image/gif', 'image/webp'])
  await setReduced(true)
  await waitFor(() => expect(images()).toHaveLength(2))
  expect(made.slice(2).map((file) => file.type)).toEqual(['image/png', 'image/png'])
  expect(revoked().sort()).toEqual(['blob:1', 'blob:2'])
  expect(asked).toHaveLength(2)
})

test('a read is cancelled when its picture leaves the screen, and its late answer makes no image', async () => {
  watchTheScreen()
  let answer = () => {}
  const wait = new Promise<void>((resolve) => {
    answer = resolve
  })
  served[at('a.png')] = { body: PNG, wait }
  chat(reply('a', '', [saved('a.png')]))
  await move(true)
  expect(signals.map((signal) => signal?.aborted)).toEqual([false])
  await move(false)
  expect(signals.map((signal) => signal?.aborted)).toEqual([true])
  await act(async () => {
    answer()
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(made).toEqual([])
  expect(document.querySelectorAll('.ui-chat-picture')).toHaveLength(1)
  await move(true)
  await waitFor(() => expect(images()).toHaveLength(1))
  expect(asked).toHaveLength(2)
})

test('a first frame that is ready after its picture left the screen makes no image', async () => {
  watchTheScreen()
  reduceMotion(true)
  let decoded = (_: unknown) => {}
  const decode = vi.fn(
    () =>
      new Promise((resolve) => {
        decoded = resolve
      }),
  )
  vi.stubGlobal('createImageBitmap', decode)
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
    drawImage() {},
  } as unknown as RenderingContext)
  const encode = vi
    .spyOn(HTMLCanvasElement.prototype, 'toBlob')
    .mockImplementation((done) => done(new Blob(['first frame'], { type: 'image/png' })))
  served[at('a.gif')] = { body: MOVING_GIF }
  chat(reply('a', '', [saved('a.gif')]))
  await move(true)
  await waitFor(() => expect(decode).toHaveBeenCalledTimes(1))
  await move(false)
  await act(async () => {
    decoded({ width: 48, height: 32, close() {} })
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(encode).toHaveBeenCalledTimes(1)
  expect(made).toEqual([])
})

test('a picture far away lets its bytes go, keeps its frame and link, and is drawn again when it comes back', async () => {
  watchTheScreen()
  served[at('a.png')] = { body: PNG }
  chat(reply('a', '', [saved('a.png')]))
  await move(true)
  await waitFor(() => expect(images()).toHaveLength(1))
  drawAll()
  expect(revoked()).toEqual([])
  await move(false)
  expect(revoked()).toEqual(['blob:1'])
  expect(images()).toHaveLength(0)
  expect(document.querySelectorAll('.ui-chat-picture-box')).toHaveLength(1)
  expect(screen.getByRole('link', { name: 'Open a.png in Files & Docs' })).toBeTruthy()
  await move(true)
  await waitFor(() => expect(images().map((i) => i.getAttribute('src'))).toEqual(['blob:2']))
  expect(images()[0].hidden).toBe(true)
  drawAll()
  expect(images()[0].hidden).toBe(false)
})

test('one version shown twice is read and checked once, and let go when nobody shows it', async () => {
  served[at('a.png')] = { body: PNG }
  const both = reply('a', '![one](a.png) and ![two](a.png)', [saved('a.png')])
  const { rerender, unmount } = chat(both)
  await waitFor(() => expect(images().map((i) => i.getAttribute('src'))).toEqual(['blob:1', 'blob:1']))
  expect(asked).toHaveLength(1)
  rerender(transcript({ ...both, text: '![one](a.png)' }))
  await act(async () => {})
  expect(images()).toHaveLength(1)
  expect(revoked()).toEqual([])
  unmount()
  await act(async () => {})
  expect(revoked()).toEqual(['blob:1'])
})

test('pictures that move to the reply being written are not read again, before they are told to be near', async () => {
  watchTheScreen()
  served[at('a.png')] = { body: PNG }
  const tool = reply('a', '', [saved('a.png')])
  const { rerender } = chat(tool)
  await move(true)
  await waitFor(() => expect(images()).toHaveLength(1))
  rerender(transcript(tool, reply('b', 'Here it is.')))
  await act(async () => {})
  expect(images().map((i) => i.getAttribute('src'))).toEqual(['blob:1'])
  expect(asked).toHaveLength(1)
  expect(revoked()).toEqual([])
})

test('signing out lets a picture’s bytes go', async () => {
  served[at('a.png')] = { body: PNG }
  chat(reply('a', '', [saved('a.png')]))
  await waitFor(() => expect(images()).toHaveLength(1))
  act(() => endSession())
  expect(revoked()).toEqual(['blob:1'])
})

test('pictures that all fail after "show more" leave nothing, and only those that can be shown are counted', async () => {
  const names = Array.from({ length: 6 }, (_, i) => `${i}.png`)
  served[at('5.png')] = { body: PNG }
  chat(reply('a', '', names.map(saved)))
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-picture')).toHaveLength(0))
  expect(asked).toHaveLength(8)
  fireEvent.click(screen.getByRole('button', { name: 'Show 2 more pictures' }))
  await waitFor(() => expect(images()).toHaveLength(1))
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-picture')).toHaveLength(1))
  expect(screen.queryByRole('button', { name: /pictures$/ })).toBeNull()
  fireEvent.error(images()[0])
  expect(group() === null).toBe(true)
})
