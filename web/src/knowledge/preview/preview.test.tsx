// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import JSZip from 'jszip'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { EXPECTED_USER_HEADER } from '../../api'
import { setPreferences } from '../../i18n'
import { rememberLogin } from '../../offline/pendingSignOut'
import { beginSession, endSession, resetSession } from '../../session'
import { MAX_SVG_BYTES } from '../../svg/drawableSvg'
import { fakeFetch } from '../../test/fakes'
import { Content } from '../Content'
import { isSlides, isWord, resolveDocLink } from '../docs'
import { MAX_PREVIEW_BYTES } from './bytes'
import { renderDocx } from './docx'
import { FilePreview } from './FilePreview'
import { FRAME_SANDBOX, PreviewFrame, webAddress } from './PreviewFrame'
import { StoredFilePreview } from './StoredFilePreview'

vi.mock('./docx', () => ({ renderDocx: vi.fn() }))

const rendered = vi.mocked(renderDocx)
const RAW = '/api/workspaces/1/spaces/3/docs/contract.docx?raw=true'
const FIRST = `${RAW}&version=${'a'.repeat(40)}`
const SECOND = `${RAW}&version=${'b'.repeat(40)}`

let watcher: MutationObserver | null = null

function loadSrcdocInJsdom() {
  const filled = new WeakSet<HTMLIFrameElement>()
  const fill = (frame: HTMLIFrameElement) => {
    if (filled.has(frame)) return
    filled.add(frame)
    const doc = frame.contentDocument
    const html = frame.getAttribute('srcdoc')
    if (!doc || !html) return
    doc.documentElement.innerHTML = new DOMParser().parseFromString(html, 'text/html').documentElement.innerHTML
    frame.dispatchEvent(new Event('load'))
  }
  watcher = new MutationObserver((records) => {
    for (const record of records)
      for (const node of record.addedNodes)
        for (const frame of node instanceof HTMLIFrameElement
          ? [node]
          : ((node as Element).querySelectorAll?.('iframe') ?? []))
          fill(frame)
  })
  watcher.observe(document.body, { childList: true, subtree: true })
}

beforeEach(() => {
  loadSrcdocInJsdom()
  rendered.mockReset()
  rendered.mockImplementation(async (_bytes, into) => {
    into.innerHTML = '<h1>Master agreement</h1><a id="web" href="https://example.com/terms">terms</a>'
  })
})

