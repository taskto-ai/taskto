// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ApiError } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { AppView } from './AppView'
import { type AppTransport, httpTransport } from './transport'

let visibility: DocumentVisibilityState = 'visible'

beforeEach(() => {
  visibility = 'visible'
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility })
  vi.useFakeTimers()
  beginSession(1)
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
  resetSession()
})

const surface = 'app-1'

const values = (value: unknown) => ({
  version: 'v0.9',
  updateDataModel: { surfaceId: surface, path: '/_sources', value },
})

const opening = (sources?: unknown) => [
  { version: 'v0.9', createSurface: { catalogId: 'https://taskto.ai/catalogs/apps/v1.json', surfaceId: surface } },
  {
    version: 'v0.9',
    updateComponents: {
      surfaceId: surface,
      components: [
        { id: 'root', component: 'Column', children: ['used'] },
        { id: 'used', component: 'Stat', label: 'Used', value: { path: '/_sources/usage/used_mb' } },
      ],
    },
  },
  {
    version: 'v0.9',
    updateDataModel: { surfaceId: surface, path: '/', value: sources === undefined ? {} : { _sources: sources } },
  },
]

function transport(
  first: unknown,
  poll: () => Promise<unknown[]>,
): AppTransport & { sources: ReturnType<typeof vi.fn> } {
  const sources = vi.fn(poll)
  return { load: async () => opening(first), act: async () => [], sources }
}

const show = (t: AppTransport) => render(<AppView surfaceId={surface} label="Storage" transport={t} />)

const settle = () => act(() => vi.advanceTimersByTimeAsync(0))
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const used = () => document.querySelector('.ui-stat-value')?.textContent

test('an open app asks for its data source values every minute while it is visible, and shows the new ones', async () => {
  let n = 1
  const t = transport({ usage: { used_mb: 1 } }, async () => [values({ usage: { used_mb: ++n } })])
  show(t)
  await settle()
  expect(used()).toBe('1')
  expect(t.sources).not.toHaveBeenCalled()
  await pass(59_000)
  expect(t.sources).not.toHaveBeenCalled()
  await pass(1_000)
  expect(t.sources).toHaveBeenCalledTimes(1)
  expect(used()).toBe('2')
  await pass(60_000)
  expect(t.sources).toHaveBeenCalledTimes(2)
  expect(used()).toBe('3')
})

test('a hidden page asks for nothing, and asks at once when it is shown again', async () => {
  const t = transport({ usage: { used_mb: 1 } }, async () => [values({ usage: { used_mb: 9 } })])
  show(t)
  await settle()
  visibility = 'hidden'
  document.dispatchEvent(new Event('visibilitychange'))
  await pass(300_000)
  expect(t.sources).not.toHaveBeenCalled()
  expect(used()).toBe('1')
  visibility = 'visible'
  document.dispatchEvent(new Event('visibilitychange'))
  await settle()
  expect(t.sources).toHaveBeenCalledTimes(1)
  expect(used()).toBe('9')
})

test('a slot the server says is unavailable draws as unavailable, never as zero', async () => {
  const t = transport({ usage: { _unavailable: true } }, async () => [values({ usage: { _unavailable: true } })])
  show(t)
  await settle()
  const dash = screen.getByRole('img', { name: 'Not available' })
  expect(dash.textContent).toBe('—')
  expect(used()).not.toContain('0')
})

test('a value the server sent as zero is shown as zero, and only a missing one is a dash', async () => {
  const t = transport({ usage: { used_mb: 0 } }, async () => [])
  show(t)
  await settle()
  expect(used()).toBe('0')
  expect(screen.queryByRole('img', { name: 'Not available' })).toBeNull()
})

test('a revocation seen by a refresh replaces the old values, which are never kept', async () => {
  const t = transport({ usage: { used_mb: 7 } }, async () => [values({ usage: { _unavailable: true } })])
  show(t)
  await settle()
  expect(used()).toBe('7')
  await pass(60_000)
  expect(screen.getByRole('img', { name: 'Not available' })).toBeTruthy()
  expect(document.body.textContent).not.toContain('7')
})

test('a refresh the server refuses leaves no stale value on the screen', async () => {
  const t = transport({ usage: { used_mb: 7 } }, async () => {
    throw new ApiError(403, 'no', { code: 'app_forbidden' })
  })
  show(t)
  await settle()
  await pass(60_000)
  expect(screen.getByRole('img', { name: 'Not available' })).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a refresh that fails on the network keeps the last values and says nothing', async () => {
  const t = transport({ usage: { used_mb: 7 } }, async () => {
    throw new TypeError('offline')
  })
  show(t)
  await settle()
  await pass(60_000)
  expect(t.sources).toHaveBeenCalledTimes(1)
  expect(used()).toBe('7')
  expect(screen.queryByRole('alert')).toBeNull()
})

test('requests never pile up: one still waiting holds the next ones back', async () => {
  let release: (m: unknown[]) => void = () => {}
  const t = transport({ usage: { used_mb: 1 } }, () => new Promise<unknown[]>((r) => (release = r)))
  show(t)
  await settle()
  await pass(180_000)
  expect(t.sources).toHaveBeenCalledTimes(1)
  release([values({ usage: { used_mb: 4 } })])
  await settle()
  expect(used()).toBe('4')
  await pass(60_000)
  expect(t.sources).toHaveBeenCalledTimes(2)
})

test('an app that is closed stops asking, on the clock and when the page is shown again', async () => {
  const t = transport({ usage: { used_mb: 1 } }, async () => [values({ usage: { used_mb: 5 } })])
  const view = show(t)
  await settle()
  await pass(60_000)
  expect(t.sources).toHaveBeenCalledTimes(1)
  view.unmount()
  await pass(600_000)
  document.dispatchEvent(new Event('visibilitychange'))
  await settle()
  expect(t.sources).toHaveBeenCalledTimes(1)
})

