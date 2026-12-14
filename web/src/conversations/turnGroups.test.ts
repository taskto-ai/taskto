import { expect, test } from 'vitest'
import type { ChatMessage, TurnMetrics } from './transcript'
import { dayKey, placeTurns } from './turnGroups'

const user = (key: string, text = 'ask'): ChatMessage => ({ key, role: 'user', text, tools: [] })
const reply = (key: string, text = 'answer', extra: Partial<ChatMessage> = {}): ChatMessage => ({
  key,
  role: 'assistant',
  text,
  tools: [],
  ...extra,
})
const turn = (first: number, last: number, extra: Partial<TurnMetrics> = {}): TurnMetrics => ({
  first_entry: first,
  last_entry: last,
  input_tokens: 1,
  output_tokens: 2,
  cache_read_tokens: 3,
  cache_write_tokens: 4,
  ...extra,
})

const footers = (messages: ChatMessage[], turns: TurnMetrics[], running = false, zone?: string) =>
  [...placeTurns(messages, turns, running, zone)].flatMap(([key, p]) => (p.footer ? [[key, p.footer] as const] : []))
const days = (messages: ChatMessage[], turns: TurnMetrics[], zone?: string) =>
  [...placeTurns(messages, turns, false, zone)].flatMap(([key, p]) => (p.day ? [[key, p.day] as const] : []))

test('each finished turn has one footer, under its last reply', () => {
  const messages = [user('1.0'), reply('2.0'), user('3.0'), reply('4.0', 'first part'), reply('6.0', 'second part')]
  const got = footers(messages, [turn(1, 2), turn(3, 6)])
  expect(got.map(([key]) => key)).toEqual(['2.0', '6.0'])
  expect(got[1][1].turn).toEqual(turn(3, 6))
  expect(got[1][1].markdown).toBe('first part\n\nsecond part')
  expect(got[1][1].speakable.map((m) => m.key)).toEqual(['4.0', '6.0'])
})

test('no footer under a reply that is still being written, nor under the last turn while the run goes on', () => {
  const pending = [user('1.0'), reply('live', 'half', { pending: true })]
  expect(footers(pending, [])).toEqual([])
  const running = [user('1.0'), reply('2.0'), user('3.0'), reply('4.0')]
  expect(footers(running, [turn(1, 2)], true).map(([key]) => key)).toEqual(['2.0'])
  expect(footers(running, [turn(1, 2)], false).map(([key]) => key)).toEqual(['2.0', '4.0'])
})

test('a turn is matched by its entry range and a reply outside every range gets no numbers', () => {
  const messages = [user('1.0'), reply('2.0'), user('3.0'), reply('4.0')]
  const got = footers(messages, [turn(3, 4, { output_tokens: 99 })])
  expect(got[0][1].turn).toBeUndefined()
  expect(got[1][1].turn?.output_tokens).toBe(99)
})

test('numbers that stop before the final reply of a turn are not shown under it', () => {
  const messages = [user('1.0'), reply('2.0', 'first'), reply('4.0', 'final')]
  const got = footers(messages, [turn(1, 2, { output_tokens: 5 })])
  expect(got.map(([key]) => key)).toEqual(['4.0'])
  expect(got[0][1].turn).toBeUndefined()
  expect(footers(messages, [turn(1, 4, { output_tokens: 6 })])[0][1].turn?.output_tokens).toBe(6)
})

test('a turn that starts before the loaded page still gets its footer and numbers', () => {
  const messages = [reply('5.0', 'tail of a long turn'), reply('6.0', 'the end'), user('7.0'), reply('8.0')]
  const got = footers(messages, [turn(3, 6), turn(7, 8)])
  expect(got.map(([key]) => key)).toEqual(['6.0', '8.0'])
  expect(got[0][1].turn).toEqual(turn(3, 6))
  expect(got[0][1].user).toBeUndefined()
  expect(got[0][1].markdown).toBe('tail of a long turn\n\nthe end')
  expect(footers([reply('5.0')], [])[0][1].turn).toBeUndefined()
})

