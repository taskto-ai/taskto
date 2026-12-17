import { describe, expect, it } from 'vitest'
import { isAccountHandle } from './cli.js'

describe('an account handle', () => {
  it.each(['claude.1', 'codex-2.42', 'grok-9.7', 'antigravity.5', 'antigravity-2.42'])('accepts %s', (handle) => {
    expect(isAccountHandle(handle)).toBe(true)
  })

  it.each(['antigravity-1.42', 'antigravity-10.4', 'antigravity.0', 'antigravity', 'vim.1', 'antigravity-2.'])(
    'refuses %s',
    (handle) => {
      expect(isAccountHandle(handle)).toBe(false)
    },
  )
})
