// @vitest-environment jsdom

import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { AdminRoutine } from '../api'
import { fakeFetch } from '../test/fakes'
import { RoutinesTab } from './RoutinesTab'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const routine = (id: number, title: string, paused_reason: AdminRoutine['paused_reason']): AdminRoutine => ({
  id,
  owner_id: 2,
  owner_name: 'Ana',
  title,
  calendar: { days: ['mon'], at: '08:00', time_zone: 'UTC' },
  has_precheck: false,
  paused_at: '2026-12-01T00:00:00.000Z',
  paused_reason,
  next_run_at: null,
  last_run: null,
  last_check: null,
})

test('an admin can turn on what an admin turned off, not what a restore paused', async () => {
  fakeFetch({
    'GET /api/workspaces/1/admin/routines': {
      body: { routines: [routine(1, 'Restored', 'restore'), routine(2, 'Switched off', 'admin')] },
    },
  })
  render(<RoutinesTab workspace={1} />)
  const [restored, off] = within(await screen.findByRole('list')).getAllByRole('listitem') as [HTMLElement, HTMLElement]
  expect(within(restored).getByText(/^Paused because the server was restored from a backup/)).toBeTruthy()
  expect(within(restored).getByRole<HTMLButtonElement>('button').disabled).toBe(true)
  expect(within(off).getByRole<HTMLButtonElement>('button').disabled).toBe(false)
})
