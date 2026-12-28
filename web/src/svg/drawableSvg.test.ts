// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test, vi } from 'vitest'
import { drawableSvg, MAX_SVG_BYTES } from './drawableSvg'

const penguin = readFileSync(join(__dirname, '../../e2e/testdata/penguin.svg'), 'utf8')
const PNG = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/iZk9HQAAAABJRU5ErkJggg=='
const NS = 'xmlns="http://www.w3.org/2000/svg"'

function markup(source: string): string {
  const src = drawableSvg(source)?.src
  if (!src) throw new Error('not drawable')
  const [kind, data] = src.split(',')
  expect(kind).toBe('data:image/svg+xml;base64')
  return new TextDecoder().decode(Uint8Array.from(atob(data), (c) => c.charCodeAt(0)))
}

const svg = (body: string, attributes = 'viewBox="0 0 10 10"') => `<svg ${NS} ${attributes}>${body}</svg>`

test('text and bytes give the same picture, an inert data address and never a blob', () => {
  const text = drawableSvg(penguin)
  expect(text).not.toBeNull()
  expect(drawableSvg(new TextEncoder().encode(penguin))).toEqual(text)
  expect(drawableSvg(new TextEncoder().encode(penguin).buffer)).toEqual(text)
  expect(markup(penguin)).toContain('radialGradient')
})

test('a root without its namespaces is completed, after a declaration, a doctype and comments', () => {
  const bare = '<svg viewBox="0 0 10 10"><g id="a"/><use xlink:href="#a"/></svg>'
  for (const prolog of [
    '',
    '\uFEFF\n\n',
    '<?xml version="1.0"?>\n<!-- <svg> -->\n\n<!-- > -->\n',
    '<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd">\n',
  ])
    expect(markup(prolog + bare)).toMatch(/^<svg [^>]*xmlns="http:\/\/www\.w3\.org\/2000\/svg"/)
})

test.each([
  ['viewBox="0 0 400 480"', 640 * (400 / 480), 640],
  ['viewBox="0 0 2,1" width="100%" height="100%"', 640, 320],
  ['viewBox="0 0 1000000 1000000"', 640, 640],
  ['viewBox="0 0 20 10" width="50"', 50, 25],
  ['viewBox="0 0 20 10" height="1in"', 192, 96],
  ['width="24" height="12"', 24, 12],
  ['', 300, 150],
  ['width="4000" height="4000"', 4000, 4000],
])('the size of a picture with %j', (attributes, width, height) => {
  const picture = drawableSvg(svg('', attributes))
  expect(picture?.width).toBeCloseTo(width)
  expect(picture?.height).toBeCloseTo(height)
})

test('a picture without a viewBox is given one, so it shrinks with its box', () => {
  expect(markup(svg('', 'width="24" height="12"'))).toContain('viewBox="0 0 24 12"')
})

test.each([
  ['past a side', 'width="8193" height="1"'],
  ['past the pixels', 'width="4001" height="4000"'],
  ['of no width', 'width="0" height="10"'],
  ['with an empty viewBox', 'viewBox="0 0 0 10"'],
  ['with five numbers in its viewBox', 'viewBox="0 0 10 10 10"'],
  ['with three numbers in its viewBox', 'viewBox="0 10 10"'],
  ['with a word in its viewBox', 'viewBox="x 0 10 10"'],
  ['with an endless viewBox', 'viewBox="0 0 1e999 10"'],
  ['of a negative width', 'viewBox="0 0 10 10" width="-5"'],
  ['of a malformed height', 'viewBox="0 0 10 10" height="tall"'],
  ['of an unknown unit', 'viewBox="0 0 10 10" width="5parsec"'],
  ['of an endless relative width', 'viewBox="0 0 10 10" width="1e999%"'],
  ['with a broken viewBox', 'viewBox="none"'],
])('a picture %s is not drawn', (_, attributes) => {
  expect(drawableSvg(svg('', attributes))).toBeNull()
})

