import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { type Block, parseBlocks } from '../markdown'
import { replyParser } from '../svg/rawSvg'

type Case = { name: string; text: string; pages: string[] }
const cases: Case[] = JSON.parse(readFileSync('../internal/speech/testdata/pages.json', 'utf8'))
const read = (text: string, streaming = false) => replyParser().parse(text, streaming)
const pages = (blocks: Block[]): string[] =>
  blocks.flatMap((b) => {
    if (b.kind === 'quote') return pages(b.blocks)
    if (b.kind === 'list') return b.items.flatMap(pages)
    return b.kind === 'code' && b.closed && b.lang?.toLowerCase() === 'html' ? [b.text] : []
  })

test.each(cases)('$name', ({ text, pages: expected }) => {
  const blocks = read(text)
  expect(pages(blocks)).toEqual(expected)
  if (expected.length === 0) expect(blocks).toEqual(parseBlocks(text))
})

test.each(cases)('$name: read as it is written it ends the same', ({ text }) => {
  const parser = replyParser()
  for (let cut = 0; cut <= text.length; cut++) parser.parse(text.slice(0, cut), true)
  expect(parser.parse(text, false)).toEqual(read(text))
})

test('a document that is still written is code, and no character of it is missing', () => {
  const page = '<!doctype html>\n<html lang="en">\n\n<body>\n    <p>Hi</p>\n</body>\n</html>'
  for (let cut = '<!doctype html>'.length; cut <= page.length; cut++)
    expect(read(`Here:\n\n${page.slice(0, cut)}`, true).slice(1)).toEqual([
      { kind: 'code', lang: 'html', text: page.slice(0, cut), closed: false },
    ])
  expect(read(`Here:\n\n${page}\n`, true)[1]).toMatchObject({ text: page, closed: true })
})

test('a document cut at any place keeps every character once the reply has ended', () => {
  const bare = (text: string) => text.replace(/\s+/g, '')
  const page = '<!doctype html>\n<html lang="en"><body>\n\n<p>Hi</p>\n</body></html>'
  for (let cut = 0; cut <= page.length; cut++)
    for (const gap of ['', ' ', '\n', '\n\n']) {
      const text = `${page.slice(0, cut)}${gap}Here is why.\n\nEnd.`
      const shown = read(text).map((b) => ('text' in b ? b.text : ''))
      expect(bare(shown.join('')), text).toBe(bare(text))
    }
})

test.each([
  ['openings', '<html>\n<p>\n\n'],
  ['doctypes', '<!doctype html>\n\n'],
  ['open tags', '<html a\n\n'],
  ['words at an end', '<html><p></html> a\n\n'],
])('%s that never close are read in a time that grows with the text', (_, part) => {
  const began = performance.now()
  read(part.repeat(20_000))
  expect(performance.now() - began).toBeLessThan(3000)
})
