// @vitest-environment jsdom

import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { PublicPageScreen } from './PublicPage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const PATH = '/api/public/p/token-one'
const page = (content: string, title = 'Plan') => ({
  body: { kind: 'document', title, content, updated_at: '2026-11-29T10:00:00Z' },
})

test('the page is the title and the text the server sent, under the page title, with the footer', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('The plan.\n\n## Part') })
  render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { level: 1, name: 'Plan' })).toBeTruthy()
  expect(screen.getByRole('heading', { level: 3, name: 'Part' })).toBeTruthy()
  expect(screen.getByText('The plan.')).toBeTruthy()
  expect(screen.getByText('Published with taskto.ai')).toBeTruthy()
  await waitFor(() => expect(document.title).toBe('Plan'))
})

test('the request is never cached and carries the browser session', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('Text') })
  render(<PublicPageScreen token="token-one" />)
  await screen.findByText('Text')
  const init = vi.mocked(fetch).mock.calls[0][1]
  expect(init?.cache).toBe('no-store')
  expect(init?.credentials).toBe('same-origin')
  expect(init?.referrerPolicy).toBe('no-referrer')
  expect(new Headers(init?.headers).has('X-Taskto-Expected-User')).toBe(false)
})

test('links to other documents are plain text, markup is text, and only the Markdown renderer draws the page', async () => {
  fakeFetch({
    [`GET ${PATH}`]: page(
      'See [the other](other.md) and [site](https://example.com/x).\n\n<script>alert(1)</script>\n\n[bad](javascript:alert(1))',
    ),
  })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await screen.findByText(/See/)
  const anchors = [...container.querySelectorAll('a')]
  expect(anchors.map((a) => a.getAttribute('href'))).toEqual(['https://example.com/x'])
  expect(anchors[0].getAttribute('rel')).toContain('noreferrer')
  expect(container.querySelector('script')).toBeNull()
  expect(container.textContent).toContain('<script>alert(1)</script>')
})

test('a link that is withdrawn or ended says so, with no trace of the text', async () => {
  fakeFetch({ [`GET ${PATH}`]: { status: 404, body: { error: 'x', code: 'publication_not_found' } } })
  const { container } = render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { level: 1, name: 'This page isn’t available' })).toBeTruthy()
  expect(screen.getByText('This link doesn’t exist or has been withdrawn.')).toBeTruthy()
  expect(container.querySelector('article')).toBeNull()
})

test('a page restored from the back-forward cache asks the server again and shows its new answer, not the old text', async () => {
  let withdrawn = false
  fakeFetch({
    [`GET ${PATH}`]: () =>
      withdrawn ? { status: 404, body: { code: 'publication_not_found' } } : page('Old secret text'),
  })
  render(<PublicPageScreen token="token-one" />)
  await screen.findByText('Old secret text')
  withdrawn = true
  act(() => {
    window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: true }))
  })
  await waitFor(() => expect(screen.queryByText('Old secret text')).toBeNull())
  expect(await screen.findByRole('heading', { level: 1, name: 'This page isn’t available' })).toBeTruthy()
  expect(fetch).toHaveBeenCalledTimes(2)
})

test('a pageshow that is not from the cache asks nothing', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('Text') })
  render(<PublicPageScreen token="token-one" />)
  await screen.findByText('Text')
  act(() => {
    window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: false }))
  })
  expect(fetch).toHaveBeenCalledTimes(1)
})

test('too many reads and a failed load can be tried again', async () => {
  let n = 0
  fakeFetch({
    [`GET ${PATH}`]: () => {
      n += 1
      return n === 1 ? { status: 429, body: { code: 'publication_rate_limited' } } : page('Back')
    },
  })
  render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByText('Too many requests. Try again in a moment.')).toBeTruthy()
  act(() => screen.getByRole('button', { name: 'Try again' }).click())
  expect(await screen.findByText('Back')).toBeTruthy()
})

