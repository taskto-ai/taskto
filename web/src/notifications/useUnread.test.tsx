// @vitest-environment jsdom

import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { INBOX_CHANGED } from './api'
import { useUnread } from './useUnread'

afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(navigator, 'setAppBadge')
  Reflect.deleteProperty(navigator, 'clearAppBadge')
})

test('the app badge follows the current inbox, clears at zero and sign-out and ignores late responses', async () => {
  const set = vi.fn().mockRejectedValue(new Error('unsupported'))
  const clear = vi.fn()
  Object.defineProperties(navigator, {
    setAppBadge: { value: set, configurable: true },
    clearAppBadge: { value: clear, configurable: true },
  })
  beginSession(1)
  let unread = 4
  const calls = fakeFetch({ 'GET /api/workspaces/1/notifications/count': () => ({ body: { unread } }) })
  const { result } = renderHook(() => useUnread(1, 'first'))
  await waitFor(() => expect(result.current).toBe(4))
  expect(set).toHaveBeenCalledWith(4)
  expect(calls[0].headers['x-taskto-expected-session']).toBe('first')
  clear.mockClear()
  unread = 0
  act(() => {
    window.dispatchEvent(new Event(INBOX_CHANGED))
  })
  await waitFor(() => expect(clear).toHaveBeenCalledOnce())
  unread = 10
  await act(async () => {
    window.dispatchEvent(new Event(INBOX_CHANGED))
    endSession()
    await calls.at(-1)?.read
  })
  expect(clear).toHaveBeenCalledTimes(2)
  expect(set).toHaveBeenCalledOnce()
})
