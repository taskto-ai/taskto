// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { type Place, PlaceContext } from '../router'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { forgetDraftsOf } from '../uiState'
import { KnowledgePage } from './KnowledgePage'
import { readViewed, recentFiles, rememberViewed } from './viewed'

beforeEach(() => beginSession(7))
afterEach(() => {
  cleanup()
  endSession()
  localStorage.clear()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const base = '/api/workspaces/1/spaces'
const doc = (path: string) => ({ path, version: 'a'.repeat(40), size: 7, versioned: true })
const docs = [doc('plan.md'), doc('ideas.md')]
const edited = (path: string, time: string) => ({ ...doc(path), time })
const serve = (extra: Parameters<typeof fakeFetch>[0] = {}) =>
  fakeFetch({
    [`GET ${base}`]: {
      body: { spaces: [{ id: 2, workspace_id: 1, kind: 'private', name: 'Private', access: 'write' }] },
    },
    [`GET ${base}/2/docs`]: { body: { docs } },
    [`GET ${base}/2/docs?limit=1000&collection=personal`]: { body: { docs: [] } },
    [`GET ${base}/2/agent-private`]: { body: { paths: [] } },
    [`GET ${base}/2/integrations`]: { body: { integrations: [] } },
    [`GET ${base}/2/recent-documents`]: { body: { docs: [edited('plan.md', '2026-12-20T10:00:00Z')] } },
    [`GET ${base}/2/docs/plan.md`]: { body: { ...doc('plan.md'), content: '# Plan\n' } },
    [`GET ${base}/2/docs/ideas.md`]: { body: { ...doc('ideas.md'), content: '# Ideas\n' } },
    ...extra,
  })
const names = (region: HTMLElement) =>
  [...region.querySelectorAll('.kb-recent-path')].map((el) => el.textContent?.replace(/\s+/g, ''))

test('Personal lists the files edited or viewed last, and opens one', async () => {
  serve()
  rememberViewed(1, 2, 'ideas.md')
  render(<KnowledgePage workspace={1} open="2" />)
  const recent = await screen.findByRole('region', { name: 'Recent files' })
  await waitFor(() => expect(names(recent)).toEqual(['ideas.md', 'plan.md']))
  const [ideas, plan] = within(recent).getAllByRole('button')
  expect(ideas.textContent).toContain('Viewed')
  expect(plan.textContent).toContain('Edited')
  fireEvent.click(plan)
  await screen.findByRole('article', { name: 'plan.md' })
  await waitFor(() => expect(readViewed(1, 2)[0].path).toBe('plan.md'))
})

test('viewed files still show when the edited ones cannot be loaded', async () => {
  serve({ [`GET ${base}/2/recent-documents`]: { status: 503, body: { error: 'unavailable' } } })
  rememberViewed(1, 2, 'ideas.md')
  render(<KnowledgePage workspace={1} open="2" />)
  await screen.findByText('Could not load recent documents')
  expect(names(screen.getByRole('region', { name: 'Recent files' }))).toEqual(['ideas.md'])
})

test('a file appears once with its latest time, and a deleted one not at all', () => {
  const times = [
    { path: 'plan.md', time: '2026-12-21T10:00:00Z' },
    { path: 'gone.md', time: '2026-12-22T10:00:00Z' },
  ]
  expect(recentFiles([edited('plan.md', '2026-12-20T10:00:00Z')], times, docs)).toEqual([
    { path: 'plan.md', time: '2026-12-21T10:00:00Z', kind: 'viewed' },
  ])
})

test('viewed files are kept per person and removed with the account', () => {
  rememberViewed(1, 2, 'plan.md')
  beginSession(8)
  expect(readViewed(1, 2)).toEqual([])
  forgetDraftsOf(7)
  beginSession(7)
  expect(readViewed(1, 2)).toEqual([])
})

test('My files opens beside the same list of documents, marked as the current place', async () => {
  serve()
  const place: Place = { id: 'p', path: '/w/1/files', navigate: vi.fn(), setTitle: vi.fn() }
  const page = (props: { open?: string; files?: { item?: string } }) => (
    <PlaceContext.Provider value={place}>
      <KnowledgePage workspace={1} {...props} />
    </PlaceContext.Provider>
  )
  const view = render(page({ files: {} }))
  await screen.findByRole('heading', { name: 'My files', level: 1 })
  const link = await screen.findByRole('link', { name: 'My files' })
  expect(link.getAttribute('aria-current')).toBe('page')
  const tree = await screen.findByRole('list', { name: 'Documents' })
  fireEvent.click(await within(tree).findByRole('button', { name: /^plan\.md/ }))
  const path = `/w/1/knowledge/${encodeURIComponent('2:plan.md')}`
  expect(place.navigate).toHaveBeenLastCalledWith(path, { replace: false })
  view.rerender(page({ open: '2:plan.md' }))
  await screen.findByRole('article', { name: 'plan.md' })
  expect(screen.getByRole('list', { name: 'Documents' })).toBe(tree)
  view.rerender(page({ files: {} }))
  await screen.findByRole('heading', { name: 'My files', level: 1 })
  expect(screen.queryByRole('article')).toBeNull()
})