afterEach(() => {
  resetSession()
  watcher?.disconnect()
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function frame() {
  return screen.getByTitle('Preview of contract.docx') as HTMLIFrameElement
}

test('a Word file is fetched raw, drawn by the renderer into the frame, and the frame is named', async () => {
  const calls = fakeFetch({ [`GET ${RAW}`]: { body: {} } })
  render(<FilePreview src={RAW} name="contract.docx" size={1200} />)
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect(calls.map((c) => c.path)).toEqual([RAW])
  expect(frame().contentDocument?.querySelector('h1')?.textContent).toBe('Master agreement')
  await waitFor(() => expect(frame().hidden).toBe(false))
  expect(rendered.mock.calls[0][1]).toBe(frame().contentDocument?.body)
})

test('an old version is asked for by its commit, with a signal that ends the request', async () => {
  const at = '/api/workspaces/1/spaces/3/docs/contract.docx?at=abc123&raw=true'
  const calls = fakeFetch({ [`GET ${at}`]: { body: {} } })
  render(<FilePreview src={at} name="contract.docx" size={4} />)
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect(calls.map((c) => c.path)).toEqual([at])
  expect(calls[0].signal).toBeInstanceOf(AbortSignal)
})

test('a file over the limit shows the notice and fetches nothing', async () => {
  const calls = fakeFetch({})
  render(<FilePreview src={RAW} name="contract.docx" size={MAX_PREVIEW_BYTES + 1} />)
  expect(await screen.findByText(/This file is over 20 MB/)).toBeTruthy()
  expect(calls).toHaveLength(0)
  expect(screen.queryByTitle('Preview of contract.docx')).toBeNull()
  expect(rendered).not.toHaveBeenCalled()
})

test('a renderer error shows the failure notice, and Download stays beside it', async () => {
  rendered.mockRejectedValue(new Error('not a zip'))
  fakeFetch({ [`GET ${FIRST}`]: { body: {} } })
  const doc = { path: 'contract.docx', version: 'a'.repeat(40), size: 12, versioned: true }
  render(<Content url="/api/workspaces/1/spaces/3/docs/contract.docx" doc={doc} onLink={() => null} />)
  expect(await screen.findByText('This file can’t be previewed; download it to open it.')).toBeTruthy()
  expect(screen.queryByTitle('Preview of contract.docx')).toBeNull()
  const download = screen.getByRole('link', { name: 'Download' })
  expect(download.getAttribute('href')).toBe(RAW)
})

test('a failed fetch shows the failure notice', async () => {
  fakeFetch({})
  render(<FilePreview src={RAW} name="contract.docx" size={12} />)
  expect(await screen.findByText('This file can’t be previewed; download it to open it.')).toBeTruthy()
  expect(rendered).not.toHaveBeenCalled()
})

test('switching documents aborts the previous fetch and draws only the new one', async () => {
  const other = '/api/workspaces/1/spaces/3/docs/other.docx?raw=true'
  const calls = fakeFetch({
    [`GET ${RAW}`]: () => new Promise(() => {}),
    [`GET ${other}`]: { body: {} },
  })
  const { rerender } = render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(calls).toHaveLength(1))
  const first = calls[0].signal
  expect(first?.aborted).toBe(false)
  rerender(<FilePreview src={other} name="other.docx" size={1} />)
  await waitFor(() => expect(first?.aborted).toBe(true))
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect(calls.map((c) => c.path)).toEqual([RAW, other])
  expect(screen.getByTitle('Preview of other.docx')).toBeTruthy()
})

test('a Word file in Content is previewed above the Download link, and an archive shows file details', async () => {
  fakeFetch({ [`GET ${FIRST}`]: { body: {} } })
  const base = { version: 'a'.repeat(40), size: 12, versioned: true }
  const { rerender } = render(
    <Content
      url="/api/workspaces/1/spaces/3/docs/contract.docx"
      doc={{ ...base, path: 'contract.docx' }}
      onLink={() => null}
    />,
  )
  await waitFor(() => expect(frame()).toBeTruthy())
  expect(screen.getByRole('link', { name: 'Download' })).toBeTruthy()
  rerender(<Content url="/api/workspaces/1/spaces/3/docs/a.zip" doc={{ ...base, path: 'a.zip' }} onLink={() => null} />)
  expect(screen.queryByTitle(/Preview of/)).toBeNull()
})

test('the frame is sandboxed with allow-same-origin only and carries a policy that blocks everything else', async () => {
  const done = vi.fn()
  render(<PreviewFrame title="t" render={async () => {}} onRendered={done} onFailed={() => {}} />)
  const el = screen.getByTitle('t') as HTMLIFrameElement
  expect(el.getAttribute('sandbox')).toBe('allow-same-origin')
  expect(FRAME_SANDBOX).toBe('allow-same-origin')
  await waitFor(() => expect(done).toHaveBeenCalledOnce())
  const policy = el.contentDocument
    ?.querySelector('meta[http-equiv="Content-Security-Policy"]')
    ?.getAttribute('content')
  expect(policy).toBe("default-src 'none'; style-src 'unsafe-inline'; img-src blob: data:; font-src data:")
})

test('a click on a link inside the frame opens only web addresses, without an opener', async () => {
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  const done = vi.fn()
  render(
    <PreviewFrame
      title="t"
      render={async (body) => {
        body.innerHTML =
          '<a id="js" href="javascript:alert(1)">x</a><a id="web" href="https://example.com/a?b=1"><span id="inner">y</span></a><a id="rel" href="other.docx">z</a><a id="mail" href="mailto:a@b.c">m</a><a id="data" href="data:text/html,hi">d</a>'
      }}
      onRendered={done}
      onFailed={() => {}}
    />,
  )
  await waitFor(() => expect(done).toHaveBeenCalledOnce())
  const doc = (screen.getByTitle('t') as HTMLIFrameElement).contentDocument as Document
  for (const id of ['js', 'rel', 'mail', 'data']) {
    const event = new MouseEvent('click', { bubbles: true, cancelable: true })
    doc.getElementById(id)?.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
  }
  expect(open).not.toHaveBeenCalled()
  const event = new MouseEvent('click', { bubbles: true, cancelable: true })
  doc.getElementById('inner')?.dispatchEvent(event)
  expect(event.defaultPrevented).toBe(true)
  expect(open).toHaveBeenCalledExactlyOnceWith('https://example.com/a?b=1', '_blank', 'noopener,noreferrer')
})

test('the frame renders once and reports a renderer that throws', async () => {
  const failed = vi.fn()
  const done = vi.fn()
  const render1 = vi.fn(async () => {
    throw new Error('bad')
  })
  const { rerender } = render(<PreviewFrame title="t" render={render1} onRendered={done} onFailed={failed} />)
  await waitFor(() => expect(failed).toHaveBeenCalledOnce())
  rerender(<PreviewFrame title="t" render={render1} onRendered={done} onFailed={failed} />)
  expect(render1).toHaveBeenCalledOnce()
  expect(done).not.toHaveBeenCalled()
})

test('only http and https addresses are web addresses', () => {
  expect(webAddress('https://example.com')).toBe('https://example.com/')
  expect(webAddress('http://example.com/x')).toBe('http://example.com/x')
  for (const bad of [
    null,
    '',
    'javascript:alert(1)',
    'data:text/html,x',
    'mailto:a@b.c',
    'file:///etc/passwd',
    '#top',
    'x.docx',
  ])
    expect(webAddress(bad)).toBeNull()
  fireEvent.click(document.body)
})

function heldFetch(urls: string[]) {
  const answers = new Map<string, ((res: Response) => void)[]>()
  const requested: string[] = []
  const headers: Record<string, string>[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      requested.push(url)
      headers.push(Object.fromEntries(new Headers(init?.headers).entries()))
      if (!urls.includes(url)) return new Response('{}', { status: 404 })
      return new Promise<Response>((resolve) => answers.set(url, [...(answers.get(url) ?? []), resolve]))
    }),
  )
  const bytes = (...values: number[]) => new Response(new Uint8Array(values))
  const latest = (url: string) => answers.get(url)?.at(-1)
  return {
    requested,
    headers,
    answer: (url: string, ...values: number[]) => latest(url)?.(bytes(...values)),
    answerWith: (url: string, res: Response) => latest(url)?.(res),
  }
}

const OTHER = '/api/workspaces/1/spaces/3/docs/other.docx?raw=true'

test('a response for the document that was left is dropped even if the network ignores the abort', async () => {
  const net = heldFetch([RAW, OTHER])
  const { rerender } = render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  rerender(<FilePreview src={OTHER} name="other.docx" size={1} />)
  await waitFor(() => expect(net.requested).toEqual([RAW, OTHER]))
  await act(async () => net.answer(RAW, 1, 1, 1))
  expect(rendered).not.toHaveBeenCalled()
  expect(screen.queryByTitle(/Preview of/)).toBeNull()
  await act(async () => net.answer(OTHER, 2, 2))
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect([...new Uint8Array(rendered.mock.calls[0][0])]).toEqual([2, 2])
  expect(screen.getByTitle('Preview of other.docx')).toBeTruthy()
})

test('a response that arrives after the preview was closed draws nothing', async () => {
  const net = heldFetch([RAW])
  const { unmount } = render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  unmount()
  await act(async () => net.answer(RAW, 1))
  expect(rendered).not.toHaveBeenCalled()
  expect(document.querySelector('iframe')).toBeNull()
})

