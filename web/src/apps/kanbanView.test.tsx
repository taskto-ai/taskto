// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { AppView } from './AppView'
import { APPS_CATALOG_ID, DEFINITION_VERSION } from './catalog'
import type { ActionPayload } from './transport'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: null })
})

const options = [
  { value: 'open', label: 'Open' },
  { value: 'doing', label: 'Doing' },
  { value: 'done', label: 'Done' },
]

const items = [
  { id: 1, _revision: 4, title: 'Pay rent', status: 'open', amount: 1234.5 },
  { id: 2, _revision: 1, title: 'Fix the shelf', status: 'doing', amount: 20 },
  { id: 3, _revision: 2, title: 'Call the bank', amount: 3 },
]

function surface(rows: unknown[] = items, board: Record<string, unknown> = {}, fields: Record<string, unknown> = {}) {
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'app-1', catalogId: APPS_CATALOG_ID } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: 'app-1',
        components: [
          {
            id: 'root',
            component: 'Kanban',
            items: { path: '/items' },
            field: 'status',
            title: 'title',
            label: 'Deals',
            move: 'set_status',
            open: 'open_deal',
            details: [{ field: 'amount', label: 'Amount', type: 'number' }],
            ...board,
          },
        ],
      },
    },
    {
      version: 'v0.9',
      updateDataModel: {
        surfaceId: 'app-1',
        path: '/',
        value: {
          items: rows,
          draft: {},
          _fields: { status: { options, required: false, editable: false }, ...fields },
        },
      },
    },
  ]
}

function app(
  messages: unknown[],
  sent: ActionPayload[] = [],
  act: (action: ActionPayload) => Promise<unknown[]> = async () => [],
) {
  return (
    <AppView
      surfaceId="app-1"
      label="Deals app"
      release={{ definition_version: DEFINITION_VERSION, requires: ['component.Kanban'] }}
      transport={{
        load: async () => structuredClone(messages),
        act: async (action) => {
          sent.push(action)
          return act(action)
        },
      }}
    />
  )
}

const column = (name: string) => screen.findByRole('list', { name: new RegExp(`^${name}\\b`) })
const cardOf = async (name: string, title: string) =>
  within(await column(name))
    .getByRole('heading', { name: title })
    .closest('li') as HTMLElement

test('columns follow the choice options, with counts, and a record with no value sits in No status', async () => {
  render(app(surface()))
  expect(within(await column('Open')).getByRole('heading', { name: 'Pay rent' })).toBeTruthy()
  expect(within(await column('Open')).getByText('1,234.5')).toBeTruthy()
  expect(within(await column('Doing')).getByRole('heading', { name: 'Fix the shelf' })).toBeTruthy()
  expect(within(await column('Done')).queryByRole('listitem')).toBeNull()
  expect(within(await column('No status')).getByRole('heading', { name: 'Call the bank' })).toBeTruthy()
  expect((await column('Open')).getAttribute('aria-label')).toBe('Open 1')
  expect((await column('Done')).getAttribute('aria-label')).toBe('Done 0')
})

test('Move to runs the update with the row’s id and the option', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(), sent))
  fireEvent.click(within(await column('No status')).getByRole('button', { name: 'Move to Call the bank' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Move to Done' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'set_status', context: { id: 3, status: 'done' }, expectedRevision: 2 })
})

test('the menu opens from the keyboard', async () => {
  render(app(surface()))
  const button = await within(await column('Open')).findByRole('button', { name: 'Move to Pay rent' })
  button.focus()
  fireEvent.keyDown(button, { key: 'ArrowDown' })
  expect(screen.getByRole('menuitem', { name: 'Move to Done' })).toBeTruthy()
})

test('dropping a card on a column runs the same update', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(), sent))
  const card = await cardOf('Open', 'Pay rent')
  const done = await column('Done')
  fireEvent.dragStart(card)
  fireEvent.dragOver(done)
  fireEvent.drop(done)
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'set_status', context: { id: 1, status: 'done' }, expectedRevision: 4 })
})

