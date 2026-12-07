// @vitest-environment jsdom

import { afterAll, describe, expect, test, vi } from 'vitest'

describe('the dialog polyfill in the test setup', () => {
  afterAll(() => {
    vi.useRealTimers()
  })

  test('a dialog that is opened and closed schedules its close event and the test ends at once', () => {
    vi.useFakeTimers()
    const dialog = document.createElement('dialog')
    document.body.append(dialog)
    dialog.showModal()
    dialog.close()
    expect(vi.getTimerCount()).toBe(1)
  })

  test('the next test finds no timer the previous one left behind', () => {
    expect(vi.getTimerCount()).toBe(0)
  })
})
