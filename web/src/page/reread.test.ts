// @vitest-environment jsdom

import { expect, test, vi } from 'vitest'
import { buildPage } from './buildPage'
import type * as cleaner from './cleanCss'

const written = vi.hoisted(() => ({ sheet: 'p{top:0;}', inline: 'left:0;' }))

vi.mock('./cleanCss', async (original) => {
  const real = await original<typeof cleaner>()
  const cssCleaner: typeof real.cssCleaner = (...given) => ({
    ...real.cssCleaner(...given),
    sheet: () => written.sheet,
    declarations: () => written.inline,
  })
  return { ...real, cssCleaner }
})

const page = '<style>p{top:0}</style><p style="left:0">Words</p>'

test.each([
  ['what is accepted', 'p{top:0;}', 'left:0;', true],
  ['an address in the sheet', 'p{background:url(//a.example);}', 'left:0;', false],
  ['a comment with no end', 'p{transition:/*;}', 'left:0;', false],
  ['an address in a style attribute', 'p{top:0;}', 'background:url(//a.example);', false],
])('a fault of the cleaner is seen when its result is read again: %s', (_, sheet, inline, isPage) => {
  Object.assign(written, { sheet, inline })
  expect(buildPage(page) !== null).toBe(isPage)
})
