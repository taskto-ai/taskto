// @vitest-environment jsdom

import { afterEach, expect, test, vi } from 'vitest'
import { shortcutKeys } from './shortcut'

afterEach(() => vi.unstubAllGlobals())

test.each([
  ['MacIntel', '⌘K'],
  ['iPhone', '⌘K'],
  ['iPad', '⌘K'],
  ['iPod', '⌘K'],
  ['Win32', 'Ctrl+K'],
  ['Linux armv81', 'Ctrl+K'],
])('on %s the shortcut reads %s', (platform, keys) => {
  vi.stubGlobal('navigator', { platform })
  expect(shortcutKeys()).toBe(keys)
})

test('the platform the browser reports about itself wins over the old property', () => {
  vi.stubGlobal('navigator', { platform: 'Win32', userAgentData: { platform: 'macOS' } })
  expect(shortcutKeys()).toBe('⌘K')
})
