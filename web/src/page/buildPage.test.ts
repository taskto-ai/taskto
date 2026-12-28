// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { expect, test, vi } from 'vitest'
import { buildPage, PAGE_LIMITS, PAGE_POLICY } from './buildPage'
import { cssTokens } from './cssTokens'
import hostilePages from './testdata/hostilePages.json'

const PIXEL =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=='
const escaped = (text: string) =>
  text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')
const build = (source: string) => buildPage(source, () => 0)
const markup = (source: string) => build(source)?.markup ?? null
const body = (source: string) => /<body[^>]*>([\s\S]*)<\/body>/.exec(markup(source) ?? '')?.[1]

test('a page keeps its text, structure and styles, under its own policy', () => {
  const built = build(
    '<!doctype html><html lang="en"><head><title> My\n page </title><style>h1{color:red}</style></head>' +
      '<body class="a" style="margin:0"><h1 id="t">Hi &amp; <b>you</b></h1><pre>\n\nx</pre><td>cell</td></body></html>',
  )
  expect(built?.title).toBe('My page')
  expect(built?.markup).toContain('<html lang="en"><head><meta charset="utf-8">')
  expect(built?.markup).toContain(`<meta http-equiv="Content-Security-Policy" content="${PAGE_POLICY}">`)
  expect(built?.markup).toContain('<style>h1{color:red;}</style>')
  expect(built?.markup).toContain(
    '<body class="a" style="margin:0;"><h1 id="t">Hi &amp; <b>you</b></h1><pre>\n\nx</pre>cell</body>',
  )
  expect(PAGE_POLICY).toMatch(/^default-src 'none';/)
})

test.each([
  ['a script', '<script>a()</script>', ''],
  ['a handler', '<p onclick="a()" onfocus="a()">b</p>', '<p>b</p>'],
  ['a link', '<a href="https://a.example" target="_top" ping="//a.example" download>b</a>', '<a>b</a>'],
  ['a link inside the page', '<a href="#b">b</a>', '<a>b</a>'],
  ['a script address', '<a href="javascript:a()">b</a>', '<a>b</a>'],
  [
    'a form',
    '<form action="//a.example"><label for="i">b</label><input name="i" autofocus><textarea>c</textarea></form>',
    '<x-form><label for="i">b</label><x-input name="i"><span data-hint="">\u00a0</span></x-input><x-textarea>c</x-textarea></x-form>',
  ],
  [
    'a button',
    '<button type="submit" formaction="//a.example" popovertarget="x">b</button>',
    '<button type="button" tabindex="-1">b</button>',
  ],
  ['a remote picture', '<img src="//a.example" srcset="//a.example 2x" alt="b" loading="lazy">', '<img alt="b">'],
  ['a drawing as a picture', '<img src="data:image/svg+xml,<svg/>" alt="b">', '<img alt="b">'],
  ['a broken picture', '<img src="data:image/png;base64,????" alt="b">', '<img alt="b">'],
  [
    'a picture with sources',
    '<picture><source srcset="//a.example"><img alt="b"></picture>',
    '<picture><img alt="b"></picture>',
  ],
  [
    'a table background',
    '<table background="//a.example"><tr><td>b</table>',
    '<table><tbody><tr><td>b</td></tr></tbody></table>',
  ],
  [
    'an embed',
    'b<iframe src="//a.example" srcdoc="c">c</iframe><object data="//a.example">c</object><embed src="//a.example">',
    'b',
  ],
  ['media', 'b<video src="//a.example" poster="//a.example">c</video><audio src="//a.example"></audio>', 'b'],
  [
    'head parts in the body',
    'b<link rel="stylesheet" href="//a.example"><meta http-equiv="refresh" content="0;//a.example"><base href="//a.example">',
    'b',
  ],
  ['a template', 'b<template><p>c</p></template>', 'b'],
  ['an area', 'b<map name="c"><area href="//a.example"></map>', 'b<map name="c"></map>'],
  [
    'a formula',
    '<math href="//a.example" display="block"><mfrac linethickness="0"><mi xlink:href="//a.example">b</mi><mn>2</mn></mfrac></math>',
    '<math display="block"><mfrac linethickness="0"><mi>b</mi><mn>2</mn></mfrac></math>',
  ],
  [
    'a formula’s source',
    '<math><semantics><mi>b</mi><annotation>c</annotation></semantics></math>',
    '<math><semantics><mi>b</mi></semantics></math>',
  ],
  ['a comment', '<!-- a --><p>b</p>', '<p>b</p>'],
  ['an unknown element', '<x-card class="c" onclick="a()"><p>b</p></x-card>', '<span class="c"><p>b</p></span>'],
  [
    'a large span',
    '<ol start="2"><li value="3">b</li></ol><table><td colspan="1000000" rowspan="2">c</table>',
    '<ol start="2"><li value="3">b</li></ol><table><tbody><tr><td colspan="99" rowspan="2">c</td></tr></tbody></table>',
  ],
  [
    'markup in an attribute',
    '<p title="&quot;><script>a()</script>">b</p>',
    '<p title="&quot;&gt;&lt;script&gt;a()&lt;/script&gt;">b</p>',
  ],
])('%s', (_, source, expected) => {
  expect(body(`<i>x</i>${source}`)).toBe(`<i>x</i>${expected}`)
})

