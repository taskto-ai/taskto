// @vitest-environment jsdom

import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { Markdown, parseBlocks } from '../markdown'
import * as highlighter from '../ui/highlight'
import { ReplyMarkdown } from './ReplyMarkdown'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

const F = '```'

test('a fence says whether its end was written', () => {
  const closed = (text: string) => parseBlocks(text).map((b) => b.kind === 'code' && b.closed)
  expect(closed(`${F}js\na\n${F}`)).toEqual([true])
  expect(closed(`${F}js\na`)).toEqual([false])
  expect(closed(`${F}js\na\n\`\``)).toEqual([false])
  expect(closed('    indented')).toEqual([undefined])
})

test('each marked quote is a notice with its name, and any other quote stays a quote', () => {
  const kinds = ['NOTE', 'TIP', 'IMPORTANT', 'WARNING', 'CAUTION']
  const text = [...kinds.map((k) => `> [!${k}]\n> About **${k}**\n>\n> - more`), '> [!OTHER]\n> plain', '> [!NOTE](x)']
  const { container } = render(<ReplyMarkdown text={text.join('\n\n')} />)
  const notices = [...container.querySelectorAll<HTMLElement>('.ui-notice')]
  expect(notices.map((n) => n.querySelector('.ui-notice-title')?.textContent)).toEqual([
    'Note',
    'Tip',
    'Important',
    'Warning',
    'Caution',
  ])
  notices.forEach((notice, i) => {
    expect(within(notice).getByText(kinds[i]).tagName).toBe('STRONG')
    expect(within(notice).getByRole('listitem').textContent).toBe('more')
    expect(notice.textContent).not.toContain('[!')
    expect(notice.getAttribute('role')).toBeNull()
  })
  expect(container.querySelectorAll('blockquote')).toHaveLength(2)
})

test('elsewhere the same text keeps its plain quote, code and table', () => {
  const text = `> [!NOTE]\n> a\n\n${F}js\nlet a\n${F}\n\n| a |\n| - |\n| b |`
  for (const look of [undefined, 'document'] as const) {
    const { container } = render(<Markdown text={text} look={look} />)
    expect(container.querySelector('blockquote')?.textContent).toContain('[!NOTE]')
    expect(container.querySelector('pre > code')?.getAttribute('data-lang')).toBe('js')
    expect(container.querySelector('.ui-code, .ui-notice, .ui-scroll-region, button')).toBeNull()
    cleanup()
  }
})

test('while a reply streams a finished block is read once and its elements are kept', async () => {
  await highlighter.loadLanguage('js')
  const highlight = vi.spyOn(highlighter, 'highlight')
  const start = `${F}js\nconst first = 1\n${F}\n\nThen\n\n${F}js\nconst second`
  const { container, rerender } = render(<ReplyMarkdown text={start} streaming />)
  await waitFor(() => expect(container.querySelector('.ui-code-part')).toBeTruthy())
  const kept = [...container.querySelectorAll('.ui-code')[0].querySelectorAll('.ui-code-part')]
  highlight.mockClear()
  let text = start
  for (const more of [' = 2', '\nconst third', ' = 3']) {
    text += more
    rerender(<ReplyMarkdown text={text} streaming />)
  }
  expect(highlight).not.toHaveBeenCalled()
  const [first, second] = container.querySelectorAll('.ui-code')
  expect([...first.querySelectorAll('.ui-code-part')]).toEqual(kept)
  expect(second.querySelector('.ui-code-part')).toBeNull()
  rerender(<ReplyMarkdown text={text} />)
  expect(second.querySelector('.ui-code-part')?.textContent).toBe('const')
  expect(highlight.mock.calls.every(([code]) => code.includes('second'))).toBe(true)
})

test('a reply’s first heading comes after the page’s own', () => {
  render(<ReplyMarkdown text="# Plan" />)
  expect(screen.getByRole('heading', { level: 3, name: 'Plan' })).toBeTruthy()
})
