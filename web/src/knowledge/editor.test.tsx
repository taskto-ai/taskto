// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { openSearchPanel } from '@codemirror/search'
import { EditorView } from '@codemirror/view'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { Editor } from '@tiptap/core'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { SYNTAX_COLORS } from '../ui/syntax'
import { CodeEditor } from './CodeEditor'
import { Content } from './Content'
import { canVisualEdit, docText, encodeTextBase64, lineEnding, localImageSrc } from './docs'
import { KnowledgePage } from './KnowledgePage'
import { sameMarkdown } from './sameMarkdown'
import { markdownDestination, VisualEditor } from './VisualEditor'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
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
      onUnsupported={() => {}}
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

const source = (path: string) => readFileSync(join(process.cwd(), path), 'utf8')

const SPACES = {
  body: {
    spaces: [
      { id: 3, workspace_id: 1, kind: 'shared', name: 'Team', archived_at: null, role: 'editor', access: 'write' },
    ],
  },
}

function wideEditor() {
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
}

async function openEditor(path: string, routes: Parameters<typeof fakeFetch>[0], size = 20) {
  const calls = fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': SPACES,
    [`GET ${S}/docs`]: { body: { docs: [{ path, version: V1, size, versioned: true }] } },
    ...routes,
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: new RegExp(`^${path.replace('.', '\\.')}`) }))
  const article = await screen.findByRole('article', { name: path })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  return { calls, article }
}

test('documents the visual editor would rewrite are left to the source editor', () => {
  expect(canVisualEdit('~~~md\n```js\nlet a\n```\n~~~\n\ntext')).toBe(false)
  expect(canVisualEdit('````md\n```js\nlet a\n```\n````')).toBe(false)
  expect(canVisualEdit('[![logo](logo.png)](https://example.com)')).toBe(false)
  expect(canVisualEdit('\uFEFF# Plan')).toBe(false)
  expect(canVisualEdit('# Plan\r\n\r\ntext')).toBe(false)
  expect(canVisualEdit('~~~\nplain\n~~~')).toBe(true)
})

test('line endings are told apart so only a uniform file reaches the code editor', () => {
  expect(lineEnding('a\nb\n')).toBe('lf')
  expect(lineEnding('a\r\nb\r\n')).toBe('crlf')
  expect(lineEnding('a\r\nb\n')).toBe('mixed')
  expect(lineEnding('a\rb')).toBe('mixed')
})

test('a byte order mark survives decoding', () => {
  const bytes = new Uint8Array([0xef, 0xbb, 0xbf, 0x61])
  expect(docText({ content_base64: btoa(String.fromCharCode(...bytes)) })).toBe('\uFEFFa')
})

test('loading a revision with front matter leaves the visual editor', async () => {
  wideEditor()
  const gets: string[] = []
  const front = '---\ntitle: Plan\n---\n\n# Plan\n'
  const { article } = await openEditor('plan.md', {
    [`GET ${S}/docs/plan.md`]: () => {
      gets.push('get')
      return {
        body: {
          path: 'plan.md',
          version: gets.length === 1 ? V1 : V2,
          size: 20,
          versioned: true,
          content: gets.length === 1 ? '# Plan\n' : front,
        },
      }
    },
    [`PUT ${S}/docs/plan.md`]: { status: 409, body: { error: 'changed', code: 'doc_conflict' } },
  })
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  fireEvent.click(await within(article).findByRole('button', { name: 'Load their version' }))
  const source = await within(article).findByLabelText('Text', { selector: 'textarea' })
  expect((source as HTMLTextAreaElement).value).toBe(front)
  expect(within(article).queryByRole('radio', { name: 'Visual' })).toBeNull()
})

test('the visual editor does not request images the space refuses', async () => {
  render(
    <VisualEditor
      value={'![Remote](https://example.com/a.png)\n\n![Local](images/a.png)\n'}
      onChange={() => {}}
      label="Text"
      resolveImage={(src) => (src.startsWith('images/') ? `/files/${src}` : null)}
      onUploadImage={async () => null}
      onUnsupported={() => {}}
    />,
  )
  expect(await screen.findByRole('img', { name: 'Local' })).toBeTruthy()
  expect(document.querySelector('img[src*="example.com"]')).toBeNull()
  expect(screen.getByRole('img', { name: 'Remote' }).tagName).toBe('SPAN')
})

