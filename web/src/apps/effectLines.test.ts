import { expect, test } from 'vitest'
import type { AppDraft } from '../api'
import { effectLines } from './effectLines'

const f = { list: (items: readonly string[]) => items.join(', '), number: (n: number) => String(n) }

test('a payment link is said with its slot, amount, currency and where the link goes', () => {
  const draft: AppDraft = {
    definition_version: 3,
    requires: ['effect.create_payment_link'],
    actions: {
      send: {
        kind: 'update',
        effects: [
          {
            kind: 'create_payment_link',
            integration: 'payments',
            amount_field: 'total',
            currency: 'EUR',
            url_field: 'pay_url',
            id_field: 'payment_id',
          },
        ],
      },
      resend: {
        kind: 'update',
        effects: [
          {
            kind: 'create_payment_link',
            integration: 'payments',
            amount_field: 'total',
            currency_field: 'currency',
            url_field: 'pay_url',
            id_field: 'payment_id',
            when: { field: 'status', op: 'eq', value: 'overdue' },
          },
        ],
      },
    },
  }
  expect(effectLines({ effect_targets: [] }, draft, f)).toEqual([
    'Asks the “payments” integration for a link to pay total in the currency of currency, and puts the link in pay_url and its id in payment_id, only when status is “overdue”.',
    'Asks the “payments” integration for a link to pay total in EUR, and puts the link in pay_url and its id in payment_id.',
  ])
})

test('an agent turn is said as sending the record to the agent for the person who acted, never as opening a document', () => {
  const draft: AppDraft = {
    definition_version: 5,
    requires: ['effect.run_agent'],
    actions: {
      add: { kind: 'insert', effects: [{ kind: 'run_agent', prompt: 'Summarize {{text}}', result_field: 'summary' }] },
    },
  }
  expect(effectLines({ effect_targets: [] }, draft, f)).toEqual([
    'Asks the agent, on the model each person picks, and writes its answer into summary.',
  ])
})

test('a reply is said as a message to the address the message came from, never as opening a document', () => {
  const draft: AppDraft = {
    definition_version: 5,
    requires: ['effect.send_message'],
    actions: {
      reply: {
        kind: 'update',
        effects: [
          {
            kind: 'send_message',
            integration: 'inbox',
            to_field: 'sender',
            channel_field: 'channel',
            text_field: 'reply',
            sent_at_field: 'sent',
          },
        ],
      },
      again: {
        kind: 'update',
        effects: [
          {
            kind: 'send_message',
            integration: 'inbox',
            to_field: 'sender',
            channel_field: 'channel',
            text_field: 'reply',
            when: { field: 'status', op: 'eq', value: 'open' },
          },
        ],
      },
    },
  }
  expect(effectLines({ effect_targets: [] }, draft, f)).toEqual([
    'Sends the text of reply through the “inbox” integration to the address the message came from, only when status is “open”.',
    'Sends the text of reply through the “inbox” integration to the address the message came from, and writes the time it was sent to sent.',
  ])
})
