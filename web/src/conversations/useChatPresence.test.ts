// @vitest-environment jsdom

import { renderHook } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { api } from '../api'
import { useChatPresence } from './useChatPresence'

vi.mock('../api', () => ({ api: vi.fn(async () => undefined) }))

test('only a visible focused owner renews presence and blur ends it', () => {
  vi.useFakeTimers()
  const visible = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
  const focus = vi.spyOn(document, 'hasFocus').mockReturnValue(true)
  const chat = { current: document.createElement('section') }
  const { rerender, unmount } = renderHook((owner: boolean) => useChatPresence('/chat', owner, chat), {
    initialProps: true,
  })
  try {
    vi.advanceTimersByTime(30000)
    expect(api).not.toHaveBeenCalled()
    visible.mockReturnValue('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    vi.advanceTimersByTime(10000)
    focus.mockReturnValue(false)
    window.dispatchEvent(new Event('blur'))
    vi.advanceTimersByTime(30000)
    rerender(false)
    focus.mockReturnValue(true)
    window.dispatchEvent(new Event('focus'))
    expect(
      vi.mocked(api).mock.calls.map(([url, init]) => [url, (init?.body as { visible: boolean } | undefined)?.visible]),
    ).toEqual([
      ['/chat/foreground', true],
      ['/chat/foreground', true],
      ['/chat/foreground', false],
    ])
  } finally {
    unmount()
    vi.restoreAllMocks()
    vi.useRealTimers()
  }
})