test('a drawing in the page keeps its shapes and loses what could load or act', () => {
  expect(
    body(
      '<svg viewBox="0 0 9 9" onload="a()"><defs><linearGradient id="g"><stop offset="0" stop-color="red"/></linearGradient></defs>' +
        '<path d="M0 0L9 9" fill="url(#g)" stroke="url(//a.example#g)" filter="url(#f)"/><rect width="9" transform="rotate(45 4 4)"/>' +
        '<a href="//a.example"><text x="1">b</text></a><use href="//a.example#x"/><image href="//a.example"/>' +
        '<animate attributeName="href" to="//a.example"/><foreignObject><p>c</p></foreignObject><script>a()</script></svg>',
    ),
  ).toBe(
    '<svg viewBox="0 0 9 9"><defs><linearGradient id="g"><stop offset="0" stop-color="red"></stop></linearGradient></defs>' +
      '<path d="M0 0L9 9" fill="url(#g)"></path><rect width="9" transform="rotate(45 4 4)"></rect><text x="1">b</text></svg>',
  )
})

test('a checked picture in the page itself is drawn, up to a number of them', () => {
  expect(body(`<img src="${PIXEL}" alt="b">`)).toBe(`<img alt="b" src="${PIXEL}">`)
  const many = body(`<img src="${PIXEL}">`.repeat(PAGE_LIMITS.maxPictures + 2))
  expect(many?.match(/src=/g)).toHaveLength(PAGE_LIMITS.maxPictures)
})

test.each([
  ['nothing', ''],
  ['only a script', '<div id="root"></div><script>draw()</script>'],
  ['only a head', '<meta name="a" content="b"><link rel="icon" href="c">'],
  ['too many bytes', `<p>${'é'.repeat(PAGE_LIMITS.maxBytes / 2)}</p>`],
  ['too many marks', '<b></b>'.repeat(PAGE_LIMITS.maxMarks / 2 + 1)],
  ['too many elements', `b${'<br>'.repeat(3000)}`],
  ['elements too deep', `${'<div>'.repeat(PAGE_LIMITS.maxDepth + 2)}b`],
  [
    'too many attributes on a mark',
    `<p ${Array.from({ length: PAGE_LIMITS.maxAttributes + 1 }, (_, at) => `a${at}`).join(' ')}>b</p>`,
  ],
  ['too much style', `<style>${' '.repeat(PAGE_LIMITS.maxCss + 1)}</style>b`],
  ['too many declarations', `<style>a{${'top:0;'.repeat(PAGE_LIMITS.maxCssItems + 1)}}</style>b`],
  ['frames', '<frameset><frame src="//a.example"></frameset>'],
])('%s is no page', (_, source) => {
  expect(build(source)).toBeNull()
})

