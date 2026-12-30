// @vitest-environment jsdom

import { renderHook } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { api } from '../api'
import { useChatPresence } from './useChatPresence'

vi.mock('../api', () => ({ api: vi.fn(async () => undefined) }))

test('only a visible focused owner renews presence and blur ends it', async () => {
  vi.clearAllMocks()
  vi.useFakeTimers()
  const visible = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
  const focus = vi.spyOn(document, 'hasFocus').mockReturnValue(true)
  const chat = { current: document.createElement('section') }
  const { rerender, unmount } = renderHook((owner: boolean) => useChatPresence('/chat', owner, chat), {
    initialProps: true,
  })
  try {
    await vi.advanceTimersByTimeAsync(30000)
    expect(api).not.toHaveBeenCalled()
    visible.mockReturnValue('visible')
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.advanceTimersByTimeAsync(10000)
    focus.mockReturnValue(false)
    window.dispatchEvent(new Event('blur'))
    await vi.advanceTimersByTimeAsync(30000)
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

test('a delayed blur finishes before focus and the last queued state wins on unmount', async () => {
  vi.clearAllMocks()
  vi.useFakeTimers()
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
  vi.spyOn(document, 'hasFocus').mockReturnValue(true)
  const chat = { current: document.createElement('section') }
  const states = () =>
    vi.mocked(api).mock.calls.map(([, init]) => (init?.body as { visible: boolean } | undefined)?.visible)
  const { unmount } = renderHook(() => useChatPresence('/chat', true, chat))
  try {
    await vi.advanceTimersByTimeAsync(0)
    let finishBlur!: () => void
    vi.mocked(api).mockReturnValueOnce(
      new Promise<void>((resolve) => {
        finishBlur = resolve
      }),
    )
    window.dispatchEvent(new Event('blur'))
    window.dispatchEvent(new Event('focus'))
    expect(states()).toEqual([true, false])
    let failFocus!: (error: Error) => void
    vi.mocked(api).mockReturnValueOnce(
      new Promise<void>((_, reject) => {
        failFocus = reject
      }),
    )
    finishBlur()
    await vi.advanceTimersByTimeAsync(0)
    expect(states()).toEqual([true, false, true])
    await vi.advanceTimersByTimeAsync(10000)
    unmount()
    expect(states()).toEqual([true, false, true])
    failFocus(new Error('offline'))
    await vi.advanceTimersByTimeAsync(0)
    expect(states()).toEqual([true, false, true, false])
    const reports = vi.mocked(api).mock.calls.map(([, init]) => init?.body as { tab: string; seq: number })
    expect(new Set(reports.map((report) => report.tab)).size).toBe(1)
    expect(reports.map((report) => report.seq)).toEqual([1, 2, 3, 4])
  } finally {
    unmount()
    vi.restoreAllMocks()
    vi.useRealTimers()
  }
})