test('a file that exceeds the byte limit while streaming cancels the response', async () => {
  const net = heldFetch([RAW])
  const cancel = vi.fn()
  const body = new ReadableStream({
    start(controller) {
      controller.enqueue(new Uint8Array(MAX_PREVIEW_BYTES))
      controller.enqueue(new Uint8Array([1]))
    },
    cancel,
  })
  render(<FilePreview src={RAW} name="contract.docx" size={10} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  await act(async () => net.answerWith(RAW, new Response(body)))
  expect(await screen.findByText(/This file is over 20 MB/)).toBeTruthy()
  expect(cancel).toHaveBeenCalledOnce()
  expect(rendered).not.toHaveBeenCalled()
  expect(screen.queryByTitle('Preview of contract.docx')).toBeNull()
})

test('a file exactly at the limit is previewed', async () => {
  const net = heldFetch([RAW])
  render(<FilePreview src={RAW} name="contract.docx" size={MAX_PREVIEW_BYTES} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  await act(async () => net.answerWith(RAW, new Response(new Uint8Array(MAX_PREVIEW_BYTES))))
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
})

test('a frame that is closed while its renderer runs reports nothing afterwards', async () => {
  let finish: () => void = () => {}
  let fail: (e: Error) => void = () => {}
  const done = vi.fn()
  const failed = vi.fn()
  const slow = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)))
  const broken = vi.fn(() => new Promise<void>((_, reject) => (fail = reject)))
  const first = render(<PreviewFrame title="a" render={slow} onRendered={done} onFailed={failed} />)
  await waitFor(() => expect(slow).toHaveBeenCalledOnce())
  first.unmount()
  finish()
  await new Promise((r) => setTimeout(r, 0))
  const second = render(<PreviewFrame title="b" render={broken} onRendered={done} onFailed={failed} />)
  await waitFor(() => expect(broken).toHaveBeenCalledOnce())
  second.unmount()
  fail(new Error('late'))
  await new Promise((r) => setTimeout(r, 0))
  expect(done).not.toHaveBeenCalled()
  expect(failed).not.toHaveBeenCalled()
})

test('a frame that is reloaded is not drawn into a second time', async () => {
  const draw = vi.fn(async (body: HTMLElement) => {
    body.innerHTML = '<p>x</p>'
  })
  render(<PreviewFrame title="t" render={draw} onRendered={() => {}} onFailed={() => {}} />)
  await waitFor(() => expect(draw).toHaveBeenCalledOnce())
  const el = screen.getByTitle('t') as HTMLIFrameElement
  el.dispatchEvent(new Event('load'))
  el.dispatchEvent(new Event('load'))
  expect(draw).toHaveBeenCalledOnce()
})

test('only a file named .docx is previewed', () => {
  expect(isWord('a/b/Contract.DOCX')).toBe(true)
  for (const other of ['a.doc', 'a.docx.zip', 'docx', 'a.xlsx', 'a.docm', 'a.md', 'a.pptx'])
    expect(isWord(other)).toBe(false)
})

test('only a file named .pptx is outlined', () => {
  expect(isSlides('a/b/Deck.PPTX')).toBe(true)
  for (const other of ['a.ppt', 'a.pptx.zip', 'pptx', 'a.odp', 'a.pptm', 'a.docx']) expect(isSlides(other)).toBe(false)
})

test('a failure for the document that was left shows nothing on the one now open', async () => {
  const requested: string[] = []
  const rejects = new Map<string, (e: Error) => void>()
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      requested.push(String(input))
      return new Promise<Response>((_, reject) => rejects.set(String(input), reject))
    }),
  )
  const { rerender } = render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(requested).toEqual([RAW]))
  rerender(<FilePreview src={OTHER} name="other.docx" size={1} />)
  await waitFor(() => expect(requested).toEqual([RAW, OTHER]))
  await act(async () => rejects.get(RAW)?.(new TypeError('network')))
  expect(screen.queryByText('This file can’t be previewed; download it to open it.')).toBeNull()
  expect(screen.getByRole('status', { name: 'Loading the preview' })).toBeTruthy()
})

test('a second document is drawn by a frame of its own, after the first was drawn', async () => {
  const calls = fakeFetch({ [`GET ${RAW}`]: { body: { a: 1 } }, [`GET ${OTHER}`]: { body: { b: 2 } } })
  rendered.mockImplementation(async (_bytes, into) => {
    into.innerHTML = `<h1>${calls.length === 1 ? 'First' : 'Second'}</h1>`
  })
  const { rerender } = render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(frame().contentDocument?.querySelector('h1')?.textContent).toBe('First'))
  rerender(<FilePreview src={OTHER} name="other.docx" size={1} />)
  await waitFor(() => expect(rendered).toHaveBeenCalledTimes(2))
  const next = screen.getByTitle('Preview of other.docx') as HTMLIFrameElement
  await waitFor(() => expect(next.contentDocument?.querySelector('h1')?.textContent).toBe('Second'))
  expect(screen.queryByTitle('Preview of contract.docx')).toBeNull()
})

test('the frame stays hidden behind the loading skeleton until the document is drawn', async () => {
  let finish: () => void = () => {}
  rendered.mockImplementation(
    (_bytes, into) =>
      new Promise<void>((resolve) => {
        into.innerHTML = '<h1>Master agreement</h1>'
        finish = resolve
      }),
  )
  fakeFetch({ [`GET ${RAW}`]: { body: {} } })
  const { container } = render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect(frame().hidden).toBe(true)
  expect(screen.getByRole('status', { name: 'Loading the preview' })).toBeTruthy()
  expect(container.querySelector('.kb-preview')?.getAttribute('aria-busy')).toBe('true')
  await act(async () => finish())
  await waitFor(() => expect(frame().hidden).toBe(false))
  expect(screen.queryByRole('status', { name: 'Loading the preview' })).toBeNull()
  expect(container.querySelector('.kb-preview')?.getAttribute('aria-busy')).toBe('false')
})

test('a load of the frame before its document exists draws nothing and throws nothing', async () => {
  watcher?.disconnect()
  const draw = vi.fn(async () => {})
  const thrown = vi.fn()
  window.addEventListener('error', thrown)
  render(<PreviewFrame title="t" render={draw} onRendered={() => {}} onFailed={() => {}} />)
  const el = screen.getByTitle('t') as HTMLIFrameElement
  Object.defineProperty(el, 'contentDocument', { value: null, configurable: true })
  el.dispatchEvent(new Event('load'))
  window.removeEventListener('error', thrown)
  expect(draw).not.toHaveBeenCalled()
  expect(thrown).not.toHaveBeenCalled()
})

