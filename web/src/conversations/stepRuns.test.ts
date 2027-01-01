import { expect, test } from 'vitest'
import { stepRuns } from './stepRuns'
import type { ChatMessage, ToolUse } from './transcript'

const tool = (id: string): ToolUse => ({ id, key: id, name: 'read_doc' })
const reply = (key: string, tools: string[], extra: Partial<ChatMessage> = {}): ChatMessage => ({
  key,
  role: 'assistant',
  text: '',
  tools: tools.map(tool),
  ...extra,
})
const mine = (key: string): ChatMessage => ({ key, role: 'user', text: 'go', tools: [] })
const never = () => false

const shown = (messages: ChatMessage[], opens = never as (key: string) => boolean, closes = opens) => {
  const { steps, newest } = stepRuns(messages, opens, closes)
  return { steps: Object.fromEntries([...steps].map(([key, tools]) => [key, tools.map((t) => t.id)])), newest }
}

test('steps of replies in a row with no words between them are read as one group', () => {
  expect(shown([mine('1'), reply('2', ['a']), reply('3', ['b']), reply('4', ['c'])])).toEqual({
    steps: { 2: ['a', 'b', 'c'], 3: [], 4: [] },
    newest: '2',
  })
})

test('words, the person’s message, an error and a stop end a group, so no step moves past them', () => {
  expect(shown([reply('1', ['a']), reply('2', ['b'], { text: 'Found it' }), reply('3', ['c'])]).steps).toEqual({
    1: ['a'],
    2: ['b', 'c'],
    3: [],
  })
  expect(shown([reply('1', ['a']), mine('2'), reply('3', ['b'])]).steps).toEqual({ 1: ['a'], 3: ['b'] })
  expect(shown([reply('1', ['a'], { error: 'no' }), reply('2', ['b'])]).steps).toEqual({ 1: ['a'], 2: ['b'] })
  expect(shown([reply('1', ['a'], { stopped: true }), reply('2', ['b'])]).steps).toEqual({ 1: ['a'], 2: ['b'] })
})

test('a new day above a reply and what a reply ends with keep their place between the groups', () => {
  const list = [reply('1', ['a']), reply('2', ['b']), reply('3', ['c'])]
  expect(shown(list, (key) => key === '2', never).steps).toEqual({ 1: ['a'], 2: ['b', 'c'], 3: [] })
  expect(shown(list, never, (key) => key === '2').steps).toEqual({ 1: ['a', 'b'], 2: [], 3: ['c'] })
})

test('every step is shown exactly once, and a copied reply never joins a new one', () => {
  const list = [reply('1', ['a', 'b'], { copied: true }), reply('2', ['c']), reply('3', ['d'])]
  const { steps } = shown(list)
  expect(Object.values(steps).flat()).toEqual(['a', 'b', 'c', 'd'])
  expect(steps[1]).toEqual(['a', 'b'])
})

test('the newest group is none once the turn has ended with something else', () => {
  expect(shown([reply('1', ['a']), mine('2')]).newest).toBeUndefined()
})
