// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Memory, MemoryNote } from '../api.gen'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { clearToasts, Toaster } from '../ui/Toast'
import { MemoryTab } from './MemoryTab'

const PATH = '/api/workspaces/1/memory'
const note = (id: number, text: string, over: Partial<MemoryNote> = {}): MemoryNote => ({
  id,
  text,
  version: 1,
  created_at: '2026-11-02T08:00:00.000Z',
  updated_at: '2026-11-02T08:00:00.000Z',
  agent: null,
  conversation: { id: 41, title: 'Offer for Lisbon' },
  ...over,
})
const memory = (notes: MemoryNote[], enabled = true): Memory => ({ enabled, notes, max_notes: 50, max_text: 500 })
const changes = (calls: Call[]) => calls.filter((c) => c.method !== 'GET')

beforeEach(() => beginSession(1))
afterEach(() => {
  cleanup()
  clearToasts()
  endSession()
  vi.unstubAllGlobals()
})

const show = () =>
  render(
    <>
      <MemoryTab workspace={1} />
      <Toaster />
    </>,
  )

test('memory is off at first, and the switch turns it on', async () => {
  const calls = fakeFetch({ [`GET ${PATH}`]: { body: memory([], false) }, [`PUT ${PATH}`]: { body: memory([]) } })
  show()
  const toggle = (await screen.findByRole('switch', { name: 'Use notes in new chats' })) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  screen.getByText('No notes yet.')
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(changes(calls)).toEqual([{ method: 'PUT', path: PATH, body: { enabled: true } }])
})

test('each note has its date, the chat it came from and its agent', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: memory([
        note(1, 'Prefers tables', { agent: { id: 3, title: 'Sales' } }),
        note(2, 'Old', { conversation: null }),
      ]),
    },
  })
  show()
  const [first, second] = await screen.findAllByRole('listitem')
  expect(within(first).getByRole('link', { name: 'Offer for Lisbon' }).getAttribute('href')).toBe(
    '/w/1/conversations/41',
  )
  within(first).getByText(/2026/)
  within(first).getByText('Only with Sales')
  within(second).getByText('From a deleted chat')
  screen.getByText('2 of 50')
})

test('an edit names the version it changes, and a refused one stays open with the reason', async () => {
  let tries = 0
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: memory([note(1, 'Prefers tables')]) },
    [`PUT ${PATH}/notes/1`]: () =>
      ++tries === 1
        ? { status: 422, body: { error: 'x', code: 'memory_secret' } }
        : { body: memory([note(1, 'Prefers lists', { version: 2 })]) },
  })
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Edit Prefers tables' }))
  const dialog = await screen.findByRole('dialog')
  const save = () => fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  fireEvent.change(within(dialog).getByRole('textbox', { name: 'Note' }), { target: { value: 'Prefers lists' } })
  save()
  await within(dialog).findByText(/password or a key/)
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false),
  )
  save()
  await screen.findByText('Prefers lists')
  expect(changes(calls).at(-1)).toEqual({
    method: 'PUT',
    path: `${PATH}/notes/1`,
    body: { text: 'Prefers lists', version: 1 },
  })
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('deleting one note or all of them asks first', async () => {
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: memory([note(1, 'Prefers tables', { version: 3 }), note(2, 'Works in Lisbon')]) },
    [`DELETE ${PATH}/notes/1?version=3`]: { body: memory([note(2, 'Works in Lisbon')]) },
    [`DELETE ${PATH}/notes`]: { body: memory([]) },
  })
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Delete Prefers tables' }))
  let ask = await screen.findByRole('alertdialog')
  within(ask).getByText('Prefers tables')
  expect(changes(calls)).toEqual([])
  fireEvent.click(within(ask).getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(screen.queryByText('Prefers tables')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'Delete all' }))
  ask = await screen.findByRole('alertdialog')
  fireEvent.click(within(ask).getByRole('button', { name: 'Delete all' }))
  await screen.findByText('No notes yet.')
  expect(changes(calls).map((c) => `${c.method} ${c.path}`)).toEqual([
    `DELETE ${PATH}/notes/1?version=3`,
    `DELETE ${PATH}/notes`,
  ])
})

test('a note edited since the question was asked is kept, and shown as it is now', async () => {
  let reads = 0
  fakeFetch({
    [`GET ${PATH}`]: () => ({
      body: memory([++reads === 1 ? note(1, 'Prefers tables') : note(1, 'Prefers lists', { version: 2 })]),
    }),
    [`DELETE ${PATH}/notes/1?version=1`]: { status: 409, body: { error: 'x', code: 'memory_changed' } },
  })
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Delete Prefers tables' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
  await screen.findByText('Prefers lists')
  expect(screen.queryByText('Note deleted.')).toBeNull()
})

test('an edit may be as long as the server allows, counted the same way', async () => {
  fakeFetch({ [`GET ${PATH}`]: { body: { ...memory([note(1, 'x')]), max_text: 3 } } })
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Edit x' }))
  const box = within(await screen.findByRole('dialog')).getByRole('textbox', { name: 'Note' }) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: '🍎🍎🍎🍐' } })
  expect(box.value).toBe('🍎🍎🍎')
})
