// @vitest-environment jsdom
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { ShareDialog } from './ShareDialog'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

for (const attached of [true, false]) {
  test(`sharing guidance and availability with attachments ${attached}`, async () => {
    const url = '/api/workspaces/1/conversations/2'
    fakeFetch({
      [`GET ${url}/members`]: { body: { members: [] } },
      [`GET ${url}/share-availability`]: { body: { private_attachments: attached } },
      'GET /api/workspaces/1/members': { body: { members: [{ id: 2, name: 'Bea' }] } },
    })
    render(<ShareDialog workspace={1} url={url} owner={1} open onClose={() => {}} />)
    expect(screen.getByText(/Some tool output and diagnostics are filtered out/)).toBeTruthy()
    expect(screen.getByText(/including notes/)).toBeTruthy()
    const select = await screen.findByRole('combobox', { name: 'Add a person' })
    await screen.findByRole('option', { name: 'Bea' })
    if (attached) {
      expect(await screen.findByText(/contains attached private transcripts or files/)).toBeTruthy()
      expect((select as HTMLSelectElement).disabled).toBe(true)
      expect((screen.getByRole('button', { name: 'Share' }) as HTMLButtonElement).disabled).toBe(true)
    } else {
      await vi.waitFor(() => expect((select as HTMLSelectElement).disabled).toBe(false))
    }
  })
}
