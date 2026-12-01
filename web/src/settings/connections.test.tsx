// @vitest-environment jsdom
import { cleanup, render, screen, within } from '@testing-library/react'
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
