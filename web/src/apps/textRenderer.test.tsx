// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { AppView } from './AppView'
import { APPS_CATALOG_ID } from './catalog'
import { escapeText } from './escapeText'

afterEach(cleanup)

function messages() {
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'text', catalogId: APPS_CATALOG_ID } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: 'text',
        components: [
          { id: 'root', component: 'Column', children: ['plain', 'styled', 'notes', 'lines'] },
          { id: 'plain', component: 'Text', text: 'Hello there' },
          { id: 'styled', component: 'Text', text: 'Some **bold** words and <b>no html</b>' },
          { id: 'notes', component: 'Markdown', text: 'A **formatted** note' },
          { id: 'lines', component: 'Text', text: 'first\r\nsecond\u0000third' },
        ],
      },
    },
  ]
}

test('a Text component shows its words as written, beside a Markdown one, and the console stays quiet', async () => {
  const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined)
  const error = vi.spyOn(console, 'error').mockImplementation(() => undefined)
  const { container } = render(
    <AppView surfaceId="text" label="Text" transport={{ load: async () => messages(), act: async () => [] }} />,
  )
  await screen.findByText('Hello there')
  await screen.findByText(/Some \*\*bold\*\* words and <b>no html<\/b>/)
  await screen.findByText('formatted')
  expect(container.querySelector('b')).toBeNull()
  expect(container.textContent).toContain('first\r\nsecond\uFFFDthird')
  const logged = [...warn.mock.calls, ...error.mock.calls].flat().join(' ')
  expect(logged).not.toContain('MarkdownDirective')
  expect(logged).not.toContain('collision')
  warn.mockRestore()
  error.mockRestore()
})

test('escaping leaves no markup behind', () => {
  expect(escapeText(`<img src=x onerror="a()"> & 'q'`)).toBe(
    '&lt;img src=x onerror=&quot;a()&quot;&gt; &amp; &#39;q&#39;',
  )
})
