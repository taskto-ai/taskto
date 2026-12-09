// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { ShellOutbox } from './ShellOutbox'

const state = vi.hoisted(() => ({ user: 1 }))
vi.mock('./hooks', () => ({
  useRuntime: () => ({ runtime: { user: state.user } }),
  useOfflineData: () => ({
    items: [{ scopeKey: '2/3/4', workspace: 2, space: 3, app: 4, state: 'attention', attention: 'refused' }],
    downloads: [{ key: '2/3/4', name: 'Inspections' }],
  }),
}))

afterEach(cleanup)

test('a refused record is visible from another page and identifies its workspace', async () => {
  HTMLDialogElement.prototype.showModal = function () {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open')
  }
  render(
    <>
      <main>Another page</main>
      <ShellOutbox user={1} workspaces={[{ id: 2, name: 'Field team' } as never]} />
    </>,
  )
  fireEvent.click(screen.getByRole('button', { name: /1 offline records/i }))
  expect((await screen.findByRole('link', { name: 'Inspections' })).getAttribute('href')).toBe('/w/2/apps/3-4')
  expect(screen.getByText(/Field team/)).toBeTruthy()
  expect(screen.getByText(/1 need attention/)).toBeTruthy()
  state.user = 9
  cleanup()
  render(<ShellOutbox user={1} workspaces={[]} />)
  await waitFor(() => expect(screen.queryByRole('button')).toBeNull())
})
