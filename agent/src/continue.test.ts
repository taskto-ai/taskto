import { describe, expect, it } from 'vitest'
import { ATTEMPT_KEPT_MS, validAttemptId, withAttempt } from './continue.js'

const attempt = (id: string, at: number) => ({ id, submission: 7, afterEntry: 3, at })

describe('withAttempt', () => {
  it('keeps the earlier attempts, so a late read of one still finds it', () => {
    const list = withAttempt(withAttempt([], attempt('a', 100)), attempt('b', 200))
    expect(list.map((kept) => kept.id)).toEqual(['a', 'b'])
  })

  it('drops attempts older than the time they are kept for', () => {
    const list = withAttempt([attempt('old', 0), attempt('new', ATTEMPT_KEPT_MS - 1)], attempt('now', ATTEMPT_KEPT_MS))
    expect(list.map((kept) => kept.id)).toEqual(['new', 'now'])
  })

  it('records an id once', () => {
    const list = withAttempt([attempt('a', 100)], attempt('a', 200))
    expect(list).toEqual([attempt('a', 200)])
  })
})

describe('validAttemptId', () => {
  it('takes 32 lowercase hexadecimal characters and nothing else', () => {
    expect(validAttemptId('0123456789abcdef0123456789abcdef')).toBe(true)
    expect(validAttemptId('0123456789ABCDEF0123456789ABCDEF')).toBe(false)
    expect(validAttemptId('0123456789abcdef')).toBe(false)
    expect(validAttemptId(undefined)).toBe(false)
    expect(validAttemptId(7)).toBe(false)
  })
})
