// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { type Place, PlaceContext } from '../router'
import { fakeFetch } from '../test/fakes'
import { Message } from './Message'
import { documentToken } from './mentionSearch'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const doc = { space_id: 3, path: 'notes/a (b).md', title: '' }

test('a citation link names the document only, never a content version', () => {
  const token = documentToken(1, doc)
  expect(token).toBe('[notes/a (b).md](/w/1/knowledge/3%3Anotes%2Fa%20%28b%29.md)')
  expect(token).not.toContain('?')
})

test.each([
  ['a link without a version', '/w/1/knowledge/3%3Anotes%2Fa%20%28b%29.md'],
  ['an older link that still carries a version', '/w/1/knowledge/3%3Anotes%2Fa%20%28b%29.md?v=0123abcd'],
])('opening %s opens the current document without reading it first', (_name, href) => {
  const calls = fakeFetch({})
  const navigate = vi.fn()
  const place: Place = { id: 'p', path: '/w/1/conversations/7', navigate, setTitle: vi.fn() }
  render(
    <PlaceContext.Provider value={place}>
      <Message
        message={{ key: 'm', role: 'assistant', text: `see [a b](${href})`, tools: [] }}
        workspace={1}
        apps={new Set()}
      />
    </PlaceContext.Provider>,
  )
  fireEvent.click(screen.getByRole('link', { name: 'a b' }))
  expect(navigate).toHaveBeenCalledWith('/w/1/knowledge/3%3Anotes%2Fa%20%28b%29.md')
  expect(calls).toEqual([])
})
