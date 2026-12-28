// @vitest-environment jsdom

import { afterEach, expect, test, vi } from 'vitest'
import * as drawable from './drawableSvg'
import { drawSvg } from './drawSvg'

const svg = (side: number) => `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${side} ${side}"/>`

afterEach(() => vi.restoreAllMocks())

test('drawings are checked one at a time, and the page gets a turn between them', async () => {
  const steps: string[] = []
  const check = drawable.drawableSvg
  vi.spyOn(drawable, 'drawableSvg').mockImplementation((...args) => {
    steps.push('check')
    setTimeout(() => steps.push('page'))
    return check(...args)
  })
  const { signal } = new AbortController()
  const drawn = Promise.all([1, 2, 3].map((side) => drawSvg(svg(side), { signal })))
  expect(steps).toEqual([])
  expect((await drawn).map((d) => d?.src)).toEqual([1, 2, 3].map((side) => check(svg(side))?.src))
  expect(steps).toEqual(['check', 'page', 'check', 'page', 'check'])
})

test('a drawing no longer wanted is never checked, and the ones after it are', async () => {
  const check = vi.spyOn(drawable, 'drawableSvg')
  const [first, second, third] = [new AbortController(), new AbortController(), new AbortController()]
  const one = drawSvg(svg(1), { signal: first.signal })
  const two = drawSvg(svg(2), { signal: second.signal })
  const three = drawSvg(svg(3), { signal: third.signal, still: true, maxBytes: 500 })
  second.abort()
  await expect(two).rejects.toBe(second.signal.reason)
  await expect(drawSvg(svg(2), { signal: second.signal })).rejects.toBe(second.signal.reason)
  expect(await one).not.toBeNull()
  expect(await three).not.toBeNull()
  expect(check.mock.calls).toEqual([
    [svg(1), drawable.MAX_SVG_BYTES, false],
    [svg(3), 500, true],
  ])
})

test('what can’t be drawn is null, and the next drawing is still checked', async () => {
  const { signal } = new AbortController()
  const [bad, good] = await Promise.all([drawSvg('<svg', { signal }), drawSvg(svg(1), { signal })])
  expect(bad).toBeNull()
  expect(good).not.toBeNull()
})
