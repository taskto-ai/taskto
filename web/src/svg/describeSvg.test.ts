// @vitest-environment jsdom

import { expect, test } from 'vitest'
import { describeSvg } from './describeSvg'

const labelled = (title: string) => describeSvg(`<svg viewBox="0 0 4 2"><title>${title}</title></svg>`)

test('a name is a hundred characters at most, the ellipsis included', () => {
  expect(labelled('é'.repeat(100)).label).toBe('é'.repeat(100))
  expect(labelled('é'.repeat(101)).label).toBe(`${'é'.repeat(99)}…`)
})

test('only the drawing’s own title names it, else its label', () => {
  expect(describeSvg('<svg aria-label="B"><g><title>A</title></g></svg>').label).toBe('B')
  expect(describeSvg('<svg aria-label="B"><!-- <title>A</title> --><title>C &amp; D</title></svg>').label).toBe('C & D')
})
