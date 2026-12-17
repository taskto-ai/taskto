// @vitest-environment jsdom

import { cleanup, render, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { sameMarkdown } from './sameMarkdown'
import { VisualEditor } from './VisualEditor'

afterEach(cleanup)

const range = document.createRange()
if (!range.getClientRects) {
  const rect = { x: 0, y: 0, top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0, toJSON: () => ({}) }
  Range.prototype.getClientRects = () =>
    ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList
  Range.prototype.getBoundingClientRect = () => rect as DOMRect
}

const RESTYLED = [
  '* one\n* two\n',
  '_italic_ text\n',
  '__bold__ text\n',
  '|a|b|\n|-|-|\n|1|2|\n',
  'Plan\n====\n\nSteps\n-----\n\nText.\n',
  '1. a\n1. b\n',
  '- [X] Done\n',
  '***\n',
  '    indented code\n',
  '[site](https://example.com "Home page")\n',
]

const LOST = ['> ```\n> ```\n> inner\n> ```\n', 'a <b>raw</b> word\n', '- a\n - b\n']

test('spellings that display the same are the same Markdown', () => {
  expect(sameMarkdown('* a\n* b', '- a\n- b')).toBe(true)
  expect(sameMarkdown('_a_ __b__', '*a* **b**')).toBe(true)
  expect(sameMarkdown('|a|b|\n|-|-|\n|1|2|', '| a | b |\n| --- | --- |\n| 1 | 2 |')).toBe(true)
  expect(sameMarkdown('Plan\n====', '# Plan')).toBe(true)
  expect(sameMarkdown('Plan\n---', '## Plan')).toBe(true)
  expect(sameMarkdown('    code', '```\ncode\n```')).toBe(true)
  expect(sameMarkdown('- a\n\n- b', '- a\n- b')).toBe(true)
})

test('a change of content, target, code, level, nesting, order, check, cell or emphasis is not the same', () => {
  expect(sameMarkdown('[Plan](<./Q4 plan.md>)', '[Plan](./Q4 plan.md)')).toBe(false)
  expect(sameMarkdown('[a](x.md)', '[a](y.md)')).toBe(false)
  expect(sameMarkdown('![a](x.png)', '![a](y.png)')).toBe(false)
  expect(sameMarkdown('![a](x.png)', '![b](x.png)')).toBe(false)
  expect(sameMarkdown('```js\na\n```', '```js\nb\n```')).toBe(false)
  expect(sameMarkdown('```js\na\n```', '```ts\na\n```')).toBe(false)
  expect(sameMarkdown('> ```\n> ```\n> inner\n> ```', '> ```\n>\n> ```\n>\n> inner\n> \\`\\`\\`')).toBe(false)
  expect(sameMarkdown('# a', '## a')).toBe(false)
  expect(sameMarkdown('- a\n  - b', '- a\n- b')).toBe(false)
  expect(sameMarkdown('- a\n- b', '- b\n- a')).toBe(false)
  expect(sameMarkdown('3. a', '1. a')).toBe(false)
  expect(sameMarkdown('- [x] a', '- [ ] a')).toBe(false)
  expect(sameMarkdown('|a|b|\n|-|-|\n|1|2|', '|a|b|\n|-|-|\n|1|3|')).toBe(false)
  expect(sameMarkdown('|a|b|\n|-|-|\n|1|2|', '|a|b|\n|:-|-|\n|1|2|')).toBe(false)
  expect(sameMarkdown('*a*', '**a**')).toBe(false)
  expect(sameMarkdown('*a*', '~~a~~')).toBe(false)
  expect(sameMarkdown('a <b>x</b>', 'a **x**')).toBe(false)
  expect(sameMarkdown('`a  b`', '`a b`')).toBe(false)
  expect(sameMarkdown('text', 'text more')).toBe(false)
})

test('a task marker is compared as a checkbox, apart from the text after it', () => {
  expect(sameMarkdown('1. [x] Done', '1. \\[x\\] Done')).toBe(false)
  expect(sameMarkdown('- [ ] Open', '- \\[ \\] Open')).toBe(false)
  expect(sameMarkdown('- [x] Done', '- \\[x\\] Done')).toBe(false)
  expect(sameMarkdown('- [X] Done', '- [x] Done')).toBe(true)
  expect(sameMarkdown('1. [X] Done', '1. [x] Done')).toBe(true)
  expect(sameMarkdown('- [ ] Open', '- [ ] Open')).toBe(true)
  expect(sameMarkdown('- [ ] *Open*', '- [ ] _Open_')).toBe(true)
  expect(sameMarkdown('- [ ] Open', '- [ ] Shut')).toBe(false)
  expect(sameMarkdown('- \\[x\\] Done', '- \\[x] Done')).toBe(true)
})

const open = async (value: string) => {
  const onChange = vi.fn()
  const onUnsupported = vi.fn()
  render(
    <VisualEditor
      value={value}
      onChange={onChange}
      label="Text"
      resolveImage={() => null}
      onUploadImage={async () => null}
      onUnsupported={onUnsupported}
    />,
  )
  await waitFor(() => expect(document.querySelector('.ProseMirror')).toBeTruthy())
  return { onChange, onUnsupported }
}

test.each(RESTYLED)('the visual editor opens %j, which it would only respell, and changes nothing', async (text) => {
  const { onChange, onUnsupported } = await open(text)
  expect(onUnsupported).not.toHaveBeenCalled()
  expect(onChange).not.toHaveBeenCalled()
})

test.each(LOST)('the visual editor refuses %j, whose meaning it would change', async (text) => {
  const { onChange, onUnsupported } = await open(text)
  expect(onUnsupported).toHaveBeenCalledWith(text)
  expect(onChange).not.toHaveBeenCalled()
})