test('saving and switching views wait for an image upload to finish', async () => {
  wideEditor()
  let finish: () => void = () => {}
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  const { calls, article } = await openEditor('plan.md', {
    [`GET ${S}/docs/plan.md`]: {
      body: { path: 'plan.md', version: V1, size: 20, versioned: true, content: '# Plan\n' },
    },
    [`PUT ${S}/docs/shot.png`]: async () => {
      await pending
      return { body: { commit: 'c3', doc: { path: 'shot.png', version: V2, size: 3, versioned: true } } }
    },
    [`PUT ${S}/docs/plan.md`]: { body: { commit: 'c4', doc: { path: 'plan.md', version: V2, size: 20 } } },
  })
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  const input = article.querySelector<HTMLInputElement>('input[type="file"]')
  fireEvent.change(input as HTMLInputElement, {
    target: { files: [new File([new Uint8Array([1, 2, 3])], 'shot.png', { type: 'image/png' })] },
  })
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/shot.png'))).toBe(true))
  const save = within(article).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  expect(within(article).getByText('An image is still uploading.').querySelector('.ui-spinner')).toBeTruthy()
  expect((within(article).getByRole('radio', { name: 'Write' }) as HTMLInputElement).disabled).toBe(true)
  await act(async () => finish())
  await waitFor(() =>
    expect((within(article).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false),
  )
  expect(calls.some((c) => c.method === 'PUT' && c.path.endsWith('/plan.md'))).toBe(false)
})

test('a code file is saved against the version of the text the editor loaded', async () => {
  const path = 'config.json'
  const text = '{}\n'
  const { calls, article } = await openEditor(
    path,
    {
      [`GET ${S}/docs/${path}?metadata=true`]: { body: { path, version: V1, size: 3, versioned: true } },
      [`GET ${S}/docs/${path}`]: {
        body: { path, version: V2, size: 3, versioned: true, content_base64: encodeTextBase64(text) },
      },
      [`PUT ${S}/docs/${path}`]: { body: { commit: 'c2', doc: { path, version: V2, size: 3, versioned: true } } },
    },
    3,
  )
  await within(article).findByRole('textbox', { name: 'Text' })
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toMatchObject({ base_version: V2 })
})

test('a code file keeps its byte order mark and CRLF line endings through an edit', async () => {
  const path = 'notes.txt'
  const original = '\uFEFFone\r\ntwo\r\n'
  const { calls, article } = await openEditor(
    path,
    {
      [`GET ${S}/docs/${path}?metadata=true`]: { body: { path, version: V1, size: 12, versioned: true } },
      [`GET ${S}/docs/${path}`]: {
        body: { path, version: V1, size: 12, versioned: true, content_base64: encodeTextBase64(original) },
      },
      [`PUT ${S}/docs/${path}`]: { body: { commit: 'c2', doc: { path, version: V2, size: 12, versioned: true } } },
    },
    12,
  )
  await within(article).findByRole('textbox', { name: 'Text' })
  const view = EditorView.findFromDOM(article.querySelector('.cm-editor') as HTMLElement)
  expect(view).toBeTruthy()
  await act(async () => view?.dispatch({ changes: { from: view.state.doc.length, insert: 'three' } }))
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const body = calls.find((c) => c.method === 'PUT')?.body as { content_base64: string } | undefined
  expect(docText({ content_base64: body?.content_base64 })).toBe('\uFEFFone\r\ntwo\r\nthree')
})

test('text with LF line breaks pasted into a CRLF file is saved with CRLF', async () => {
  const path = 'notes.txt'
  const original = 'one\r\ntwo\r\n'
  const { calls, article } = await openEditor(
    path,
    {
      [`GET ${S}/docs/${path}?metadata=true`]: { body: { path, version: V1, size: 10, versioned: true } },
      [`GET ${S}/docs/${path}`]: {
        body: { path, version: V1, size: 10, versioned: true, content_base64: encodeTextBase64(original) },
      },
      [`PUT ${S}/docs/${path}`]: { body: { commit: 'c2', doc: { path, version: V2, size: 10, versioned: true } } },
    },
    10,
  )
  await within(article).findByRole('textbox', { name: 'Text' })
  const view = EditorView.findFromDOM(article.querySelector('.cm-editor') as HTMLElement)
  expect(view).toBeTruthy()
  await act(async () => view?.dispatch({ changes: { from: view.state.doc.length, insert: 'three\nfour\n' } }))
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const body = calls.find((c) => c.method === 'PUT')?.body as { content_base64: string } | undefined
  const saved = docText({ content_base64: body?.content_base64 })
  expect(saved).toBe('one\r\ntwo\r\nthree\r\nfour\r\n')
  expect(lineEnding(saved ?? '')).toBe('crlf')
})

test('a code file with mixed line endings is not opened in the editor', async () => {
  const path = 'mixed.txt'
  const { article } = await openEditor(
    path,
    {
      [`GET ${S}/docs/${path}?metadata=true`]: { body: { path, version: V1, size: 8, versioned: true } },
      [`GET ${S}/docs/${path}`]: {
        body: { path, version: V1, size: 8, versioned: true, content_base64: encodeTextBase64('a\r\nb\n') },
      },
    },
    8,
  )
  expect(await within(article).findByText(/can’t be edited here/)).toBeTruthy()
  expect(within(article).queryByRole('textbox', { name: 'Text' })).toBeNull()
})

test('the code editor search panel speaks the interface language', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<CodeEditor value="alpha" onChange={() => {}} label="Texto" filename="a.txt" />)
  const view = EditorView.findFromDOM(document.querySelector('.cm-editor') as HTMLElement)
  expect(view).toBeTruthy()
  await act(async () => {
    if (view) openSearchPanel(view)
  })
  expect(await screen.findByLabelText('Localizar')).toBeTruthy()
  expect(screen.getByLabelText('fechar')).toBeTruthy()
  expect(screen.getByText('diferenciar maiúsculas')).toBeTruthy()
  expect(screen.queryByText('match case')).toBeNull()
})

