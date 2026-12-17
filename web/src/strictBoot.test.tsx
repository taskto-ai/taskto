// @vitest-environment jsdom

import { render, waitFor } from '@testing-library/react'
import { StrictMode, useLayoutEffect } from 'react'
import { expect, test, vi } from 'vitest'
import { sameSession } from './session'
import { fakeFetch } from './test/fakes'

const seen = vi.hoisted(() => ({ mounts: [] as (() => boolean)[] }))

vi.mock('./shell/Shell', () => ({
  Shell: () => {
    useLayoutEffect(() => {
      seen.mounts.push(sameSession())
    }, [])
    return null
  },
}))

const { App } = await import('./App')

const me = { user: { id: 1, email: 'owner@example.com', name: 'Owner' }, workspaces: [] }

test('the app signs in once when its effects run twice, so the shell keeps the session it mounted in', async () => {
  let asked = 0
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': async () => {
      asked += 1
      if (asked > 1) await new Promise((r) => setTimeout(r, 60))
      return { body: me }
    },
  })
  render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
  await waitFor(() => expect(seen.mounts.length).toBeGreaterThan(0))
  await new Promise((r) => setTimeout(r, 200))
  expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/me')).toHaveLength(1)
  expect(seen.mounts.every((same) => same())).toBe(true)
})
