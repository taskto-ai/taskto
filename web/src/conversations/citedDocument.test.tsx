// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { type Place, PlaceContext } from '../router'
import { fakeFetch } from '../test/fakes'
import { citedDocument, citedVersionIsCurrent } from './citedDocument'
import { Message } from './Message'
import { documentToken } from './mentionSearch'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const cited = { space: 3, path: 'notes/a (b).md', version: 'v1' }
const token = documentToken(1, { space_id: 3, path: cited.path, title: '' }, 'v1')
const href = token.slice(token.indexOf('](') + 2, -1)

test('a citation link names its document and version, and a plain link does not', () => {
  expect(citedDocument(href, 1)).toEqual(cited)
  expect(citedDocument(href, 2)).toBeNull()
  expect(citedDocument('/w/1/knowledge/3%3Aa.md', 1)).toBeNull()
  expect(citedDocument('/w/1/files/3%3Aa.md?v=x', 1)).toBeNull()
  expect(citedDocument('https://other.example/w/1/knowledge/3%3Aa.md?v=x', 1)).toBeNull()
})

test('a version that changed is not current, and an unreadable document is left to open and say so', async () => {
  const url = '/api/workspaces/1/spaces/3/docs/notes/a%20(b).md?metadata=true'
  fakeFetch({ [`GET ${url}`]: { body: { path: cited.path, version: 'v2' } } })
  expect(await citedVersionIsCurrent(1, cited)).toBe(false)
  fakeFetch({ [`GET ${url}`]: { body: { path: cited.path, version: 'v1' } } })
  expect(await citedVersionIsCurrent(1, cited)).toBe(true)
  fakeFetch({ [`GET ${url}`]: { status: 404, body: { code: 'doc_not_found' } } })
  expect(await citedVersionIsCurrent(1, cited)).toBe(true)
})

function reply(version: string) {
  fakeFetch({
    'GET /api/workspaces/1/spaces/3/docs/notes/a%20(b).md?metadata=true': { body: { path: cited.path, version } },
  })
  const navigate = vi.fn()
  const place: Place = { id: 'p', path: '/w/1/conversations/7', navigate, setTitle: vi.fn() }
  render(
    <PlaceContext.Provider value={place}>
      <Message
        message={{ key: 'm', role: 'assistant', text: `see ${token}`, tools: [] }}
        workspace={1}
        apps={new Set()}
      />
    </PlaceContext.Provider>,
  )
  fireEvent.click(screen.getByRole('link', { name: /a \(b\)\.md/ }))
  return navigate
}

test('opening a citation whose document is still the cited version opens it', async () => {
  const navigate = reply('v1')
  await waitFor(() => expect(navigate).toHaveBeenCalledWith('/w/1/knowledge/3%3Anotes%2Fa%20%28b%29.md'))
})

test('opening a citation whose document was replaced does not open the replacement', async () => {
  const navigate = reply('v2')
  await new Promise((done) => setTimeout(done, 50))
  expect(navigate).not.toHaveBeenCalled()
})