test('a page as large as the limits allow is built in good time', () => {
  const rules = Array.from({ length: 1000 }, (_, n) => `.a${n} b{color:red;top:${n}px}`).join('')
  const began = performance.now()
  expect(build(`<style>${rules}</style>${'<p style="top:0">b</p>'.repeat(2500)}`)).not.toBeNull()
  expect(performance.now() - began).toBeLessThan(3000)
})

test.each([
  ['an old price', '<strike>5</strike> <s>4</s> <del>3</del> <ins>2</ins>', null],
  ['a power', '10<sup>6</sup> H<sub>2</sub>O', null],
  ['a reading', '<ruby>a<rp>(</rp><rt>b</rt></ruby>', null],
  ['a long list', '<ol start="1200000" type="i" reversed=""><li value="-3">b</li></ol>', null],
  ['a level', '<progress value="1234567.5" max="2e6"></progress><meter min="0" max=".5" value=".25">b</meter>', null],
  ['details', '<details open=""><summary>b</summary>c</details>', '<details open=""><summary>b</summary>c</details>'],
  ['old text', '<xmp><b>1</b></xmp>', '<pre>\n&lt;b&gt;1&lt;/b&gt;</pre>'],
  ['a closed dialog', '<dialog>b</dialog><div popover>c</div>', ''],
  ['a chosen option', '<select><option>1<option selected>2<option>3</select>', '<x-select>2</x-select>'],
  ['a written field', '<input value="42"><input type="hidden" value="b">', '<x-input>42</x-input>'],
  ['a hint', '<input placeholder="Find">', '<x-input><span data-hint="">Find</span></x-input>'],
  ['a password', '<input type="password" value="abc">', '<x-input type="password">•••</x-input>'],
  [
    'ticks',
    '<input type="checkbox" checked><input type="radio">',
    '<x-input type="checkbox" data-checked=""></x-input><x-input type="radio"></x-input>',
  ],
  ['a button', '<input type="submit" value="Send">', '<button type="button" tabindex="-1">Send</button>'],
  ['a slider', '<input type="range" min="1" max="5">', '<meter type="range" min="1" max="5" value="3"></meter>'],
])('%s says what it said', (_, source, expected) => {
  expect(body(`<i>x</i>${source}`)).toBe(`<i>x</i>${expected ?? source}`)
})

test.each([
  [
    'a formula with a part that is not known',
    '<math><menclose notation="updiagonalstrike"><mn>4</mn></menclose></math>',
  ],
  ['a list that starts at a number that is not read', '<ol start="99999999999999"><li>a</ol>'],
  ['a cell over too many rows', '<table><tr><td rowspan="100">a</table>'],
])('%s is no page, since it would say something else', (_, source) => {
  expect(build(`b${source}`)).toBeNull()
})

test.each([
  ['a frame', 'b<iframe src="//a.example"></iframe>', true],
  ['a script', 'b<script>draw()</script>', true],
  ['a style sheet', '<link rel="stylesheet" href="//a.example/x.css">b', true],
  ['a remote picture', 'b<img src="//a.example">', true],
  ['a background picture', '<style>p{background:url(//a.example)}</style><p>b</p>', true],
  ['a part of a drawing', 'b<svg><use href="#a"/></svg>', true],
  ['a file field', 'b<input type="file">', true],
  ['a font', '<link rel="stylesheet" href="//a.example/font">b', false],
  ['facts for machines', 'b<script type="application/ld+json">{}</script>', false],
  ['nothing', '<p>b</p><input value="c">', false],
])('a page tells that something is missing: %s', (_, source, expected) => {
  expect(build(source)?.leftOut).toBe(expected)
})

test.each([
  ['hidden by its style', '<style>main{display:none}</style><main>b</main>'],
  ['hidden with its body', '<style>body{opacity:0}</style><p>b</p><script>show()</script>'],
  ['hidden where it stands', '<div style="visibility: hidden"><p>b</p></div>'],
  ['hidden by an attribute', '<div hidden>b</div>'],
  ['an empty box', '<style>.a{border:1px solid red}</style><div class="a"><canvas></canvas></div>'],
  ['a class', '<div class="a"></div>'],
  ['a picture with no name', '<img src="//a.example">'],
])('a page with nothing left to see is none: %s', (_, source) => {
  expect(build(source)).toBeNull()
})

