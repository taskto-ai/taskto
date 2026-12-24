// @vitest-environment jsdom
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces'
const spaces = [
  { id: 2, workspace_id: 1, kind: 'private', name: 'Private', access: 'write' },
  { id: 3, workspace_id: 1, kind: 'shared', name: 'Marketing', access: 'read' },
]
const source = { id: 7, display_name: 'Drive', kind: 'files', status: 'active' }

const serve = () =>
  fakeFetch({
    [`GET ${base}`]: { body: { spaces } },
    [`GET ${base}/2/docs`]: { body: { docs: [] } },
    [`GET ${base}/3/docs`]: { body: { docs: [] } },
    [`GET ${base}/2/integrations`]: { body: { integrations: [] } },
    [`GET ${base}/3/integrations`]: { body: { integrations: [source] } },
  })

test('the personal space links to My files and the connected sources', async () => {
  serve()
  render(<KnowledgePage workspace={1} open="2" />)
  const places = await screen.findByRole('navigation', { name: 'My files and connected sources' })
  const drive = await within(places).findByRole('link', { name: 'Drive' })
  expect(within(places).getByRole('link', { name: 'My files' }).getAttribute('href')).toBe('/w/1/files')
  expect(drive.getAttribute('href')).toBe('/w/1/files/source%3A7')
})

test('a team space does not offer My files', async () => {
  serve()
  render(<KnowledgePage workspace={1} open="3" />)
  await screen.findByRole('heading', { name: 'Marketing', level: 1 })
  expect(screen.queryByRole('link', { name: 'My files' })).toBeNull()
})
