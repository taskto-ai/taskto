import { expect, test } from 'vitest'
import {
  cleanName,
  folderFor,
  MAX_ATTACHMENTS,
  nameOf,
  numbered,
  parseRefs,
  pastedName,
  typedText,
} from './attachmentFiles'

test('the folder is the UTC day', () => {
  expect(folderFor(new Date('2026-12-06T23:59:59Z'))).toBe('attachments/2026-12-06')
  expect(folderFor(new Date('2026-01-02T00:00:00Z'))).toBe('attachments/2026-01-02')
})

test.each([
  ['report.pdf', 'report.pdf'],
  ['a/b\\c.txt', 'a_b_c.txt'],
  ['tab\there.txt', 'tab_here.txt'],
  ['  spaced.txt  ', 'spaced.txt'],
  ['', 'file'],
  ['..', 'file'],
  ['.git', 'file-git'],
  ['.taskto', 'file-taskto'],
  ['.', 'file'],
  ['résumé.pdf', 'résumé.pdf'],
])('the name %j becomes %j', (name, clean) => {
  expect(cleanName(name)).toBe(clean)
})

test('a long name is cut to its limit and keeps its extension', () => {
  const clean = cleanName(`${'a'.repeat(300)}.pdf`)
  expect(clean).toHaveLength(120)
  expect(clean.endsWith('.pdf')).toBe(true)
})

test('a taken name gets a number before its extension', () => {
  expect(numbered('report.pdf', 1)).toBe('report.pdf')
  expect(numbered('report.pdf', 2)).toBe('report (2).pdf')
  expect(numbered('archive.tar.gz', 3)).toBe('archive.tar (3).gz')
  expect(numbered('README', 2)).toBe('README (2)')
})

test('a pasted screenshot gets a name of its own and a named file keeps its name', () => {
  const now = new Date('2026-12-06T09:08:07Z')
  expect(pastedName({ name: 'image.png', type: 'image/png' }, now)).toBe('pasted-image-090807.png')
  expect(pastedName({ name: 'image.jpeg', type: 'image/jpeg' }, now)).toBe('pasted-image-090807.jpg')
  expect(pastedName({ name: 'photo.png', type: 'image/png' }, now)).toBe('photo.png')
  expect(pastedName({ name: 'image.png', type: '' }, now)).toBe('image.png')
})

test('the name of a path is its last part', () => {
  expect(nameOf('attachments/2026-12-06/a b.pdf')).toBe('a b.pdf')
})

test('typed text ends where the last block of files starts', () => {
  const header = "Attached files (in the user's knowledge base):"
  expect(typedText(`hi\n\n${header}\n- attachments/a (space_id 1)`)).toBe('hi')
  expect(typedText(`${header}\n- attachments/a (space_id 1)`)).toBe('')
  expect(typedText('hi')).toBe('hi')
})

test('kept refs are read strictly and never exceed the maximum', () => {
  const many = Array.from({ length: 20 }, (_, i) => ({ space: 1, path: `attachments/d/${i}` }))
  expect(parseRefs(JSON.stringify(many))).toHaveLength(MAX_ATTACHMENTS)
  expect(parseRefs(null)).toEqual([])
  expect(parseRefs('not json')).toEqual([])
  expect(parseRefs('{"space":1}')).toEqual([])
  expect(
    parseRefs(
      JSON.stringify([
        { space: 0, path: 'attachments/a' },
        { space: 1, path: 'x/a' },
        { space: 1.5, path: 'attachments/a' },
      ]),
    ),
  ).toEqual([])
})
