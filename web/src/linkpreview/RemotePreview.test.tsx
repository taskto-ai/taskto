// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { Markdown, soleLink } from '../markdown'
import { RemoteMediaContext } from './RemotePreview'

const requests: string[] = []

beforeEach(() => {
  requests.length = 0
  vi.stubGlobal('fetch', async (input: RequestInfo | URL) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
    requests.push(url)
    return new Response(
      JSON.stringify({
        url: 'https://example.org/goose',
        host: 'example.org',
        title: 'Canada goose',
        description: 'A plate.',
        site: 'Example',
        image: 'https://example.org/goose.png',
      }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    )
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function chat(text: string) {
  return render(
    <RemoteMediaContext.Provider value={{ workspace: 7 }}>
      <Markdown text={text} />
    </RemoteMediaContext.Provider>,
  )
}

test('a remote image is not requested until the person asks, and then comes through the server', () => {
  const { container } = chat('![A goose](https://upload.example.org/goose.png)')
  expect(container.querySelector('img')).toBeNull()
  expect(requests).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: /upload\.example\.org/ }))
  const img = container.querySelector('img')
  expect(img?.getAttribute('src')).toBe(
    `/api/workspaces/7/link-preview/image?url=${encodeURIComponent('https://upload.example.org/goose.png')}`,
  )
  expect(img?.getAttribute('alt')).toBe('A goose')
  expect(img?.getAttribute('referrerpolicy')).toBe('no-referrer')
})

test('a remote image never points at the remote host from the page', () => {
  const { container } = chat('![x](https://upload.example.org/a.png)')
  fireEvent.click(screen.getByRole('button'))
  for (const el of container.querySelectorAll('[src]')) {
    expect(el.getAttribute('src')?.startsWith('/api/')).toBe(true)
  }
})

test('without the chat context an image stays a link and nothing is offered', () => {
  const { container } = render(<Markdown text="![x](https://upload.example.org/a.png)" />)
  expect(container.querySelector('img')).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
})

test('a link on its own line offers a card, which is fetched only on a click', async () => {
  const { container } = chat('Look:\n\nhttps://example.org/goose')
  expect(requests).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: /example\.org/ }))
  await waitFor(() => expect(screen.getByText('Canada goose')).toBeTruthy())
  expect(requests).toEqual([`/api/workspaces/7/link-preview?url=${encodeURIComponent('https://example.org/goose')}`])
  const card = container.querySelector('a.ui-remote-card')
  expect(card?.getAttribute('href')).toBe('https://example.org/goose')
  expect(card?.getAttribute('rel')).toContain('noopener')
  expect(card?.querySelector('img')?.getAttribute('src')).toBe(
    `/api/workspaces/7/link-preview/image?url=${encodeURIComponent('https://example.org/goose.png')}`,
  )
})

test('a link inside a sentence stays a plain link with no card', () => {
  chat('See https://example.org/goose for more.')
  expect(screen.queryByRole('button')).toBeNull()
})

test('only a whole paragraph that is one web link gets a card', () => {
  expect(soleLink('https://example.org/a')).toBe('https://example.org/a')
  expect(soleLink('<https://example.org/a>')).toBe('https://example.org/a')
  expect(soleLink('[Goose](https://example.org/a)')).toBe('https://example.org/a')
  expect(soleLink('see https://example.org/a')).toBeNull()
  expect(soleLink('https://example.org/a https://example.org/b')).toBeNull()
  expect(soleLink('![x](https://example.org/a.png)')).toBeNull()
  expect(soleLink('[x](javascript:alert(1))')).toBeNull()
  expect(soleLink('mailto:a@example.org')).toBeNull()
})

test('a picture inside a link’s text is not offered as a button inside the link', () => {
  chat('[![x](https://upload.example.org/a.png)](https://example.org/page)')
  expect(screen.queryByRole('button')).toBeNull()
})
