// @vitest-environment jsdom

import { expect, test } from 'vitest'
import { drawableSvg, MAX_SVG_COST } from './drawableSvg'
import { drawingCost } from './drawingCost'

const svg = (body: string, attributes = '') =>
  `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" ${attributes}>${body}</svg>`
const cost = (body: string, attributes = '') =>
  drawingCost(new DOMParser().parseFromString(svg(body, attributes), 'image/svg+xml').documentElement, MAX_SVG_COST)
const drawn = (body: string) => cost(body) <= MAX_SVG_COST
const shapes = (count: number, attributes = '') => `<path ${attributes} d="M0 0L1 1"/>`.repeat(count)
const times = (count: number, of: (at: number) => string) => Array.from({ length: count }, (_, at) => of(at)).join('')

test('elements are counted', () => {
  expect(cost(shapes(20))).toBe(21)
  expect(drawn('<g/>'.repeat(MAX_SVG_COST - 1))).toBe(true)
  expect(drawn('<g/>'.repeat(MAX_SVG_COST))).toBe(false)
})

test('shapes that are repeated through one another are counted each time', () => {
  const levels = (depth: number) =>
    `<g id="l0">${shapes(1)}</g>${times(depth, (at) => `<g id="l${at + 1}">${`<use href="#l${at}"/>`.repeat(10)}</g>`)}`
  expect(drawn(levels(2))).toBe(true)
  expect(drawn(levels(4))).toBe(false)
  expect(drawn(levels(40))).toBe(false)
})

test('a shape that refers to itself ends the count', () => {
  expect(drawn('<g id="a"><use href="#b"/></g><g id="b"><use href="#a"/></g>')).toBe(true)
})

const pattern = `<pattern id="p" width="1" height="1">${shapes(100)}</pattern>`

test.each([
  ['an attribute', (n: number) => pattern + shapes(n, 'fill="url(#p)"')],
  ['a style', (n: number) => pattern + shapes(n, `style="stroke:red;fill:url('#p')"`)],
  ['a variable', (n: number) => `${pattern}<g style="--p:url(#p)">${shapes(n, 'fill="var(--p)"')}</g>`],
  ['a group its shapes inherit from', (n: number) => `${pattern}<g fill="url(#p)">${shapes(n)}</g>`],
  [
    'a stylesheet',
    (n: number) => `<style>@media all { .s { fill: url(#p) } }</style>${pattern}${shapes(n, 'class="s"')}`,
  ],
  [
    'a long selector',
    (n: number) => `<style>g > path.s:not([d="}"], .x) { fill: url("#p") }</style>${pattern}${shapes(n, 'class="s"')}`,
  ],
  [
    'a nested rule',
    (n: number) => `<style>svg { path { fill: url(#p); &amp; { color: red } } }</style>${pattern}${shapes(n)}`,
  ],
])('a pattern used through %s is counted for each shape', (_, body) => {
  expect(drawn(body(20))).toBe(true)
  expect(drawn(body(150))).toBe(false)
})

const dots = (count: number) => `<polyline id="line" points="${'1,1 '.repeat(count)}"/>`
const PAINTS: [string, string, string, (count: number) => string][] = [
  ['a marker on each point', 'marker-mid="url(#m)"', `<marker id="m">${shapes(50)}</marker>`, dots],
  ['a fill', 'fill="url(#p)"', pattern, (count) => `<g id="line">${shapes(count)}</g>`],
  ['a stroke', 'stroke="url(#p)"', pattern, (count) => `<g id="line">${shapes(count)}</g>`],
  [
    'an arrow',
    'marker-end="url(#m)"',
    `<marker id="m">${shapes(50)}</marker>`,
    (count) => `<g id="line">${shapes(count)}</g>`,
  ],
]

test.each(PAINTS)('%s costs as much through a use, or a use of a use, as drawn directly', (_, paint, target, body) => {
  const direct = (count: number) => cost(`${target}<g ${paint}>${body(count)}</g>`)
  const reused = (count: number) => cost(`${target}<defs>${body(count)}</defs><use href="#line" ${paint}/>`)
  const nested = (count: number) =>
    cost(`${target}<defs>${body(count)}<g id="again"><use href="#line"/></g></defs><use href="#again" ${paint}/>`)
  for (const spend of [direct, reused, nested]) {
    expect(spend(20) - spend(10)).toBeGreaterThanOrEqual(500)
    expect(spend(20)).toBeLessThanOrEqual(MAX_SVG_COST)
    expect(spend(400)).toBeGreaterThan(MAX_SVG_COST)
  }
})

