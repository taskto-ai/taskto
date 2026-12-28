// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { SvgPicture } from './SvgPicture'

afterEach(cleanup)

const picture = (color: string) =>
  `<svg viewBox="0 0 20 10"><rect id="inside" width="20" height="10" fill="${color}"/></svg>`
const show = (source: string) => (
  <SvgPicture source={source} label="A box" loading={<p>Loading</p>} failed={<p>Failed</p>} />
)

test('the source is only ever the address of an image, shown once it is decoded', () => {
  const { container } = render(show(picture('red')))
  const image = screen.getByAltText<HTMLImageElement>('A box')
  expect(image.getAttribute('src')).toMatch(/^data:image\/svg\+xml;base64,/)
  expect([image.width, image.height]).toEqual([640, 320])
  expect(image.hidden).toBe(true)
  expect(screen.getByText('Loading')).toBeTruthy()
  fireEvent.load(image)
  expect(image.hidden).toBe(false)
  expect(screen.queryByText('Loading')).toBeNull()
  expect(container.querySelector('svg, rect, #inside, iframe, object, embed, a')).toBeNull()
})

test('a source that can’t be drawn, or that the browser refuses, shows what the caller gives', () => {
  const { rerender } = render(show('<svg><g></svg>'))
  expect(screen.getByText('Failed')).toBeTruthy()
  rerender(show(picture('red')))
  fireEvent.error(screen.getByAltText('A box'))
  expect(screen.getByText('Failed')).toBeTruthy()
  rerender(show(picture('blue')))
  fireEvent.load(screen.getByAltText('A box'))
  expect(screen.queryByText('Failed')).toBeNull()
})

const DRAFT = '<svg><g>'

test.each([
  ['failed', (image: HTMLElement) => fireEvent.error(image)],
  ['was drawn', (image: HTMLElement) => fireEvent.load(image)],
])('a picture that %s, then a draft, then the same picture is loaded again', (_, settle) => {
  const { rerender } = render(show(picture('red')))
  settle(screen.getByAltText('A box'))
  rerender(show(DRAFT))
  expect(screen.getByText('Failed')).toBeTruthy()
  rerender(show(picture('red')))
  const image = screen.getByAltText<HTMLImageElement>('A box')
  expect(image.hidden).toBe(true)
  expect(screen.getByText('Loading')).toBeTruthy()
  fireEvent.load(image)
  expect(image.hidden).toBe(false)
})

test('a caller may ask for a smaller limit', () => {
  const source = picture('red')
  render(<SvgPicture source={source} maxBytes={source.length - 1} label="A box" failed={<p>Failed</p>} />)
  expect(screen.getByText('Failed')).toBeTruthy()
})
