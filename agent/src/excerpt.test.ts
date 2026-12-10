import type { EntryRecord } from '@earendil-works/pi-durable'
import { expect, test } from 'vitest'
import { excerptOf } from './excerpt.js'

const entry = (value: unknown) => value as EntryRecord

test('takes the first user input and prefers its typed text to model context', () => {
  expect(
    excerptOf([
      entry({ kind: 'taskto.note', data: { text: 'not the message' } }),
      entry({
        kind: 'taskto.input',
        data: { text: '  My\nfirst   question  ' },
        model: [{ role: 'user', content: 'expanded context' }],
      }),
      entry({ kind: 'pi.user', model: [{ role: 'user', content: 'later' }] }),
    ]),
  ).toBe('My first question')
})

test('handles older messages, attachment context and bounded Unicode text', () => {
  expect(
    excerptOf([entry({ kind: 'pi.user', model: [{ role: 'user', content: [{ type: 'text', text: 'hello' }] }] })]),
  ).toBe('hello')
  expect(
    excerptOf([
      entry({
        kind: 'taskto.input',
        data: { files: [{}] },
        model: [{ role: 'user', content: "hello\n\nAttached files (in the user's knowledge base): private path" }],
      }),
    ]),
  ).toBe('hello')
  expect(
    Array.from(excerptOf([entry({ kind: 'pi.user', model: [{ role: 'user', content: '😀'.repeat(100) }] })])),
  ).toHaveLength(80)
})
