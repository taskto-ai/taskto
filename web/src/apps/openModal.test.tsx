// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { ApiError } from '../api'
import { modalOpen } from '../ui/layers'
import { AppView } from './AppView'
import { APPS_CATALOG_ID } from './catalog'

afterEach(cleanup)

function screenOf(components: object[], items: object[] = []) {
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'app', catalogId: APPS_CATALOG_ID } },
    { version: 'v0.9', updateDataModel: { surfaceId: 'app', path: '/items', value: items } },
    { version: 'v0.9', updateComponents: { surfaceId: 'app', components } },
  ]
}

const withModal = screenOf([
  { id: 'root', component: 'Column', children: ['more'] },
  { id: 'more', component: 'Modal', trigger: 'open', content: 'send' },
  { id: 'open', component: 'Text', text: 'More' },
  { id: 'send', component: 'Button', child: 'send-text', action: { event: { name: 'send' } } },
  { id: 'send-text', component: 'Text', text: 'Send' },
])

test('a refusal is shown and focused inside the open modal, and stays on the screen after it closes', async () => {
  const act = async () => {
    throw new ApiError(400, 'refused by the server')
  }
  render(<AppView surfaceId="app" label="App" transport={{ load: async () => withModal, act }} />)
  await screen.findByText('More')
  fireEvent.click(screen.getByText('More'))
  const dialog = await screen.findByRole('dialog')
  await waitFor(() => expect(modalOpen()).toBe(true))
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  const alert = await screen.findByRole('alert')
  expect(dialog.contains(alert)).toBe(true)
  await waitFor(() => expect(document.activeElement?.contains(alert)).toBe(true))
  expect(dialog.contains(document.activeElement)).toBe(true)

  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(modalOpen()).toBe(false))
  expect(screen.getAllByRole('alert')).toHaveLength(1)
})

function longList(rows: number) {
  const texts = ['a', 'b', 'c', 'd', 'e']
  return screenOf(
    [
      { id: 'root', component: 'Column', children: ['list', 'end'] },
      { id: 'list', component: 'List', children: { componentId: 'row', path: '/items' } },
      { id: 'row', component: 'Column', children: texts },
      ...texts.map((id) => ({ id, component: 'Text', text: { path: 'name' } })),
      { id: 'end', component: 'Text', text: 'The end' },
    ],
    Array.from({ length: rows }, (_, i) => ({ id: i + 1, name: `Row ${i + 1}` })),
  )
}

const CUT_SHORT = /some of it is missing/

test('a list too long to draw whole says that some of it is missing', async () => {
  const act = async () => []
  render(<AppView surfaceId="app" label="App" transport={{ load: async () => longList(1700), act }} />)
  expect(await screen.findByText(CUT_SHORT, {}, { timeout: 60_000 })).toBeTruthy()
}, 90_000)

test('a list that fits says nothing', async () => {
  const act = async () => []
  render(<AppView surfaceId="app" label="App" transport={{ load: async () => longList(3), act }} />)
  await screen.findByText('The end')
  expect(screen.queryByText(CUT_SHORT)).toBeNull()
})
