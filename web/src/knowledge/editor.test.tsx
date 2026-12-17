// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { canVisualEdit, docText, encodeTextBase64, localImageSrc } from './docs'
import { KnowledgePage } from './KnowledgePage'
import { VisualEditor } from './VisualEditor'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const S = '/api/workspaces/1/spaces/3'
const V1 = 'a'.repeat(40)
const V2 = 'b'.repeat(40)

const range = document.createRange()
if (!range.getClientRects) {
  const rect = { x: 0, y: 0, top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0, toJSON: () => ({}) }
  Range.prototype.getClientRects = () =>
    ({ length: 0, item: () => null, [Symbol.iterator]: function* () {} }) as unknown as DOMRectList
  Range.prototype.getBoundingClientRect = () => rect as DOMRect
}
if (typeof HTMLElement.prototype.scrollIntoView !== 'function') {
  HTMLElement.prototype.scrollIntoView = () => {}
}

test('the visual editor handles normal Markdown and leaves special syntax to the source editor', () => {
  expect(canVisualEdit('# Plan\n\n- [x] Done\n\n![pic](images/pic.png)')).toBe(true)
  expect(canVisualEdit('```html\n<div>example</div>\n```\n\nUse `<b>` here.')).toBe(true)
  expect(canVisualEdit('hello <b>raw</b>')).toBe(false)
  expect(canVisualEdit('---\ntitle: Plan\n---\n\n# Plan')).toBe(false)
  expect(canVisualEdit('text[^1]\n\n[^1]: note')).toBe(false)
  expect(canVisualEdit('[link][1]\n\n[1]: https://example.com')).toBe(false)
})

test('local images resolve against the document and leave the space only by URL', () => {
  expect(localImageSrc(S, 'notes/plan.md', '../images/a b.png')).toBe(`${S}/docs/images/a%20b.png?raw=true`)
  expect(localImageSrc(S, 'notes/plan.md', 'https://example.com/a.png')).toBeNull()
  expect(localImageSrc(S, 'plan.md', '../outside.png')).toBeNull()
})

test('non-Markdown text is encoded and decoded as UTF-8', () => {
  const text = '{"name":"João","emoji":"✅"}\n'
  const encoded = encodeTextBase64(text)
  expect(docText({ content_base64: encoded })).toBe(text)
  expect(docText({ content_base64: 'not-base64!' })).toBeUndefined()
})

test('the visual editor renders Markdown, resolves local images and inserts an uploaded image', async () => {
  const onChange = vi.fn()
  const upload = vi.fn(async () => 'images/new.png')
  render(
    <VisualEditor
      value={'# Plan\n\nSome **bold** text.\n\n![Old](images/old.png)\n'}
      onChange={onChange}
      label="Text"
      resolveImage={(src) => `/files/${src}`}
      onUploadImage={upload}
    />,
  )
  expect(await screen.findByRole('heading', { name: 'Plan' })).toBeTruthy()
  expect(screen.getByText('bold').tagName).toBe('STRONG')
  expect(screen.getByRole('img', { name: 'Old' }).getAttribute('src')).toBe('/files/images/old.png')

  const input = document.querySelector<HTMLInputElement>('input[type="file"]')
  expect(input).toBeTruthy()
  fireEvent.change(input as HTMLInputElement, {
    target: { files: [new File([new Uint8Array([1, 2, 3])], 'new.png', { type: 'image/png' })] },
  })
  await waitFor(() => expect(upload).toHaveBeenCalledOnce())
  await waitFor(() => expect(onChange.mock.lastCall?.[0]).toContain('![new](images/new.png)'))
  expect(screen.getByRole('img', { name: 'new' }).getAttribute('src')).toBe('/files/images/new.png')
})

test('a wide editor opens in visual mode by default and keeps the source tab', async () => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) {
        this.callback(
          [{ target, contentRect: { width: 900 } } as ResizeObserverEntry],
          this as unknown as ResizeObserver,
        )
      }
      disconnect() {}
      unobserve() {}
    },
  )
  fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          {
            id: 3,
            workspace_id: 1,
            kind: 'shared',
            name: 'Team',
            archived_at: null,
            role: 'editor',
            access: 'write',
          },
        ],
      },
    },
    [`GET ${S}/docs`]: { body: { docs: [{ path: 'plan.md', version: V1, size: 20, versioned: true }] } },
    [`GET ${S}/docs/plan.md`]: {
      body: { path: 'plan.md', version: V1, size: 20, versioned: true, content: '# Plan\n\nSome **bold** text.\n' },
    },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^plan\.md/ }))
  const article = await screen.findByRole('article', { name: 'plan.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  expect(within(article).getByRole('radio', { name: 'Visual' })).toBeTruthy()
  expect(within(article).getByRole('radio', { name: 'Write' })).toBeTruthy()
  expect(within(article).queryByLabelText('Text', { selector: 'textarea' })).toBeNull()
})

test('a UTF-8 text file opens in the code editor and saves as base64 bytes', async () => {
  const path = 'config.json'
  const text = '{"name":"João"}\n'
  const encoded = encodeTextBase64(text)
  const calls = fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          {
            id: 3,
            workspace_id: 1,
            kind: 'shared',
            name: 'Team',
            archived_at: null,
            role: 'editor',
            access: 'write',
          },
        ],
      },
    },
    [`GET ${S}/docs`]: { body: { docs: [{ path, version: V1, size: text.length, versioned: true }] } },
    [`GET ${S}/docs/${path}?metadata=true`]: {
      body: { path, version: V1, size: text.length, versioned: true },
    },
    [`GET ${S}/docs/${path}`]: {
      body: { path, version: V1, size: text.length, versioned: true, content_base64: encoded },
    },
    [`PUT ${S}/docs/${path}`]: {
      body: { commit: 'c2', doc: { path, version: V2, size: text.length, versioned: true } },
    },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^config\.json/ }))
  const article = await screen.findByRole('article', { name: path })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  const code = await within(article).findByRole('textbox', { name: 'Text' })
  expect(code.textContent).toContain('João')
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ content_base64: encoded, base_version: V1 })
})
