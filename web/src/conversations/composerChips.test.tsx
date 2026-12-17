// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { Composer } from './Composer'
import { CHIP_GAP } from './chips'

afterEach(() => {
  cleanup()
  resetSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const DOC = '[Quarterly plan](/w/1/knowledge/3%3Anotes%2Fplan.md)'
const CARD = '[Fix login](/w/1/boards/3%3A4%3A9)'

const doc = {
  space_id: 3,
  space_name: 'Team',
  path: 'notes/plan.md',
  title: 'Quarterly plan',
  snippet: [],
  score: 1,
  match: 'text',
  version: 'v',
  commit: 'c',
}
const card = { space_id: 3, space_name: 'Team', board_id: 4, board_name: 'Launch', card_id: 9, title: 'Fix login' }

function setUp() {
  const calls = fakeFetch({
    'GET /api/workspaces/1/search': { body: { results: [doc] } },
    'GET /api/workspaces/1/search/conversations': { body: { results: [] } },
    'GET /api/workspaces/1/search/cards': { body: { results: [card] } },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 1 } },
  })
  render(
    <Composer
      workspace={1}
      base="/api/workspaces/1/conversations/7"
      archived={false}
      running={false}
      onSent={() => {}}
    />,
  )
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  return { calls, box }
}

const type = (box: HTMLTextAreaElement, value: string) => fireEvent.change(box, { target: { value } })

async function pickDocument(box: HTMLTextAreaElement, typed = 'see @pla') {
  type(box, typed)
  fireEvent.click(await screen.findByRole('option', { name: /Quarterly plan/ }))
}

async function pickCard(box: HTMLTextAreaElement, typed = 'see #fix') {
  type(box, typed)
  fireEvent.click(await screen.findByRole('option', { name: /Fix login/ }))
}

const sent = async (calls: ReturnType<typeof setUp>['calls']) => {
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  const call = calls.find((c) => c.method === 'POST')
  return (call as { body: { content: string } }).body.content
}

const mirrorChips = () => Array.from(document.querySelectorAll('.ui-chat-link-chip')).map((c) => c.textContent)

test('a document picked with @ shows as a chip with its title, not as Markdown', async () => {
  const { box } = setUp()
  await pickDocument(box)
  expect(box.value).toBe(`see ${CHIP_GAP}Quarterly plan `)
  expect(mirrorChips()).toEqual([`${CHIP_GAP}Quarterly plan`])
  expect(document.querySelector('.ui-chat-link-chip')?.getAttribute('data-kind')).toBe('document')
  expect(box.value).not.toContain('](')
})

test('a card picked with # shows as a chip with its title, not as Markdown', async () => {
  const { box } = setUp()
  await pickCard(box)
  expect(box.value).toBe(`see ${CHIP_GAP}Fix login `)
  expect(document.querySelector('.ui-chat-link-chip')?.getAttribute('data-kind')).toBe('card')
})

test('the chips are read out with their kind and title, through the box’s description', async () => {
  const { box } = setUp()
  await pickDocument(box)
  await pickCard(box, `${box.value}#fix`)
  const described = (box.getAttribute('aria-describedby') ?? '')
    .split(' ')
    .map((id) => document.getElementById(id)?.textContent)
    .join(' ')
  expect(described).toContain('Links in this message: Document: Quarterly plan and Card: Fix login')
  expect(document.querySelector('.ui-chat-input-mirror')?.getAttribute('aria-hidden')).toBe('true')
})

test('the message sent is the same Markdown it always was, byte for byte', async () => {
  const { box, calls } = setUp()
  await pickDocument(box, 'see @pla')
  await pickCard(box, `${box.value}and #fix`)
  type(box, `${box.value}now`)
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await sent(calls)).toBe(`see ${DOC} and ${CARD} now`)
})

test('backspace right after a chip removes the whole chip and nothing else', async () => {
  const { box, calls } = setUp()
  await pickDocument(box)
  type(box, `${box.value}more`)
  const end = `see ${CHIP_GAP}Quarterly plan`.length
  box.setSelectionRange(end, end)
  fireEvent.keyDown(box, { key: 'Backspace' })
  expect(box.value).toBe('see  more')
  expect(mirrorChips()).toEqual([])
  expect(screen.getByRole('status').textContent).toBe('Removed Document: Quarterly plan')
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await sent(calls)).toBe('see  more')
})

test('delete right before a chip removes the whole chip', async () => {
  const { box } = setUp()
  await pickCard(box)
  box.setSelectionRange(4, 4)
  fireEvent.keyDown(box, { key: 'Delete' })
  expect(box.value).toBe('see  ')
  expect(mirrorChips()).toEqual([])
})

