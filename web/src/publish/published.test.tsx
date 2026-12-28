// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Publication } from '../api'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { claimDrafts, draftKey, forgetDrafts, readDraft } from '../uiState'
import { Published } from './Published'

afterEach(() => {
  cleanup()
  forgetDrafts()
  endSession()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const base = '/api/workspaces/1'
const item: Publication = {
  id: 42,
  space_id: 3,
  space_name: 'Office',
  kind: 'document',
  format: 'site',
  subject: 'office/index.html',
  title: 'Front desk',
  access: 'public',
  token_hint: 'abcd',
  created_by: 1,
  created_by_name: 'Alex',
  created_at: '2026-10-01T00:00:00Z',
  updated_at: '2026-10-01T00:00:00Z',
  last_opened_at: '2026-12-01T12:00:00Z',
  views: 3,
  ended: false,
  can_write: true,
}

const open = (items: Publication[], extra: Parameters<typeof fakeFetch>[0] = {}) => {
  beginSession(1)
  claimDrafts(1)
  const calls = fakeFetch({
    [`GET ${base}/published`]: { body: { available: true, enabled: true, publications: items } },
    ...extra,
  })
  render(<Published workspace={1} admin={false} onClose={() => {}} />)
  return calls
}

test('published lists metadata and actions only for the access it has', async () => {
  const calls = open([item, { ...item, id: 77, title: 'Guide', ended: true, can_write: false }])
  await screen.findByText('Front desk')
  expect(screen.getByText('Live')).toBeTruthy()
  expect(screen.getByText('Link ended')).toBeTruthy()
  expect(screen.getAllByText('Site')).toHaveLength(2)
  expect(screen.getAllByText('Published by Alex')).toHaveLength(2)
  expect(screen.getAllByText(/Last opened/)).toHaveLength(2)
  expect(screen.getAllByRole('button', { name: /Manage/ })).toHaveLength(1)
  expect(calls.map((c) => c.path)).toEqual([`${base}/published`])
})

test('the domain request opens an unsent conversation draft with IDs and no link data', async () => {
  const calls = open([item], { [`POST ${base}/conversations`]: { status: 201, body: { id: 88 } } })
  fireEvent.click(await screen.findByRole('button', { name: 'Ask about Front desk' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Custom domain' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/88'))
  const draft = readDraft(draftKey('message', `${base}/conversations/88`))
  expect(draft).toContain('verified domain')
  expect(draft).toContain('Leave the publication unchanged')
  expect(draft).toContain('Publication ID 42, space ID 3')
  expect(draft).not.toContain('abcd')
  expect(draft).not.toContain('Front desk')
  expect(calls.filter((c) => c.method === 'POST')).toEqual([
    expect.objectContaining({ path: `${base}/conversations`, body: { defaults: 'all' } }),
  ])
})

test('a publication replaced at the same path cannot be managed through a stale row', async () => {
  const calls = open([item], {
    [`GET ${base}/spaces/3/publications`]: {
      body: { available: true, enabled: true, publications: [{ ...item, id: 73 }] },
    },
  })
  fireEvent.click(await screen.findByRole('button', { name: /Manage/ }))
  await screen.findByText(/doesn’t exist or has been withdrawn/)
  expect(screen.queryByRole('button', { name: 'Withdraw' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull()
  expect(calls.some((c) => c.path.endsWith('/73'))).toBe(false)
})