test('a load of the frame whose document has no body yet draws nothing and throws nothing', async () => {
  watcher?.disconnect()
  const draw = vi.fn(async () => {})
  const thrown = vi.fn()
  window.addEventListener('error', thrown)
  render(<PreviewFrame title="t" render={draw} onRendered={() => {}} onFailed={() => {}} />)
  const el = screen.getByTitle('t') as HTMLIFrameElement
  const doc = el.contentDocument as Document
  Object.defineProperty(doc, 'body', { value: null, configurable: true })
  el.dispatchEvent(new Event('load'))
  window.removeEventListener('error', thrown)
  expect(draw).not.toHaveBeenCalled()
  expect(thrown).not.toHaveBeenCalled()
})

test('the frame follows its content with a size observer that ends with it', async () => {
  const observed: Element[] = []
  const disconnect = vi.fn()
  let resize: () => void = () => {}
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: () => void) {
        resize = callback
      }
      observe(el: Element) {
        observed.push(el)
      }
      disconnect = disconnect
    },
  )
  const done = vi.fn()
  const { unmount } = render(<PreviewFrame title="t" render={async () => {}} onRendered={done} onFailed={() => {}} />)
  await waitFor(() => expect(done).toHaveBeenCalledOnce())
  const el = screen.getByTitle('t') as HTMLIFrameElement
  expect(observed).toEqual([el.contentDocument?.body])
  Object.defineProperty(el.contentDocument?.documentElement, 'scrollHeight', { value: 321, configurable: true })
  resize()
  expect(el.style.blockSize).toBe('321px')
  unmount()
  expect(disconnect).toHaveBeenCalledOnce()
})

test('a version in History is previewed from its own commit through Content', async () => {
  const at = `/api/workspaces/1/spaces/3/docs/contract.docx?at=abc123&raw=true&version=${'a'.repeat(40)}`
  const calls = fakeFetch({ [`GET ${at}`]: { body: {} } })
  const doc = { path: 'dir/contract.docx', version: 'a'.repeat(40), size: 12, versioned: true }
  render(<Content url="/api/workspaces/1/spaces/3/docs/contract.docx?at=abc123" doc={doc} onLink={() => null} />)
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect(calls.map((c) => c.path)).toEqual([at])
  expect(screen.getByTitle('Preview of contract.docx')).toBeTruthy()
})

test('a new version of the same file is fetched and drawn again, and the old request is ended', async () => {
  rendered.mockImplementation(async (bytes, into) => {
    into.innerHTML = `<h1>${new TextDecoder().decode(bytes)}</h1>`
  })
  const calls = fakeFetch({
    [`GET ${FIRST}`]: { body: { v: 1 } },
    [`GET ${SECOND}`]: { body: { v: 2 } },
  })
  const url = '/api/workspaces/1/spaces/3/docs/contract.docx'
  const first = { path: 'contract.docx', version: 'a'.repeat(40), size: 7, versioned: true }
  const { rerender } = render(<Content url={url} doc={first} onLink={() => null} />)
  await waitFor(() => expect(frame().contentDocument?.querySelector('h1')?.textContent).toBe('{"v":1}'))
  rerender(<Content url={url} doc={{ ...first, version: 'b'.repeat(40) }} onLink={() => null} />)
  await waitFor(() => expect(frame().contentDocument?.querySelector('h1')?.textContent).toBe('{"v":2}'))
  expect(calls.map((c) => c.path)).toEqual([FIRST, SECOND])
  expect(calls[0].signal?.aborted).toBe(true)
})

test('a version that is restored while the first is still downloading shows only the restored one', async () => {
  const net = heldFetch([FIRST, SECOND])
  const url = '/api/workspaces/1/spaces/3/docs/contract.docx'
  const first = { path: 'contract.docx', version: 'a'.repeat(40), size: 1, versioned: true }
  const { rerender } = render(<Content url={url} doc={first} onLink={() => null} />)
  await waitFor(() => expect(net.requested).toEqual([FIRST]))
  rerender(<Content url={url} doc={{ ...first, version: 'b'.repeat(40) }} onLink={() => null} />)
  await waitFor(() => expect(net.requested).toEqual([FIRST, SECOND]))
  await act(async () => net.answer(SECOND, 2, 2))
  await waitFor(() => expect(rendered).toHaveBeenCalledOnce())
  expect([...new Uint8Array(rendered.mock.calls[0][0])]).toEqual([2, 2])
  await act(async () => net.answer(FIRST, 1, 1))
  expect(rendered).toHaveBeenCalledOnce()
  expect([...new Uint8Array(rendered.mock.calls[0][0])]).toEqual([2, 2])
  expect(frame().contentDocument?.querySelector('h1')?.textContent).toBe('Master agreement')
})

const SIGN_INS: [string, () => void][] = [
  ['signs out', () => endSession()],
  ['signs in as another account in another tab', () => beginSession(8)],
  ['signs in again as the same account', () => beginSession(7)],
]

test.each(SIGN_INS)('bytes that arrive after the person %s draw nothing and show no notice', async (_, change) => {
  beginSession(7)
  const net = heldFetch([RAW])
  render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  change()
  await act(async () => net.answer(RAW, 1, 2))
  expect(rendered).not.toHaveBeenCalled()
  expect(document.querySelector('iframe')).toBeNull()
  expect(screen.queryByText('This file can’t be previewed; download it to open it.')).toBeNull()
})

test.each(SIGN_INS)('a failure that arrives after the person %s shows no notice', async (_, change) => {
  beginSession(7)
  const net = heldFetch([RAW])
  render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  change()
  await act(async () => net.answerWith(RAW, new Response('{}', { status: 500 })))
  expect(screen.queryByText('This file can’t be previewed; download it to open it.')).toBeNull()
  expect(rendered).not.toHaveBeenCalled()
})

