import { readFileSync } from 'node:fs'
import { setFlagsFromString } from 'node:v8'
import { runInNewContext } from 'node:vm'
import { expect, test } from 'vitest'
import { type Block, type CodeFence, parseBlocks } from '../markdown'
import { replyParser } from './rawSvg'

type Case = { name: string; text: string; drawings: { closed: boolean; source: string }[] }
const cases: Case[] = JSON.parse(readFileSync('../internal/speech/testdata/drawings.json', 'utf8'))
const penguin = readFileSync('e2e/testdata/penguin.svg', 'utf8')

const read = (text: string, streaming = false) => replyParser().parse(text, streaming)
const drawings = (blocks: Block[]): CodeFence[] =>
  blocks.flatMap((b) => {
    if (b.kind === 'quote') return drawings(b.blocks)
    if (b.kind === 'list') return b.items.flatMap(drawings)
    return b.kind === 'code' && b.lang === 'svg' ? [b] : []
  })

test.each(cases)('$name', ({ text, drawings: expected }) => {
  const blocks = read(text)
  expect(drawings(blocks).map(({ closed, text: source }) => ({ closed, source }))).toEqual(expected)
  if (expected.length === 0) expect(blocks).toEqual(parseBlocks(text))
})

test('a drawing on the next line of a list item stays in the item', () => {
  expect(read('- one\n  <svg a="b"><g/></svg>\n<svg a="b"><g/></svg>')).toMatchObject([{ kind: 'list' }])
})

test('without the step a drawing parses as it always did', () => {
  expect(drawings(parseBlocks(penguin))).toEqual([])
  expect(parseBlocks(penguin)[0]).toMatchObject({ kind: 'paragraph' })
})

test('a drawing cut at any place while it streams shows none of its markup as words', () => {
  const text = `Here it is.\n\n${penguin}\nI hope you like it.`
  const start = text.indexOf('<?xml')
  const end = text.indexOf('</svg>') + '</svg>'.length
  for (let cut = start; cut < text.length; cut++) {
    const [words, ...rest] = read(text.slice(0, cut), true)
    expect(words).toEqual({ kind: 'paragraph', text: 'Here it is.' })
    if (cut >= end) expect(rest[0]).toMatchObject({ kind: 'code', text: penguin.trimEnd(), closed: true })
    else if (rest.length > 0) {
      expect(rest).toHaveLength(1)
      expect(rest[0]).toMatchObject({ kind: 'code', lang: 'svg', closed: false })
    }
  }
})

test('the start of a mention is held back only until it can be told from a drawing', () => {
  const at = (text: string) => read(text, true)
  for (const held of ['<', '<s', '<svg', '<svg ', '<svg>', '<svg is', '<svg><', '<!-- a'])
    expect(at(`Hi\n\n${held}`)).toHaveLength(1)
  for (const words of ['<svg is a', '<svg> is', '<sp', '<!-- a -->\nb']) expect(at(`Hi\n\n${words}`)).toHaveLength(2)
  expect(at(`<svg a="${'b'.repeat(5000)}`)[0]).toMatchObject({ kind: 'paragraph' })
})

test.each(cases)('$name: read as it is written it ends the same', ({ text }) => {
  const parser = replyParser()
  const step = text.length > 1000 ? 97 : 1
  for (let cut = 0; cut < text.length; cut += step) parser.parse(text.slice(0, cut), true)
  expect(parser.parse(text, false)).toEqual(read(text))
})

test('an unchanged text is read once, and a finished drawing keeps its source when more is written', () => {
  const parser = replyParser()
  const drawing = '<svg a="b"><g/></svg>'
  const first = parser.parse(drawing, true)
  expect(parser.parse(drawing, true)).toBe(first)
  expect(parser.parse(drawing, false)).toBe(first)
  for (const more of [' ', '  ', '  \n', '  \n\nDone.'])
    expect(parser.parse(drawing + more, true)[0]).toMatchObject({ text: drawing, closed: true })
})

