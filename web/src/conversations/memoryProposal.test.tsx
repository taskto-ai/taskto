// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { MemoryProposal as Proposal } from '../api.gen'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { MemoryProposal } from './MemoryProposal'
import { StartedNotesDialog } from './StartedNotes'

const PATH = '/api/workspaces/1/memory/proposals/4'
const TEXT = 'Quotes are always in euros'
const proposal = (over: Partial<Proposal> = {}): Proposal => ({
  id: 4,
  state: 'pending',
  text: TEXT,
  note: null,
  agent: null,
  enabled: true,
  max_text: 500,
  ...over,
})
const saved = (text: string) =>
  proposal({
    state: 'approved',
    text: null,
    note: { id: 2, text, version: 1, created_at: '', updated_at: '', agent: null, conversation: null },
  })
const posts = (calls: Call[]) => calls.filter((c) => c.method === 'POST')
const press = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }))

beforeEach(() => beginSession(1))
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

test('Remember sends back exactly the text on the card, and the card then says so', async () => {
  const calls = fakeFetch({ [`GET ${PATH}`]: { body: proposal() }, [`POST ${PATH}/approve`]: { body: saved(TEXT) } })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await screen.findByText(TEXT)
  expect(screen.getByText('The agent wrote this, perhaps from something it read.')).toBeTruthy()
  expect(screen.queryByRole('checkbox')).toBeNull()
  await press('Remember')
  const outcome = await screen.findByText('Remembered for your later chats')
  expect(posts(calls)).toEqual([
    { method: 'POST', path: `${PATH}/approve`, body: { proposed: TEXT, text: TEXT, agent_only: false } },
  ])
  await waitFor(() => expect(document.activeElement).toBe(outcome))
  expect(screen.queryByRole('button', { name: 'Remember' })).toBeNull()
})

test('an edited note sends the text that was shown and the text the person wrote, on one line', async () => {
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: proposal({ agent: { id: 3, title: 'Sales' } }) },
    [`POST ${PATH}/approve`]: { body: saved('Quotes in euros, no cents') },
  })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await press('Edit')
  fireEvent.change(screen.getByRole('textbox', { name: 'Note' }), { target: { value: 'Quotes in euros,\nno cents' } })
  expect((screen.getByRole('checkbox', { name: 'Use only with Sales' }) as HTMLInputElement).checked).toBe(true)
  await press('Remember')
  await screen.findByText('Quotes in euros, no cents')
  expect(posts(calls)[0].body).toEqual({ proposed: TEXT, text: 'Quotes in euros, no cents', agent_only: true })
})

test('No drops the note', async () => {
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: proposal() },
    [`POST ${PATH}/refuse`]: { body: proposal({ state: 'refused', text: null }) },
  })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await press('No')
  await screen.findByText('Not remembered')
  expect(posts(calls).map((c) => c.path)).toEqual([`${PATH}/refuse`])
  expect(screen.queryByText(TEXT)).toBeNull()
})

test('a note answered in another window is read again instead of sent twice', async () => {
  let reads = 0
  fakeFetch({
    [`GET ${PATH}`]: () => ({ body: ++reads === 1 ? proposal() : proposal({ state: 'refused', text: null }) }),
    [`POST ${PATH}/approve`]: { status: 409, body: { error: 'x', code: 'memory_answered' } },
  })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await press('Remember')
  await screen.findByText('Not remembered')
})

test('with memory off a note can only be refused, and a deleted one says so', async () => {
  fakeFetch({ [`GET ${PATH}`]: { body: proposal({ enabled: false }) } })
  render(<MemoryProposal workspace={1} proposal={4} />)
  expect(((await screen.findByRole('button', { name: 'Remember' })) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'No' }) as HTMLButtonElement).disabled).toBe(false)
  cleanup()
  fakeFetch({ [`GET ${PATH}`]: { body: proposal({ state: 'approved', text: null }) } })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await screen.findByText('This note has been deleted')
})

test('an edit is cut at the same number of characters as the server counts', async () => {
  const calls = fakeFetch({
    [`GET ${PATH}`]: { body: proposal({ max_text: 5 }) },
    [`POST ${PATH}/approve`]: { body: saved('x') },
  })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await press('Edit')
  const box = screen.getByRole('textbox', { name: 'Note' }) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: '🍎🍎🍎🍎🍎' } })
  expect(box.value).toBe('🍎🍎🍎🍎🍎')
  fireEvent.change(box, { target: { value: '🍎🍎🍎🍎🍎🍐' } })
  expect(box.value).toBe('🍎🍎🍎🍎🍎')
  await press('Remember')
  await waitFor(() => expect(posts(calls)[0]?.body).toMatchObject({ text: '🍎🍎🍎🍎🍎' }))
})

test('a note whose agent was deleted meanwhile can no longer be saved, and the card says so', async () => {
  let reads = 0
  fakeFetch({
    [`GET ${PATH}`]: () =>
      ++reads === 1
        ? { body: proposal({ agent: { id: 3, title: 'Sales' } }) }
        : { status: 404, body: { error: 'x', code: 'memory_not_found' } },
    [`POST ${PATH}/approve`]: { status: 404, body: { error: 'x', code: 'memory_not_found' } },
  })
  render(<MemoryProposal workspace={1} proposal={4} />)
  await press('Remember')
  await screen.findByText('This note can no longer be answered. Nothing was saved.')
  expect(screen.queryByText(TEXT)).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
})

test('the notes a chat started with say what became of each', async () => {
  const url = '/api/workspaces/1/conversations/9'
  fakeFetch({
    [`GET ${url}/memory`]: {
      body: {
        notes: [
          { text: 'Prefers tables', state: 'sent' },
          { text: 'Works in Lisbon', state: 'changed' },
          { text: null, state: 'deleted' },
        ],
      },
    },
  })
  render(<StartedNotesDialog workspace={1} url={url} open onClose={() => {}} />)
  const rows = await screen.findAllByRole('listitem')
  expect(rows.map((row) => row.textContent)).toEqual([
    'Prefers tables',
    'Works in LisbonEdited since, so no longer used in this chat.',
    'Deleted noteNo longer used in this chat.',
  ])
})