test('backspace with the caret away from a chip is left to the browser', async () => {
  const { box } = setUp()
  await pickCard(box)
  box.setSelectionRange(2, 2)
  expect(fireEvent.keyDown(box, { key: 'Backspace' })).toBe(true)
  expect(mirrorChips()).toHaveLength(1)
})

test('the arrow keys step over a chip in one move', async () => {
  const { box } = setUp()
  await pickCard(box)
  const start = 4
  const end = `see ${CHIP_GAP}Fix login`.length
  box.setSelectionRange(start, start)
  expect(fireEvent.keyDown(box, { key: 'ArrowRight' })).toBe(false)
  expect(box.selectionStart).toBe(end)
  expect(fireEvent.keyDown(box, { key: 'ArrowLeft' })).toBe(false)
  expect(box.selectionStart).toBe(start)
  box.setSelectionRange(1, 1)
  expect(fireEvent.keyDown(box, { key: 'ArrowRight' })).toBe(true)
})

test('a caret or selection that lands inside a chip moves to hold the whole chip', async () => {
  const { box } = setUp()
  await pickCard(box)
  const start = 4
  const end = `see ${CHIP_GAP}Fix login`.length
  box.setSelectionRange(start + 3, start + 3)
  fireEvent.select(box)
  expect(box.selectionStart).toBe(start)
  expect(box.selectionEnd).toBe(start)
  box.setSelectionRange(end - 2, end - 2)
  fireEvent.select(box)
  expect(box.selectionStart).toBe(end)
  box.setSelectionRange(2, start + 3)
  fireEvent.select(box)
  expect([box.selectionStart, box.selectionEnd]).toEqual([2, end])
})

test('typing after a chip keeps it, and what is sent still carries its link', async () => {
  const { box, calls } = setUp()
  await pickDocument(box)
  type(box, `${box.value}thanks`)
  expect(mirrorChips()).toHaveLength(1)
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await sent(calls)).toBe(`see ${DOC} thanks`)
})

test('cutting into a chip’s title removes the chip whole', async () => {
  const { box, calls } = setUp()
  await pickDocument(box)
  const value = box.value
  const cut = value.replace('Quarterly', 'Quarterl')
  fireEvent.change(box, { target: { value: cut } })
  expect(mirrorChips()).toEqual([])
  expect(box.value).toBe('see  ')
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await sent(calls)).toBe('see')
})

test('a link typed by hand is sent as typed, and one that is not a picked kind stays Markdown', async () => {
  const { box, calls } = setUp()
  type(box, 'read [docs](https://example.com/a) first')
  expect(box.value).toBe('read [docs](https://example.com/a) first')
  expect(mirrorChips()).toEqual([])
  type(box, `${box.value} and ${CARD}`)
  expect(mirrorChips()).toEqual([`${CHIP_GAP}Fix login`])
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await sent(calls)).toBe(`read [docs](https://example.com/a) first and ${CARD}`)
})

test('a link pasted in a draft comes back as a chip and a note never makes one', async () => {
  const { box } = setUp()
  type(box, `${CARD} `)
  expect(box.value).toBe(`${CHIP_GAP}Fix login `)
  fireEvent.click(screen.getByRole('button', { name: /Add a note/ }))
  expect(screen.queryByText(`${CHIP_GAP}Fix login `)).toBeNull()
  type(box, `note ${CARD}`)
  expect(box.value).toBe(`note ${CARD}`)
  expect(mirrorChips()).toEqual([])
})

test('the caret goes back after a chip when the text around it changes', async () => {
  const { box } = setUp()
  await pickDocument(box)
  type(box, `${box.value}x`)
  expect(box.selectionStart).toBe(box.value.length)
})

test('pasting over a whole chip keeps all the pasted text, even where it ends like the title', async () => {
  const { box, calls } = setUp()
  await pickCard(box, '#fix')
  const chipEnd = `${CHIP_GAP}Fix login`.length
  box.setSelectionRange(0, chipEnd)
  fireEvent(box, new InputEvent('beforeinput', { bubbles: true, inputType: 'insertFromPaste' }))
  type(box, `Skip login${box.value.slice(chipEnd)}`)
  expect(mirrorChips()).toEqual([])
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await sent(calls)).toBe('Skip login')
})

test('a backward selection that snaps to a chip keeps its direction, so Shift+Left can go on', async () => {
  const { box } = setUp()
  await pickCard(box)
  const start = 4
  const end = `see ${CHIP_GAP}Fix login`.length
  box.setSelectionRange(end - 1, end, 'backward')
  fireEvent.select(box)
  expect([box.selectionStart, box.selectionEnd]).toEqual([start, end])
  expect(box.selectionDirection).toBe('backward')
})
