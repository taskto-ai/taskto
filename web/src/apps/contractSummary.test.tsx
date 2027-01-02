// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { IntegrationContract } from '../api'
import { setPreferences } from '../i18n'
import { contract } from '../test/integrations'
import { ContractSummary } from './ContractSummary'

const openDetails = () => fireEvent.click(screen.getByRole('button', { name: 'Show contract details' }))

afterEach(async () => {
  cleanup()
  await setPreferences({ user: null })
})

test.each([
  {
    locale: 'en',
    text: /another app already reads, mail read before this app is published is not delivered to this app, even if it arrived after the approval/,
  },
  {
    locale: 'pt-BR',
    text: /outro app já lê, os e-mails lidos antes da publicação deste app não são entregues a ele, mesmo que tenham chegado depois da aprovação/,
  },
])(
  'in $locale only a messages contract says what a late publication misses on a shared mailbox',
  async ({ locale, text }) => {
    await setPreferences({ user: locale })
    const { rerender } = render(
      <ContractSummary contract={{ ...contract, kind: 'messages', links: [], handlers: [] }} />,
    )
    expect(screen.getByText(text)).toBeTruthy()
    rerender(<ContractSummary contract={contract} />)
    expect(screen.queryByText(text)).toBeNull()
  },
)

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
  expect(screen.getByText(/“sender” gets the sender’s address/)).toBeTruthy()
  expect(screen.getByText(/“body” gets the message/)).toBeTruthy()
  expect(screen.getByText(/“status” gets “new”/)).toBeTruthy()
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
  openDetails()
  const limits = screen.getByText(
    /Through a WhatsApp integration, replies go to the WhatsApp phone number or business-scoped user ID the message came from/,
  )
  expect(limits.textContent).toContain('within 24 hours of the customer’s last message')
  expect(limits.textContent).toContain('Instagram')
  const instagram = screen.getByText(/Through a Meta integration with an Instagram account ID/)
  expect(instagram.textContent).toContain('a Meta integration with an Instagram account ID')
  expect(instagram.textContent).toContain('plain-text direct message of up to 1,000 bytes')
  expect(instagram.textContent).toContain('to the Instagram account the message came from')
  expect(instagram.textContent).toContain('usually 24 hours after the customer’s last message')
  expect(limits.textContent).not.toContain('no phone number')
  const email = screen.getByText(/Through an email mailbox, a reply is a plain-text email/)
  expect(email.textContent).toContain('sent from the mailbox’s own address')
  expect(email.textContent).toContain('only to the address the customer’s email came from')
  expect(email.textContent).toContain('no copy or blind copy and no attachments')
  expect(email.textContent).toContain('“Re:” and the customer’s subject')
  expect(email.textContent).toContain('when their message has a usable ID')
  expect(email.textContent).toContain('It goes once, when the action runs')
  expect(email.textContent).toContain('If the mail server never confirms it, it is not sent again by itself')
  expect(email.textContent).toContain('tries to keep a copy in the mailbox’s Sent folder')
})

