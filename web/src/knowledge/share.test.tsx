// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Space } from '../api'
import { fakeFetch } from '../test/fakes'
import { ShareDialog } from './ShareDialog'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const space: Space = { id: 3, workspace_id: 1, kind: 'shared', name: 'Team', access: 'read', archived_at: null }
const base = '/api/workspaces/1/spaces/3'

test('a viewer can copy a live file link and see space members without publishing or managing access', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  fakeFetch({
    [`GET ${base}/members`]: {
      body: {
        members: [
          { id: 2, name: 'Bea', role: 'viewer' },
          { id: 3, name: 'Cy', role: 'editor' },
        ],
      },
    },
  })
  render(
    <ShareDialog
      workspace={1}
      space={space}
      base={base}
      path="folder/a.pdf"
      canPublish={false}
      admin={false}
      onClose={() => {}}
    />,
  )
  expect(await screen.findByText('Bea — Viewer')).toBeTruthy()
  expect(screen.getByText('Cy — Editor')).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Manage space access' })).toBeNull()
  expect(screen.queryByText('Published snapshot')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Copy document link' }))
  await waitFor(() =>
    expect(writeText).toHaveBeenCalledWith(
      `${window.location.origin}/w/1/knowledge/${encodeURIComponent('3:folder/a.pdf')}`,
    ),
  )
})

test('an admin can reach space settings and a writer can open snapshot publishing', async () => {
  fakeFetch({
    [`GET ${base}/members`]: { body: { members: [] } },
    [`GET ${base}/publications`]: { body: { enabled: true, available: true, publications: [] } },
  })
  render(<ShareDialog workspace={1} space={space} base={base} path="a.md" canPublish admin onClose={() => {}} />)
  expect(screen.getByRole('link', { name: 'Manage space access' }).getAttribute('href')).toBe('/w/1/admin/spaces')
  fireEvent.click(screen.getByRole('button', { name: 'Publish or manage link…' }))
  const dialog = await screen.findByRole('dialog', { name: 'Publish to a link' })
  expect(within(dialog).getByText(/even if they cannot access this space/)).toBeTruthy()
})

test('a private document offers the existing copy to shared space action', () => {
  const onCopyToShared = vi.fn()
  render(
    <ShareDialog
      workspace={1}
      space={{ ...space, kind: 'private' }}
      base={base}
      path="a.md"
      canPublish
      admin={false}
      onCopyToShared={onCopyToShared}
      onClose={() => {}}
    />,
  )
  expect(screen.getByText(/Only you can open the current document/)).toBeTruthy()
  expect(screen.getByText(/Members of the shared space can read the copy/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Copy to a shared space' }))
  expect(onCopyToShared).toHaveBeenCalledOnce()
})
