// @vitest-environment jsdom

import { cleanup, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { ApiError, api, errorText } from '../api'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { announceSecretFindings } from './secretFindings'

afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

test('a saved file with a finding tells the person its kind and line, never a value', async () => {
  announceSecretFindings({
    commit: 'c',
    doc: { path: 'notes.md' },
    secret_findings: [{ kind: 'aws_access_key', line: 4 }],
  })
  expect(
    await screen.findByText(
      'notes.md was saved, but line 4 looks like an AWS access key. Consider removing it and rotating it.',
    ),
  ).toBeTruthy()
})

test('a reply with no finding says nothing', () => {
  announceSecretFindings({ commit: 'c' })
  announceSecretFindings(null)
  expect(screen.queryByText(/looks like/)).toBeNull()
})

test('a write whose reply carries a finding is announced, a read is not', async () => {
  fakeFetch({
    'PUT /api/x': {
      body: { commit: 'c', doc: { path: 'a.txt' }, secret_findings: [{ kind: 'private_key', line: 1 }] },
    },
    'GET /api/y': {
      body: { commit: 'c', doc: { path: 'b.txt' }, secret_findings: [{ kind: 'private_key', line: 1 }] },
    },
  })
  await api('/api/y')
  expect(screen.queryByText(/b.txt was saved/)).toBeNull()
  await api('/api/x', { method: 'PUT', body: {} })
  expect(await screen.findByText(/a.txt was saved, but line 1 looks like a private key/)).toBeTruthy()
})

test('a blocked upload names the kind in words', () => {
  const e = new ApiError(422, 'refused', {
    code: 'upload_secret_found',
    params: { path: 'a.md', kind: 'github_token', line: 3 },
  })
  expect(errorText(e)).toBe(
    'a.md wasn’t saved: line 3 looks like a GitHub token. Remove the secret and try again, or ask a workspace admin about the upload scan setting.',
  )
})
