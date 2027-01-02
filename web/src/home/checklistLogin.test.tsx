// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Checklist, Me } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'

const afterNotice = vi.hoisted(() => ({ run: undefined as (() => void) | undefined }))

vi.mock('react', async (importOriginal) => {
  const react = await importOriginal<typeof import('react')>()
  return {
    ...react,
    useSyncExternalStore: (
      subscribe: (listener: () => void) => () => void,
      getSnapshot: () => unknown,
      getServerSnapshot?: () => unknown,
    ) =>
      react.useSyncExternalStore(
        react.useCallback(
          (listener: () => void) =>
            subscribe(() => {
              const run = afterNotice.run
              afterNotice.run = undefined
              if (run) queueMicrotask(run)
              listener()
            }),
          [subscribe],
        ),
        getSnapshot,
        getServerSnapshot,
      ),
  }
})

const admin: Me = {
  user: { id: 1, email: 'ann@example.com', name: 'Ann' },
  workspaces: [{ id: 1, name: 'Acme', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const emptyHome = { widgets: [], pins: [], hidden: [], limits: { widgets: 24, pins: 20 } }

const list: Checklist = {
  dismissed: false,
  complete: false,
  free_models: false,
  items: [
    { id: 'invite', state: 'todo', optional: false },
    { id: 'provider', state: 'done', optional: false },
    { id: 'space', state: 'todo', optional: false },
    { id: 'app', state: 'todo', optional: false },
    { id: 'email', state: 'todo', optional: true },
    { id: 'backups', state: 'todo', optional: true },
  ],
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/home')
  localStorage.clear()
})
afterEach(() => {
  afterNotice.run = undefined
  act(() => {
    resetToasts()
    endSession()
  })
  cleanup()
  vi.unstubAllGlobals()
})

const toasts = () => document.querySelector('.ui-toaster')?.textContent ?? ''

test('a login that begins right after the checklist is told of a dismissal shows no toast', async () => {
  let release: (() => void) | undefined
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list },
    'PUT /api/workspaces/1/checklist/dismissed': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 204 }
    },
  })
  beginSession(1)
  rememberLogin(1, 'first', 1000)
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await waitFor(() => expect(release).toBeDefined())
  const login = vi.fn(() => rememberLogin(1, 'second', 2000))
  afterNotice.run = login
  await act(async () => release?.())
  await waitFor(() => expect(login).toHaveBeenCalledTimes(1))
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(toasts()).not.toContain('Setup checklist hidden')
})