test('the live reply is never read aloud and a note never splits a turn', () => {
  const note: ChatMessage = { key: '3', role: 'note', text: 'private', tools: [] }
  const messages = [user('1.0'), reply('2.0', 'one'), note, reply('4.0', 'two')]
  const got = footers(messages, [turn(1, 4)])
  expect(got.map(([key]) => key)).toEqual(['4.0'])
  expect(got[0][1].speakable.map((m) => m.key)).toEqual(['2.0', '4.0'])
  expect(footers([user('1.0'), reply('live', 'x')], [])[0][1].speakable).toEqual([])
})

const late = turn(1, 2, { started_at: '2026-12-05T22:00:00Z' })
const next = turn(3, 4, { started_at: '2026-12-06T02:00:00Z' })
const talk = [user('1.0'), reply('2.0'), user('3.0'), reply('4.0')]

test.each([
  ['UTC', ['1.0', '3.0']],
  ['America/Los_Angeles', ['1.0']],
  ['Pacific/Auckland', ['1.0']],
])("the days are the viewer's days: the same two turns in %s", (zone, at) => {
  expect(days(talk, [late, next], zone).map(([key]) => key)).toEqual(at)
})

test('a divider is placed before the first message of a day, once, and only for a turn with a time', () => {
  const messages = [user('1.0'), reply('2.0'), user('3.0'), reply('4.0'), user('5.0'), reply('6.0')]
  const same = turn(5, 6, { started_at: '2026-12-06T03:00:00Z' })
  expect(days(messages, [late, next, same], 'UTC').map(([key]) => key)).toEqual(['1.0', '3.0'])
  expect(days(messages, [turn(1, 2), turn(3, 4)], 'UTC')).toEqual([])
})

test('a day is the calendar day in the zone and a bad time is no day', () => {
  expect(dayKey('2026-12-05T23:30:00Z', 'UTC')).toBe('2026-12-05')
  expect(dayKey('2026-12-05T23:30:00Z', 'Asia/Tokyo')).toBe('2026-12-06')
  expect(dayKey('soon', 'UTC')).toBeNull()
})

const spoken = (key: string, at: string, role: 'user' | 'assistant' = 'user'): ChatMessage => ({
  key,
  role,
  text: 'text',
  tools: [],
  at,
})

test('a day line comes from the messages’ own times, so it is there while the reply streams and does not move when the turn arrives', () => {
  const streaming = [
    spoken('1.0', '2026-12-05T10:00:00Z'),
    spoken('2.0', '2026-12-05T10:00:05Z', 'assistant'),
    spoken('3.0', '2026-12-06T10:00:00Z'),
    { ...spoken('live', '2026-12-06T10:00:04Z', 'assistant'), pending: true },
  ]
  const before = [...placeTurns(streaming, [], true, 'UTC')].flatMap(([key, p]) => (p.day ? [key] : []))
  expect(before).toEqual(['1.0', '3.0'])
  const finished = [...streaming.slice(0, 3), { ...spoken('4.0', '2026-12-06T10:00:04Z', 'assistant') }]
  const after = [
    ...placeTurns(
      finished,
      [turn(1, 2, { started_at: '2026-12-05T10:00:00Z' }), turn(3, 4, { started_at: '2026-12-06T10:00:00Z' })],
      false,
      'UTC',
    ),
  ].flatMap(([key, p]) => (p.day ? [key] : []))
  expect(after).toEqual(['1.0', '3.0'])
})

test('a message’s own time wins over the turn’s, so a late turn record cannot add or move a line', () => {
  const messages = [spoken('1.0', '2026-12-05T10:00:00Z'), spoken('2.0', '2026-12-05T10:00:05Z', 'assistant')]
  const wrong = turn(1, 2, { started_at: '2026-12-09T10:00:00Z' })
  expect(days(messages, [wrong], 'UTC')).toEqual([['1.0', '2026-12-05T10:00:00Z']])
})
