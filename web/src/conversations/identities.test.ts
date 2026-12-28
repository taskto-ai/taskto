import { expect, test } from 'vitest'
import { follow, type Identities, identityOf, NO_IDENTITIES } from './identities'
import { type ConversationView, transcript } from './transcript'

type Entry = NonNullable<ConversationView['entries']>[number]

const call = (id: string) => ({ type: 'toolCall', id, name: 'list_docs', arguments: {} })
const said = (text: string, ...tools: string[]) => ({
  role: 'assistant',
  content: [{ type: 'text', text }, ...tools.map(call)],
})
const user = (id: number, content = 'go'): Entry => ({ id, kind: 'pi.user', model: [{ role: 'user', content }] })
const reply = (id: number, text: string, ...tools: string[]): Entry => ({
  id,
  kind: 'pi.assistant',
  model: [said(text, ...tools)],
})
const ended = (id: number, text: string, stopReason: string): Entry => ({
  id,
  kind: 'pi.assistant',
  model: [{ ...said(text), stopReason, errorMessage: 'no' }],
})
const result = (id: number, tool: string): Entry => ({
  id,
  kind: 'pi.toolResult',
  model: [{ role: 'toolResult', toolCallId: tool, toolName: 'list_docs', content: [] }],
})
const view = (entries: Entry[], live?: object): ConversationView => ({
  entries,
  docs: { 'pi.live': live ? { run: {}, generation: { message: live } } : {} },
})

function walk(...views: ConversationView[]): string[][] {
  let at: Identities = NO_IDENTITIES
  return views.map((v) => {
    const { messages } = transcript(v)
    at = follow(at, messages)
    const keys = messages.map((m) => identityOf(at, m.key))
    expect(new Set(keys).size).toBe(keys.length)
    return keys
  })
}

test('a reply keeps its identity when it is saved, and the next one gets its own', () => {
  const got = walk(
    view([user(1)], said('Hel')),
    view([user(1)], said('Hello')),
    view([user(1), reply(2, 'Hello.')]),
    view([user(1), reply(2, 'Hello.'), user(3)], said('More')),
    view([user(1), reply(2, 'Hello.'), user(3), reply(4, 'More')]),
  )
  expect(got[2]).toEqual(got[0])
  expect(got[4]).toEqual(got[3])
  expect(got[4]).toEqual(['1.0', 'live.0', '3.0', 'live.1'])
})

test('texts with tools between them are followed one by one, also when one is saved as the next begins', () => {
  const saved = [user(1), reply(2, 'First', 'a'), result(3, 'a')]
  const got = walk(
    view([user(1)], said('First', 'a')),
    view(saved, said('Second')),
    view([...saved, reply(4, 'Second')]),
  )
  expect(got).toEqual([
    ['1.0', 'live.0'],
    ['1.0', 'live.0', 'live.1'],
    ['1.0', 'live.0', 'live.1'],
  ])
})

test('a stopped or failed reply keeps its place, and a retry is another message', () => {
  expect(walk(view([user(1)], said('Half')), view([user(1), ended(2, 'Half', 'aborted')])).at(-1)).toEqual([
    '1.0',
    'live.0',
  ])
  const failed = [user(1), ended(2, 'Half', 'error')]
  expect(walk(view([user(1)], said('Half')), view(failed), view(failed, said('Again'))).at(-1)).toEqual([
    '1.0',
    'live.0',
    'live.1',
  ])
})

test('a snapshot after a reconnect finds the reply among what else was saved, by its own words', () => {
  const got = walk(
    view([user(1)], said('Hello')),
    view([user(1), reply(2, 'Hello there', 'a'), result(3, 'a'), reply(4, 'Hello again'), user(5)], said('Now')),
  )
  expect(got[1]).toEqual(['1.0', 'live.0', '4.0', '5.0', 'live.1'])
})

test('a later reply with the same first words never takes the place of one that was saved differently', () => {
  const open = '~~~js\nlet a'
  const saved = [user(1), ended(2, '~~~js\nlet b', 'error'), user(3)]
  const got = walk(
    view([user(1)], said(open)),
    view([...saved, reply(4, `${open} = 42`)]),
    view([...saved, reply(4, `${open} = 42`), user(5)], said(open)),
  )
  expect(got[0]).toEqual(['1.0', 'live.0'])
  expect(got[1]).toEqual(['1.0', '2.0', '3.0', '4.0'])
  expect(got[2]).toEqual(['1.0', '2.0', '3.0', '4.0', '5.0', 'live.1'])
  expect(walk(view([user(1)], said(open)), view(saved, said(`${open} = 42`)))[1].at(-1)).toBe('live.1')
  expect(walk(view([user(1)], said(open)), view([user(1), user(3), reply(4, open)]))[1]).toEqual(['1.0', '3.0', '4.0'])
})

test('a live message that is replaced or goes away, with nothing saved for it, leaves its name unused', () => {
  const got = walk(
    view([user(1)], said('One')),
    view([user(1)], said('Two')),
    view([user(1)]),
    view([user(1)], said('Two')),
    view([user(1), reply(2, 'Two')]),
  )
  expect(got.map((keys) => keys[1])).toEqual(['live.0', 'live.1', undefined, 'live.2', 'live.2'])
})

test('history loaded above, a message sent meanwhile and a reply with other words take no identity', () => {
  const got = walk(
    view([user(5)], said('He')),
    view([user(1), reply(2, 'Hello'), user(5), user(6)], said('Hey')),
    view([user(1), reply(2, 'Hello'), user(5), user(6), reply(7, 'Other')]),
  )
  expect(got[1]).toEqual(['1.0', '2.0', '5.0', '6.0', 'live.0'])
  expect(got[2]).toEqual(['1.0', '2.0', '5.0', '6.0', '7.0'])
})
