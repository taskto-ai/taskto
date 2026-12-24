// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { useLayoutEffect } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { api, type Me, NetworkError } from '../api'
import { AddCard } from '../boards/AddCard'
import { COLUMNS } from '../boards/columns'
import { useRequestError } from '../connection'
import { NewDoc } from '../knowledge/NewDoc'
import { beginSession } from '../session'
import { useAction } from '../settings/parts'
import { fakeFetch } from '../test/fakes'
import { resetToasts, Toaster, toast } from '../ui/Toast'
import { Shell } from './Shell'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const LINE = 'You’re offline. Changes can’t be saved until you’re back.'

let onLine: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  beginSession(1)
  resetToasts()
  localStorage.clear()
  onLine = vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(true)
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/boards': { body: { boards: [] } },
    'GET /api/workspaces/1/backup': { body: { health: 'none' } },
    'GET /api/workspaces/1/updates': { body: { configured: false, running_version: 'dev', status: null } },
  })
})
afterEach(() => {
  cleanup()
  onLine.mockRestore()
  vi.unstubAllGlobals()
})

function go(offline: boolean) {
  onLine.mockReturnValue(!offline)
  act(() => {
    window.dispatchEvent(new Event(offline ? 'offline' : 'online'))
  })
}

test.each([
  ['conversations', '/w/1/conversations'],
  ['the boards', '/w/1/boards'],
  ['Files & Docs', '/w/1/knowledge'],
  ['settings', '/w/1/settings/profile'],
])('on %s, being offline shows the one line and coming back removes it', async (_, path) => {
  window.history.replaceState(null, '', path)
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(screen.queryByText(LINE)).toBeNull()
  go(true)
  expect(screen.getAllByText(LINE)).toHaveLength(1)
  expect(screen.getByText(LINE).closest('.ui-shell-column')).not.toBeNull()
  go(false)
  expect(screen.queryByText(LINE)).toBeNull()
})

test('opening a page while offline shows the line at once', async () => {
  onLine.mockReturnValue(false)
  window.history.replaceState(null, '', '/w/1/boards')
  render(<Shell me={me} onLogout={() => undefined} />)
  expect(await screen.findByText(LINE)).toBeTruthy()
})

test('a reconnect as soon as a request error appears clears the error', () => {
  go(true)
  const { result } = renderHook(() => {
    const [error, report] = useRequestError()
    useLayoutEffect(() => {
      if (!error) return
      onLine.mockReturnValue(true)
      window.dispatchEvent(new Event('online'))
    }, [error])
    return { error, report }
  })

  act(() => result.current.report(new NetworkError(new TypeError('Failed to fetch'))))
  expect(navigator.onLine).toBe(true)
  expect(result.current.error).toBeNull()
})

test('a card form’s failed request is cleared when the connection returns, and keeps the typed title', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    }),
  )
  render(<AddCard url="/api/workspaces/1/boards/1/cards" column={COLUMNS[0]} onAdded={() => {}} onCancel={() => {}} />)
  fireEvent.change(screen.getByLabelText('Card title'), { target: { value: 'Pay rent' } })
  go(true)
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await screen.findByRole('alert')
  expect(screen.getByRole('alert').textContent).toContain('Can’t reach the server')
  expect((screen.getByLabelText('Card title') as HTMLInputElement).value).toBe('Pay rent')
  go(false)
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect((screen.getByLabelText('Card title') as HTMLInputElement).value).toBe('Pay rent')
})

test('a toast raised while offline is cleared when the connection returns, one raised online stays', async () => {
  render(<Toaster />)
  act(() => {
    toast({ tone: 'danger', message: 'Online failure' })
  })
  go(true)
  act(() => {
    toast({ tone: 'danger', message: 'Offline failure' })
  })
  expect(screen.getAllByText('Offline failure').length).toBeGreaterThan(0)
  go(false)
  expect(screen.queryByText('Offline failure')).toBeNull()
  expect(screen.getAllByText('Online failure').length).toBeGreaterThan(0)
})

function offlineFetch() {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    }),
  )
}

test('a new document’s failed request is cleared when the connection returns', async () => {
  offlineFetch()
  render(<NewDoc base="/api/workspaces/1/spaces/1" onCreated={() => {}} onChanged={() => {}} onCancel={() => {}} />)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'notes' } })
  go(true)
  fireEvent.submit(screen.getByRole('form'))
  await screen.findByText(/Can’t reach the server/)
  go(false)
  await waitFor(() => expect(screen.queryByText(/Can’t reach the server/)).toBeNull())
})

function Save() {
  const { error, run } = useAction()
  return (
    <>
      <button type="button" onClick={() => run(() => api('/api/x'))}>
        Save
      </button>
      {error && <p>{error}</p>}
    </>
  )
}

test('a settings save’s failed request is cleared when the connection returns', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    }),
  )
  render(<Save />)
  go(true)
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText(/Can’t reach the server/)
  go(false)
  await waitFor(() => expect(screen.queryByRole('paragraph')).toBeNull())
})