const SLIDE_NS = 'http://schemas.openxmlformats.org/presentationml/2006/main'
const DRAWING_NS = 'http://schemas.openxmlformats.org/drawingml/2006/main'
const REL_NS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const PKG_NS = 'http://schemas.openxmlformats.org/package/2006/relationships'
const SLIDE_REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide'

async function pptxBytes(): Promise<ArrayBuffer> {
  const zip = new JSZip()
  zip.file(
    'docProps/thumbnail.png',
    Uint8Array.from(
      atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=='),
      (char) => char.charCodeAt(0),
    ),
  )
  zip.file(
    'ppt/slides/slide1.xml',
    `<?xml version="1.0" encoding="UTF-8"?><pxx:sld xmlns:pxx="${SLIDE_NS}" xmlns:dml="${DRAWING_NS}"><pxx:cSld><pxx:spTree><pxx:sp><pxx:nvSpPr><pxx:nvPr><pxx:ph type="title"/></pxx:nvPr></pxx:nvSpPr><pxx:txBody><dml:p><dml:r><dml:t>Opening</dml:t></dml:r></dml:p></pxx:txBody></pxx:sp></pxx:spTree></pxx:cSld></pxx:sld>`,
  )
  zip.file(
    'ppt/presentation.xml',
    `<?xml version="1.0" encoding="UTF-8"?><pxx:presentation xmlns:pxx="${SLIDE_NS}" xmlns:rel="${REL_NS}"><pxx:sldIdLst><pxx:sldId id="256" rel:id="rId2"/></pxx:sldIdLst></pxx:presentation>`,
  )
  zip.file(
    'ppt/_rels/presentation.xml.rels',
    `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${PKG_NS}"><Relationship Id="rId2" Type="${SLIDE_REL}" Target="slides/slide1.xml"/></Relationships>`,
  )
  return zip.generateAsync({ type: 'arraybuffer' })
}

test('a PowerPoint file shows its cover and outline, and the cover address is revoked on unmount', async () => {
  const bytes = await pptxBytes()
  const src = '/api/workspaces/1/spaces/3/docs/plan.pptx?raw=true'
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(bytes)),
  )
  const created: string[] = []
  const create = vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
    const url = `blob:cover-${created.length}`
    created.push(url)
    void blob
    return url
  })
  const revoke = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  const { unmount } = render(<FilePreview src={src} name="plan.pptx" size={bytes.byteLength} />)
  const frame = (await screen.findByTitle('Preview of plan.pptx')) as HTMLIFrameElement
  await waitFor(() => expect(frame.contentDocument?.querySelector('img')?.getAttribute('src')).toBe('blob:cover-0'))
  expect(frame.contentDocument?.querySelector('img')?.getAttribute('alt')).toBe('plan.pptx')
  expect(frame.contentDocument?.body.textContent).toContain('Slide 1: Opening')
  expect(frame.contentDocument?.body.textContent).toContain('Text of each slide; download the file to see the design')
  expect(rendered).not.toHaveBeenCalled()
  unmount()
  expect(revoke).toHaveBeenCalledWith('blob:cover-0')
  create.mockRestore()
  revoke.mockRestore()
})

test('older slide formats stay download-only', async () => {
  const base = { version: 'a'.repeat(40), size: 12, versioned: true }
  const { rerender } = render(
    <Content url="/api/workspaces/1/spaces/3/docs/deck.ppt" doc={{ ...base, path: 'deck.ppt' }} onLink={() => null} />,
  )
  expect(screen.queryByTitle(/Preview of/)).toBeNull()
  expect(screen.getByRole('link', { name: 'Download' })).toBeTruthy()
  rerender(
    <Content url="/api/workspaces/1/spaces/3/docs/deck.odp" doc={{ ...base, path: 'deck.odp' }} onLink={() => null} />,
  )
  expect(screen.queryByTitle(/Preview of/)).toBeNull()
  expect(screen.getByRole('link', { name: 'Download' })).toBeTruthy()
})

test('the download is asked for on behalf of the signed-in account, so another account gets a refusal', async () => {
  beginSession(7)
  const net = heldFetch([RAW])
  render(<FilePreview src={RAW} name="contract.docx" size={1} />)
  await waitFor(() => expect(net.requested).toEqual([RAW]))
  expect(net.headers[0][EXPECTED_USER_HEADER.toLowerCase()]).toBe('7')
})

const SS_MAIN = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
const SS_OFFICE = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const SS_PKG = 'http://schemas.openxmlformats.org/package/2006/relationships'
const XLSX = '/api/workspaces/1/spaces/3/docs/budget.xlsx?raw=true'

const DEFAULT_XFS = `<?xml version="1.0" encoding="UTF-8"?><styleSheet xmlns="${SS_MAIN}"><cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="4"/></cellXfs></styleSheet>`

async function workbookBytes(sheets: { name: string; rows: string }[], styles = DEFAULT_XFS): Promise<ArrayBuffer> {
  const zip = new JSZip()
  const sheetTags = sheets
    .map((sheet, i) => `<sheet name="${sheet.name}" sheetId="${i + 1}" r:id="rId${i + 1}"/>`)
    .join('')
  zip.file(
    'xl/workbook.xml',
    `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="${SS_MAIN}" xmlns:r="${SS_OFFICE}"><sheets>${sheetTags}</sheets></workbook>`,
  )
  const relTags = sheets
    .map(
      (_sheet, i) =>
        `<Relationship Id="rId${i + 1}" Type="${SS_OFFICE}/worksheet" Target="worksheets/sheet${i + 1}.xml"/>`,
    )
    .join('')
  zip.file(
    'xl/_rels/workbook.xml.rels',
    `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="${SS_PKG}">${relTags}</Relationships>`,
  )
  zip.file('xl/styles.xml', styles)
  for (const [i, sheet] of sheets.entries()) {
    zip.file(
      `xl/worksheets/sheet${i + 1}.xml`,
      `<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="${SS_MAIN}"><sheetData>${sheet.rows}</sheetData></worksheet>`,
    )
  }
  return zip.generateAsync({ type: 'arraybuffer' })
}

