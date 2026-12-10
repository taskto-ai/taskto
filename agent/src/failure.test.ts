import { describe, expect, it } from 'vitest'
import { failureReason } from './failure.js'

describe('failureReason', () => {
  it.each([
    [401, 'dial tcp retry:429: connect: connection refused', 'sign_in'],
    [401, 'upstream refused at https://ollama.example/v1/billing', 'sign_in'],
    [401, 'rate limit billing quota', 'sign_in'],
    [429, 'something else', 'limit'],
    [503, 'something else', 'unavailable'],
    [413, 'something else', 'too_long'],
  ] as const)('lets the status %i decide over %j: %s', (status, text, reason) => {
    expect(failureReason(text, status)).toBe(reason)
  })

  it.each([
    ['401: {"message":"dial tcp retry:429: connect: connection refused"}', 'sign_in'],
    ['401: {"message":"refused at https://ollama.example/v1/billing"}', 'sign_in'],
    ['OpenAI API error (429): slow down', 'limit'],
    ['403 status code (no body)', 'sign_in'],
    ['502 Bad Gateway', 'unavailable'],
    ['socket closed, HTTP_STATUS:429', 'limit'],
    ['socket closed, status: 429', 'limit'],
    ['socket closed, status code 503', 'unavailable'],
  ] as const)('reads the status of %j from its own label: %s', (text, reason) => {
    expect(failureReason(text)).toBe(reason)
  })

  it.each([
    'dial tcp retry:429: connect: refused',
    'upstream refused at https://ollama.example/v1/billing',
    'gave up on ollama.example/billing',
    'dial tcp 10.0.0.1:429 failed',
    'request 4290 took 5030 ms',
  ])('never takes a port, path or URL in %j for a reason', (text) => {
    expect(failureReason(text)).toBeUndefined()
  })

  it.each([
    ['context length exceeded', 'too_long'],
    ['rate limit reached', 'limit'],
    ['invalid api key', 'sign_in'],
    ['model overloaded', 'unavailable'],
    ['the stream broke', undefined],
  ])('classifies the words of %j: %s', (text, reason) => {
    expect(failureReason(text)).toBe(reason)
  })
})
