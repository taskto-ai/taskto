// @vitest-environment jsdom
import { act, cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { ConnectionsTab } from './ConnectionsTab'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('shows only the caller status for each available source', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ id: 2 }] } },
    'GET /api/workspaces/1/spaces/2/integrations': {
      body: {
        integrations: [
          { id: 7, display_name: 'Work Drive', kind: 'files', status: 'active' },
          { id: 8, display_name: 'Other Drive', kind: 'files', status: 'active' },
        ],
      },
    },
    'GET /api/workspaces/1/integrations/7/connection': { body: { state: 'connected' } },
    'GET /api/workspaces/1/integrations/8/connection': { body: { state: 'reconnect' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const connected = (await screen.findByText('Work Drive')).closest('li')
  const expired = (await screen.findByText('Other Drive')).closest('li')
  if (!connected || !expired) throw new Error('missing connection row')
  expect(await within(connected).findByText('Connected')).toBeTruthy()
  expect(await within(expired).findByRole('button', { name: 'Reconnect Google Drive' })).toBeTruthy()
  expect(within(connected).queryByRole('button')).toBeNull()
})

test('shows loading for source and status requests and lets users connect when status fails', async () => {
  let revealSources!: (value: { body: unknown }) => void
  let rejectStatus!: (value: { status: number; body: unknown }) => void
  fakeFetch({
    'GET /api/workspaces/1/spaces': () =>
      new Promise((resolve) => {
        revealSources = resolve
      }),
    'GET /api/workspaces/1/spaces/2/integrations': {
      body: { integrations: [{ id: 7, display_name: 'Work Drive', kind: 'files', status: 'active' }] },
    },
    'GET /api/workspaces/1/integrations/7/connection': () =>
      new Promise((resolve) => {
        rejectStatus = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  expect(screen.getByRole('status').getAttribute('aria-busy')).toBe('true')
  await act(async () => revealSources({ body: { spaces: [{ id: 2 }] } }))
  const row = (await screen.findByText('Work Drive')).closest('li')
  if (!row) throw new Error('missing connection row')
  expect(within(row).getByRole('status').textContent).toContain('Loading')
  await act(async () => rejectStatus({ status: 503, body: { error: 'Status unavailable' } }))
  expect(within(row).queryByRole('status')).toBeNull()
  expect(within(row).getByRole('button', { name: 'Connect Google Drive' })).toBeTruthy()
})