function sheetFrame(): HTMLIFrameElement {
  return screen.getByTitle(/budget\.xlsx/) as HTMLIFrameElement
}

test('a spreadsheet is drawn with a tab per sheet, and switching tabs redraws the other sheet', async () => {
  const bytes = await workbookBytes([
    { name: 'Sales', rows: '<row r="1"><c r="A1" s="1"><v>1234.5</v></c></row>' },
    { name: 'Costs', rows: '<row r="1"><c r="A1"><v>42</v></c></row>' },
  ])
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(bytes)),
  )
  render(<FilePreview src={XLSX} name="budget.xlsx" size={bytes.byteLength} />)
  await waitFor(() => expect(sheetFrame().contentDocument?.body.textContent).toContain('1,234.50'))
  expect(sheetFrame().contentDocument?.body.textContent).toContain('Values as last saved in Excel.')
  await act(async () => fireEvent.click(screen.getByRole('tab', { name: 'Costs' })))
  await waitFor(() => expect(sheetFrame().contentDocument?.body.textContent).toContain('42'))
  expect(rendered).not.toHaveBeenCalled()
})

test('a workbook past the sheet cap keeps its preview and says that sheets are left out', async () => {
  const bytes = await workbookBytes(
    Array.from({ length: 51 }, (_, i) => ({ name: `S${i + 1}`, rows: '<row r="1"><c r="A1"><v>1</v></c></row>' })),
  )
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(bytes)),
  )
  render(<FilePreview src={XLSX} name="budget.xlsx" size={bytes.byteLength} />)
  expect(await screen.findByText('Showing the first 50 sheets; the rest is in the download.')).toBeTruthy()
  expect(screen.getByRole('tablist', { name: 'Sheets' }).querySelectorAll('.ui-tab')).toHaveLength(50)
  await waitFor(() =>
    expect(sheetFrame().contentDocument?.body.textContent).toContain('Values as last saved in Excel.'),
  )
})

test('changing the language redraws the sheet in that language’s formats', async () => {
  const bytes = await workbookBytes([{ name: 'Sales', rows: '<row r="1"><c r="A1" s="1"><v>1234.5</v></c></row>' }])
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(bytes)),
  )
  render(<FilePreview src={XLSX} name="budget.xlsx" size={bytes.byteLength} />)
  await waitFor(() => expect(sheetFrame().contentDocument?.body.textContent).toContain('1,234.50'))
  await act(async () => {
    await setPreferences({ user: 'pt-BR' })
  })
  await waitFor(() => expect(sheetFrame().contentDocument?.body.textContent).toContain('1.234,50'))
  await act(async () => {
    await setPreferences({ user: null })
  })
})

test('a styled cell keeps its font and fill in the frame', async () => {
  const bytes = await workbookBytes(
    [{ name: 'Sales', rows: '<row r="1" ht="24"><c r="A1" s="1"><v>1234.5</v></c></row>' }],
    `<?xml version="1.0" encoding="UTF-8"?><styleSheet xmlns="${SS_MAIN}"><fonts count="1"><font><b/><color rgb="FFFF0000"/></font></fonts><cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="4" fontId="0" applyFont="1"/></cellXfs></styleSheet>`,
  )
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(bytes)),
  )
  render(<FilePreview src={XLSX} name="budget.xlsx" size={bytes.byteLength} />)
  await waitFor(() => expect(sheetFrame().contentDocument?.body.textContent).toContain('1,234.50'))
  const frame = sheetFrame().contentDocument
  expect(frame?.querySelector('tbody td')?.className).toBe('x-xf1')
  const sheet = [...(frame?.body.querySelectorAll('style') ?? [])].map((el) => el.textContent).join('')
  expect(sheet).toContain('font-weight:700')
  expect(sheet).toContain('color:#FF0000')
  expect(frame?.querySelector('tbody tr')?.getAttribute('style')).toBe('height: 24pt;')
})

test('a small PNG is checked before display, and an unsupported image offers download', async () => {
  const png = Uint8Array.from(
    atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGP4z8DwHwAFAAH/iZk9HQAAAABJRU5ErkJggg=='),
    (c) => c.charCodeAt(0),
  )
  const create = vi.fn().mockReturnValue('blob:checked')
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: create, revokeObjectURL: vi.fn() }))
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(png)))
  const doc = { path: 'image.png', version: 'a'.repeat(40), size: png.length, versioned: true }
  const { rerender } = render(<Content url="/image.png" doc={doc} onLink={() => null} />)
  await waitFor(() => expect(create).toHaveBeenCalledOnce())
  const image = document.querySelector('img') as HTMLImageElement
  expect(image.getAttribute('src')).toBe('blob:checked')
  fireEvent.load(image)
  expect(image.hidden).toBe(false)
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(new Uint8Array([1, 2, 3]))))
  rerender(<Content url="/other.gif" doc={{ ...doc, path: 'other.gif', size: 3 }} onLink={() => null} />)
  expect(await screen.findByText('This file can’t be previewed; download it to open it.')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/other.gif?raw=true')
  expect(create).toHaveBeenCalledOnce()
})

const MOVING_GIF =
  'R0lGODlhMAAgAPAAAP8AAAAAACH/C05FVFNDQVBFMi4wAwEAAAAh+QQACgAAACwAAAAAMAAgAAACJoSPqcvtD6OctNqLs968+w+G4kiW5omm6sq27gvH8kzX9o3n+l0AACH5BAAKAAAALAAAAAAwACAAgAAA/wAAAAImhI+py+0Po5y02ouz3rz7D4biSJbmiabqyrbuC8fyTNf2jef6XQAAOw=='

const FAILED = 'This file can’t be previewed; download it to open it.'