test.each([
  ['one of two', '<style>.p{display:none}.p.on{display:block}</style><div class="p on">b</div><div class="p">c</div>'],
  [
    'on a wide screen only',
    '<style>main{display:none}@media(min-width:1px){main{display:block}}</style><main>b</main>',
  ],
  ['hidden on a phone only', '<style>@media(max-width:9px){main{display:none}}</style><main>b</main>'],
  ['after an animation', '<style>p{opacity:0;animation:in 1s forwards}@keyframes in{to{opacity:1}}</style><p>b</p>'],
  ['shapes of styles alone', '<style>.sun{background:gold;width:9px;height:9px}</style><div class="sun"></div>'],
])('a page that is seen stays: %s', (_, source) => {
  expect(build(source)).not.toBeNull()
})

test('the background of the page is its own', () => {
  const built = markup('<style>body{background:navy;color:white}</style><p>b</p>')
  expect(built).toContain('<style>body{background:navy;color:white;}</style>')
  expect(built).not.toMatch(/(?:html|:root|body\))\{[^}]*(?:background|[{;]color)/)
})

test.each([
  ['invoice', 'max-width:600px', false],
  ['landing-dark', '.reveal.visible,.reveal{opacity:1;', true],
  ['landing-light', '.service h3{color:darkgreen;', true],
  ['report', '<mfrac><mn>1</mn><mn>2</mn></mfrac>', false],
  ['tabs', '#t1[data-checked] ~ .p1,#t2[data-checked] ~ .p2{display:block;}', false],
])('the page %s keeps every word and what holds it together', (name, part, leftOut) => {
  const source = readFileSync(`src/page/testdata/${name}.html.txt`, 'utf8')
  const built = build(source)
  expect(built?.markup).toContain(part)
  expect(built?.leftOut).toBe(leftOut)
  const doc = new DOMParser().parseFromString(source, 'text/html')
  const texts = doc.createTreeWalker(doc.body, NodeFilter.SHOW_TEXT)
  let from = built?.markup.indexOf('<body') ?? 0
  while (texts.nextNode()) {
    if (texts.currentNode.parentElement?.closest('script, style, option:not([selected])')) continue
    const written = escaped(texts.currentNode.nodeValue?.trim() ?? '')
    const at = built?.markup.indexOf(written, from) ?? -1
    expect(at, written).toBeGreaterThanOrEqual(from)
    from = at + written.length
  }
})

const INSIDE_A_TAG = /^\/?([a-z][\w-]*)((?: [\w:-]+="[^"]*")*)$/i
const LOADS = /^(?:on|href|xlink|src|srcset|action|formaction|data$|background|poster|ping|target|http-equiv|is$)/i
const DRAWN =
  /^(?:x-(?:form|input|textarea|select)|svg|rect|math|m[ion]|mtext|semantics|p|b|i|ul|li|a|img|picture|table|tbody|tr|td|span|pre|div|body|html)$/

function addressesIn(css: string): string[] {
  return cssTokens(css).tokens.flatMap((token) => {
    if (token.kind === 'bad' || token.kind === 'at') return [token.kind]
    if (token.kind === 'url') return token.value.startsWith('#') ? [] : [token.value]
    return token.kind === 'call' && /url|src|image|cross|element/i.test(token.value) ? [token.value] : []
  })
}

test.each(Object.entries(hostilePages))('nothing that acts or loads comes out of the page %s', (_, source) => {
  const built = markup(source)
  if (built === null) return
  const [head, inside] = built.split('</head>')
  const styles = head.split('<style>')[2].split('</style>')[0]
  expect(addressesIn(styles.replace(/@(?:layer|container|media|keyframes) /g, ''))).toEqual([])
  expect(styles).not.toContain('/*')
  expect(cssTokens(styles).tokens).not.toContainEqual({ kind: 'name', value: 'columns' })
  for (const piece of inside.split('<').slice(1)) {
    const written = piece.split('>', 1)[0]
    expect(written).toMatch(INSIDE_A_TAG)
    const [, tag, attributes] = INSIDE_A_TAG.exec(written) ?? []
    expect(tag).toMatch(DRAWN)
    for (const [, name, value] of attributes.matchAll(/ ([\w:-]+)="([^"]*)"/g)) {
      expect(name).not.toMatch(LOADS)
      if (name === 'style') expect(addressesIn(value.replaceAll('&quot;', '"'))).toEqual([])
    }
  }
})