test.each([
  ['nothing', ''],
  ['plain text', 'a penguin'],
  ['another root', '<html xmlns="http://www.w3.org/1999/xhtml"/>'],
  ['a cut file', penguin.slice(0, 900)],
  ['declared entities', `<!DOCTYPE svg [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]>${svg('<text>&b;</text>')}`],
])('%s is not drawn', (_, source) => {
  expect(drawableSvg(source)).toBeNull()
})

test('bytes that are not UTF-8 are not drawn', () => {
  expect(drawableSvg(new Uint8Array([0x3c, 0x73, 0xff, 0xfe]))).toBeNull()
})

test('a source past the byte limit is not drawn, counted in bytes for text too', () => {
  const padded = (length: number, fill: string) => svg(`<!--${fill.repeat(length)}-->`)
  expect(drawableSvg(padded(MAX_SVG_BYTES - 2000, 'a'))).not.toBeNull()
  expect(drawableSvg(padded(MAX_SVG_BYTES, 'a'))).toBeNull()
  expect(drawableSvg(new TextEncoder().encode(padded(MAX_SVG_BYTES, 'a')))).toBeNull()
  expect(drawableSvg(padded(MAX_SVG_BYTES / 2, 'é'))).toBeNull()
  expect(drawableSvg(penguin, penguin.length - 1)).toBeNull()
  expect(drawableSvg(penguin, penguin.length)).not.toBeNull()
  expect(drawableSvg(padded(MAX_SVG_BYTES, 'a'), 2 * MAX_SVG_BYTES)).toBeNull()
})

test('scripts, handlers and outside addresses are left out of what is drawn', () => {
  const drawn = markup(
    svg(
      `<script>alert(1)</script><script href="https://example.com/a.js"/>
       <rect id="kept" width="5" height="5" onclick="alert(1)" onload="alert(1)"/>
       <image href="https://example.com/a.png"/><use href="https://example.com/a.svg#b"/><use href="#kept"/>
       <a href="java&#10;script:alert(1)"><text>words</text></a>
       <foreignObject width="5" height="5"><p xmlns="http://www.w3.org/1999/xhtml">label</p>
       <iframe xmlns="http://www.w3.org/1999/xhtml" src="https://example.com"/></foreignObject>`,
      'viewBox="0 0 10 10" onload="alert(1)"',
    ),
  )
  expect(drawn).not.toMatch(/script|alert|example\.com|onload|onclick|iframe/)
  expect(drawn).toContain('href="#kept"')
  expect(drawn).toContain('words')
  expect(drawn).toContain('label')
})

test('an embedded picture is drawn only when it is a PNG or JPEG the raster checks accept', () => {
  const image = (address: string) => svg(`<image href="${address}" width="5" height="5"/>`)
  expect(markup(image(`data:image/png;base64,${PNG}`))).toContain(PNG)
  expect(drawableSvg(image(`data:image/png;base64,${btoa('no picture')}`))).toBeNull()
  expect(drawableSvg(image(`data:image/svg+xml;base64,${btoa(svg(''))}`))).toBeNull()
  expect(drawableSvg(image('da&#10;ta:image/svg+xml,x'))).toBeNull()
})

test('words that only look like an address are not one', () => {
  const words = 'data-label="Data: Image classification \\(a)" class="data:image" id="b"'
  expect(markup(svg(`<g ${words}><title>see https://example.com</title></g>`))).toContain('Image classification')
})

const OUTSIDE = 'https://outside.example/x'