test('an answer of an older request never replaces a newer one', async () => {
  const held: (() => void)[] = []
  let n = 0
  fakeFetch({
    [`GET ${PATH}`]: () => {
      n += 1
      const mine = n
      return new Promise((resolve) => {
        held.push(() => resolve(page(mine === 1 ? 'First answer' : 'Second answer')))
      })
    },
  })
  render(<PublicPageScreen token="token-one" />)
  await waitFor(() => expect(held).toHaveLength(1))
  act(() => {
    window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: true }))
  })
  await waitFor(() => expect(held).toHaveLength(2))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('The page didn’t load')).toBeNull()
  expect(screen.getByRole('status')).toBeTruthy()
  held[1]()
  await screen.findByText('Second answer')
  held[0]()
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('First answer')).toBeNull()
  expect(screen.getByText('Second answer')).toBeTruthy()
})

test('workspace pages ask the reader to sign in and retry', async () => {
  fakeFetch({ [`GET ${PATH}`]: { status: 401, body: { code: 'publication_login_required' } } })
  render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { name: 'Sign in to read this page' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Sign in' }).getAttribute('href')).toBe('/')
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
})

test('a password link asks for a password and opens after unlock', async () => {
  let unlocked = false
  fakeFetch({
    [`GET ${PATH}`]: () =>
      unlocked ? page('Protected text') : { status: 401, body: { code: 'publication_password_required' } },
    [`POST ${PATH}/unlock`]: () => {
      unlocked = true
      return { status: 204 }
    },
  })
  render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { level: 1, name: 'This page is protected' })).toBeTruthy()
  const input = screen.getByLabelText('Password') as HTMLInputElement
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'correct horse')
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  act(() => screen.getByRole('button', { name: 'Unlock' }).click())
  expect(await screen.findByText('Protected text')).toBeTruthy()
})

test('a document that starts with a heading shows it once, as the page title', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('# Launch plan\n\nThe plan.\n\n## Steps\n\nGo.', 'Launch plan') })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await screen.findByText('The plan.')
  expect(screen.getAllByRole('heading', { level: 1 }).map((h) => h.textContent)).toEqual(['Launch plan'])
  expect(screen.getAllByText('Launch plan')).toHaveLength(1)
  expect(screen.getByRole('heading', { level: 2, name: 'Steps' })).toBeTruthy()
  expect(container.textContent).toContain('Updated')
})

test('a document with no leading heading is titled by the publication, with all its text', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('Intro first.\n\n# Later heading\n\nBody.', 'Named by the publisher') })
  render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { level: 1, name: 'Named by the publisher' })).toBeTruthy()
  expect(screen.getByText('Intro first.')).toBeTruthy()
  expect(screen.getByRole('heading', { level: 2, name: 'Later heading' })).toBeTruthy()
})

test('a leading heading may come after blank lines, and its styling is kept', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('\n\n# The **big** plan\n\nText.', 'Other') })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await screen.findByText('Text.')
  expect(container.querySelector('h1 strong')?.textContent).toBe('big')
  expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
  await waitFor(() => expect(document.title).toBe('Other'))
})

test('a setext opening heading is the title once, and a later heading stays in the body', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('Launch plan\n===========\n\nThe plan.\n\n# Steps\n\nGo.', 'Other') })
  render(<PublicPageScreen token="token-one" />)
  await screen.findByText('The plan.')
  expect(screen.getAllByRole('heading', { level: 1 }).map((h) => h.textContent)).toEqual(['Launch plan'])
  expect(screen.getAllByText('Launch plan')).toHaveLength(1)
  expect(screen.getByRole('heading', { level: 2, name: 'Steps' })).toBeTruthy()
  expect(screen.queryByText(/=====/)).toBeNull()
})

test('a setext opening heading alone is the title, with nothing of it left in the body', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('Launch plan\n-----------\n\nThe plan.', 'Other') })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await screen.findByText('The plan.')
  expect(screen.getAllByRole('heading', { level: 1 }).map((h) => h.textContent)).toEqual(['Launch plan'])
  expect(screen.getAllByText('Launch plan')).toHaveLength(1)
  expect(container.querySelector('hr')).toBeNull()
})