test.each(['dnsprefetch', 'preconnect', 'iframe', 'link', 'refresh'] as const)(
  'the browser is told of no address by the page %s',
  (name) => {
    expect(hostilePages[name]).toContain('example.test')
    expect(markup(hostilePages[name])).not.toMatch(/example\.test|<link|<iframe|dns-prefetch|refresh/)
  },
)

test.each([
  ['cells over many places', `<table>${`<tr>${'<td rowspan=99 colspan=99>a'.repeat(9)}`.repeat(100)}</table>`],
  ['a wide row over many rows', `<table><tr>${'<td colspan=99>a'.repeat(200)}${'<tr><td>a'.repeat(1300)}</table>`],
  ['columns over many rows', `<table>${'<col span=99>'.repeat(1200)}${'<tr><td>a'.repeat(800)}</table>`],
  [
    'counted siblings',
    `<style>${Array.from({ length: 200 }, (_, n) => `:nth-last-child(${n}n+1)~i{color:red}`).join('')}</style>${'<i>a</i>'.repeat(2900)}`,
  ],
  ['shadows', `<style>i{box-shadow:${Array(25).fill('0 0 9px red').join()}}</style>${'<i>a</i>'.repeat(2900)}`],
  ['shadows where they stand', `<i style="box-shadow:${Array(9).fill('0 0 9px red').join()}">a</i>`.repeat(500)],
])('%s would hold the window, so the page is none', (_, source) => {
  expect(build(source)).toBeNull()
  expect(build('<table><tr><td rowspan=9 colspan=9>a<tr><td>b</table>')).not.toBeNull()
})

const uniqueSiblings = (count: number) => Array.from({ length: count }, (_, n) => `<a${n}>b</a${n}>`).join('')

test.each([
  ['parts that scroll', '*{overflow:auto}', 900],
  ['parts that scroll, by kind', ':first-of-type{overflow:auto}', 20],
  ['hidden parts', '*{visibility:hidden}*{visibility:visible}', 450],
])('looking for %s again and again ends as code', (_, rule, count) => {
  const page = (times: number) => `<style>${rule.repeat(times)}</style>${uniqueSiblings(1000)}`
  expect(build(page(1))).not.toBeNull()
  expect(build(page(count))).toBeNull()
})

test('a page that takes too long to clean is code', () => {
  const source = '<style>p{color:red}b{overflow:auto}</style><p style="top:0">a</p><b>c</b>'
  const lasting = (step: number) => {
    let now = 0
    let asked = 0
    const built = buildPage(source, () => {
      asked++
      now += step
      return now
    })
    return { built, asked }
  }
  const { asked } = lasting(0)
  expect(asked).toBeGreaterThan(10)
  expect(lasting(300 / asked).built).not.toBeNull()
  expect(lasting(300 / (asked - 1.5)).built).toBeNull()
})

test('the clock is read for each element and each style, before anything is looked up', () => {
  const asked = (inside: string) => {
    let count = 0
    buildPage(inside, () => {
      count++
      return 0
    })
    return count
  }
  expect(asked('<i>b</i>'.repeat(100)) - asked('<i>b</i>')).toBe(2 * 99)
  expect(asked('<i style="">b</i>'.repeat(100)) - asked('<i>b</i>'.repeat(100))).toBeGreaterThanOrEqual(100)
})

test('the time to parse a page is part of its time', () => {
  let now = 0
  const parse = vi.spyOn(DOMParser.prototype, 'parseFromString').mockImplementation((source) => {
    parse.mockRestore()
    now = 301
    return new DOMParser().parseFromString(source, 'text/html')
  })
  expect(buildPage('b', () => now)).toBeNull()
  expect(now).toBe(301)
  expect(buildPage('b', () => now)).not.toBeNull()
})