test.each([
  ['M0 0h1h1h1', 4],
  ['M0 0h1 1 1', 4],
  ['M0 0L1 1L2 2', 3],
  ['M0,0 1.5.5-1-1z', 4],
  ['M0 0C1 1 2 2 3 3', 2],
])('the points of %s are counted', (d, points) => {
  const one = cost(`<marker id="m"/><path d="M0 0" marker-mid="url(#m)"/>`)
  expect(cost(`<marker id="m"/><path d="${d}" marker-mid="url(#m)"/>`) - one).toBe(points - 1)
})

test('a pattern, marker or mask that would inherit another is refused', () => {
  expect(cost(`${pattern}<g fill="url(#p)"><marker id="m"/></g>`)).toBe(Number.POSITIVE_INFINITY)
  expect(cost(`${pattern}<g fill="url(#p)"><mask id="m"/></g>`)).toBe(Number.POSITIVE_INFINITY)
  expect(cost(pattern, 'fill="url(#p)"')).toBe(Number.POSITIVE_INFINITY)
  expect(cost(`${pattern}<marker id="m"><path fill="context-fill"/></marker>`)).toBe(Number.POSITIVE_INFINITY)
})

test('gradients cost nothing more per shape', () => {
  const stops = '<stop offset="0"/>'.repeat(20)
  expect(cost(`<linearGradient id="g">${stops}</linearGradient>${shapes(500, 'fill="url(#g)"')}`)).toBe(522)
})

test('a pattern, marker or mask may inherit a gradient', () => {
  const holders = '<pattern id="p"/><marker id="m"/><mask id="k"><circle r="1"/></mask>'
  expect(cost(`${holders}<linearGradient id="g"/><rect mask="url(#k)"/>`, 'fill="url(#g)"')).toBeLessThan(20)
})

test('steps of a filter are dear, once for each use', () => {
  const blurred = (uses: number) =>
    `<filter id="f"><feGaussianBlur stdDeviation="9"/></filter>${shapes(uses, 'filter="url(#f)"')}`
  expect(drawn(blurred(100))).toBe(true)
  expect(drawn(blurred(250))).toBe(false)
  expect(drawn(shapes(100, 'style="filter:blur(9px)"'))).toBe(true)
  expect(drawn(shapes(250, 'style="filter:blur(9px)"'))).toBe(false)
})

test('nesting has a limit', () => {
  const nested = (depth: number) => '<g>'.repeat(depth) + '</g>'.repeat(depth)
  expect(drawn(nested(200))).toBe(true)
  expect(drawn(nested(300))).toBe(false)
})

const ARROW = '<marker id="arrow" orient="auto"><path d="M0 0L10 5L0 10z"/></marker>'

test.each([
  [
    'a chart of 30 lines of 365 points with an arrow at the end',
    ARROW +
      times(30, (at) => `<path fill="none" marker-end="url(#arrow)" d="M0 0${times(364, (x) => `L${x} ${at}.5`)}"/>`),
  ],
  [
    'a chart of 30 lines of 365 points with an arrow at the start',
    ARROW +
      times(30, (at) => `<path fill="none" marker-start="url(#arrow)" d="M0 0${times(364, (x) => `L${x} ${at}.5`)}"/>`),
  ],
  [
    'a chart with a dot at each point',
    `<marker id="dot"><circle r="2"/></marker>${times(5, () => `<polyline marker-mid="url(#dot)" points="${times(365, (x) => `${x},7 `)}"/>`)}`,
  ],
  [
    'a logo with clips, gradients and a shadow',
    `<style>.a{clip-path:url(#c)}.b{fill:url(#g)}.c{filter:url(#s)}</style><clipPath id="c"><rect/></clipPath>
     <linearGradient id="g"><stop/><stop/></linearGradient><filter id="s"><feDropShadow/></filter>
     <g class="a">${shapes(40, 'class="b"')}</g><g class="c">${shapes(10)}</g>`,
  ],
  [
    'a sheet of 300 icons',
    times(300, (at) => `<symbol id="i${at}" viewBox="0 0 24 24">${shapes(3)}</symbol><use href="#i${at}" x="${at}"/>`),
  ],
])('%s is drawn', (_, body) => {
  expect(drawableSvg(svg(body))).not.toBeNull()
})

test('a drawing past the cost is refused', () => {
  const lines = (uses: number) => svg(`<g id="a">${shapes(100)}</g>${'<use href="#a"/>'.repeat(uses)}`)
  expect(drawableSvg(lines(50))).not.toBeNull()
  expect(drawableSvg(lines(150))).toBeNull()
})