test.each([
  ['an import', `<style>@import url(${OUTSIDE}?a;b); .a{fill:red}</style>`],
  ['an import by name', `<style>@import "${OUTSIDE}?a;b" screen; .a{fill:red}</style>`],
  ['a font', `<style>@font-face{font-family:x;src:url('${OUTSIDE}') format("woff2")}</style>`],
  ['a comment in a sheet', `<style>a{b:"/*"} @import "${OUTSIDE}"; c{d:"*/"}</style>`],
  ['a fill', `<rect fill="URL( '${OUTSIDE}#a' ) red"/>`],
  ['a style', `<rect style="mask-image:url(${OUTSIDE})"/>`],
  ['a cursor', `<rect cursor="url(//outside.example/x)"/>`],
  ['an address left open', `<rect style="mask:url(${OUTSIDE}"/>`],
  ['an animated address', `<image href="#a"><set attributeName="href" to="${OUTSIDE}"/></image>`],
  ['an animated fill', `<rect><animate attributeName="fill" values="url(${OUTSIDE})"/></rect>`],
  ['a base', `<g xml:base="${OUTSIDE}"/>`],
  ['a stylesheet instruction', `<?xml-stylesheet href="${OUTSIDE}"?>`],
  [
    'HTML',
    `<foreignObject><div xmlns="http://www.w3.org/1999/xhtml"><meta http-equiv="refresh" content="0;url=${OUTSIDE}"/>
     <link rel="stylesheet" href="${OUTSIDE}"/><img srcset="#a 1x, ${OUTSIDE} 2x"/><video poster="${OUTSIDE}"/>
     <table background="${OUTSIDE}"/><a ping="#a ${OUTSIDE}">a</a></div></foreignObject>`,
  ],
])('the outside address of %s is left out', (_, body) => {
  const drawn = markup(`<?xml-stylesheet href="${OUTSIDE}"?>${svg(body)}`)
  expect(drawn).not.toContain('outside.example')
})

test('an import left out joins nothing around it into a comment', () => {
  const drawn = markup(svg('<style>/@import none;*{fill:red} .a{fill:blue}</style><rect class="a"/>'))
  expect(drawn).not.toContain('/*')
  expect(drawn).toContain('.a{fill:blue}')
})

test.each([
  ['an escape', `<style>.a{fill:\\75rl(${OUTSIDE})}</style>`],
  ['an escape in an attribute', `<rect fill="\\75rl(${OUTSIDE})"/>`],
  ['an escaped import', `<style>@\\69mport "${OUTSIDE}";</style>`],
  ['image()', `<rect style="mask-image:image('${OUTSIDE}')"/>`],
  ['image-set()', `<style>.a{mask-image:-webkit-image-set("${OUTSIDE}" 1x)}</style>`],
  ['src()', `<style>.a{mask-image:src("${OUTSIDE}")}</style>`],
])('a drawing with %s is refused', (_, body) => {
  expect(drawableSvg(svg(body))).toBeNull()
})