test('a bundled image in the opening heading is drawn in the page title', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: {
        kind: 'document',
        title: 'Plan',
        content: '# ![logo](logo.png) Plan\n\nText.',
        updated_at: '2026-11-29T10:00:00Z',
        files: [{ name: 'logo.png', type: 'image/png', data: 'iVBORw0KGgo=' }],
      },
    },
  })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await screen.findByText('Text.')
  expect(container.querySelector('h1 img')?.getAttribute('src')).toBe('data:image/png;base64,iVBORw0KGgo=')
})

test('the password page names what it is without the creation rule, and says a wrong password', async () => {
  fakeFetch({
    [`GET ${PATH}`]: { status: 401, body: { code: 'publication_password_required' } },
    [`POST ${PATH}/unlock`]: { status: 401, body: { code: 'publication_password_required' } },
  })
  const { container } = render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { level: 1, name: 'This page is protected' })).toBeTruthy()
  expect(container.textContent).not.toContain('8')
  expect(container.textContent).not.toContain('characters')
  const input = screen.getByLabelText('Password') as HTMLInputElement
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set?.call(input, 'wrong words')
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
  act(() => screen.getByRole('button', { name: 'Unlock' }).click())
  expect(await screen.findByText('That password did not work.')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Unlock' })).toBeTruthy()
})

test('after a promoted heading, no other heading is a page title and none skips a level', async () => {
  fakeFetch({ [`GET ${PATH}`]: page('## Overview\n\nOne.\n\n### Detail\n\nTwo.\n\n# Odd\n\nThree.', 'Named') })
  render(<PublicPageScreen token="token-one" />)
  await screen.findByText('Three.')
  expect(screen.getAllByRole('heading', { level: 1 }).map((h) => h.textContent)).toEqual(['Overview'])
  expect(screen.getByRole('heading', { level: 2, name: 'Detail' })).toBeTruthy()
  expect(screen.getByRole('heading', { level: 2, name: 'Odd' })).toBeTruthy()
})

test('a site runs only in a script-only opaque frame without the link or referrer', async () => {
  fakeFetch({
    [`GET ${PATH}`]: {
      body: {
        ...page('').body,
        format: 'site',
        files: [{ name: 'index.html', type: 'text/html', data: btoa('<script>parent.invalid=true</script>') }],
      },
    },
  })
  const { container } = render(<PublicPageScreen token="token-one" />)
  const frame = await screen.findByTitle('Plan')
  expect(frame.getAttribute('sandbox')).toBe('allow-scripts')
  expect(frame.getAttribute('referrerpolicy')).toBe('no-referrer')
  expect(frame.getAttribute('src')).toMatch(/^data:text\/html/)
  expect(frame.getAttribute('src')).not.toContain('token-one')
  expect(container.querySelector('script')).toBeNull()
})

test('a public conversation requests no credentials and renders only inert snapshot text', async () => {
  const text = '![image](https://example.com/track) <b>hello</b>'
  fakeFetch({
    'GET /api/public/p/chat.test': {
      body: {
        kind: 'conversation',
        title: 'private title',
        content: 'private body',
        updated_at: '2026-11-29T10:00:00Z',
        messages: [
          { role: 'user', text },
          { role: 'assistant', text: 'final answer' },
        ],
      },
    },
  })
  const { container } = render(<PublicPageScreen token="chat.test" />)
  await screen.findByRole('heading', { name: 'Shared conversation' })
  expect(screen.getByText(text)).toBeTruthy()
  expect(screen.getByText('final answer')).toBeTruthy()
  expect(container.querySelector('article img,article a,article b')).toBeNull()
  expect(container.textContent).not.toContain('private')
  const init = vi.mocked(fetch).mock.calls[0][1]
  expect(init?.credentials).toBe('omit')
  expect(init?.cache).toBe('no-store')
  expect(init?.referrerPolicy).toBe('no-referrer')
})
