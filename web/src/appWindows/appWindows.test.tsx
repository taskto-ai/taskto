// @vitest-environment jsdom

import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { EXPECTED_USER_HEADER, ME_STALE, type Me, type Workspace } from '../api'
import { useChatPreferences } from '../chatPreferences'
import { setTabHandler, type TabHandler } from '../desk/open'
import { setPreferences } from '../i18n'
import { beginSession, resetSession } from '../session'
import { chatPreferences, PREFERENCES } from '../test/chatPreferences'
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

function mount(over: Partial<Workspace> = {}, desk: 'takes' | 'held' | 'full' | 'none' = 'takes') {
  const streams = fakeStreams()
  const opened: string[] = []
  const themes: string[] = []
  const handler: TabHandler = (path, _group, done) => {
    if (desk === 'full') return false
    opened.push(path)
    if (desk === 'takes') done?.()
    return true
  }
  setTabHandler(desk === 'none' ? null : handler)
  const { unmount } = render(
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
  return { ...streams, opened, themes, unmount }
}

function later<T>() {
  let settle!: (value: T) => void
  const promise = new Promise<T>((resolve) => {
    settle = resolve
  })
  return { promise, settle }
}

beforeEach(() => {
  visibility = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
  beginSession(1)
})

afterEach(async () => {
  await setPreferences({ user: null })
  window.history.replaceState(null, '', '/')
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

test('a desk with no room for a tab, or with no tabs, offers a button and replaces nothing until it is pressed', async () => {
  for (const desk of ['full', 'none'] as const) {
    window.history.replaceState(null, '', '/w/1/home')
    const { sources, opened, unmount } = mount({}, desk)
    act(() => sources[0].send({ seq: 1, type: 'open', data: { path: '/w/1/boards' } }))
    expect(await screen.findByText('Your agent wants to open a page here')).toBeTruthy()
    expect(screen.queryByText('Your agent opened a tab')).toBeNull()
    expect(window.location.pathname).toBe('/w/1/home')
    expect(opened).toEqual([])
    fireEvent.click(screen.getByRole('button', { name: 'Open' }))
    expect(window.location.pathname).toBe('/w/1/boards')
    act(() => sources[0].send({ seq: 2, type: 'open', data: { path: '/w/1/boards' } }))
    expect(screen.queryByText('Your agent wants to open a page here')).toBeNull()
    unmount()
    act(() => clearToasts())
  }
})

test('a tab the page in front holds back is not said to have opened', async () => {
  const { sources, opened } = mount({}, 'held')
  act(() => sources[0].send({ seq: 1, type: 'open', data: { path: '/w/1/boards' } }))
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(opened).toEqual(['/w/1/boards'])
  expect(screen.queryByText('Your agent opened a tab')).toBeNull()
  expect(screen.queryByText('Your agent wants to open a page here')).toBeNull()
})

test('a command says it ran once its page opened, and not while the page in front holds it back', async () => {
  const taken = mount()
  act(() => taken.sources[0].send({ seq: 1, type: 'command', data: { id: 'buildApp' } }))
  expect(await screen.findByText('Your agent ran “Build an app”')).toBeTruthy()
  expect(taken.opened).toHaveLength(1)
  taken.unmount()
  act(() => clearToasts())
  const held = mount({}, 'held')
  act(() => held.sources[0].send({ seq: 1, type: 'command', data: { id: 'buildApp' } }))
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(held.opened).toHaveLength(1)
  expect(screen.queryByText('Your agent ran “Build an app”')).toBeNull()
})

test('a command whose page could only be offered says so and not that it ran', async () => {
  window.history.replaceState(null, '', '/w/1/home')
  const { sources } = mount({}, 'none')
  act(() => sources[0].send({ seq: 1, type: 'command', data: { id: 'buildApp' } }))
  expect(await screen.findByText('Your agent wants to open a page here')).toBeTruthy()
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(screen.queryByText('Your agent ran “Build an app”')).toBeNull()
  expect(window.location.pathname).toBe('/w/1/home')
})

test('a command that arrives as its window lets go is not started', async () => {
  const calls = fakeFetch({ 'POST /api/workspaces/1/conversations': { status: 201, body: { id: 9 } } })
  const { sources, opened, unmount } = mount()
  act(() => {
    sources[0].send({ seq: 1, type: 'command', data: { id: 'newConversation' } })
    unmount()
  })
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(calls).toEqual([])
  expect(opened).toEqual([])
})

test('a command that finishes after its window let go opens nothing and says nothing', async () => {
  const made = later<{ status: number; body: { id: number } }>()
  const calls = fakeFetch({ 'POST /api/workspaces/1/conversations': () => made.promise })
  const { sources, opened, unmount } = mount()
  act(() => sources[0].send({ seq: 1, type: 'command', data: { id: 'newConversation' } }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
  unmount()
  render(<Toaster />)
  await act(async () => {
    made.settle({ status: 201, body: { id: 9 } })
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(opened).toEqual([])
  expect(screen.queryByText('Your agent ran “New conversation”')).toBeNull()
})

test('a settings change is read again, takes the new language and tells the shell', async () => {
  const calls = fakeFetch({ 'GET /api/me': { body: { ...me, user: { ...me.user, locale: 'pt-BR' } } } })
  const stale = vi.fn()
  window.addEventListener(ME_STALE, stale)
  try {
    const { sources, opened } = mount()
    act(() => sources[0].send({ seq: 1, type: 'settings' }))
    await waitFor(() => expect(stale).toHaveBeenCalledTimes(1))
    expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual(['GET /api/me'])
    expect(calls[0].headers[EXPECTED_USER_HEADER.toLowerCase()]).toBe('1')
    act(() => sources[0].send({ seq: 2, type: 'open', data: { path: '/w/1/boards' } }))
    expect(opened).toEqual(['/w/1/boards'])
    expect(await screen.findByText('Seu agente abriu uma aba')).toBeTruthy()
  } finally {
    window.removeEventListener(ME_STALE, stale)
  }
})

function Effort() {
  return <output>{useChatPreferences(1).data?.effort ?? 'none'}</output>
}

test('chat defaults a tool changed are read again by an open window, and after its stream was away', async () => {
  let effort: 'low' | 'medium' | 'high' = 'low'
  const calls = fakeFetch({
    'GET /api/me': { body: me },
    [PREFERENCES]: () => ({ body: chatPreferences({ effort }) }),
  })
  const reads = () => calls.filter((c) => c.path.endsWith('/chat-preferences')).length
  const { sources } = mount()
  act(() => sources[0].send({ seq: 1, type: 'ready' }))
  expect(reads()).toBe(0)
  render(<Effort />)
  await screen.findByText('low')
  effort = 'high'
  act(() => sources[0].send({ seq: 2, type: 'settings' }))
  await screen.findByText('high')
  expect(reads()).toBe(2)
  effort = 'medium'
  act(() => show('hidden'))
  act(() => show('visible'))
  act(() => sources[1].send({ seq: 1, type: 'ready' }))
  await screen.findByText('medium')
  expect(reads()).toBe(3)
})

test('settings read for a login that is gone, or for another account, change nothing', async () => {
  const stale = vi.fn()
  window.addEventListener(ME_STALE, stale)
  try {
    const answer = later<{ body: Me }>()
    fakeFetch({ 'GET /api/me': () => answer.promise })
    const first = mount()
    act(() => first.sources[0].send({ seq: 1, type: 'settings' }))
    act(() => resetSession())
    await act(async () => {
      answer.settle({ body: { ...me, user: { ...me.user, locale: 'pt-BR' } } })
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    first.unmount()
    beginSession(1)
    const calls = fakeFetch({ 'GET /api/me': { body: { ...me, user: { ...me.user, id: 2, locale: 'pt-BR' } } } })
    const second = mount()
    act(() => second.sources[0].send({ seq: 1, type: 'settings' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    act(() => second.sources[0].send({ seq: 2, type: 'open', data: { path: '/w/1/boards' } }))
    expect(await screen.findByText('Your agent opened a tab')).toBeTruthy()
    expect(stale).not.toHaveBeenCalled()
  } finally {
    window.removeEventListener(ME_STALE, stale)
  }
})