test.each(['url(#g)', 'url( #g )', "url( '#g' )", 'URL(\n"#g"\n)'])(
  'a gradient of the drawing itself is kept as %j',
  (fill) => {
    const gradient = '<linearGradient id="g"><stop/></linearGradient>'
    const byAttribute = markup(svg(`${gradient}<rect fill='${fill.replaceAll("'", '&apos;')}'/>`))
    const bySheet = markup(svg(`<style>.a{fill:${fill}}</style>${gradient}<rect class="a"/>`))
    expect(byAttribute).toMatch(/fill="url\([^)]*#g/i)
    expect(bySheet).toContain(`.a{fill:${fill}}`)
  },
)

test('geometry in CSS, whose points are not counted, is refused', () => {
  expect(drawableSvg(svg('<style>path{d:path("M0 0h1h1")}</style>'))).toBeNull()
})

test('too much markup is refused before it is read', () => {
  expect(drawableSvg(svg('<g a="" b="" c=""/>'.repeat(3000)))).not.toBeNull()
  const read = vi.spyOn(DOMParser.prototype, 'parseFromString')
  expect(drawableSvg(svg('<g a="" b="" c=""/>'.repeat(4500)))).toBeNull()
  expect(drawableSvg(svg(`<style>${'a{b:c()}'.repeat(12000)}</style>`))).toBeNull()
  expect(read).not.toHaveBeenCalled()
  read.mockRestore()
})

test('notes around the drawing are left out, and anything else after it refuses it', () => {
  expect(markup(`<!-- a -->${svg('')}\n<!-- b -->\n<?c?>\n`)).toMatch(/^<svg [^>]*\/>$/)
  expect(drawableSvg(`${svg('<g/>')}<p/>`)).toBeNull()
})

test('stylesheets have a limit, all of them together', () => {
  const sheets = (count: number) => svg(`<style>${' '.repeat(100_000)}</style>`.repeat(count))
  expect(drawableSvg(sheets(2))).not.toBeNull()
  expect(drawableSvg(sheets(3))).toBeNull()
})

test('one element has no more attributes than a browser reads quickly', () => {
  const attributes = (count: number) => Array.from({ length: count }, (_, at) => `a${at}=""`).join(' ')
  expect(drawableSvg(svg(`<g ${attributes(200)}/>`))).not.toBeNull()
  expect(drawableSvg(svg(`<g ${attributes(300)}/>`))).toBeNull()
})

test('a picture asked for still keeps its shapes and nothing that could move them, however it was written', () => {
  const inert = (body: string, attributes = '') => {
    const source = svg(body, `viewBox="0 0 10 10" ${attributes}`)
    const drawn = (still: boolean) => atob(drawableSvg(source, MAX_SVG_BYTES, still)?.src.split(',')[1] ?? '')
    expect(drawn(false)).toMatch(/animat|transition|marquee|progress|<set/i)
    expect(drawn(true)).toMatch(/<rect\b/)
    expect(drawn(true)).not.toMatch(/animation|transition|keyframes|<animate|<set|<discard|marquee|progress/i)
    return drawn(true)
  }
  const frames = '@keyframes fade{from{opacity:0}50%{opacity:.5}to{opacity:1}}'
  const rect = '<rect width="1" height="1"/>'
  inert(`<style>${frames}</style><rect style="animation:fade 1s infinite!important" width="1" height="1"/>`)
  inert(rect, 'style="fill:red;transition:all 1s"')
  inert(`<style>${frames}rect{animation:fade 1s infinite!important}</style>${rect}`)
  inert(`<style>@-webkit-keyframes a{to{x:1px}}rect{-webkit-animation :a 1s;ANIMATION-NAME:a}</style>${rect}`)
  inert(`<style>rect{fill:red;animation/**/:fade 1s}</style>${rect}`)
  inert(`<style>@media all{rect{transition-property:x;transition-duration:1s}}</style>${rect}`)
  inert(`${rect}<animateTransform attributeName="transform" type="rotate" to="9"/><animate attributeName="x" to="9"/>`)
  inert(`${rect}<set attributeName="y" to="1"/><animateMotion path="M0 0L9 9"/>`)
  inert(
    `${rect}<foreignObject><marquee xmlns="http://www.w3.org/1999/xhtml">a</marquee><progress xmlns="http://www.w3.org/1999/xhtml"/></foreignObject>`,
  )
  const kept = inert(
    `<style>rect{fill:red;animation:fade 1s;stroke:blue}.b{opacity:.5}${frames}g{x:1px}</style>${rect}`,
  )
  expect(kept).toContain('rect{fill:red; ;stroke:blue}.b{opacity:.5} g{x:1px}')
})

test('what is taken out of a still picture never joins the text around it', () => {
  const split = '<style>.a{fill:u@keyframes x{}rl(https://outside.example/x)}</style><rect class="a"/>'
  const drawn = atob(drawableSvg(svg(split), MAX_SVG_BYTES, true)?.src.split(',')[1] ?? '')
  expect(drawn).toContain('rl(https:')
  expect(drawn).not.toMatch(/url\(/i)
})
