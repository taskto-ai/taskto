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

function inChat(text: string, workspace = 7) {
  return (
    <RemoteMediaContext.Provider value={{ workspace }}>
      <Markdown text={text} />
    </RemoteMediaContext.Provider>
  )
}

function chat(text: string) {
  return render(inChat(text))
}

test('a remote image is not requested until the person asks, and then comes through the server', () => {
  const { container } = chat('![A goose](https://example.net/goose.png)')
  expect(container.querySelector('img')).toBeNull()
  expect(requests).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: /example\.net/ }))
  const img = container.querySelector('img')
  expect(img?.getAttribute('src')).toBe(
    `/api/workspaces/7/link-preview/image?url=${encodeURIComponent('https://example.net/goose.png')}`,
  )
  expect(img?.getAttribute('alt')).toBe('A goose')
  expect(img?.getAttribute('referrerpolicy')).toBe('no-referrer')
})

test('a remote image never points at the remote host from the page', () => {
  const { container } = chat('![x](https://example.net/a.png)')
  fireEvent.click(screen.getByRole('button'))
  for (const el of container.querySelectorAll('[src]')) {
    expect(el.getAttribute('src')?.startsWith('/api/')).toBe(true)
  }
})

test('without the chat context an image stays a link and nothing is offered', () => {
  const { container } = render(<Markdown text="![x](https://example.net/a.png)" />)
  expect(container.querySelector('img')).toBeNull()
  expect(screen.queryByRole('button')).toBeNull()
})

test('a link on its own line offers a card, which is fetched only on a click', async () => {
  const { container } = chat('Look:\n\nhttps://example.org/goose')
  expect(requests).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: /example\.org/ }))
  await waitFor(() => expect(container.querySelector('a.ui-remote-card')?.textContent).toContain('Canada goose'))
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
  expect(soleLink('[Go](https://example.org/Go_(language))')).toBe('https://example.org/Go_(language)')
  expect(soleLink('[Goose](<https://example.org/a> "A goose")')).toBe('https://example.org/a')
  expect(soleLink('[Goose](https://example.org/a) and more')).toBeNull()
  expect(soleLink('see https://example.org/a')).toBeNull()
  expect(soleLink('https://example.org/a https://example.org/b')).toBeNull()
  expect(soleLink('![x](https://example.org/a.png)')).toBeNull()
  expect(soleLink('[x](javascript:alert(1))')).toBeNull()
  expect(soleLink('mailto:a@example.org')).toBeNull()
})

test('a picture inside a link’s text is not offered as a button inside the link', () => {
  chat('[![x](https://example.net/a.png)](https://example.org/page)')
  expect(screen.queryByRole('button')).toBeNull()
})

test('a click counts for one preview only, not for the same link elsewhere', async () => {
  const first = chat('https://example.org/goose')
  fireEvent.click(screen.getByRole('button'))
  await waitFor(() => expect(first.container.querySelector('a.ui-remote-card')).toBeTruthy())
  first.unmount()
  requests.length = 0
  render(inChat('https://example.org/goose', 8))
  await Promise.resolve()
  expect(screen.getByRole('button', { name: /example\.org/ })).toBeTruthy()
  expect(requests).toEqual([])
})

test('a picture whose address changes waits for a new click', () => {
  const { container, rerender } = chat('![x](https://example.net/first.png)')
  fireEvent.click(screen.getByRole('button'))
  expect(container.querySelector('img')).toBeTruthy()
  rerender(inChat('![x](https://example.net/next.png)'))
  expect(container.querySelector('img')).toBeNull()
  expect(screen.getByRole('button')).toBeTruthy()
})

test('a link whose address changes drops the old card and waits for a new click', async () => {
  const { container, rerender } = chat('https://example.org/goose')
  fireEvent.click(screen.getByRole('button'))
  await waitFor(() => expect(container.querySelector('a.ui-remote-card')).toBeTruthy())
  rerender(inChat('https://example.org/goose-two'))
  expect(container.querySelector('a.ui-remote-card')).toBeNull()
  expect(screen.getByRole('button')).toBeTruthy()
  expect(requests).toHaveLength(1)
})

test('the card is of the very address the link shows', () => {
  expect(soleLink('https://example.org/article.')).toBe('https://example.org/article')
  expect(soleLink('https://example.org/a_(b)')).toBe('https://example.org/a_(b)')
})

test('a link to this server gets no card', () => {
  expect(soleLink(`${window.location.origin}/w/7/boards`)).toBeNull()
})

test('a screen reader hears the card load', async () => {
  chat('https://example.org/goose')
  const status = screen.getByRole('status')
  fireEvent.click(screen.getByRole('button'))
  expect(status.textContent).not.toBe('')
  await waitFor(() => expect(status.textContent).toBe('Canada goose'))
})

test('a link straight to a picture shows the picture after one click, through the server', async () => {
  const picture = 'https://example.org/files/goose'
  vi.stubGlobal('fetch', async (input: RequestInfo | URL) => {
    requests.push(String(input))
    return Response.json({ url: picture, host: 'example.org', title: '', description: '', site: '', image: picture })
  })
  const { container } = chat('[goose.png](https://example.org/goose.png)')
  expect(requests).toEqual([])
  fireEvent.click(screen.getByRole('button'))
  await waitFor(() => expect(container.querySelector('img.ui-remote-image')).toBeTruthy())
  const img = container.querySelector('img.ui-remote-image') as HTMLImageElement
  expect(img.getAttribute('src')).toBe(`/api/workspaces/7/link-preview/image?url=${encodeURIComponent(picture)}`)
  expect(img.getAttribute('alt')).toContain('example.org')
  expect(container.querySelector('a.ui-remote-card')).toBeNull()
  fireEvent.error(img)
  expect(container.querySelector('img')).toBeNull()
  expect(container.querySelector('.ui-remote-note a')?.getAttribute('href')).toBe(picture)
})

test('the button to load an image shows what its address carries beyond the host', () => {
  chat('![x](https://example.net/a.png?q=secret%20words)')
  expect(screen.getByText('/a.png?q=secret%20words')).toBeTruthy()
  expect(screen.getByText(/The address also carries:/)).toBeTruthy()
  expect(requests).toEqual([])
})

test('a long address is cut and says how much is left out, and a bare host shows nothing more', () => {
  chat(`![x](https://example.net/${'a'.repeat(400)})`)
  expect(screen.getByText(/\(101 more characters\)/)).toBeTruthy()
  cleanup()
  chat('![x](https://example.net/)')
  expect(screen.queryByText(/The address also carries:/)).toBeNull()
})
