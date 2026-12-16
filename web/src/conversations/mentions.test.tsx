// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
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
