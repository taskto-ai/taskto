import { expect, test } from 'vitest'
import tools from '../../../internal/agenttools/tools.json'
import { translatorFor } from '../i18n'
import en from '../i18n/locales/en'
import type { Catalog } from '../i18n/merge'
import { stepIcon, stepSentence, stepState, stepText } from './stepText'
import type { ToolUse } from './transcript'

const t = translatorFor('en', en as unknown as Catalog)
const tool = (name: string, extra: Partial<ToolUse> = {}): ToolUse => ({ id: '1', key: '1', name, ...extra })

test('every tool of the agent has an icon of its own kind', () => {
  expect(tools.map((each) => each.name).filter((name) => stepIcon(name) === 'agent')).toEqual([])
  expect(stepIcon('a_future_thing')).toBe('agent')
})

test('a step says what was done and to what, and a reader is told only what was done', () => {
  const read = tool('read_doc', { input: { path: 'plans/q3\nsecret.md' } })
  expect(stepText(t, read, true)).toEqual({
    action: 'Read a file in Files & Docs',
    target: 'plans/q3 secret.md',
    file: true,
  })
  expect(stepText(t, read, false)).toEqual({ action: 'Read a file in Files & Docs' })
  expect(stepSentence(t, read, false)).toBe('Read a file in Files & Docs')
})

test('a web address is named by its host and path, never by what follows them', () => {
  const open = tool('browser_open', { input: { url: 'https://user:pass@example.com/a?token=abc#x' } })
  expect(stepText(t, open, true).target).toBe('example.com/a')
  expect(stepText(t, tool('browser_open', { input: { url: 'not an address' } }), true).target).toBeUndefined()
})

test.each([undefined, null, 5, 'x', ['a'], { path: 7 }])('an input of %j names no target', (input) => {
  expect(stepText(t, tool('read_doc', { input }), true).target).toBeUndefined()
})

test('a step is running, waits for the person, is done, failed or was refused', () => {
  expect(stepState(tool('read_doc', { running: true }), true)).toBe('running')
  expect(stepState(tool('read_doc', { running: true }), true, true)).toBe('waiting')
  expect(stepState(tool('read_doc'), true, true)).toBe('done')
  expect(stepState(tool('read_doc', { failed: true, reason: 'no such file' }), true)).toBe('failed')
  const refused = tool('write_doc', {
    failed: true,
    reason: 'the owner did not approve this write tool call',
  })
  expect(stepState(refused, true)).toBe('refused')
  expect(stepState(refused, false)).toBe('failed')
})
