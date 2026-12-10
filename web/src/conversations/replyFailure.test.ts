import { expect, test } from 'vitest'
import { replyFailure } from './replyFailure'

test.each([
  ['429 bytes received', 'other'],
  ['503 ms elapsed', 'other'],
  ['request 4290 took 5030 ms', 'other'],
  ['See https://upstream.example/status:429', 'other'],
  ['upstream.example/status:429 was unreachable', 'other'],
  ['upstream refused at /v1/status:429', 'other'],
  ['upstream said no, see https://ollama.example/billing', 'other'],
  ['gave up on ollama.example/billing', 'other'],
  ['dial tcp retry:429: connect: refused', 'other'],
  ['dial tcp 10.0.0.1:429 failed', 'other'],
  ['upstream refused at [fd00:429::1]', 'other'],
  ['upstream refused at fd00:429::1', 'other'],
  ['dial tcp [fe80::1%en0]:429: connect: connection refused', 'other'],
  ['dial tcp status:429: connect: connection refused', 'other'],
  ['dial tcp HTTP_STATUS:429: connect: connection refused', 'other'],
  ['connect to status:429 failed', 'other'],
  ['error status:429: connection refused', 'other'],
  ['dial tcp: lookup billing on 10.0.0.2:53: no such host', 'other'],
  ['dial tcp: lookup quota: no such host', 'other'],
  ['getaddrinfo ENOTFOUND billing', 'unavailable'],
  ['a response of 429', 'other'],
  ['the stream broke', 'other'],
] as const)('%j is read as %s: no bare number, URL, host, port or address is a status', (said, kind) => {
  expect(replyFailure(said)).toBe(kind)
})

test.each([
  ['429 Too Many Requests from ollama:9', 'limit'],
  ['OpenAI API error (429): slow down', 'limit'],
  ['403 status code (no body)', 'sign_in'],
  ['502 Bad Gateway', 'unavailable'],
  ['socket closed, HTTP_STATUS:429', 'limit'],
  ['socket closed, status: 429', 'limit'],
  ['socket closed, status code 503', 'unavailable'],
  ['upstream reported status:429 from ollama:9', 'limit'],
  ['upstream reported status:429', 'limit'],
  ['upstream reported HTTP_STATUS:429', 'limit'],
  ['status=402', 'limit'],
  ['code 413', 'too_long'],
  ['408 request timeout', 'unavailable'],
  ['401: {"message":"dial tcp retry:429: connect: connection refused"}', 'sign_in'],
  ['401: {"message":"refused at https://ollama.example/v1/billing"}', 'sign_in'],
  ['context length exceeded', 'too_long'],
  ['rate limit reached', 'limit'],
  ['invalid api key', 'sign_in'],
  ['model overloaded', 'unavailable'],
] as const)('%j is read as %s from its labelled status or its words', (said, kind) => {
  expect(replyFailure(said)).toBe(kind)
})
