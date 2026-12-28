// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import * as markdown from '../markdown'
import * as drawable from '../svg/drawableSvg'
import { DRAWING_LIMITS } from './Drawing'
import { ReplyMarkdown } from './ReplyMarkdown'

const F = '```'
const penguin = readFileSync('e2e/testdata/penguin.svg', 'utf8').trimEnd()
const box = (inside = '<rect width="4" height="4"/>', attributes = '') =>
  `<svg viewBox="0 0 4 4"${attributes}>${inside}</svg>`

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const turns = (ms = 1000) => act(() => vi.advanceTimersByTimeAsync(ms))
const words = (address: string) =>
  new TextDecoder().decode(Uint8Array.from(atob(address.split(',')[1]), (c) => c.charCodeAt(0)))
const pictures = () => [...document.querySelectorAll<HTMLImageElement>('.svg-picture-image')]
const markup = () => words(pictures()[0].src)

test.each([
  ['raw', penguin],
  ['in an svg fence', `${F}svg\n${penguin}\n${F}`],
  ['in an xml fence', `${F}XML\n${penguin}\n${F}`],
])('a penguin %s is drawn, with its name', async (_, text) => {
  const { container } = render(<ReplyMarkdown text={`Here:\n\n${text}\n\nDone.`} />)
  await turns()
  expect(pictures()).toHaveLength(1)
  expect(markup()).toContain('radialGradient')
  expect(screen.getByRole('figure', { name: 'Drawing: A penguin' })).toBeTruthy()
  expect(container.textContent).not.toContain('<')
  expect(screen.getByText('Done.')).toBeTruthy()
})

test.each([
  ['a mention', `The \`<svg>\` element and <svg> too: ${box()}`],
  ['a quote', `> ${box()}`],
  ['other code', `${F}html\n${box()}\n${F}`],
  ['an xml fence of another root', `${F}xml\n<note>${box()}</note>\n${F}`],
  ['a cut one', box().slice(0, -8)],
  ['one cut in its first tag', '<svg><path d="M0'],
  ['a fence that was cut', `${F}svg\n${box()}`],
  ['a broken one', `${F}svg\n<svg><g></svg>\n${F}`],
  ['one with too many tags', box('<g/>'.repeat(DRAWING_LIMITS.maxMarks))],
  ['one past the size', `${F}svg\n${box(`<!--${'a'.repeat(DRAWING_LIMITS.maxBytes)}-->`)}\n${F}`],
])('%s is not drawn and shows its text', async (_, text) => {
  const { container } = render(<ReplyMarkdown text={text} />)
  await turns()
  expect(pictures()).toEqual([])
  expect(container.textContent).toContain('<')
  expect(container.querySelector('.ui-notice, .ui-chat-drawing')).toBeNull()
})

test('hostile markup is drawn without what could act, and never enters the page', async () => {
  const inside = `<title>&lt;b&gt;Hi&lt;/b&gt;\u202e</title><script>alert(1)</script><rect id="own" onclick="alert(1)"/><image href="https://example.com/a.png"/>`
  const { container } = render(<ReplyMarkdown text={box(inside, ' onload="alert(1)"')} />)
  await turns()
  expect(markup()).not.toMatch(/script|alert|example\.com|onload/)
  expect(container.querySelector('#own, rect, script, b')).toBeNull()
  expect(pictures()[0].alt).toBe('<b>Hi</b>')
})

test('a long title is cut', async () => {
  render(<ReplyMarkdown text={box(`<title>${'w'.repeat(200)}</title>`)} />)
  await turns()
  expect(pictures()[0].alt.length).toBe(100)
})

test.each([
  ['raw', `${penguin}`],
  ['fenced', `${F}svg\n${penguin}\n${F}`],
])('a %s drawing that streams in shows no markup, is drawn once and stays the same picture', async (_, drawing) => {
  const draw = vi.spyOn(drawable, 'drawableSvg')
  const text = `Here:\n\n${drawing}  \n\nEnjoy.`
  const { container, rerender } = render(<ReplyMarkdown text="Here:" streaming />)
  const closed = text.indexOf(drawing) + drawing.length
  for (let cut = 6; cut < closed; cut += cut < 60 || cut > closed - 12 ? 1 : 97) {
    rerender(<ReplyMarkdown text={text.slice(0, cut)} streaming />)
    await turns(40)
    expect(container.textContent).not.toMatch(/[<>]/)
    expect(pictures()).toEqual([])
  }
  expect(draw).not.toHaveBeenCalled()
  rerender(<ReplyMarkdown text={text.slice(0, closed)} streaming />)
  await turns()
  const [picture] = pictures()
  fireEvent.load(picture)
  for (let cut = closed + 1; cut <= text.length; cut++) rerender(<ReplyMarkdown text={text.slice(0, cut)} streaming />)
  rerender(<ReplyMarkdown text={text} />)
  await turns()
  expect(pictures()).toEqual([picture])
  expect(picture.hidden).toBe(false)
  expect(draw).toHaveBeenCalledTimes(1)
})

