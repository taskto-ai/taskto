// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { setPreferences } from '../i18n'
import { ptBR } from '../test/locales'
import { ToolRuns } from './ToolLine'
import { type ConversationView, type ToolUse, transcript } from './transcript'

afterEach(() => {
  cleanup()
  setPreferences({ user: 'en' })
})

type Entry = NonNullable<ConversationView['entries']>[number]

const step = (id: string) => ({ type: 'toolCall', id, name: 'private_step', arguments: {} })
const call = (id: string, name = 'search_docs') => ({ type: 'toolCall', id, name, arguments: {} })
const reply = (id: number, ...content: unknown[]): Entry => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content }],
})
const result = (id: number, toolCallId: string): Entry => ({
  id,
  kind: 'pi.tool-result',
  model: [{ role: 'toolResult', toolCallId, toolName: 'private_step', content: [], isError: false }],
})
const text = (said: string) => ({ type: 'text', text: said })
const names = (view: ConversationView) =>
  transcript(view).messages.map((m) => [m.key, m.text, m.tools.map((tool) => tool.name)])

const show = (tools: ToolUse[]) => render(<ToolRuns tools={tools} workspace={1} apps={new Set()} />)

test('withheld steps in a row are one, across the messages that hold only them', () => {
  expect(
    names({
      entries: [
        reply(1, text('Looking'), step('step-1-0-1'), step('step-1-0-2')),
        result(2, 'step-1-0-1'),
        reply(3, step('step-3-0-0')),
        reply(4, step('step-4-0-0'), call('a')),
        reply(5, step('step-5-0-0')),
        reply(6, text('Done'), step('step-6-0-1')),
      ],
    }),
  ).toEqual([
    ['1.0', 'Looking', ['private_step']],
    ['4.0', '', ['search_docs']],
    ['5.0', '', ['private_step']],
    ['6.0', 'Done', ['private_step']],
  ])
})

test('a person’s message between withheld steps keeps them apart', () => {
  const asked: Entry = { id: 2, kind: 'taskto.input', model: [{ role: 'user', content: 'and now?' }] }
  expect(names({ entries: [reply(1, step('a')), asked, reply(3, step('b'))] }).map(([key]) => key)).toEqual([
    '1.0',
    '2.0',
    '3.0',
  ])
})

test('a call that still streams shows as work under way and no step', () => {
  const message = { role: 'assistant', content: [{ ...step('live-0'), name: 'pending_step' }] }
  const { messages } = transcript({ entries: [], docs: { 'pi.live': { run: {}, generation: { message } } } })
  expect(messages).toMatchObject([{ pending: true, tools: [] }])
})

test('a coding agent’s turn that did something private says so after its own line', () => {
  const { messages } = transcript({
    entries: [
      reply(1, call('c1', 'cli_turn')),
      {
        id: 2,
        kind: 'pi.tool-result',
        model: [
          { role: 'toolResult', toolCallId: 'c1', toolName: 'cli_turn', content: [], details: { private: true } },
        ],
      },
    ],
  })
  expect(messages[0].tools.map((tool) => tool.name)).toEqual(['cli_turn', 'private_step'])
})

test.each([
  ['en', 'The agent worked on something private'],
  ['pt-BR', ptBR.conversations.tool.private],
])('a withheld step is one neutral line with nothing to open, in %s', async (locale, said) => {
  setPreferences({ user: locale })
  show([
    { id: 'a', key: 'a', name: 'search_docs' },
    { id: 'p', key: 'p', name: 'private_step' },
    { id: 'b', key: 'b', name: 'search_docs' },
  ])
  const line = (await screen.findByText(said)).closest('.ui-chat-tool')
  expect(line).not.toBeNull()
  expect(line?.querySelector('button, details')).toBeNull()
  expect(document.querySelector('.ui-chat-steps-head')).toBeNull()
  expect(document.querySelectorAll('.ui-chat-tool')).toHaveLength(3)
  expect(document.body.textContent).not.toContain('private_step')
})