test('an error leaves the card where it was', async () => {
  render(
    app(surface(), [], async () => {
      throw new Error('refused')
    }),
  )
  fireEvent.click(within(await column('Open')).getByRole('button', { name: 'Move to Pay rent' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Move to Done' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened')
  expect(within(await column('Open')).getByRole('heading', { name: 'Pay rent' })).toBeTruthy()
  expect(within(await column('Done')).queryByRole('heading', { name: 'Pay rent' })).toBeNull()
})

test('without move, nothing can be dragged or moved', async () => {
  render(app(surface(items, { move: undefined })))
  const card = await cardOf('Open', 'Pay rent')
  expect(screen.queryByRole('button', { name: /^Move to / })).toBeNull()
  expect(card.draggable).toBe(false)
})

test('a required choice offers no way to clear it', async () => {
  render(app(surface(items, {}, { status: { options, required: true, editable: false } })))
  fireEvent.click(within(await column('Open')).getByRole('button', { name: 'Move to Pay rent' }))
  expect(screen.queryByRole('menuitem', { name: 'Move to No status' })).toBeNull()
  expect(screen.getByRole('menuitem', { name: 'Move to Done' })).toBeTruthy()
})

test('clearing a value sends null', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(), sent))
  fireEvent.click(within(await column('Open')).getByRole('button', { name: 'Move to Pay rent' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Move to No status' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'set_status', context: { id: 1, status: null } })
})

test('the title is the way in and runs the navigate action', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(), sent))
  const open = await column('Open')
  expect(within(open).queryByRole('button', { name: 'Open Pay rent' })).toBeNull()
  fireEvent.click(within(open).getByRole('button', { name: 'Pay rent' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'open_deal', context: { id: 1 }, expectedRevision: 4 })
})

test('the whole card opens the record, but the move menu does not', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(), sent))
  const card = await cardOf('Open', 'Pay rent')
  expect(card.hasAttribute('data-opens')).toBe(true)
  fireEvent.click(within(card).getByText('1,234.5'))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'open_deal', context: { id: 1 } })
  fireEvent.click(within(card).getByRole('button', { name: 'Move to Pay rent' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Move to Done' }))
  await waitFor(() => expect(sent).toHaveLength(2))
  expect(sent[1]).toMatchObject({ name: 'set_status', context: { id: 1, status: 'done' } })
})

test('without open, the title is plain text and the card does not open', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(items, { open: undefined }), sent))
  const card = await cardOf('Open', 'Pay rent')
  expect(card.hasAttribute('data-opens')).toBe(false)
  expect(within(card).queryByRole('button', { name: 'Pay rent' })).toBeNull()
  fireEvent.click(within(card).getByText('1,234.5'))
  expect(sent).toHaveLength(0)
})

test('a card that is not saved yet is plain text and does not open', async () => {
  const sent: ActionPayload[] = []
  render(app(surface([{ id: -1, _revision: 1, title: 'Draft deal', status: 'open', amount: 5 }]), sent))
  const card = await cardOf('Open', 'Draft deal')
  expect(card.hasAttribute('data-opens')).toBe(false)
  expect(within(card).queryByRole('button', { name: 'Draft deal' })).toBeNull()
  fireEvent.click(within(card).getByText('5'))
  expect(sent).toHaveLength(0)
})

test('selecting text on a card does not open it', async () => {
  const sent: ActionPayload[] = []
  render(app(surface(), sent))
  const card = await cardOf('Open', 'Pay rent')
  const text = within(card).getByText('1,234.5')
  const range = document.createRange()
  range.selectNodeContents(text)
  window.getSelection()?.removeAllRanges()
  window.getSelection()?.addRange(range)
  fireEvent.click(text)
  expect(sent).toHaveLength(0)
  window.getSelection()?.removeAllRanges()
  fireEvent.click(text)
  await waitFor(() => expect(sent).toHaveLength(1))
})