test('the code can be read while the drawing is still written, and stays chosen', async () => {
  const { container, rerender } = render(<ReplyMarkdown text={`${F}svg\n<svg a="b"><g/>`} streaming />)
  expect(screen.getByText('The drawing is on its way')).toBeTruthy()
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Download the picture' }).disabled).toBe(true)
  fireEvent.click(screen.getByRole('radio', { name: 'Code' }))
  expect(container.querySelector('pre')?.textContent).toBe('<svg a="b"><g/>')
  rerender(<ReplyMarkdown text={`${F}svg\n${box()}\n${F}`} />)
  await turns()
  expect(container.querySelector('pre')?.textContent).toBe(box())
  expect(pictures()).toEqual([])
  fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
  await turns()
  expect(pictures()).toHaveLength(1)
})

test('a drawing that turns out broken gives the focus to its code', async () => {
  render(<ReplyMarkdown text={`${F}svg\n<svg><g></svg>\n${F}`} />)
  screen.getByRole('radio', { name: 'Preview' }).focus()
  await turns()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Copy code' }))
})

test('the copy is the source as written, and the download is the picture that is shown', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  const blobs: Blob[] = []
  URL.createObjectURL = (blob: Blob) => {
    blobs.push(blob)
    return 'blob:drawing'
  }
  URL.revokeObjectURL = vi.fn()
  const names: string[] = []
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    names.push(this.download)
  })
  const source = box('<title>../a: "b"</title><script>alert(1)</script><text onclick="alert(1)">é</text>')
  render(<ReplyMarkdown text={source} />)
  const button = screen.getByRole<HTMLButtonElement>('button', { name: 'Download the picture' })
  expect(button.disabled).toBe(true)
  await turns()
  await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Copy code' })))
  expect(writeText).toHaveBeenCalledWith(source)
  fireEvent.click(button)
  expect(names).toEqual(['a b.svg'])
  expect(blobs[0].type).toBe('application/octet-stream')
  vi.useRealTimers()
  const file = await blobs[0].text()
  expect(file).toBe(markup())
  expect(file).toContain('é')
  expect(file).not.toMatch(/script|alert/)
})

test('a drawing stands still when the device asks for less motion', async () => {
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: query.includes('reduced-motion') }))
  render(<ReplyMarkdown text={box('<rect><animate attributeName="x" to="3" dur="1s"/></rect>')} />)
  await turns()
  expect(markup()).toContain('rect')
  expect(markup()).not.toContain('animate')
})

test('a text that stays the same is not read again, whatever else changes', async () => {
  const parse = vi.spyOn(markdown, 'parseBlocks')
  const text = `${box()}\n\nDone.`
  const { rerender } = render(<ReplyMarkdown text={text} streaming onLink={() => null} />)
  rerender(<ReplyMarkdown text={text} streaming onLink={() => null} />)
  rerender(<ReplyMarkdown text={text} onLink={() => null} />)
  expect(parse).toHaveBeenCalledTimes(1)
  await turns()
})

test('drawings are checked one at a time, only near the screen, and let go when far', async () => {
  const seen = new Map<Element, (near: boolean) => void>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private readonly told: (entries: { isIntersecting: boolean }[]) => void) {}
      observe(el: Element) {
        seen.set(el, (near) => this.told([{ isIntersecting: near }]))
      }
      disconnect() {}
    },
  )
  render(<ReplyMarkdown text={Array.from({ length: 4 }, () => box()).join('\n\n')} />)
  await turns()
  expect(pictures()).toEqual([])
  const [first, second, third] = [...seen.values()]
  act(() => {
    for (const near of [first, second, third]) near(true)
  })
  const shown: number[] = []
  for (let turn = 0; turn < 3; turn++) {
    await turns(turn === 0 ? 0 : 1)
    shown.push(pictures().length)
  }
  expect(shown).toEqual([1, 2, 3])
  act(() => first(false))
  expect(pictures()).toHaveLength(2)
})