test('a messages contract that sends no reply does not state reply limits', () => {
  render(
    <ContractSummary
      contract={{ ...contract, kind: 'messages', operations: ['receive'], links: [], handlers: [], messages: [] }}
    />,
  )
  expect(screen.queryByText(/replies go to the WhatsApp phone number or business-scoped user ID/)).toBeNull()
  expect(screen.queryByText(/Through an email mailbox/)).toBeNull()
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

test('a reply contract names the channels its choice field lists, and says what a text field means', () => {
  const reply = {
    action: 'reply',
    action_kind: 'update',
    to_field: 'sender',
    channel_field: 'channel',
    text_field: 'answer',
    max_length: 500,
  }
  const base: IntegrationContract = {
    ...contract,
    kind: 'messages',
    operations: ['receive', 'send'],
    links: [],
    handlers: [],
    messages: [reply],
  }
  const { unmount } = render(
    <ContractSummary
      contract={{
        ...base,
        fields: [{ name: 'channel', type: 'choice', options: ['instagram', 'whatsapp'] }],
      }}
    />,
  )
  openDetails()
  expect(
    screen.getByText(/In the field “channel”, the channels a reply can go out on are: “instagram” and “whatsapp”/),
  ).toBeTruthy()
  expect(screen.queryByText(/accepts any text/)).toBeNull()
  unmount()
  render(<ContractSummary contract={{ ...base, fields: [{ name: 'channel', type: 'string', max_length: 20 }] }} />)
  openDetails()
  expect(screen.getByText(/The field “channel” accepts any text.*only on WhatsApp/)).toBeTruthy()
  expect(screen.queryByText(/the channels a reply can go out on are/)).toBeNull()
})

test('payment details retain field constraints and event rules', () => {
  render(<ContractSummary contract={contract} />)
  expect(screen.getByText(/payment link for the amount in “total”/).textContent).toContain('EUR')
  expect(screen.getByText(/only if/).textContent).toContain('status')
  expect(screen.queryByText(/“receipt”: /)).toBeNull()
  openDetails()
  expect(screen.getByText(/“receipt”: /).textContent).toContain('5,000,000 bytes')
  expect(screen.getByText(/“receipt”: /).textContent).toContain('2 files')
  expect(screen.getByText(/“total”: /).textContent).toContain('100,000')
  expect(screen.getByText(/“status”: /).textContent).toContain('“draft”')
  expect(screen.getByText(/“status”: /).textContent).toContain('“paid”')
  expect(screen.getByText(/“status”: /).textContent).toContain('“sent”')
})

test('contract detail preserves field rules, currencies, descriptions and conditional writes', () => {
  render(
    <ContractSummary
      contract={{
        ...contract,
        links: [
          {
            ...contract.links[0],
            currency: undefined,
            currency_field: 'currency',
            currency_options: ['BRL', 'EUR'],
            when: { field: 'status', op: 'eq', value: 'sent' },
          },
        ],
        fields: [
          { name: 'barcode', type: 'barcode', required: true, format: 'qr', editable: true },
          {
            name: 'attachment',
            type: 'attachment',
            required_when: { field: 'status', op: 'eq', value: 'paid' },
            max_files: 3,
            max_bytes: 1234567,
          },
          { name: 'amount', type: 'number', min: 0, max: 321 },
          { name: 'currency', type: 'choice', options: ['BRL', 'EUR'] },
          { name: 'memo', type: 'string', max_length: 77 },
        ],
      }}
    />,
  )
  openDetails()
  const text = document.body.textContent ?? ''
  for (const term of [
    'currency',
    'BRL',
    'EUR',
    'customer',
    'number',
    'record’s number',
    'status',
    'sent',
    'barcode',
    'qr',
    'required',
    'replaced',
    'attachment',
    'paid',
    '3 files',
    '1,234,567 bytes',
    '321',
    'memo',
    '77 characters',
    'paid_at',
    'payment succeeds',
  ])
    expect(text).toContain(term)
})

test('message handler conditions are visible', () => {
  render(
    <ContractSummary
      contract={{
        ...contract,
        kind: 'messages',
        links: [],
        messages: [],
        only_if: [{ event: 'message.received', rule: { field: 'status', op: 'eq', value: 'open' } }],
      }}
    />,
  )
  expect(screen.getByText(/For event message.received, only when/).textContent).toContain('open')
})

test('a calculated field of the contract is told with what it is calculated from', () => {
  const fields = [
    { name: 'total', type: 'number', calculation: { op: 'subtract', fields: ['price', 'discount'], decimals: 2 } },
  ]
  render(<ContractSummary contract={{ ...contract, fields }} />)
  openDetails()
  expect(screen.getByText(/calculated: “price” − “discount”, rounded to 2 decimal places/)).toBeTruthy()
})
