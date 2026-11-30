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
