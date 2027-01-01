import { expect, test } from 'vitest'
import type { CliQuestion } from '../api'
import { waitingSteps } from './approvalCall'
import type { ToolUse } from './transcript'

const call = (key: string, name: string): ToolUse => ({ id: key, key, name, running: true, input: {} })
const question = (tool: string) => ({ id: 'q', tool }) as CliQuestion
const waiting = (calls: ToolUse[], ...asked: string[]) => [...waitingSteps(calls, asked.map(question))]

test('the step a question is about waits for the person', () => {
  expect(waiting([call('a', 'write_doc'), call('b', 'read_doc')], 'write_doc')).toEqual(['a'])
  expect(waiting([call('a', 'write_doc')])).toEqual([])
})

test('a question of a coding agent is its turn’s', () => {
  expect(waiting([call('a', 'cli_turn'), call('b', 'read_doc')], 'Bash')).toEqual(['a'])
})

test('with two steps of one name none is pointed at, since the question does not say which', () => {
  expect(waiting([call('a', 'write_doc'), call('b', 'write_doc')], 'write_doc')).toEqual([])
})

test('a request for help waits with no question at all', () => {
  expect(waiting([call('a', 'browser_help')])).toEqual(['a'])
})
