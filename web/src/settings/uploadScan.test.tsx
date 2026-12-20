// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { UploadScanPanel } from './UploadScan'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const GET = 'GET /api/workspaces/1/upload-scan'
const PUT = 'PUT /api/workspaces/1/upload-scan'

test('it shows the saved mode and sends the admin’s choice', async () => {
  const state = { mode: 'off' }
  const calls = fakeFetch({
    [GET]: () => ({ body: { mode: state.mode, kinds: ['private_key'] } }),
    [PUT]: (call) => {
      state.mode = (call.body as { mode: string }).mode
      return { body: { mode: state.mode, kinds: ['private_key'] } }
    },
  })
  render(<UploadScanPanel workspace={1} />)
  const select = (await screen.findByLabelText('When a file holds what looks like a secret')) as HTMLSelectElement
  expect(select.value).toBe('off')
  fireEvent.change(select, { target: { value: 'block' } })
  await waitFor(() => expect(select.value).toBe('block'))
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([{ mode: 'block' }])
  expect(await screen.findByText('Secret scanning is set to block.')).toBeTruthy()
})

test('a refusal is shown and the mode stays as the server has it', async () => {
  fakeFetch({
    [GET]: { body: { mode: 'warn', kinds: [] } },
    [PUT]: { status: 403, body: { error: 'no', code: 'admin_only' } },
  })
  render(<UploadScanPanel workspace={1} />)
  const select = (await screen.findByLabelText('When a file holds what looks like a secret')) as HTMLSelectElement
  fireEvent.change(select, { target: { value: 'off' } })
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  expect(select.value).toBe('warn')
})
