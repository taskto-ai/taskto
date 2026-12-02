// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { IntegrationContract } from '../api'
import { contract } from '../test/integrations'
import { ContractSummary } from './ContractSummary'

afterEach(cleanup)

test('two links with the same action and fields are two lines, with no duplicate key', () => {
  const error = vi.spyOn(console, 'error').mockImplementation(() => {})
  try {
    const link = contract.links?.[0]
    if (!link) throw new Error('the fixture has a link')
    render(<ContractSummary contract={{ ...contract, links: [link, { ...link, when: undefined }] }} />)
    expect(screen.getAllByText(/it asks for a payment link for the amount in “total”/)).toHaveLength(2)
    const keyWarnings = error.mock.calls.filter((c) => String(c[0]).includes('same key'))
    expect(keyWarnings).toEqual([])
  } finally {
    error.mockRestore()
  }
})

test('a messages contract says which fields a message fills, the cut, and who can read the records', () => {
  const messages: IntegrationContract = {
    version: 5,
    kind: 'messages',
    operations: ['receive'],
    sends: [],
    currencies: [],
    events: ['message.received'],
    writes: [{ field: 'body', values: [], from: ['body'] }],
    only_if: [],
    links: [],
    handlers: [
      {
        event: 'message.received',
        sets: [
          { field: 'sender', from: 'from_address' },
          { field: 'body', from: 'body' },
          { field: 'status', value: 'new' },
        ],
      },
    ],
    fields: [],
    truncates: [{ field: 'body', max_length: 20 }],
  }
  render(<ContractSummary contract={messages} />)
  expect(screen.getByText(/Receives messages from the connected channel/)).toBeTruthy()
  expect(screen.getByText(/“sender” ← the sender's address/)).toBeTruthy()
  expect(screen.getByText(/“body” ← the message/)).toBeTruthy()
  expect(screen.getByText(/“status” ← “new”/)).toBeTruthy()
  expect(screen.getByText(/Text in “body” longer than 20 characters is cut/)).toBeTruthy()
  expect(screen.getByText(/people who may read all records of this app/)).toBeTruthy()
})

test('a messages contract that sends says what is sent, how long, to whom and when', () => {
  const messages: IntegrationContract = {
    version: 5,
    kind: 'messages',
    operations: ['receive', 'send'],
    sends: ['body', 'channel', 'sender'],
    currencies: [],
    events: ['message.received'],
    writes: [],
    only_if: [],
    links: [],
    handlers: [],
    fields: [],
    messages: [
      {
        action: 'reply',
        action_kind: 'update',
        to_field: 'sender',
        channel_field: 'channel',
        text_field: 'answer',
        max_length: 500,
        sent_at_field: 'sent',
        when: { field: 'status', op: 'eq', value: 'open' },
      },
    ],
  }
  render(<ContractSummary contract={messages} />)
  expect(screen.getByText(/Replies the app may send/)).toBeTruthy()
  const line = screen.getByText(/When the action “reply” \(it changes a record\) runs, it sends the text of “answer”/)
  expect(line.textContent).toContain('up to 500 characters')
  expect(line.textContent).toContain('to the address in “sender”, on the channel in “channel”')
  expect(line.textContent).toContain('only the address and channel the message came from')
  expect(line.textContent).toContain('writes the time it was sent to “sent”')
  expect(line.textContent).toMatch(/Only when /)
  const limits = screen.getByText(/Replies go only to WhatsApp phone numbers/)
  expect(limits.textContent).toContain('within 24 hours of the customer’s last message')
  expect(limits.textContent).toContain('Instagram')
})

test('a messages contract that sends no reply does not state reply limits', () => {
  render(
    <ContractSummary
      contract={{ ...contract, kind: 'messages', operations: ['receive'], links: [], handlers: [], messages: [] }}
    />,
  )
  expect(screen.queryByText(/Replies go only to WhatsApp phone numbers/)).toBeNull()
})

test('two replies with the same action and text field are two lines, with no duplicate key', () => {
  const error = vi.spyOn(console, 'error').mockImplementation(() => {})
  try {
    const reply = {
      action: 'reply',
      action_kind: 'update',
      to_field: 'sender',
      channel_field: 'channel',
      text_field: 'answer',
      max_length: 500,
    }
    render(
      <ContractSummary
        contract={{
          ...contract,
          kind: 'messages',
          operations: ['receive', 'send'],
          links: [],
          handlers: [],
          messages: [
            { ...reply, when: { field: 'status', op: 'eq', value: 'open' } },
            { ...reply, when: { field: 'status', op: 'eq', value: 'new' } },
          ],
        }}
      />,
    )
    expect(screen.getAllByText(/it sends the text of “answer”/)).toHaveLength(2)
    expect(error.mock.calls.filter((c) => String(c[0]).includes('same key'))).toEqual([])
  } finally {
    error.mockRestore()
  }
})