function openMovingGif(startsReduced: boolean) {
  const gif = Uint8Array.from(atob(MOVING_GIF), (c) => c.charCodeAt(0))
  let reduced = startsReduced
  const listeners = new Set<() => void>()
  vi.stubGlobal('matchMedia', (query: string) => ({
    get matches() {
      return reduced && query.includes('reduced-motion')
    },
    addEventListener: (_: string, listener: () => void) => listeners.add(listener),
    removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
  }))
  const shown: Blob[] = []
  const revoke = vi.fn()
  const createObjectURL = (file: Blob) => `blob:${shown.push(file)}`
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL, revokeObjectURL: revoke }))
  const fetched = vi.fn(async () => new Response(gif))
  vi.stubGlobal('fetch', fetched)
  const close = vi.fn()
  const bitmap = { width: 48, height: 32, close } as unknown as ImageBitmap
  const decode = vi.fn(async () => bitmap)
  vi.stubGlobal('createImageBitmap', decode)
  const drawImage = vi.fn()
  const context = vi
    .spyOn(HTMLCanvasElement.prototype, 'getContext')
    .mockReturnValue({ drawImage } as unknown as RenderingContext)
  const encode = vi
    .spyOn(HTMLCanvasElement.prototype, 'toBlob')
    .mockImplementation((done) => done(new Blob(['first frame'], { type: 'image/png' })))
  const open = () =>
    render(<StoredFilePreview name="moving.gif" size={gif.length} src="/moving" downloadUrl="/moving" />)
  const setReduced = (next: boolean) =>
    act(() => {
      reduced = next
      for (const listener of listeners) listener()
    })
  return { bitmap, close, context, decode, drawImage, encode, fetched, open, revoke, setReduced, shown }
}

const picture = () => screen.queryByAltText<HTMLImageElement>('Preview of moving.gif')
const stillNote = () => screen.queryByText(/^Shown still/)

test.each([
  ['plays', false],
  ['is shown still, and the page says so,', true],
])('an animated GIF %s when reduced motion is %s', async (_, reduce) => {
  const page = openMovingGif(reduce)
  page.open()
  fireEvent.load(await screen.findByAltText('Preview of moving.gif'))
  expect(page.shown.map((file) => file.type)).toEqual([reduce ? 'image/png' : 'image/gif'])
  expect(page.drawImage).toHaveBeenCalledTimes(reduce ? 1 : 0)
  expect(page.close).toHaveBeenCalledTimes(reduce ? 1 : 0)
  expect(stillNote() !== null).toBe(reduce)
})

test('reduced motion turned on takes a moving picture off at once and draws it still from the same bytes', async () => {
  const page = openMovingGif(false)
  page.open()
  fireEvent.load(await screen.findByAltText('Preview of moving.gif'))
  let decoded = (_: ImageBitmap) => {}
  page.decode.mockReturnValue(
    new Promise((resolve) => {
      decoded = resolve
    }),
  )
  page.setReduced(true)
  expect(picture()).toBeNull()
  expect(screen.getByRole('status', { name: 'Loading the preview' })).toBeTruthy()
  expect(page.revoke.mock.calls).toEqual([['blob:1']])
  decoded(page.bitmap)
  const still = await screen.findByAltText<HTMLImageElement>('Preview of moving.gif')
  fireEvent.load(still)
  expect(still.getAttribute('src')).toBe('blob:2')
  expect(page.shown[1].type).toBe('image/png')
  expect(stillNote()).not.toBeNull()
  expect(page.fetched).toHaveBeenCalledOnce()
})

test('reduced motion turned off plays the picture from the same bytes', async () => {
  const page = openMovingGif(true)
  page.open()
  fireEvent.load(await screen.findByAltText('Preview of moving.gif'))
  page.setReduced(false)
  expect(picture()?.getAttribute('src')).toBe('blob:2')
  expect(page.shown[1].type).toBe('image/gif')
  expect(stillNote()).toBeNull()
  expect(page.revoke.mock.calls).toEqual([['blob:1']])
  expect(page.fetched).toHaveBeenCalledOnce()
})

