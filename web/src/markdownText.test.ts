import { expect, test } from 'vitest'
import { markdownText } from './markdownText'

test('bold text and lists read as plain words on one line', () => {
  const notes = [
    '## Highlights',
    '',
    'Ask *anything*, in `plain` words.',
    '',
    '- **Hand over the busywork** - Ask in your own words.',
    '- [x] __Boards__ for everyone',
    '  1. ~~Slow~~ quick',
    '',
    '---',
    '',
    '> See [the guide](https://example.com/guide) and ![a board](board.png).',
  ].join('\n')
  expect(markdownText(notes)).toBe(
    'Highlights Ask anything, in plain words. Hand over the busywork - Ask in your own words. Boards for everyone Slow quick See the guide and a board.',
  )
})

test('tables, code blocks and line breaks keep their words', () => {
  expect(markdownText('| A | **B** |\n|---|---|\n| 1 | 2 |')).toBe('A B 1 2')
  expect(markdownText('```sh\nmake check\n```')).toBe('make check')
  expect(markdownText('one\\\ntwo  \nthree')).toBe('one two three')
})

test('a mention keeps its @ and a table row only the columns it shows', () => {
  expect(markdownText('Thanks @[Ann](user:1).')).toBe('Thanks @Ann.')
  expect(markdownText('| A |\n|---|\n| B | hidden |')).toBe('A B')
})

test('characters that are not marks stay as written', () => {
  expect(markdownText('2 * 3 = 6, snake_case and \\*stars\\*')).toBe('2 * 3 = 6, snake_case and *stars*')
  expect(markdownText('<img src="x">')).toBe('<img src="x">')
  expect(markdownText('')).toBe('')
})
