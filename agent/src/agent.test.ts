import { describe, expect, it } from 'vitest'
import { MAX_AGENT_BYTES, validAgent } from './agent.js'

describe('agent guidance', () => {
  it('accepts a reset and a full wrapped Markdown section, counting UTF-8 bytes', () => {
    const full = 'é'.repeat(MAX_AGENT_BYTES / 2)
    expect(validAgent('')).toBe(true)
    expect(validAgent('# Sales\n\tAsk for prices.')).toBe(true)
    expect(validAgent(full)).toBe(true)
    expect(validAgent(`${full}x`)).toBe(false)
  })

  it.each([undefined, null, 5, {}, ['a'], 'a\u0000b', '\u001b', '\r', '\u007f', '\u009f', '\ud800', '\udc00'])(
    'refuses invalid guidance %j',
    (value) => {
      expect(validAgent(value)).toBe(false)
    },
  )
})
