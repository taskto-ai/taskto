// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import * as builder from '../page/buildPage'
import { ReplyMarkdown } from './ReplyMarkdown'
import * as files from './saveFile'

const F = '```'
const page = '<!doctype html>\n<html>\n<head><title>Trip</title></head>\n\n<body><h1>Lisbon</h1></body>\n</html>'
const named = 'Page: \u2068Trip\u2069'
const fenced = (html: string) => `${F}html\n${html}\n${F}`

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const turns = () => act(() => vi.advanceTimersByTimeAsync(1000))
const frames = () => [...document.querySelectorAll('iframe')]

test.each([
  ['raw', page],
  ['in a fence', fenced(page)],
])('a page %s is shown in a frame that can do nothing, with its name', async (_, text) => {
  const { container } = render(<ReplyMarkdown text={`Here:\n\n${text}\n\nDone.`} />)
  await turns()
  expect(frames()).toHaveLength(1)
  const [frame] = frames()
  expect(frame.getAttribute('sandbox')).toBe('')
  expect(frame.hasAttribute('src')).toBe(false)
  expect(frame.srcdoc).toContain(builder.PAGE_POLICY)
  expect(frame.srcdoc).toContain('<h1>Lisbon</h1>')
  expect(frame.title).toBe(named)
  expect(screen.getByRole('figure', { name: named })).toBeTruthy()
  expect(screen.getByText('Done.')).toBeTruthy()
  expect(container.querySelector('h1')).toBeNull()
})

test.each([
  ['a fence that was cut', `${F}html\n<p>Hi</p>`],
  ['a fence with nothing to see', fenced('<script>draw()</script>')],
  ['one past the size', fenced(`<p>${'a'.repeat(builder.PAGE_LIMITS.maxBytes)}</p>`)],
  ['one with too many elements', fenced(`<p>${'<br>'.repeat(3000)}</p>`)],
  ['a raw one that was cut', page.slice(0, -4)],
  ['a mention', 'The `<html>` element'],
])('%s is not shown as a page and keeps its text', async (_, text) => {
  const { container } = render(<ReplyMarkdown text={text} />)
  await turns()
  expect(frames()).toEqual([])
  expect(container.textContent).toContain('<')
  expect(container.querySelector('.ui-notice, .ui-chat-page')).toBeNull()
})

test.each([
  ['raw', page],
  ['fenced', fenced(page)],
])('a %s page that streams in is code until it ends, and is built once', async (_, html) => {
  const build = vi.spyOn(builder, 'buildPage')
  const text = `Here:\n\n${html}\n\nEnjoy.`
  const closed = text.indexOf(html) + html.length
  const { container, rerender } = render(<ReplyMarkdown text="Here:" streaming />)
  for (let cut = 30; cut < closed; cut += 7) {
    rerender(<ReplyMarkdown text={text.slice(0, cut)} streaming />)
    await turns()
    expect(frames()).toEqual([])
    expect(container.querySelector('.ui-code pre')).not.toBeNull()
  }
  expect(build).not.toHaveBeenCalled()
  rerender(<ReplyMarkdown text={text.slice(0, closed + 1)} streaming />)
  await turns()
  const [frame] = frames()
  for (const more of [text, `${text} It`]) {
    rerender(<ReplyMarkdown text={more} streaming />)
    await turns()
  }
  rerender(<ReplyMarkdown text={`${text} It is short.`} />)
  await turns()
  expect(frames()).toEqual([frame])
  expect(build).toHaveBeenCalledTimes(1)
})

test('Code and Copy give the source as written, Download the page that is shown', async () => {
  const source = `<p onclick="a()">Hi</p>`
  const writeText = vi.fn(async () => {})
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  const save = vi.spyOn(files, 'saveFile').mockImplementation(() => {})
  const { container } = render(<ReplyMarkdown text={fenced(source)} />)
  await turns()
  fireEvent.click(screen.getByRole('button', { name: 'Copy code' }))
  expect(writeText).toHaveBeenCalledWith(source)
  const shown = frames()[0].srcdoc
  fireEvent.click(screen.getByRole('button', { name: 'Download the page' }))
  expect(save).toHaveBeenCalledWith(shown, 'page.html')
  expect(shown).not.toContain('onclick')
  fireEvent.click(screen.getByRole('radio', { name: 'Code' }))
  expect(frames()).toEqual([])
  expect(container.querySelector('pre')?.textContent).toBe(source)
})

test('Expand shows the same page in a frame as closed as the first', async () => {
  render(<ReplyMarkdown text={fenced(page)} />)
  await turns()
  fireEvent.click(screen.getByRole('button', { name: 'Expand the page' }))
  expect(screen.getByRole('dialog', { name: named })).toBeTruthy()
  expect(frames().map((f) => [f.getAttribute('sandbox'), f.srcdoc === frames()[0].srcdoc])).toEqual([
    ['', true],
    ['', true],
  ])
})

test('the focus stays on the block when its page turns out to be none', async () => {
  render(<ReplyMarkdown text={fenced('<script>draw()</script>')} />)
  screen.getByRole('radio', { name: 'Preview' }).focus()
  await turns()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Copy code' }))
})

test.each([
  ['a page', `${F}html\n<p>Hi</p>`, `\n${F}`, 'figure[aria-label="Page"]'],
  ['a page of its own', page.slice(0, -4), page.slice(-4), `figure[aria-label="${named}"]`],
  ['a page that is none', `${F}html\n<script>draw()</script>`, `\n${F}`, '.ui-code-language'],
  ['a drawing', `${F}svg\n<svg viewBox="0 0 4 4">`, `<rect width="4" height="4"/></svg>\n${F}`, '.ui-chat-drawing'],
])('the focus stays on Copy when %s ends', async (_, before, rest, ended) => {
  const { container, rerender } = render(<ReplyMarkdown text={before} streaming />)
  await turns()
  const copy = screen.getByRole('button', { name: 'Copy code' })
  copy.focus()
  rerender(<ReplyMarkdown text={before + rest} streaming />)
  await turns()
  rerender(<ReplyMarkdown text={before + rest} />)
  await turns()
  expect(container.querySelector(ended)).not.toBeNull()
  expect(document.activeElement).toBe(copy)
})

test('the focus stays on Copy when a drawing is cut', async () => {
  const cut = `${F}svg\n<svg viewBox="0 0 4 4"><rect`
  const { container, rerender } = render(<ReplyMarkdown text={cut} streaming />)
  await turns()
  const copy = screen.getByRole('button', { name: 'Copy code' })
  copy.focus()
  rerender(<ReplyMarkdown text={cut} />)
  await turns()
  expect(container.querySelector('.ui-chat-drawing')).toBeNull()
  expect(document.activeElement).toBe(copy)
})

test('a page that is shown in part says so, beside the preview only', async () => {
  render(<ReplyMarkdown text={fenced('<p>Hi</p><canvas></canvas>')} />)
  await turns()
  const note = 'Some parts can’t be shown here. Code has the whole page.'
  expect(screen.getByText(note)).toBeTruthy()
  fireEvent.click(screen.getByRole('radio', { name: 'Code' }))
  expect(screen.queryByText(note)).toBeNull()
  cleanup()
  render(<ReplyMarkdown text={fenced('<p>Hi</p>')} />)
  await turns()
  expect(screen.queryByText(note)).toBeNull()
})