test('the editors load on demand and the visual surface keeps a focus ring', () => {
  const editor = source('src/knowledge/Editor.tsx')
  expect(editor).not.toMatch(/^import .* from '\.\/(VisualEditor|CodeEditor)'/m)
  expect(editor).toMatch(/lazy\(\(\) => import\('\.\/VisualEditor'\)/)
  expect(editor).toMatch(/lazy\(\(\) => import\('\.\/CodeEditor'\)/)
})

test('each editing field has one edge, and its focus ring is drawn over that edge', () => {
  for (const [file, field] of [
    ['VisualEditor.css', '.kb-visual-content:has(.ProseMirror:focus)'],
    ['CodeEditor.css', '.kb-code-editor .cm-editor.cm-focused'],
    ['knowledge.css', '.kb-editor-text:focus-visible'],
  ]) {
    const css = source(`src/knowledge/${file}`)
    const rule = css.slice(css.indexOf(`${field} {`)).split('}')[0]
    expect(rule, field).toContain('outline-offset: calc(-1 * var(--line-focus));')
    if (file !== 'knowledge.css') expect(rule, field).toContain('outline: var(--line-focus) solid var(--color-focus);')
  }
})

async function visual(value: string) {
  const onChange = vi.fn()
  render(
    <VisualEditor
      value={value}
      onChange={onChange}
      label="Text"
      resolveImage={() => null}
      onUploadImage={async () => null}
      onUnsupported={() => {}}
    />,
  )
  const surface = await screen.findByRole('textbox', { name: 'Text' })
  const editor = (surface as unknown as { editor: Editor }).editor
  return { onChange, editor, toolbar: screen.getByRole('toolbar', { name: 'Formatting' }) }
}

const pressed = (toolbar: HTMLElement) =>
  within(toolbar)
    .getAllByRole('button')
    .filter((b) => b.getAttribute('aria-pressed') === 'true')
    .map((b) => b.getAttribute('aria-label'))

test('the visual toolbar draws one icon per tool, all of one size, and no letters', async () => {
  const { toolbar } = await visual('# Plan\n')
  const buttons = within(toolbar).getAllByRole('button')
  expect(buttons.map((b) => b.getAttribute('aria-label'))).toEqual([
    'Bold',
    'Italic',
    'Heading',
    'Bulleted list',
    'Checklist',
    'Quote',
    'Code block',
    'Insert table',
    'Link',
    'Insert image',
  ])
  expect(buttons.map((b) => b.textContent).join('')).toBe('')
  const icons = buttons.map((b) => b.querySelector('svg.ui-icon'))
  expect(
    new Set(icons.map((icon) => `${icon?.getAttribute('width')} ${icon?.getAttribute('stroke-width')}`)).size,
  ).toBe(1)
  expect(new Set(icons.map((icon) => icon?.querySelector('path')?.getAttribute('d'))).size).toBe(buttons.length)
})

test('the visual toolbar presses what is on at the caret', async () => {
  const { editor, toolbar } = await visual('# Plan\n\nSome **bold** text.\n\n- one\n\n> said\n')
  const at = (text: string) => {
    let found = 0
    editor.state.doc.descendants((node, pos) => {
      if (node.isText && node.text?.includes(text)) found = pos + 1
    })
    act(() => void editor.commands.setTextSelection(found))
  }
  at('Plan')
  expect(pressed(toolbar)).toEqual(['Heading'])
  at('bold')
  expect(pressed(toolbar)).toEqual(['Bold'])
  at('one')
  expect(pressed(toolbar)).toEqual(['Bulleted list'])
  at('said')
  expect(pressed(toolbar)).toEqual(['Quote'])
  expect(within(toolbar).getByRole('button', { name: 'Insert table' }).hasAttribute('aria-pressed')).toBe(false)
})

test('a pressed Heading turns a heading of any level back into text', async () => {
  const { editor, toolbar, onChange } = await visual('# Plan\n')
  act(() => void editor.commands.setTextSelection(2))
  fireEvent.click(within(toolbar).getByRole('button', { name: 'Heading' }))
  expect(onChange).toHaveBeenLastCalledWith('Plan\n')
  fireEvent.click(within(toolbar).getByRole('button', { name: 'Heading' }))
  expect(onChange).toHaveBeenLastCalledWith('## Plan\n')
})

const SENTENCE = 'Read the [guide](https://example.com/a "Guide") before **Monday** and `run` it.\n'

async function linking(value: string, select: (at: (text: string) => number) => number | { from: number; to: number }) {
  const opened = await visual(value)
  const { editor, toolbar } = opened
  const at = (text: string) => {
    let found = -1
    editor.state.doc.descendants((node, pos) => {
      const index = node.isText ? (node.text ?? '').indexOf(text) : -1
      if (index >= 0 && found < 0) found = pos + index
    })
    return found
  }
  act(() => void editor.commands.setTextSelection(select(at)))
  const tool = within(toolbar).getByRole('button', { name: 'Link' })
  act(() => tool.click())
  const box = () => screen.queryByRole('dialog', { hidden: true })
  const field = (name: string) =>
    within(box() as HTMLElement).getByRole('textbox', { name, hidden: true }) as HTMLInputElement
  const press = (name: string) =>
    fireEvent.click(within(box() as HTMLElement).getByRole('button', { name, hidden: true }))
  const enter = (address: string) => {
    fireEvent.change(field('Address'), { target: { value: address } })
    fireEvent.keyDown(field('Address'), { key: 'Enter' })
  }
  return { ...opened, tool, box, field, press, enter }
}

const word = (text: string) => (at: (text: string) => number) => ({ from: at(text), to: at(text) + text.length })

test('the link box links the selected text, and gives the selection back', async () => {
  const { editor, onChange, tool, box, field, enter } = await linking(SENTENCE, word('before'))
  const { from, to } = editor.state.selection
  expect(box()?.getAttribute('aria-label')).toBe('Add link')
  expect(tool.getAttribute('aria-expanded')).toBe('true')
  expect(document.activeElement).toBe(field('Address'))
  expect(document.querySelector('.kb-visual-link-target')?.textContent).toBe('before')
  expect(within(box() as HTMLElement).queryByRole('textbox', { name: 'Text', hidden: true })).toBeNull()
  enter(' https://example.com/b ')
  expect(onChange).toHaveBeenLastCalledWith(SENTENCE.replace('before', '[before](https://example.com/b)'))
  expect(box()).toBeNull()
  expect(document.querySelector('.kb-visual-link-target')).toBeNull()
  expect([editor.state.selection.from, editor.state.selection.to]).toEqual([from, to])
  expect(document.activeElement).toBe(editor.view.dom)
})

test('with nothing selected the link box asks for the text, and typing goes on outside the link', async () => {
  const { editor, onChange, field, enter } = await linking('Go to \n\nMonday\n', (at) => at('Monday'))
  fireEvent.change(field('Text'), { target: { value: 'the plan' } })
  enter('notes/plan.md')
  act(() => void editor.view.dispatch(editor.state.tr.insertText(' on ')))
  expect(onChange).toHaveBeenLastCalledWith('Go to \n\n[the plan](notes/plan.md) on Monday\n')
})

test('a link with no text shows its address, and keeps the type around it', async () => {
  const { onChange, enter } = await linking('**Monday**\n', (at) => at('Monday') + 3)
  enter('https://example.com')
  expect(onChange).toHaveBeenLastCalledWith('**Mon[https://example.com](https://example.com)day**\n')
})

test('the link box edits the whole link at the caret and keeps its title', async () => {
  const { editor, onChange, box, field, enter } = await linking(SENTENCE, (at) => at('guide') + 2)
  const caret = editor.state.selection.from
  expect(box()?.getAttribute('aria-label')).toBe('Edit link')
  expect(field('Address').value).toBe('https://example.com/a')
  enter('https://example.com/c')
  expect(onChange).toHaveBeenLastCalledWith(SENTENCE.replace('/a', '/c'))
  expect(editor.state.selection.empty && editor.state.selection.from).toBe(caret)
})

test('the link box removes a link and leaves its text', async () => {
  const { onChange, box, press } = await linking(SENTENCE, (at) => at('guide') + 2)
  press('Remove link')
  expect(onChange).toHaveBeenLastCalledWith(SENTENCE.replace('[guide](https://example.com/a "Guide")', 'guide'))
  expect(box()).toBeNull()
})

test.each([
  ['javascript:alert(1)', /can’t be used/],
  ['JaVa\tScRiPt:alert(1)', /can’t be used/],
  ['data:text/html,hi', /can’t be used/],
  ['vbscript:x', /can’t be used/],
  ['https://', /can’t be used/],
  ['   ', /Enter the link’s address/],
])('the link box refuses %j, selected text or not, and says why at the field', async (address, why) => {
  for (const select of [word('before'), (at: (text: string) => number) => at('before')]) {
    const { onChange, box, field, enter } = await linking(SENTENCE, select)
    enter(address)
    expect(box()).not.toBeNull()
    expect(field('Address').getAttribute('aria-invalid')).toBe('true')
    const said = field('Address').getAttribute('aria-describedby') ?? ''
    expect(document.getElementById(said)?.textContent).toMatch(why)
    expect(onChange).not.toHaveBeenCalled()
    fireEvent.change(field('Address'), { target: { value: 'h' } })
    expect(field('Address').getAttribute('aria-invalid')).toBeNull()
    cleanup()
  }
})

test('Escape and a second press of Link close the box, change nothing and give the caret back', async () => {
  const { editor, onChange, tool, box, field } = await linking(SENTENCE, word('before'))
  const { from, to } = editor.state.selection
  const closed = () => {
    expect(box()).toBeNull()
    expect(document.activeElement).toBe(editor.view.dom)
    expect([editor.state.selection.from, editor.state.selection.to]).toEqual([from, to])
  }
  fireEvent.change(field('Address'), { target: { value: 'https://example.com/b' } })
  fireEvent.keyDown(field('Address'), { key: 'Escape' })
  closed()
  fireEvent.click(tool)
  expect(field('Address').value).toBe('')
  fireEvent.click(tool)
  closed()
  fireEvent.click(tool)
  fireEvent.pointerDown(document.body)
  expect(box()).toBeNull()
  expect(onChange).not.toHaveBeenCalled()
})

test('Tab stays in the link box, and Enter while composing does not save', async () => {
  const { onChange, box, field } = await linking(SENTENCE, word('before'))
  const save = within(box() as HTMLElement).getByRole('button', { name: 'Save', hidden: true })
  fireEvent.keyDown(field('Address'), { key: 'Tab', shiftKey: true })
  expect(document.activeElement).toBe(save)
  fireEvent.keyDown(save, { key: 'Tab' })
  expect(document.activeElement).toBe(field('Address'))
  fireEvent.change(field('Address'), { target: { value: 'https://example.com/b' } })
  fireEvent.keyDown(field('Address'), { key: 'Enter', isComposing: true })
  expect(onChange).not.toHaveBeenCalled()
})

test('Link is off where the text can’t hold one', async () => {
  const { tool, box } = await linking('```\nlet a\n```\n', (at) => at('let'))
  expect(tool.getAttribute('aria-disabled')).toBe('true')
  expect(box()).toBeNull()
})

test('the toolbar is one tab stop, and the arrows move in it in the reading direction', async () => {
  const { toolbar } = await visual('Plan\n')
  const stops = () =>
    within(toolbar)
      .getAllByRole('button')
      .filter((b) => b.tabIndex === 0)
      .map((b) => b.getAttribute('aria-label'))
  expect(stops()).toEqual(['Bold'])
  const press = (key: string) => act(() => void fireEvent.keyDown(document.activeElement as Element, { key }))
  act(() => within(toolbar).getByRole('button', { name: 'Bold' }).focus())
  press('ArrowRight')
  expect(stops()).toEqual(['Italic'])
  press('End')
  expect(stops()).toEqual(['Insert image'])
  press('ArrowRight')
  expect(stops()).toEqual(['Bold'])
  toolbar.style.direction = 'rtl'
  press('ArrowLeft')
  expect(stops()).toEqual(['Italic'])
  expect(document.activeElement?.getAttribute('aria-label')).toBe('Italic')
})

function channels(color: string): [number, number, number, number] {
  const hex = /^#([0-9a-f]{6})$/i.exec(color)
  if (hex) {
    const n = Number.parseInt(hex[1], 16)
    return [(n >> 16) & 255, (n >> 8) & 255, n & 255, 1]
  }
  const rgba = /^rgba\((\d+), (\d+), (\d+), ([\d.]+)\)$/.exec(color)
  if (!rgba) throw new Error(color)
  return [Number(rgba[1]), Number(rgba[2]), Number(rgba[3]), Number(rgba[4])]
}

function luminance([r, g, b]: number[]) {
  const [lr, lg, lb] = [r, g, b].map((v) => {
    const c = v / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * lr + 0.7152 * lg + 0.0722 * lb
}

function contrast(a: number[], b: number[]) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

test('syntax colors reach 4.5:1 on the editor surface and its active line in every theme and scheme', () => {
  for (const theme of ['mint', 'harbor']) {
    const css = source(`src/ui/themes/${theme}.css`)
    const token = (name: string, scheme: 0 | 1) => {
      const found = new RegExp(`${name}: light-dark\\((.+?)\\);`).exec(css)
      if (!found) throw new Error(name)
      const parts = found[1].split(/,\s*(?![^(]*\))/)
      return channels(parts[scheme].trim())
    }
    for (const scheme of [0, 1] as const) {
      const surface = token('--color-surface', scheme)
      const selected = token('--color-selected', scheme)
      const alpha = selected[3]
      const active = [0, 1, 2].map((i) => Math.round(selected[i] * alpha + surface[i] * (1 - alpha)))
      for (const name of Object.values(SYNTAX_COLORS)) {
        const text = token(name, scheme)
        expect(contrast(text, surface), `${theme} ${scheme} ${name} on surface`).toBeGreaterThanOrEqual(4.5)
        expect(contrast(text, active), `${theme} ${scheme} ${name} on active line`).toBeGreaterThanOrEqual(4.5)
      }
    }
  }
})

const proseMirror = (article: HTMLElement) =>
  (article.querySelector('.kb-visual-content .ProseMirror') as unknown as { editor: Editor } | null)?.editor

test('a visual edit of one paragraph leaves the rest of the Markdown byte for byte', async () => {
  wideEditor()
  const original = [
    '# Plan',
    '',
    'See [Plan](<./Q4 plan.md>) and [notes](notes.md).',
    '',
    '![Shot](<images/a b.png>)',
    '',
    '- [x] Done',
    '- [ ] Todo',
    '',
    '> Quoted *text*.',
    '',
    'Last paragraph.',
    '',
  ].join('\n')
  const { calls, article } = await openEditor('plan.md', {
    [`GET ${S}/docs/plan.md`]: {
      body: { path: 'plan.md', version: V1, size: 20, versioned: true, content: original },
    },
    [`PUT ${S}/docs/plan.md`]: { body: { commit: 'c2', doc: { path: 'plan.md', version: V2, size: 20 } } },
  })
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  const editor = proseMirror(article)
  expect(editor).toBeTruthy()
  await act(async () => {
    editor?.chain().focus('end').insertContent(' Edited').run()
  })
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const body = calls.find((c) => c.method === 'PUT')?.body as { content: string } | undefined
  expect(body?.content).toBe(original.replace('Last paragraph.', 'Last paragraph. Edited'))
})

test('Markdown the visual editor would rewrite opens as text and stays unchanged', async () => {
  wideEditor()
  const original = '# Plan\n\n> ```\n> ```\n> inner\n> ```\n\n* starred item\n'
  const { article } = await openEditor('plan.md', {
    [`GET ${S}/docs/plan.md`]: {
      body: { path: 'plan.md', version: V1, size: 20, versioned: true, content: original },
    },
  })
  const source = await within(article).findByLabelText('Text', { selector: 'textarea' })
  expect((source as HTMLTextAreaElement).value).toBe(original)
  expect(within(article).queryByRole('radio', { name: 'Visual' })).toBeNull()
  expect(within(article).getByText(/can’t keep exactly/)).toBeTruthy()
  expect(article.querySelector('.ProseMirror')).toBeNull()
})

const RESPELLED = [
  '# Plan',
  '',
  '* one',
  '* two',
  '',
  '_Quiet_ and __loud__.',
  '',
  '|a|b|',
  '|-|-|',
  '|1|2|',
  '',
  'Last.',
  '',
].join('\n')

const openRespelled = (puts = false) =>
  openEditor('plan.md', {
    [`GET ${S}/docs/plan.md`]: {
      body: { path: 'plan.md', version: V1, size: 20, versioned: true, content: RESPELLED },
    },
    ...(puts
      ? { [`PUT ${S}/docs/plan.md`]: { body: { commit: 'c2', doc: { path: 'plan.md', version: V2, size: 20 } } } }
      : {}),
  })

test('Markdown the visual editor would only respell opens visually and stays byte for byte until edited', async () => {
  wideEditor()
  const { article } = await openRespelled()
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  expect(proseMirror(article)).toBeTruthy()
  expect(within(article).queryByText(/can’t keep exactly/)).toBeNull()
  fireEvent.click(within(article).getByRole('radio', { name: 'Write' }))
  const source = await within(article).findByLabelText('Text', { selector: 'textarea' })
  expect((source as HTMLTextAreaElement).value).toBe(RESPELLED)
})

test('a visual edit respells the whole document and keeps what it means', async () => {
  wideEditor()
  const { calls, article } = await openRespelled(true)
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  await act(async () => {
    proseMirror(article)?.chain().focus('end').insertContent(' Edited').run()
  })
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const saved = (calls.find((c) => c.method === 'PUT')?.body as { content: string } | undefined)?.content ?? ''
  expect(saved).toContain('- one\n- two')
  expect(saved).toContain('*Quiet* and **loud**.')
  expect(saved).toContain('Last. Edited')
  expect(sameMarkdown(saved, RESPELLED.replace('Last.', 'Last. Edited'))).toBe(true)
})

test('link and image destinations that need angle brackets keep them', () => {
  expect(markdownDestination('./Q4 plan.md')).toBe('<./Q4 plan.md>')
  expect(markdownDestination('notes.md')).toBe('notes.md')
  expect(markdownDestination('a(b')).toBe('<a(b>')
  expect(markdownDestination('a(b)c')).toBe('a(b)c')
  expect(markdownDestination('')).toBe('<>')
})

test('the conflict actions wait for an image upload to finish', async () => {
  wideEditor()
  let finish: () => void = () => {}
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  let gets = 0
  const { calls, article } = await openEditor('plan.md', {
    [`GET ${S}/docs/plan.md`]: () => {
      gets++
      return {
        body: { path: 'plan.md', version: gets === 1 ? V1 : V2, size: 20, versioned: true, content: '# Plan\n' },
      }
    },
    [`PUT ${S}/docs/plan.md`]: { status: 409, body: { error: 'changed', code: 'doc_conflict' } },
    [`PUT ${S}/docs/shot.png`]: async () => {
      await pending
      return { body: { commit: 'c3', doc: { path: 'shot.png', version: V2, size: 3, versioned: true } } }
    },
  })
  expect(await within(article).findByRole('heading', { name: 'Plan' })).toBeTruthy()
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  const overwrite = (await within(article).findByRole('button', { name: 'Overwrite with mine' })) as HTMLButtonElement
  const theirs = within(article).getByRole('button', { name: 'Load their version' }) as HTMLButtonElement
  expect(overwrite.disabled).toBe(false)
  const input = article.querySelector<HTMLInputElement>('input[type="file"]')
  fireEvent.change(input as HTMLInputElement, {
    target: { files: [new File([new Uint8Array([1, 2, 3])], 'shot.png', { type: 'image/png' })] },
  })
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/shot.png'))).toBe(true))
  await waitFor(() => expect(overwrite.disabled).toBe(true))
  expect(theirs.disabled).toBe(true)
  const puts = calls.filter((c) => c.method === 'PUT' && c.path.endsWith('/plan.md')).length
  fireEvent.click(overwrite)
  expect(calls.filter((c) => c.method === 'PUT' && c.path.endsWith('/plan.md')).length).toBe(puts)
  await act(async () => finish())
  await waitFor(() => expect(overwrite.disabled).toBe(false))
})

test('checklist checkboxes in the visual editor are labelled in the interface language', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(
    <VisualEditor
      value={'- [ ] Comprar pão\n- [ ] \n'}
      onChange={() => {}}
      label="Texto"
      resolveImage={() => null}
      onUploadImage={async () => null}
      onUnsupported={() => {}}
    />,
  )
  expect(await screen.findByRole('checkbox', { name: 'Concluído: Comprar pão' })).toBeTruthy()
  expect(document.body.textContent).not.toMatch(/Task item checkbox/)
  expect(document.querySelector('[aria-label^="Task item"]')).toBeNull()
})

test('a saved document shows its local images, not links to them', () => {
  render(
    <Content
      url={`${S}/docs/notes/plan.md`}
      doc={{
        path: 'notes/plan.md',
        version: V1,
        size: 20,
        versioned: true,
        content: '# Plan\n\n![Shot](../images/a.png)\n',
      }}
      onLink={() => () => {}}
    />,
  )
  const img = screen.getByRole('img', { name: 'Shot' })
  expect(img.tagName).toBe('IMG')
  expect(img.getAttribute('src')).toBe(`${S}/docs/images/a.png?raw=true`)
})
