// @vitest-environment jsdom

import { expect, test } from 'vitest'
import { drawableSvg, MAX_SVG_COST } from './drawableSvg'

const svg = (body: string) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10">${body}</svg>`
const drawn = (body: string) => drawableSvg(svg(body)) !== null
const shapes = (count: number, attributes = '') => `<path ${attributes} d="M0 0L1 1"/>`.repeat(count)

test('elements are counted', () => {
  expect(drawn(shapes(MAX_SVG_COST - 1))).toBe(true)
  expect(drawn(shapes(MAX_SVG_COST))).toBe(false)
})

test('shapes that are repeated through one another are counted each time', () => {
  const levels = (depth: number) =>
    `<g id="l0">${shapes(1)}</g>${Array.from({ length: depth }, (_, i) => `<g id="l${i + 1}">${`<use href="#l${i}"/>`.repeat(10)}</g>`).join('')}`
  expect(drawn(levels(2))).toBe(true)
  expect(drawn(levels(5))).toBe(false)
  expect(drawn(levels(40))).toBe(false)
})

test('a shape that refers to itself ends the count', () => {
  expect(drawn('<g id="a"><use href="#b"/></g><g id="b"><use href="#a"/></g>')).toBe(true)
})

const pattern = `<pattern id="p" width="1" height="1">${shapes(200)}</pattern>`

test.each([
  ['an attribute', (n: number) => pattern + shapes(n, 'fill="url(#p)"')],
  ['a style', (n: number) => pattern + shapes(n, `style="stroke:red;fill:url('#p')"`)],
  ['a group its shapes inherit from', (n: number) => `${pattern}<g fill="url(#p)">${shapes(n)}</g>`],
  [
    'a stylesheet',
    (n: number) => `<style>/* a */ @media all { .s { fill: url(#p) } }</style>${pattern}${shapes(n, 'class="s"')}`,
  ],
])('a pattern used through %s is counted for each shape', (_, body) => {
  expect(drawn(body(20))).toBe(true)
  expect(drawn(body(150))).toBe(false)
})

test('a marker is counted for each point of its line', () => {
  const line = (points: number) =>
    `<marker id="m">${shapes(50)}</marker><polyline marker-mid="url(#m)" points="${'1,1 '.repeat(points)}"/>`
  expect(drawn(line(100))).toBe(true)
  expect(drawn(line(1000))).toBe(false)
})

test('gradients cost nothing more per shape', () => {
  const stops = '<stop offset="0"/>'.repeat(20)
  expect(drawn(`<linearGradient id="g">${stops}</linearGradient>${shapes(5000, 'fill="url(#g)"')}`)).toBe(true)
})

test('steps of a filter are dear, once for each use', () => {
  const blurred = (uses: number) =>
    `<filter id="f"><feGaussianBlur stdDeviation="9"/></filter>${shapes(uses, 'filter="url(#f)"')}`
  expect(drawn(blurred(100))).toBe(true)
  expect(drawn(blurred(500))).toBe(false)
})

test('nesting has a limit', () => {
  const nested = (depth: number) => '<g>'.repeat(depth) + '</g>'.repeat(depth)
  expect(drawn(nested(200))).toBe(true)
  expect(drawn(nested(300))).toBe(false)
})