const TRAPS: [string, (n: number) => string][] = [
  ['openings that never close', (n) => '<svg>\n'.repeat(n)],
  ['openings with words after them', (n) => '<svg a="b">\nwords\n'.repeat(n)],
  ['drawings with words after the last closing tag', (n) => `${'<svg>\n'.repeat(n)}${'</svg>'.repeat(n)} words`],
  ['drawings begun again', (n) => '<svg a="b"><g>\n'.repeat(n)],
  ['cut texts begun again', (n) => '<svg a="b"><text>\n\n'.repeat(n)],
  ['drawings cut at an empty line in a quote', (n) => `${'<svg a="b"><p d="\n\n">\n'.repeat(n)}words`],
  ['cut comments begun again', (n) => '<svg a="b"><!--\n\n'.repeat(n)],
  ['drawings in an open span', (n) => `a \`\n${'<svg a="b"><g/></svg>\n'.repeat(n)}`],
  ['a long comment', (n) => `<svg a="b"><!--${' a'.repeat(n)}-->`],
  ['a long attribute', (n) => `<svg a="b"><path d="${'M0 0 '.repeat(n)}`],
  ['a long text', (n) => `<svg a="b"><text>${'a '.repeat(n)}`],
  ['comments', (n) => '<!-- a -->\n'.repeat(n)],
  ['comments that never close', (n) => '<!--\n'.repeat(n)],
  ['quotes that never close', (n) => '<svg a="\n'.repeat(n)],
  ['spaces', (n) => `<svg${' '.repeat(5000)}\n`.repeat(n / 250)],
  ['a tag without an end', (n) => `<svg a="b"><g ${'a '.repeat(n)}`],
]
const steps = (text: string) => {
  const [once, written] = [replyParser(), replyParser()]
  once.parse(text, false)
  for (let cut = 60; cut < text.length + 60; cut += 60) written.parse(text.slice(0, cut), true)
  return [once.charactersRead(), written.charactersRead()]
}

test.each(TRAPS)(
  '%s: the characters scanned for drawings grow with the text, at once and over a whole stream',
  (_, trap) => {
    const [short, long] = [steps(trap(1500)), steps(trap(3000))]
    for (const way of [0, 1]) expect(long[way]).toBeLessThan(2.5 * short[way])
    expect(long[0]).toBeLessThan(10 * trap(3000).length)
  },
)

test('a text that was replaced, not added to, is read from its start', () => {
  const parser = replyParser()
  parser.parse('One\ntwo\n\n<svg a="b"><!-- x', true)
  const other = 'Another\n\n<svg a="c"><b/></svg>'
  expect(parser.parse(other, true)).toEqual(read(other, true))
})

const bare = (text: string) => text.replace(/\s+/g, '')
const written = (blocks: Block[]) => bare(blocks.map((b) => ('text' in b ? b.text : '')).join(''))
const LOST = [
  penguin,
  '<svg width="20"><circle/><text>Hi <tspan>there</tspan></text><!-- wings --></svg>',
  '<!-- a -->\n<svg viewBox="0 0 9 9"><path d="M0 0\n\nL20 30"/>\n\n<g id="<a"/></svg>',
]

test.each(LOST)('no character is lost when words follow a drawing cut at any place: %.20s', (drawing) => {
  for (let cut = 0; cut <= drawing.length; cut++) {
    for (const gap of ['', ' ', '\n', '\n\n']) {
      const text = `Hello.\n\n${drawing.slice(0, cut)}${gap}Here is why.\nNext "line".\n\n<svg a="b"><g/></svg>\nEnd.`
      expect(written(read(text)), text).toBe(bare(text))
      const streamed = written(read(text, true))
      expect(bare(text).startsWith(streamed), text).toBe(true)
      expect(bare(text).slice(streamed.length), text).toMatch(/^(?:<|$)/)
    }
  }
})

test('a drawing holds a string of its own, not a part of every earlier version of the reply', () => {
  setFlagsFromString('--expose_gc')
  const collect = runInNewContext('gc') as () => void
  const parser = replyParser()
  const sources: string[] = []
  collect()
  const before = process.memoryUsage().heapUsed
  let text = ''
  for (let n = 0; n < 200; n++) {
    text += `<svg viewBox="0 0 9 ${n}"><path d="${'M10 20 '.repeat(270)}"/></svg>\n\n`
    sources.push(...drawings(parser.parse(text, true).slice(-1)).map((b) => b.text))
  }
  collect()
  expect(sources).toHaveLength(200)
  expect(process.memoryUsage().heapUsed - before).toBeLessThan(20 * text.length)
})