test('an overlong attribute is gone before anything is looked up', () => {
  const page = (length: number) => `<style>[title*="ab" i]{top:0}</style><b title="${'a'.repeat(length)}b">c</b>`
  const values: number[] = []
  const find = vi.spyOn(Document.prototype, 'querySelectorAll')
  find.mockImplementation(function (this: Document, selector: string) {
    values.push(this.querySelector('b')?.getAttribute('title')?.length ?? 0)
    return Element.prototype.querySelectorAll.call(this.documentElement, selector)
  })
  build(page(400))
  build(page(40_000).replace('top:0', 'overflow:auto'))
  find.mockRestore()
  expect(values.at(-1)).toBe(0)
  expect(values).toContain(401)
})

test.each([
  ['many tags in many paragraphs', `<p>${Array.from({ length: 50 }, (_, n) => `<b id=${n}>`).join('')}`, 1000],
  ['one long style', `<p><b style="top:${'a '.repeat(10_000)}">`, 1000],
  ['one long class', `<p><b class="${'ab '.repeat(6000)}">`, 1000],
])('%s, rebuilt in each paragraph, are no page before they are parsed', (_, start, count) => {
  const parse = vi.spyOn(DOMParser.prototype, 'parseFromString')
  expect(build(start + '<p>x'.repeat(count))).toBeNull()
  expect(parse).not.toHaveBeenCalled()
  parse.mockRestore()
  expect(build(`${start}x`)).not.toBeNull()
})

test('long lines with short dashes are too much', () => {
  const page = (dash: number) =>
    `<svg>${`<path style="stroke-dasharray:${dash}" d="M0 0${'L99999 9L0 0'.repeat(4)}"/>`.repeat(9)}</svg>`
  expect(build(page(1))).toBeNull()
  expect(build(page(99))).not.toBeNull()
})

test('what is cheap alone is too much together', () => {
  const cells = `<table>${`<tr>${'<td rowspan=9 colspan=20>a'.repeat(5)}`.repeat(10)}</table>`
  const css = '.m{animation:k 1s}.g{background:conic-gradient(red,blue)}.d{stroke-dasharray:4}'
  const lines = `<svg>${'<path class="d" d="M0 0h9"/>'.repeat(20)}</svg>`
  const parts = [cells, '<i class="m">a</i>'.repeat(200), '<i class="g">a</i>'.repeat(200), lines]
  const page = (inside: string) => build(`<style>${css}</style>${inside}`)
  for (const part of parts) expect(page(part)).not.toBeNull()
  expect(page(parts.join(''))).toBeNull()
})

test('dashes of the drawing around many lines count for each line', () => {
  const page = (lines: number) => build(`<svg style="stroke-dasharray:4">${'<path d="M0 0h9"/>'.repeat(lines)}</svg>`)
  expect(page(40)?.markup).toContain('stroke-dasharray:4')
  expect(page(200)).toBeNull()
})

test('only the first parts that open or scroll take the focus, in the order of the page', () => {
  const many = 400
  const built = markup(
    `<style>.a{overflow:auto}</style>${'<button>a</button><details><summary>b</summary></details>'.repeat(many)}` +
      `${'<div class="a">c</div><p style="overflow-y:scroll">d</p>'.repeat(many)}`,
  )
  expect(built?.match(/<button\b[^>]* tabindex="-1">/g)).toHaveLength(many)
  expect(built?.match(/<(?:summary|div|p)\b[^>]* tabindex="-1">/g)).toHaveLength(3 * many - PAGE_LIMITS.maxTabStops)
  const mixed = markup('<p style="overflow:auto">a</p><details><summary>b</summary></details>'.repeat(15))
  const [open, closed] = mixed?.split(' tabindex="-1"', 2) ?? []
  expect(open?.match(/<(?:summary|p)\b/g)).toHaveLength(PAGE_LIMITS.maxTabStops + 1)
  expect(closed).not.toMatch(/<(?:summary|p)\b[^>]*"auto/)
})

test('a long name of a page is cut, without the marks that turn it round', () => {
  expect(build(`<title>\u202eto\u2066 us${'a'.repeat(99)}</title>b`)?.title).toMatch(/^to usa{54}…$/)
})
