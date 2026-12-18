// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { type Place, PlaceContext } from '../router'
import { fakeFetch } from '../test/fakes'
import { Composer } from './Composer'
import { Message } from './Message'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('inserts a person at the selection and reports skipped recipients without names', async () => {
  const calls = fakeFetch({
    'POST /conversation/messages': { status: 202, body: { submission_id: 1, not_notified: [99] } },
  })
  render(
    <Composer
      workspace={1}
      base="/conversation"
      archived={false}
      running={false}
      onSent={() => {}}
      people={[{ id: 2, name: 'Bo' }]}
    />,
  )
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'hello world' } })
  box.setSelectionRange(6, 11)
  fireEvent.click(screen.getByRole('button', { name: 'Mention a person, agent, document or conversation' }))
  expect(box.value).toBe('hello @')
  fireEvent.click(screen.getByRole('option', { name: 'Bo' }))
  expect(box.value).toBe('hello @[Bo](user:2) ')
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  expect(await screen.findByText(/1 mentioned person can’t see this conversation/)).toBeTruthy()
  expect(screen.queryByText('99')).toBeNull()
})

test('renders current names and former members instead of token labels', () => {
  const message = { key: 'a', role: 'user' as const, text: 'Hi @[Old](user:2) and @[Secret](user:3)', tools: [] }
  const view = render(<Message message={message} workspace={1} apps={new Set()} people={[{ id: 2, name: 'Bo' }]} />)
  expect(screen.getByText('@Bo')).toBeTruthy()
  expect(screen.getByText('@a former member')).toBeTruthy()
  view.rerender(<Message message={message} workspace={1} apps={new Set()} people={[{ id: 2, name: 'Beatrice' }]} />)
  expect(screen.getByText('@Beatrice')).toBeTruthy()
})

test('a user locator without a human mention keeps the original plain text', () => {
  const text = '**Example** example(user:2)'
  const message = { key: 'a', role: 'user' as const, text, tools: [] }
  render(<Message message={message} workspace={1} apps={new Set()} />)
  expect(screen.getByText(text)).toBeTruthy()
})

test('a human mention preserves surrounding text verbatim', () => {
  const message = {
    key: 'a',
    role: 'user' as const,
    text: '**Hi** @[Bo](user:2) [site](https://example.com)',
    tools: [],
  }
  render(<Message message={message} workspace={1} apps={new Set()} people={[{ id: 2, name: 'Bo' }]} />)
  expect(screen.getByText('@Bo')).toBeTruthy()
  expect(screen.getByText('**Hi** [site](https://example.com)')).toBeTruthy()
  expect(screen.queryByRole('link')).toBeNull()
})

test('a missing author name does not imply the person left the workspace', () => {
  const message = { key: 'a', role: 'user' as const, text: 'hello', author: 7, tools: [] }
  const view = render(<Message message={message} workspace={1} apps={new Set()} />)
  expect(screen.getByText('Unknown author')).toBeTruthy()
  expect(screen.queryByText('a former member')).toBeNull()
  view.rerender(<Message message={message} workspace={1} apps={new Set()} people={[{ id: 7, name: 'Bo' }]} />)
  expect(screen.getByText('Bo')).toBeTruthy()
  expect(screen.queryByText('Unknown author')).toBeNull()
})

const DOC = '[documents/test.md](/w/1/knowledge/1%3Adocuments%2Ftest.md)'
const CARD = '[Fix login](/w/1/boards/3%3A4%3A9)'

function sent(text: string, extra: Record<string, unknown> = {}, people = [{ id: 2, name: 'Bo' }]) {
  const message = { key: 'a', role: 'user' as const, text, tools: [], ...extra }
  return render(<Message message={message} workspace={1} apps={new Set()} people={people} />)
}

test('a sent document link shows as a chip and opens the document', () => {
  const navigate = vi.fn()
  const place: Place = { id: 'p', path: '/w/1/conversations/7', navigate, setTitle: vi.fn() }
  render(
    <PlaceContext.Provider value={place}>
      <Message message={{ key: 'a', role: 'user', text: `see ${DOC} now`, tools: [] }} workspace={1} apps={new Set()} />
    </PlaceContext.Provider>,
  )
  const chip = screen.getByRole('link', { name: 'documents/test.md' })
  expect(chip.getAttribute('data-kind')).toBe('document')
  expect(document.body.textContent).not.toContain('](')
  fireEvent.click(chip)
  expect(navigate).toHaveBeenCalledWith('/w/1/knowledge/1%3Adocuments%2Ftest.md')
})

test('a sent card link shows as a card chip', () => {
  sent(`fix ${CARD}`)
  expect(screen.getByRole('link', { name: 'Fix login' }).getAttribute('data-kind')).toBe('card')
  expect(document.body.textContent).not.toContain('](')
})

test('a link that is not a document or card stays plain text', () => {
  const text = 'see [site](https://example.com) and [Plan](/w/2/knowledge/3%3Aa.md)'
  sent(text)
  expect(screen.queryByRole('link')).toBeNull()
  expect(screen.getByText(text)).toBeTruthy()
})

test('chips sit beside the agent chip and human mentions', () => {
  sent(`@[Claude](agent:cli/default) hi @[Bo](user:2) ${DOC}`)
  expect(screen.getByText('@Claude')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'documents/test.md' })).toBeTruthy()
  expect(screen.getByText('@Bo')).toBeTruthy()
})

test("another member's message shows the chip too", () => {
  sent(`look ${DOC}`, { author: 2 })
  expect(screen.getByText('Bo')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'documents/test.md' })).toBeTruthy()
})

test('a copied message keeps its link text', () => {
  sent(`look ${DOC}`, { copied: true })
  expect(screen.queryByRole('link')).toBeNull()
})

test.each([
  ['a backslash dot-dot', '[x](/w/1/knowledge/..\\..\\..\\w\\2\\knowledge\\3%3Ab.md)'],
  ['a backslash path into another workspace', '[x](/w/1/knowledge/3%3Aa.md\\..\\..\\..\\w\\2\\knowledge\\3%3Ab.md)'],
  ['a percent-encoded dot-dot', '[x](/w/1/knowledge/%2e%2e)'],
  ['an encoded dot-dot segment in the item', '[x](/w/1/knowledge/3%3A%2E%2E%2F..%2Fb.md)'],
])('a link of this workspace that resolves elsewhere stays plain text: %s', (_name, link) => {
  sent(`see ${link}`)
  expect(screen.queryByRole('link')).toBeNull()
  expect(document.body.textContent).toContain(link)
})