test('a surface that is drawn again starts one clock, not two', async () => {
  const t = transport({ usage: { used_mb: 1 } }, async () => [values({ usage: { used_mb: 5 } })])
  const view = show(t)
  await settle()
  view.rerender(<AppView surfaceId={surface} label="Storage" transport={t} reloadKey={1} />)
  await settle()
  await pass(60_000)
  expect(t.sources).toHaveBeenCalledTimes(1)
})

test('an answer that arrives after another person signed in is dropped', async () => {
  let release: (m: unknown[]) => void = () => {}
  const t = transport({ usage: { used_mb: 1 } }, () => new Promise<unknown[]>((r) => (release = r)))
  show(t)
  await settle()
  await pass(60_000)
  beginSession(2)
  release([values({ usage: { used_mb: 5 } })])
  await settle()
  expect(used()).toBe('1')
})

test('an app with no data source in its surface never asks for values', async () => {
  const t = transport(undefined, async () => [])
  show(t)
  await settle()
  await pass(600_000)
  expect(t.sources).not.toHaveBeenCalled()
})

test('a transport with no way to read sources, as offline, is never polled and keeps what it was given', async () => {
  show({ load: async () => opening({ usage: { used_mb: 1 } }), act: async () => [] })
  await settle()
  await pass(600_000)
  expect(used()).toBe('1')
})

test('only the whole app reads sources: a widget and a draft preview have no way to', () => {
  expect(httpTransport('/api/x', undefined, { widget: 'w' }).sources).toBeUndefined()
  expect(httpTransport('/api/x', 'draft').sources).toBeUndefined()
  expect(httpTransport('/api/x').sources).toBeDefined()
})

test('the values are asked of the release that is shown, and of the live one by default', async () => {
  const calls = fakeFetch({
    'GET /api/x/data-sources/values': { body: [] },
    'GET /api/x/data-sources/values?release=3': { body: [] },
  })
  await httpTransport('/api/x').sources?.()
  await httpTransport('/api/x', 3).sources?.()
  expect(calls.map((c) => c.path)).toEqual(['/api/x/data-sources/values', '/api/x/data-sources/values?release=3'])
})

test('a slow poll cannot overwrite a newer action response', async () => {
  let release: (m: unknown[]) => void = () => {}
  const first = opening({ usage: { used_mb: 1 } })
  const withButton = [
    ...first.slice(0, 1),
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: surface,
        components: [
          { id: 'root', component: 'Column', children: ['used', 'go'] },
          { id: 'used', component: 'Stat', label: 'Used', value: { path: '/_sources/usage/used_mb' } },
          { id: 'go-text', component: 'Text', text: 'Refresh' },
          { id: 'go', component: 'Button', child: 'go-text', action: { event: { name: 'refresh' } } },
        ],
      },
    },
    first[2],
  ]
  const sources = vi.fn(() => new Promise<unknown[]>((r) => (release = r)))
  const t: AppTransport = {
    load: async () => withButton,
    act: async () => [values({ usage: { _unavailable: true } })],
    sources,
  }
  show(t)
  await settle()
  await pass(60_000)
  expect(sources).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await pass(50)
  await settle()
  expect(document.body.textContent).toContain('—')
  release([values({ usage: { used_mb: 9 } })])
  await settle()
  expect(document.body.textContent).toContain('—')
  expect(document.body.textContent).not.toContain('9')
})

test('an older action answer keeps its record changes but not its data source values after a newer poll', async () => {
  let release: (m: unknown[]) => void = () => {}
  let poll: (m: unknown[]) => void = () => {}
  const first = opening({ usage: { used_mb: 1 } })
  const withButton = [
    ...first.slice(0, 1),
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: surface,
        components: [
          { id: 'root', component: 'Column', children: ['used', 'note', 'go'] },
          { id: 'used', component: 'Stat', label: 'Used', value: { path: '/_sources/usage/used_mb' } },
          { id: 'note', component: 'Text', text: { path: '/note' } },
          { id: 'go-text', component: 'Text', text: 'Refresh' },
          { id: 'go', component: 'Button', child: 'go-text', action: { event: { name: 'refresh' } } },
        ],
      },
    },
    first[2],
  ]
  const sources = vi.fn(() => new Promise<unknown[]>((r) => (poll = r)))
  const t: AppTransport = {
    load: async () => withButton,
    act: () => new Promise<unknown[]>((r) => (release = r)),
    sources,
  }
  show(t)
  await settle()
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await pass(50)
  await pass(60_000)
  expect(sources).toHaveBeenCalledTimes(1)
  poll([values({ usage: { _unavailable: true } })])
  await settle()
  expect(document.body.textContent).toContain('—')
  release([
    values({ usage: { used_mb: 9 } }),
    { version: 'v0.9', updateDataModel: { surfaceId: surface, path: '/note', value: 'Saved' } },
  ])
  await settle()
  expect(document.body.textContent).toContain('Saved')
  expect(document.body.textContent).toContain('—')
  expect(document.body.textContent).not.toContain('9')
})

test('a poll that never answers is given up on, and the next one is asked', async () => {
  const sources = vi.fn(() => new Promise<unknown[]>(() => {}))
  show({ load: async () => opening({ usage: { used_mb: 1 } }), act: async () => [], sources })
  await settle()
  await pass(60_000)
  expect(sources).toHaveBeenCalledTimes(1)
  await pass(360_000)
  expect(sources).toHaveBeenCalledTimes(2)
  expect(used()).toBe('1')
})
