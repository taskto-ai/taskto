// @vitest-environment jsdom

import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { setTabHandler } from '../desk/open'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { clearToasts, Toaster } from '../ui/Toast'
import { AGENT_COMMANDS, AppWindows, appWindowsUrl, RECONNECT_MS } from './useAppWindows'

const workspace: Workspace = { id: 1, name: 'Home', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'person@example.test', name: 'Person' },
  workspaces: [workspace],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

let visibility: DocumentVisibilityState = 'visible'

function show(state: DocumentVisibilityState) {
  visibility = state
  document.dispatchEvent(new Event('visibilitychange'))
}

function mount(over: Partial<Workspace> = {}) {
  const streams = fakeStreams()
  const opened: string[] = []
  const themes: string[] = []
  setTabHandler((path) => {
    opened.push(path)
    return true
  })
  render(
    <>
      <AppWindows
        me={me}
        workspace={{ ...workspace, ...over }}
        section="home"
        setTheme={(theme) => themes.push(theme)}
        factory={streams.factory}
      />
      <Toaster />
    </>,
  )
  return { ...streams, opened, themes }
}

beforeEach(() => {
  visibility = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
  beginSession(1)
})

afterEach(() => {
  setTabHandler(null)
  clearToasts()
  resetSession()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

test('a path of this workspace opens as a tab of the desk and says the agent did it', async () => {
  const { sources, opened } = mount()
  expect(sources.map((s) => s.url)).toEqual([appWindowsUrl(1)])
  act(() => sources[0].send({ seq: 1, type: 'open', data: { path: '/w/1/boards/2%3A3' } }))
  expect(opened).toEqual(['/w/1/boards/2%3A3'])
  expect(await screen.findByText('Your agent opened a tab')).toBeTruthy()
})

test('what is not a route of this workspace is never opened', () => {
  const { sources, opened } = mount()
  for (const path of [
    '/w/2/boards',
    'https://example.test/w/1/boards',
    '/w/1/nowhere',
    '/w/1/boards/a/b',
    7,
    undefined,
  ]) {
    act(() => sources[0].send({ seq: 1, type: 'open', data: { path } }))
  }
  act(() => sources[0].send({ seq: 2, type: 'navigate', data: { path: '/w/1/boards' } }))
  expect(opened).toEqual([])
  expect(screen.queryByText('Your agent opened a tab')).toBeNull()
})

test('only the listed commands of the palette run', async () => {
  const calls = fakeFetch({ 'POST /api/workspaces/1/conversations': { status: 201, body: { id: 9 } } })
  const { sources, opened, themes } = mount()
  act(() => sources[0].send({ seq: 1, type: 'command', data: { id: 'themeDark' } }))
  await waitFor(() => expect(themes).toEqual(['dark']))
  expect(await screen.findByText('Your agent ran “Dark theme”')).toBeTruthy()
  for (const id of ['goSettings', 'switchWorkspace-2', 'settings:admin:members', 'deleteEverything', 3]) {
    act(() => sources[0].send({ seq: 2, type: 'command', data: { id } }))
  }
  expect(themes).toEqual(['dark'])
  expect(opened).toEqual([])
  act(() => sources[0].send({ seq: 3, type: 'command', data: { id: 'newConversation' } }))
  await waitFor(() => expect(opened).toEqual(['/w/1/conversations/9']))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  expect(AGENT_COMMANDS).not.toContain('goSettings')
})

test('a command that fails says so', async () => {
  fakeFetch({ 'POST /api/workspaces/1/conversations': { status: 500, body: { error: 'x', code: 'internal' } } })
  const { sources, opened } = mount()
  act(() => sources[0].send({ seq: 1, type: 'command', data: { id: 'newConversation' } }))
  expect(await screen.findByText('Your agent couldn’t run “New conversation”')).toBeTruthy()
  expect(opened).toEqual([])
})

test('the stream is open only while the window is visible, and comes back after it closes', () => {
  vi.useFakeTimers()
  const { sources } = mount()
  expect(sources).toHaveLength(1)
  act(() => show('hidden'))
  expect(sources[0].closed).toBe(true)
  act(() => show('visible'))
  expect(sources).toHaveLength(2)
  act(() => sources[1].fail(true))
  expect(sources).toHaveLength(2)
  act(() => vi.advanceTimersByTime(RECONNECT_MS))
  expect(sources).toHaveLength(3)
  act(() => show('hidden'))
  act(() => vi.advanceTimersByTime(RECONNECT_MS * 40))
  expect(sources).toHaveLength(3)
})

test('a suspended workspace and a window that starts hidden open no stream', () => {
  expect(mount({ suspended: true }).sources).toHaveLength(0)
  visibility = 'hidden'
  expect(mount().sources).toHaveLength(0)
})

test('nothing is opened after the login changed', () => {
  const { sources, opened } = mount()
  act(() => resetSession())
  expect(sources[0].closed).toBe(true)
  act(() => sources[0].send({ seq: 1, type: 'open', data: { path: '/w/1/boards' } }))
  expect(opened).toEqual([])
})
