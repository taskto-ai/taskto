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

const bytes = (text: string) => new TextEncoder().encode(text).length
const letters = (text: string) => Array.from(new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(text))

const longNames = [
  ['Portuguese with accents', `${'relatório de avaliação do coração '.repeat(10)}.pdf`, '.pdf'],
  ['Japanese', `${'日本語のファイル名です'.repeat(20)}.docx`, '.docx'],
  ['emoji before the extension', `${'🎉'.repeat(80)}.png`, '.png'],
  ['family emoji before the extension', `${'👨‍👩‍👧‍👦'.repeat(20)}.txt`, '.txt'],
  ['ending in emoji', 'a'.repeat(253) + '🎉🎉🎉', ''],
  ['ending in emoji, no room for another', '🎉'.repeat(75), ''],
] as const

test.each(longNames)('a long name in %s is at most 255 bytes, whole and with its extension', (_label, name, ext) => {
  expect(bytes(name)).toBeGreaterThan(255)
  const clean = cleanName(name)
  expect(bytes(clean)).toBeLessThanOrEqual(255)
  expect(bytes(clean)).toBeGreaterThan(255 - 30)
  expect(clean.endsWith(ext)).toBe(true)
  expect(clean).not.toContain('�')
  expect(new TextDecoder().decode(new TextEncoder().encode(clean))).toBe(clean)
  const kept = letters(clean.slice(0, clean.length - ext.length)).map((part) => part.segment)
  expect(
    letters(name)
      .map((part) => part.segment)
      .slice(0, kept.length),
  ).toEqual(kept)
})

test('a name already within 255 bytes is left as it is, even when it has more than 120 characters', () => {
  const name = `${'ã'.repeat(60)}${'b'.repeat(100)}.pdf`
  expect(bytes(name)).toBeLessThanOrEqual(255)
  expect(name.length).toBeGreaterThan(120)
  expect(cleanName(name)).toBe(name)
})

test('a name is never cut inside an emoji sequence', () => {
  const family = '👨‍👩‍👧‍👦'
  const clean = cleanName(family.repeat(20))
  expect(clean).toBe(family.repeat(clean.length / family.length))
  expect(bytes(clean)).toBeLessThanOrEqual(255)
})

test('a first character with more than 255 bytes of marks is still cut to a name that is not empty', () => {
  const clean = cleanName(`x${'̸'.repeat(128)}`)
  expect(clean.startsWith('x')).toBe(true)
  expect(bytes(clean)).toBeLessThanOrEqual(255)
  expect(bytes(clean)).toBeGreaterThan(250)
})

test('a name that the cut leaves reserved gets the same fallback as one that was reserved', () => {
  const name = `.gitx${'̸'.repeat(126)}`
  expect(bytes(name)).toBeGreaterThan(255)
  expect(cleanName(name)).toBe('file-git')
})

test('a number added to a long name still leaves at most 255 bytes and the extension', () => {
  for (const [, name, ext] of longNames) {
    const taken = numbered(cleanName(name), 20)
    expect(bytes(taken)).toBeLessThanOrEqual(255)
    expect(taken.endsWith(ext)).toBe(true)
    if (ext !== '') expect(taken.endsWith(` (20)${ext}`)).toBe(true)
  }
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