test.each<[string, (page: ReturnType<typeof openMovingGif>) => void]>([
  ['has no canvas to draw on', (page) => page.context.mockReturnValue(null)],
  [
    'can’t be drawn',
    (page) =>
      page.drawImage.mockImplementation(() => {
        throw new Error('drawing')
      }),
  ],
  ['can’t be encoded', (page) => page.encode.mockImplementation((done) => done(null))],
])('a first frame that %s shows the notice and Download, and lets go of the bitmap', async (_, spoil) => {
  const page = openMovingGif(true)
  spoil(page)
  page.open()
  expect(await screen.findByText(FAILED)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Download' })).toBeTruthy()
  expect(picture()).toBeNull()
  expect(page.shown).toEqual([])
  expect(page.close).toHaveBeenCalledOnce()
})

test('a first frame that can’t be decoded shows the notice', async () => {
  const page = openMovingGif(true)
  page.decode.mockRejectedValue(new Error('decoding'))
  page.open()
  expect(await screen.findByText(FAILED)).toBeTruthy()
})

test('a preview closed while its first frame is decoded lets go of the bitmap and makes no address', async () => {
  const page = openMovingGif(true)
  let decoded = (_: ImageBitmap) => {}
  page.decode.mockReturnValue(
    new Promise((resolve) => {
      decoded = resolve
    }),
  )
  const { unmount } = page.open()
  await waitFor(() => expect(page.decode).toHaveBeenCalledOnce())
  unmount()
  await act(async () => decoded(page.bitmap))
  expect(page.close).toHaveBeenCalledOnce()
  expect(page.shown).toEqual([])
})

test.each([false, true])('a closed preview lets go of its address (reduced motion: %s)', async (reduce) => {
  const page = openMovingGif(reduce)
  const { unmount } = page.open()
  await screen.findByAltText('Preview of moving.gif')
  expect(page.revoke).not.toHaveBeenCalled()
  unmount()
  expect(page.revoke.mock.calls).toEqual([['blob:1']])
})

test('a preview closed while its file is fetched stops the fetch and shows nothing', async () => {
  const page = openMovingGif(false)
  let answer = (_: Response) => {}
  page.fetched.mockReturnValue(
    new Promise((resolve) => {
      answer = resolve
    }),
  )
  const { unmount } = page.open()
  const [, request] = page.fetched.mock.calls[0] as unknown as [string, RequestInit]
  unmount()
  expect(request.signal?.aborted).toBe(true)
  await act(async () => answer(new Response(Uint8Array.from(atob(MOVING_GIF), (c) => c.charCodeAt(0)))))
  expect(page.shown).toEqual([])
})

test('native media is pinned to its login and is removed on a session change', () => {
  beginSession(7)
  rememberLogin(7, 'fixture-login', Date.now() + 1000)
  render(<StoredFilePreview name="clip.webm" size={20} src="/clip?raw=true&version=abc" downloadUrl="/clip?raw=true" />)
  const player = screen.getByLabelText('Preview of clip.webm', { selector: 'video' })
  expect(player.getAttribute('src')).toBe('/clip?raw=true&version=abc&preview_user=7&preview_session=fixture-login')
  expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/clip?raw=true')
  act(() => beginSession(8))
  expect(screen.queryByLabelText('Preview of clip.webm', { selector: 'video' })).toBeNull()
})

test('HTML uses the sandbox, renders structure without active content and opens only space-relative links', async () => {
  const html = `<!doctype html><html><head><meta http-equiv="refresh" content="0;url=https://example.invalid"><base href="https://example.invalid/"></head><body>
    <h1 onclick="alert(1)">Quarterly report</h1><p style="color:red">Summary</p>
    <a href="../Q%201.md"><strong>Notes</strong></a><a href="../../outside">Outside</a>
    <a href="%2e%2e/%2e%2e/escape">Escape</a><a href="%2Fabsolute">Absolute</a>
    <a href="..%5coutside">Backslash</a><a href="javascript:alert(1)">Script</a>
    <a href="https://example.invalid">External</a><a href="//example.invalid">Remote</a>
    <img src="https://example.invalid/a" onerror="alert(1)"><script>alert(1)</script>
    <iframe srcdoc="x"></iframe><form action="/"><input></form><svg onload="alert(1)"></svg>
  </body></html>`
  const fetch = vi.fn(async () => new Response(html))
  vi.stubGlobal('fetch', fetch)
  const open = vi.fn()
  const doc = { path: 'work/report.html', version: 'a'.repeat(40), size: html.length, versioned: true }
  render(
    <Content
      url="/docs/work/report.html"
      doc={doc}
      onLink={(href) => {
        const path = resolveDocLink(doc.path, href)
        return path ? () => open(path) : null
      }}
    />,
  )
  const frame = (await screen.findByTitle('Preview of report.html')) as HTMLIFrameElement
  await waitFor(() => expect(frame.hidden).toBe(false))
  expect(frame.getAttribute('sandbox')).toBe('allow-same-origin')
  expect(frame.srcdoc).not.toContain('Quarterly report')
  const body = frame.contentDocument?.body
  expect(body?.querySelector('h1')?.textContent).toBe('Quarterly report')
  expect(body?.querySelector('script,style,img,iframe,base,meta,svg,form,input,[onclick],[style]')).toBeNull()
  expect(body?.querySelectorAll('a[href]')).toHaveLength(1)
  expect(open).not.toHaveBeenCalled()
  fireEvent.click(body?.querySelector('strong') as HTMLElement)
  expect(open).toHaveBeenCalledWith('Q 1.md')
  expect(fetch).toHaveBeenCalledTimes(1)
})

test('HTML over the text limit stays downloadable without a request or frame', () => {
  const calls = fakeFetch({})
  render(
    <StoredFilePreview name="page.htm" src="/page" downloadUrl="/download" size={512 * 1024 + 1} onLink={() => null} />,
  )
  expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/download')
  expect(document.querySelector('iframe')).toBeNull()
  expect(calls).toHaveLength(0)
})

const DRAWING = '/api/workspaces/1/spaces/3/docs/penguin.svg?at=abc123'
const svgBytes = (text: string) => new TextEncoder().encode(text)

test('an SVG of an old version is asked for by its commit, for this account, and drawn as an image', async () => {
  beginSession(7)
  const doc = { path: 'art/penguin.SVG', version: 'a'.repeat(40), size: 60, versioned: true }
  const raw = `${DRAWING}&raw=true&version=${doc.version}`
  const net = heldFetch([raw])
  render(<Content url={DRAWING} doc={doc} onLink={() => null} />)
  await waitFor(() => expect(net.requested).toEqual([raw]))
  expect(net.headers[0][EXPECTED_USER_HEADER.toLowerCase()]).toBe('7')
  await act(async () => net.answer(raw, ...svgBytes('<svg viewBox="0 0 2 1"><rect id="inside"/></svg>')))
  const image = await screen.findByAltText<HTMLImageElement>('Preview of penguin.SVG')
  expect(image.getAttribute('src')).toMatch(/^data:image\/svg\+xml;base64,/)
  expect(document.querySelector('#inside')).toBeNull()
  expect(screen.getByRole('link', { name: 'Download' })).toBeTruthy()
})

test('a broken SVG and one past the limit keep the notice and Download', async () => {
  const src = '/drawing.svg?raw=true'
  const net = heldFetch([src])
  const preview = (size: number) => (
    <StoredFilePreview name="drawing.svg" src={src} downloadUrl="/download" size={size} />
  )
  const { rerender } = render(preview(14))
  await waitFor(() => expect(net.requested).toHaveLength(1))
  await act(async () => net.answer(src, ...svgBytes('<svg><g></svg>')))
  expect(await screen.findByText(FAILED)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/download')
  rerender(preview(MAX_SVG_BYTES + 1))
  expect(screen.getByText(/^This file is over 1/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Download' }).getAttribute('href')).toBe('/download')
  expect(net.requested).toHaveLength(1)
  expect(document.querySelector('img')).toBeNull()
})

test.each(SIGN_INS)('an SVG that arrives after the person %s is not drawn', async (_, change) => {
  beginSession(7)
  const src = '/drawing.svg?raw=true'
  const net = heldFetch([src])
  render(<StoredFilePreview name="drawing.svg" src={src} downloadUrl="/download" size={14} />)
  await waitFor(() => expect(net.requested).toHaveLength(1))
  change()
  await act(async () => net.answer(src, ...svgBytes('<svg></svg>')))
  expect(document.querySelector('img')).toBeNull()
})
