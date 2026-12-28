// @vitest-environment jsdom

import { expect, test } from 'vitest'
import { PAGE_LIMITS } from './buildPage'
import { grownSize } from './growth'

const LONG = 'q'.repeat(400)
const OPEN = `<p><b id="${LONG}">`
const AFTER = '<p>x'.repeat(50)

const copies = (source: string): number =>
  new DOMParser().parseFromString(source, 'text/html').querySelectorAll(`#${LONG}`).length

test.each([
  ['nothing', `${OPEN}`],
  ['an end in a cell, which is ignored', `${OPEN}<table><tr><td></b></td></tr></table>`],
  ['an end in a box of its own', `${OPEN}<object></b></object>`],
  ['an end after a box that a table keeps open', `<div>${OPEN}<object><table></object></b></table></object></div>`],
  ['a self-closed box in a drawing that has ended', `<div>${OPEN}<svg><p><object/></p></svg></b></object></div>`],
  ['an end in quotes', `${OPEN}<span title="</b>"></span>`],
  ['an end in quotes after spaces', `${OPEN}<span title = '</b>'></span>`],
  ['an end after quotes that hold a mark', `${OPEN}<span title=">" lang='</b>'></span>`],
  ['an end in a comment', `${OPEN}<!-- > </b> -->`],
  ['an end in an unknown mark', `${OPEN}<!x </b x>`],
  ['an end in a style', `${OPEN}<style></b></style>`],
  ['an end in a text field', `${OPEN}<textarea></b></textarea>`],
  ['an end in a script', `${OPEN}<script>"</b>"</script>`],
  ['a comment that ends at once', `<!-->${OPEN}<!-- -->`],
  ['a comment that ends with a dash', `<!--->${OPEN}<!-- -->`],
  ['a comment that ends with a shout', `<!-- --!>${OPEN}<!-- -->`],
  ['a quote in a name', `<i a"b>${OPEN}<i a"b>`],
  ['a quote in a value with no quotes', `<i a=b"c>${OPEN}<i a=b"c>`],
  ['a mark that opens nothing', `a < b <3 </>${OPEN}`],
  ['an end whose letter only looks like one of ours', `<p><strike id="${LONG}"></stri\u212Ae>`],
  ['tags in capitals', `${OPEN.replace('<b', '<B')}<SPAN></SPAN>`],
])('a long tag still open after %s counts at least as often as it is rebuilt', (_, start) => {
  const real = copies(start + AFTER)
  expect(real).toBeGreaterThan(40)
  expect(grownSize(start + AFTER)).toBeGreaterThanOrEqual(real * LONG.length)
})

test.each([
  ['a drawing whose title holds tags', `<svg><title>${OPEN}</title></svg>`],
  ['a list of choices with a style that holds tags', `<select><style>${OPEN}</style></select>`],
  ['a template with a text field that holds tags', `<template><col><textarea>${OPEN}</textarea></template>`],
  ['a script that holds a script', `<script><!--<script></script>${OPEN}--></script>`],
  ['raw marks in a drawing', '<svg><![CDATA[<b>]]></svg>'],
  ['frames', '<frameset></frameset>'],
  ['text without an end', '<plaintext>'],
])('%s can be read in two ways, so it counts as the worst of them', (_, source) => {
  expect(grownSize(source)).toBeLessThan(PAGE_LIMITS.maxGrown)
  expect(grownSize(source + AFTER)).toBeGreaterThan(PAGE_LIMITS.maxGrown)
})

test.each([
  ['bold words', '<p>a <b>b</b> <i>c</i></p>'],
  ['bold words in open paragraphs', '<p>a <b>b</b><li><em>c</em>'],
  ['links around blocks', '<a href="#a"><div><p>a<h3>b</h3></div></a>'],
  ['a drawing with a name', '<svg><title>a</title><path d="M0 0"/></svg><b>b</b>'],
  ['a script that compares', '<svg></svg><script>if (a<b) c()</script><b>b</b>'],
  ['open bold words, again and again', '<p><b>a'],
])('ordinary marks keep their size, however often they come: %s', (_, part) => {
  const [some, twice] = [100, 200].map((count) => grownSize(part.repeat(count)))
  expect(twice).toBeLessThan(some * 2.1)
  expect(twice).toBeLessThan(200_000)
})

test('one end tag may rebuild all that is open many times', () => {
  const open = grownSize(`${OPEN}<p>`)
  expect(grownSize(`${OPEN}<p></b>`) - open).toBeGreaterThan(8 * LONG.length)
  expect(grownSize(`<a id="${LONG}"><p><a>`) - grownSize(`<a id="${LONG}"><p><i>`)).toBeGreaterThan(8 * LONG.length)
})
