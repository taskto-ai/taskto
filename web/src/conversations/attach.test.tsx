// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, onTestFinished, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { isNonPresencePost } from '../test/chatRequests'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { useAttachments } from './Attach'
import { Composer } from './Composer'
import { ConversationView } from './ConversationView'

const base = '/api/workspaces/1/conversations/7'
const docs = '/api/workspaces/1/spaces/3/docs/'
const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'Talk',
  archived_at: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}
const privateSpace = { id: 3, workspace_id: 1, kind: 'private', name: 'Ana', archived_at: null, access: 'write' }
type Answer = { status?: number; body?: unknown }
type Put = (call: Call, n: number) => Answer | Promise<Answer>
const created: Put = () => ({ status: 201, body: { path: 'x', version: 'v' } })
const deferred = () => {
  let resolve!: (answer: Answer) => void
  const promise = new Promise<Answer>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  claimDrafts(1)
})
afterEach(() => {
  cleanup()
  forgetDrafts()
  endSession()
  vi.unstubAllGlobals()
})

function setup(
  opts: { put?: Put; routes?: Parameters<typeof fakeFetch>[0]; meta?: Record<string, unknown>; id?: number } = {},
) {
  const id = opts.id ?? 7
  const conv = `/api/workspaces/1/conversations/${id}`
  const calls = fakeFetch({
    [`GET ${conv}`]: { body: { ...conversation, id, ...opts.meta } },
    [`GET ${conv}/members`]: { body: { members: [] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } },
    [`POST ${conv}/messages`]: { status: 202, body: { submission_id: 1 } },
    [`POST ${conv}/notes`]: { status: 202, body: { submission_id: 2 } },
    ...opts.routes,
  })
  const others = globalThis.fetch
  const put = opts.put ?? created
  let n = 0
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://localhost')
    if (init?.method !== 'PUT' || !url.pathname.startsWith(docs)) return others(input, init)
    const call = {
      method: 'PUT',
      path: url.pathname,
      body: init.body,
      headers: Object.fromEntries(new Headers(init.headers).entries()),
      signal: init.signal ?? undefined,
    } as Call
    calls.push(call)
    const answer = await put(call, n++)
    return new Response(JSON.stringify(answer.body ?? {}), {
      status: answer.status ?? 200,
      headers: { 'Content-Type': 'application/json' },
    })
  })
  const streams = fakeStreams()
  const element = (k: number) => (
    <ConversationView workspace={1} id={k} backHref="/" onChanged={() => {}} streams={streams.factory} />
  )
  return { calls, element, ...render(element(id)) }
}

type Calls = Call[]
const puts = (calls: Calls) => calls.filter((c) => c.method === 'PUT')
const posts = (calls: Calls) => calls.filter(isNonPresencePost)
const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement
const send = () => screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement
const pdf = (name = 'report.pdf') => new File(['%PDF'], name, { type: 'application/pdf' })
const chosen = (container: HTMLElement) => container.querySelector('input[type="file"]') as HTMLInputElement
const status = () => document.querySelector('.ui-chat-attach [role="status"]')?.textContent ?? ''

function choose(container: HTMLElement, ...files: File[]) {
  fireEvent.change(chosen(container), { target: { files } })
}

async function ready() {
  await screen.findByRole('heading', { name: 'Talk' })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: /^Attach files/ }).getAttribute('aria-disabled')).toBeNull(),
  )
}

test('a chosen file is uploaded with the raw PUT into the personal space, shown as a chip and sent with the message', async () => {
  const { calls, container } = setup()
  await ready()
  choose(container, pdf())

  await screen.findByText('report.pdf')
  const put = puts(calls)[0]
  expect(put.path).toMatch(/^\/api\/workspaces\/1\/spaces\/3\/docs\/attachments\/\d{4}-\d{2}-\d{2}\/report\.pdf$/)
  expect(put.headers['content-type']).toBe('application/octet-stream')
  expect(put.body).toBeInstanceOf(File)
  fireEvent.change(box(), { target: { value: 'please read it' } })
  await waitFor(() => expect(send().disabled).toBe(false))
  fireEvent.click(send())

  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  expect(posts(calls)[0].body).toMatchObject({
    content: 'please read it',
    attachments: [{ space: 3, path: put.path.slice(docs.length) }],
  })
  await waitFor(() => expect(screen.queryByText('report.pdf')).toBeNull())
})

test('sending waits: while a file uploads Enter and Send do nothing, and the message goes once it is done', async () => {
  const held = deferred()
  const { calls, container } = setup({ put: () => held.promise })
  await ready()
  choose(container, pdf())
  await screen.findByText('report.pdf')
  fireEvent.change(box(), { target: { value: 'wait for it' } })

  expect(send().disabled).toBe(true)
  fireEvent.keyDown(box(), { key: 'Enter' })
  fireEvent.submit(box().closest('form') as HTMLFormElement)
  expect(posts(calls)).toHaveLength(0)
  expect(status()).toContain('Uploading 1')

  await act(async () => held.resolve({ status: 201, body: {} }))
  await waitFor(() => expect(send().disabled).toBe(false))
  expect(posts(calls)).toHaveLength(0)
  fireEvent.keyDown(box(), { key: 'Enter' })
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
})

test('a pasted image is uploaded under a name of its own, and pasted text is left alone', async () => {
  const { calls } = setup()
  await ready()
  const shot = new File(['png'], 'image.png', { type: 'image/png' })

  const pasted = fireEvent.paste(box(), { clipboardData: { files: [shot], types: ['Files'] } })
  expect(pasted).toBe(false)
  await screen.findByText(/^pasted-image-\d{6}\.png$/)
  expect(puts(calls)[0].path).toMatch(/\/pasted-image-\d{6}\.png$/)

  const text = fireEvent.paste(box(), { clipboardData: { files: [], types: ['text/plain'], getData: () => 'hello' } })
  expect(text).toBe(true)
  expect(puts(calls)).toHaveLength(1)
})

test('a file dropped on the chat box is uploaded', async () => {
  const { calls } = setup()
  await ready()
  const area = box().closest('.ui-chat-box') as HTMLElement

  fireEvent.dragOver(area, { dataTransfer: { types: ['Files'], files: [] } })
  expect(area.hasAttribute('data-dropping')).toBe(true)
  fireEvent.drop(area, { dataTransfer: { types: ['Files'], files: [pdf('dropped.pdf')] } })

  await screen.findByText('dropped.pdf')
  expect(puts(calls)[0].path).toMatch(/\/dropped\.pdf$/)
  expect(area.hasAttribute('data-dropping')).toBe(false)
})

const fileEntry = (name: string) => ({
  name,
  isDirectory: false,
  file: (accept: (file: File) => void) => accept(pdf(name)),
})
const folderEntry = (name: string, ...inside: unknown[]) => ({
  name,
  isDirectory: true,
  createReader: () => {
    const batches = [inside]
    return { readEntries: (accept: (items: unknown[]) => void) => accept(batches.shift() ?? []) }
  },
})
const dropped = (...items: unknown[]) => ({
  dataTransfer: {
    types: ['Files'],
    items: items.map((item) => ({ kind: 'file', webkitGetAsEntry: () => item })),
    files: [new File([], 'placeholder')],
  },
})
const dropArea = () => box().closest('.ui-chat-box') as HTMLElement

test('a dropped folder attaches the files in it and says what it leaves out', async () => {
  const { calls } = setup()
  await ready()
  const hidden = ['.a', '.b', '.c', '.d', '.e'].map((name) => folderEntry(name, fileEntry('secret.txt')))
  fireEvent.drop(
    dropArea(),
    dropped(folderEntry('work', fileEntry('a.pdf'), folderEntry('sub', fileEntry('b.pdf')), ...hidden)),
  )

  await screen.findByText('b.pdf')
  await waitFor(() => expect(puts(calls)).toHaveLength(2))
  expect(puts(calls).map(({ path }) => path.split('/').pop())).toEqual(['a.pdf', 'b.pdf'])
  expect(screen.queryByText('placeholder')).toBeNull()
  expect(screen.getByText(/work\/\.a.*work\/\.c.*2 more could not be attached\./)).toBeTruthy()
})

test('a pasted folder attaches the files in it, as a dropped one does', async () => {
  const { calls } = setup()
  await ready()
  const { dataTransfer } = dropped(folderEntry('work', fileEntry('a.pdf'), folderEntry('sub', fileEntry('b.pdf'))))
  expect(fireEvent.paste(box(), { clipboardData: dataTransfer })).toBe(false)
  await screen.findByText('b.pdf')
  await waitFor(() => expect(puts(calls).map((c) => c.path.split('/').at(-1))).toEqual(['a.pdf', 'b.pdf']))
})

test('a dropped folder with more files than a message takes attaches the first ones and says so', async () => {
  const { calls } = setup()
  await ready()
  const many = Array.from({ length: 12 }, (_, i) => fileEntry(`${i}.pdf`))
  fireEvent.drop(dropArea(), dropped(folderEntry('work', ...many)))

  await screen.findByText('A message takes at most 10 files.')
  await waitFor(() => expect(puts(calls)).toHaveLength(10))
})

test('a folder still being read when the session ends attaches nothing', async () => {
  beginSession(1)
  const { calls } = setup()
  await ready()
  let give = (_: File) => {}
  const slow = { name: 'late.pdf', isDirectory: false, file: (accept: (file: File) => void) => (give = accept) }
  fireEvent.drop(dropArea(), dropped(folderEntry('work', slow)))
  await act(async () => endSession())
  await act(async () => give(pdf('late.pdf')))
  expect(puts(calls)).toHaveLength(0)
})

const refusals: [string, number, Record<string, unknown>, RegExp][] = [
  [
    'over the size limit',
    413,
    { error: 'x', code: 'file_too_large', params: { path: 'report.pdf', max: 100 } },
    /too large: the limit is 100/,
  ],
  [
    'over the quota',
    507,
    { error: 'x', code: 'quota_user', params: { max_mib: 5 } },
    /Your personal space has used its storage/,
  ],
  ['in a space that cannot be written', 403, { error: 'x', code: 'space_read_only' }, /read/i],
]

test.each(refusals)(
  'a file %s shows the server’s reason on its chip, blocks sending, and retries without a reload',
  async (_name, code, body, text) => {
    const { calls, container } = setup({ put: (_c, n) => (n === 0 ? { status: code, body } : created(_c, n)) })
    await ready()
    choose(container, pdf())

    const chip = (await screen.findByText('report.pdf')).closest('li') as HTMLElement
    await waitFor(() => expect(chip.textContent).toMatch(text))
    fireEvent.change(box(), { target: { value: 'hello' } })
    expect(send().disabled).toBe(true)
    fireEvent.keyDown(box(), { key: 'Enter' })
    expect(posts(calls)).toHaveLength(0)

    fireEvent.click(within(chip).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(send().disabled).toBe(false))
    expect(chip.textContent).not.toMatch(text)
  },
)

const tooLong: Put = (call) =>
  new TextEncoder().encode(decodeURIComponent(call.path.slice(call.path.lastIndexOf('/') + 1))).length > 255
    ? { status: 400, body: { error: 'x', code: 'doc_name_too_long', params: { max: 255 } } }
    : created(call, 0)

test.each([
  ['Portuguese with accents', `${'relatório de avaliação do coração '.repeat(10)}.pdf`],
  ['Japanese', `${'日本語のファイル名です'.repeat(20)}.pdf`],
  ['ending in emoji', `${'a'.repeat(300)}🎉.pdf`],
])('a 300-byte name in %s is uploaded under a name the server accepts', async (_label, name) => {
  const { calls, container } = setup({ put: tooLong })
  await ready()
  expect(new TextEncoder().encode(name).length).toBeGreaterThan(300)
  choose(container, pdf(name))

  await waitFor(() => expect(status()).toContain('ready'))
  expect(puts(calls)).toHaveLength(1)
  const saved = decodeURIComponent(puts(calls)[0].path.slice(puts(calls)[0].path.lastIndexOf('/') + 1))
  expect(new TextEncoder().encode(saved).length).toBeLessThanOrEqual(255)
  expect(saved.endsWith('.pdf')).toBe(true)
})

test('a name that is taken that day is saved with a number, and never replaces', async () => {
  const { calls, container } = setup({
    put: (c, n) =>
      n === 0 ? { status: 409, body: { error: 'x', code: 'doc_exists', params: { path: 'p' } } } : created(c, n),
  })
  await ready()
  choose(container, pdf())

  await waitFor(() => expect(status()).toContain('ready'))
  const paths = puts(calls).map((c) => c.path)
  expect(paths[0]).toMatch(/\/report\.pdf$/)
  expect(paths[1]).toMatch(/\/report%20\(2\)\.pdf$/)
})

test('removing a chip unblocks sending, and a message takes at most ten files', async () => {
  const { calls, container } = setup()
  await ready()
  choose(container, ...Array.from({ length: 11 }, (_, i) => pdf(`f${i}.pdf`)))

  await waitFor(() => expect(puts(calls)).toHaveLength(10))
  expect(screen.getByText('A message takes at most 10 files.')).toBeTruthy()
  expect(screen.queryByText('f10.pdf')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Remove f0.pdf' }))
  expect(screen.queryByText('f0.pdf')).toBeNull()
})

const closed: [string, Parameters<typeof setup>[0], RegExp][] = [
  ['a participant', { meta: { role: 'participant' } }, /Only the conversation’s owner/],
  [
    'a shared conversation',
    { routes: { [`GET ${base}/members`]: { body: { members: [{ user: { id: 2, name: 'Bo' }, role: 'viewer' }] } } } },
    /other people can read/,
  ],
  [
    'an unreachable personal space',
    { routes: { 'GET /api/workspaces/1/spaces': { status: 500, body: { error: 'x' } } } },
    /can’t be reached/,
  ],
]

test.each(closed)('%s cannot attach, is told why, and nothing is uploaded', async (_name, opts, reason) => {
  const { calls, container } = setup(opts)
  await screen.findByRole('heading', { name: 'Talk' })
  const button = await screen.findByRole('button', { name: reason })
  expect(button.getAttribute('aria-disabled')).toBe('true')

  choose(container, pdf())
  fireEvent.click(button)
  fireEvent.drop(box().closest('.ui-chat-box') as HTMLElement, { dataTransfer: { types: ['Files'], files: [pdf()] } })
  fireEvent.paste(box(), { clipboardData: { files: [pdf()], types: ['Files'] } })

  expect(puts(calls)).toHaveLength(0)
  expect(screen.queryByText('report.pdf')).toBeNull()
})

test('a participant never asks for the spaces', async () => {
  const { calls } = setup({ meta: { role: 'participant' } })
  await screen.findByRole('heading', { name: 'Talk' })
  expect(calls.some((c) => c.path === '/api/workspaces/1/spaces')).toBe(false)
})

test('in a note nothing is attached, sent or waited for, and the chips are back in message mode', async () => {
  const held = deferred()
  const { calls, container } = setup({ put: () => held.promise })
  await ready()
  choose(container, pdf())
  await screen.findByText('report.pdf')

  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  expect(screen.queryByText('report.pdf')).toBeNull()
  expect(screen.queryByRole('button', { name: /^Attach files/ })).toBeNull()
  fireEvent.change(box(), { target: { value: 'a note' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  expect(posts(calls)[0].path).toBe(`${base}/notes`)
  expect(posts(calls)[0].body).not.toHaveProperty('attachments')

  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  expect(screen.getByText('report.pdf')).toBeTruthy()
})

test('files cannot change while the message is being sent, and a changed set starts a new request id', async () => {
  const sending = deferred()
  const { calls, container } = setup({ routes: { [`POST ${base}/messages`]: () => sending.promise } })
  await ready()
  choose(container, pdf('a.pdf'))
  await waitFor(() => expect(status()).toContain('ready'))
  fireEvent.change(box(), { target: { value: 'one' } })
  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(1))

  expect((screen.getByRole('button', { name: 'Remove a.pdf' }) as HTMLButtonElement).disabled).toBe(true)
  choose(container, pdf('b.pdf'))
  expect(screen.queryByText('b.pdf')).toBeNull()
  expect(puts(calls)).toHaveLength(1)
  await act(async () => sending.resolve({ status: 202, body: { submission_id: 1 } }))
  await waitFor(() => expect(screen.queryByText('a.pdf')).toBeNull())
})

test('a failed send keeps the files and retries with the same request id until the files change', async () => {
  let attempts = 0
  const { calls, container } = setup({
    routes: {
      [`POST ${base}/messages`]: () =>
        attempts++ < 2 ? { status: 500, body: { error: 'x' } } : { status: 202, body: {} },
    },
  })
  await ready()
  choose(container, pdf('a.pdf'))
  await waitFor(() => expect(status()).toContain('ready'))
  fireEvent.change(box(), { target: { value: 'one' } })
  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  await waitFor(() => expect(send().disabled).toBe(false))
  expect(screen.getByText('a.pdf')).toBeTruthy()

  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(2))
  await waitFor(() => expect(send().disabled).toBe(false))
  const ids = () => posts(calls).map((c) => (c.body as { request_id: string }).request_id)
  expect(ids()[1]).toBe(ids()[0])

  choose(container, pdf('b.pdf'))
  await waitFor(() => expect(status()).toContain('ready'))
  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(3))
  expect(ids()[2]).not.toBe(ids()[0])
  expect(posts(calls)[2].body).toMatchObject({ attachments: [{ space: 3 }, { space: 3 }] })
})

test('finished chips come back after a reload and are dropped once sent; unfinished ones are not kept', async () => {
  const held = deferred()
  const first = setup({ put: (c, n) => (n === 0 ? created(c, n) : held.promise) })
  await ready()
  choose(first.container, pdf('kept.pdf'))
  await waitFor(() => expect(status()).toContain('ready'))
  choose(first.container, pdf('pending.pdf'))
  await screen.findByText('pending.pdf')
  first.unmount()
  cleanup()

  const second = setup()
  await screen.findByText('kept.pdf')
  expect(screen.queryByText('pending.pdf')).toBeNull()
  fireEvent.change(box(), { target: { value: 'go' } })
  await waitFor(() => expect(send().disabled).toBe(false))
  fireEvent.click(send())
  await waitFor(() => expect(screen.queryByText('kept.pdf')).toBeNull())
  expect(posts(second.calls)[0].body).toMatchObject({ attachments: [{ space: 3 }] })
  held.resolve({ status: 201, body: {} })
})

test('leaving the conversation while a file uploads aborts it and adds nothing to the next one', async () => {
  const held = deferred()
  const one = setup({ put: () => held.promise })
  await ready()
  choose(one.container, pdf())
  await screen.findByText('report.pdf')
  const signal = puts(one.calls)[0].signal

  window.history.replaceState(null, '', '/w/1/conversations/8')
  one.rerender(one.element(8))
  await waitFor(() => expect(signal?.aborted).toBe(true))
  await act(async () => held.resolve({ status: 201, body: {} }))
  expect(screen.queryByText('report.pdf')).toBeNull()
})

test('a sign-out while a file uploads leaves no chip behind', async () => {
  const held = deferred()
  const { calls, container } = setup({ put: () => held.promise })
  beginSession(1)
  await ready()
  choose(container, pdf())
  await screen.findByText('report.pdf')
  const signal = (await waitFor(() => puts(calls)[0])).signal

  act(() => endSession())
  expect(signal?.aborted).toBe(true)
  await act(async () => held.resolve({ status: 201, body: {} }))
  expect(screen.queryByText('report.pdf')).toBeNull()
})

const today = () => new Date().toISOString().slice(0, 10)

test('a retry after a lost reply adopts the file the first try stored and makes no second copy', async () => {
  const { calls, container } = setup({
    put: (_c, n) => {
      if (n === 0) throw new TypeError('network down')
      return { status: 409, body: { error: 'x', code: 'doc_exists', params: { path: 'p' } } }
    },
    routes: { [`GET ${docs}attachments/${today()}/report.pdf`]: { body: { size: 4, versioned: false } } },
  })
  await ready()
  choose(container, pdf())
  const chip = (await screen.findByText('report.pdf')).closest('li') as HTMLElement
  fireEvent.click(await within(chip).findByRole('button', { name: 'Retry' }))

  await waitFor(() => expect(status()).toContain('ready'))
  expect(puts(calls)).toHaveLength(1)
  fireEvent.change(box(), { target: { value: 'hello' } })
  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  expect(posts(calls)[0].body).toMatchObject({
    attachments: [{ space: 3, path: `attachments/${today()}/report.pdf` }],
  })
})

test('a retry whose own look-up also fails stays failed and makes no copy, and a later retry adopts the file', async () => {
  let lookups = 0
  const path = `${docs}attachments/${today()}/report.pdf`
  const { calls, container } = setup({
    put: (_c, n) => {
      if (n === 0) throw new TypeError('network down')
      return { status: 409, body: { error: 'x', code: 'doc_exists', params: { path: 'p' } } }
    },
    routes: {
      [`GET ${path}`]: () => {
        lookups += 1
        if (lookups === 1) throw new TypeError('network down')
        return { body: { size: 4, versioned: false } }
      },
    },
  })
  await ready()
  choose(container, pdf())
  const chip = (await screen.findByText('report.pdf')).closest('li') as HTMLElement
  fireEvent.click(await within(chip).findByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(lookups).toBe(1))
  fireEvent.click(await within(chip).findByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(status()).toContain('ready'))
  expect(puts(calls)).toHaveLength(1)
})

let latest: ReturnType<typeof useAttachments> | undefined

function Shareable({ shared }: { shared: boolean }) {
  const attachments = useAttachments({ workspace: 1, base, owner: true, shared })
  latest = attachments
  return (
    <Composer workspace={1} base={base} archived={false} running={false} onSent={() => {}} attachments={attachments} />
  )
}

test('a failed chip cannot be retried once the conversation is shared', async () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } } })
  const others = globalThis.fetch
  const sent: string[] = []
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method !== 'PUT') return others(input, init)
    sent.push(String(input))
    return Promise.resolve(new Response('{"error":"x","code":"space_read_only"}', { status: 403 }))
  })
  const view = render(<Shareable shared={false} />)
  await waitFor(() =>
    expect(screen.getByRole('button', { name: /^Attach files/ }).getAttribute('aria-disabled')).toBeNull(),
  )
  choose(view.container, pdf())
  const chip = (await screen.findByText('report.pdf')).closest('li') as HTMLElement
  const retry = await within(chip).findByRole('button', { name: 'Retry' })
  expect(sent).toHaveLength(1)

  view.rerender(<Shareable shared />)
  await waitFor(() =>
    expect((within(chip).getByRole('button', { name: 'Retry' }) as HTMLButtonElement).disabled).toBe(true),
  )
  fireEvent.click(retry)
  act(() => latest?.retry('new 1'))
  expect(sent).toHaveLength(1)
  expect(chip.getAttribute('data-status')).toBe('failed')
})

function Running() {
  const attachments = useAttachments({ workspace: 1, base, owner: true, shared: false })
  return <Composer workspace={1} base={base} archived={false} running onSent={() => {}} attachments={attachments} />
}

test('while the agent works, Steer, Queue and Enter all wait for the files, and a message of only files can be steered or queued', async () => {
  const held = deferred()
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } },
    [`POST ${base}/messages`]: { status: 202, body: { submission_id: 1 } },
  })
  const others = globalThis.fetch
  let first = true
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method !== 'PUT') return others(input, init)
    const wait = first ? held.promise : Promise.resolve({ status: 201 })
    first = false
    return wait.then(
      (a) => new Response('{}', { status: a.status ?? 201, headers: { 'Content-Type': 'application/json' } }),
    )
  })
  const { container } = render(<Running />)
  await waitFor(() =>
    expect(screen.getByRole('button', { name: /^Attach files/ }).getAttribute('aria-disabled')).toBeNull(),
  )
  choose(container, pdf('only.pdf'))
  await screen.findByText('only.pdf')
  fireEvent.change(box(), { target: { value: 'typed too' } })

  const send = screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement
  expect(send.disabled).toBe(true)
  fireEvent.keyDown(box(), { key: 'Enter' })
  fireEvent.submit(box().closest('form') as HTMLFormElement)
  fireEvent.click(send)
  expect(screen.queryByRole('menuitem')).toBeNull()
  expect(posts(calls)).toHaveLength(0)

  await act(async () => held.resolve({ status: 201, body: {} }))
  await waitFor(() => expect(send.disabled).toBe(false))
  fireEvent.click(send)
  fireEvent.click(await screen.findByRole('menuitem', { name: /^Send when done/ }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  expect(posts(calls)[0].body).toMatchObject({
    content: 'typed too',
    when_busy: 'follow_up',
    attachments: [{ space: 3 }],
  })

  choose(container, pdf('two.pdf'))
  await waitFor(() => expect(status()).toContain('ready'))
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: /^Send now/ }))
  await waitFor(() => expect(posts(calls)).toHaveLength(2))
  expect(posts(calls)[1].body).toMatchObject({ content: '', when_busy: 'steer', attachments: [{ space: 3 }] })
})

test('in a note a finished file does not make an empty note sendable, and pasting a file does nothing', async () => {
  const { calls, container } = setup()
  await ready()
  choose(container, pdf())
  await waitFor(() => expect(status()).toContain('ready'))

  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  expect((screen.getByRole('button', { name: 'Add note' }) as HTMLButtonElement).disabled).toBe(true)
  expect(fireEvent.paste(box(), { clipboardData: { files: [pdf('p.pdf')], types: ['Files'] } })).toBe(true)
  expect(puts(calls)).toHaveLength(1)
})

test('when the people of the conversation cannot be read, nothing can be attached', async () => {
  const { container, calls } = setup({ routes: { [`GET ${base}/members`]: { status: 500, body: { error: 'x' } } } })
  await screen.findByRole('heading', { name: 'Talk' })
  await waitFor(() => expect(calls.some((c) => c.path === `${base}/members`)).toBe(true))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/workspaces/1/spaces')).toBe(true))
  await act(async () => {})

  choose(container, pdf())
  expect(puts(calls)).toHaveLength(0)
  expect(screen.queryByText('report.pdf')).toBeNull()
})

test('until the people of the conversation are known nothing can be attached, and no reason is given', async () => {
  const members = deferred()
  const { container, calls } = setup({ routes: { [`GET ${base}/members`]: () => members.promise } })
  await screen.findByRole('heading', { name: 'Talk' })
  const button = await screen.findByRole('button', {
    name: 'Attach files',
  })
  await waitFor(() => expect(calls.some((c) => c.path === '/api/workspaces/1/spaces')).toBe(true))

  expect(button.getAttribute('aria-disabled')).toBe('true')
  choose(container, pdf())
  expect(puts(calls)).toHaveLength(0)

  await act(async () => members.resolve({ body: { members: [] } }))
  await ready()
})

test('a chip removed before its turn is never uploaded', async () => {
  const held = deferred()
  const { calls, container } = setup({ put: (c, n) => (n === 0 ? held.promise : created(c, n)) })
  await ready()
  choose(container, pdf('first.pdf'), pdf('second.pdf'))
  await screen.findByText('second.pdf')

  fireEvent.click(screen.getByRole('button', { name: 'Remove second.pdf' }))
  await act(async () => held.resolve({ status: 201, body: {} }))
  await waitFor(() => expect(status()).toContain('ready'))

  expect(puts(calls)).toHaveLength(1)
  expect(puts(calls)[0].path).toMatch(/first\.pdf$/)
})

test('an attached image shows a thumbnail of the file in memory, a PDF none, and a restored image one from its raw bytes', async () => {
  const made: Blob[] = []
  const revoked: string[] = []
  const original = { create: URL.createObjectURL, revoke: URL.revokeObjectURL }
  onTestFinished(() => {
    URL.createObjectURL = original.create
    URL.revokeObjectURL = original.revoke
  })
  URL.createObjectURL = (blob: Blob) => {
    made.push(blob)
    return `blob:thumb-${made.length}`
  }
  URL.revokeObjectURL = (url: string) => {
    revoked.push(url)
  }
  const first = setup()
  await ready()
  const shot = new File(['png'], 'shot.png', { type: 'image/png' })
  choose(first.container, shot, pdf())
  await screen.findByText('report.pdf')
  await waitFor(() => expect(status()).toContain('ready'))

  const thumbs = () => Array.from(document.querySelectorAll('.ui-chat-attach-thumb'))
  expect(thumbs().map((img) => img.getAttribute('src'))).toEqual(['blob:thumb-1'])
  expect(made).toEqual([shot])
  fireEvent.click(screen.getByRole('button', { name: /Remove shot\.png/ }))
  expect(thumbs()).toHaveLength(0)
  expect(revoked).toEqual(['blob:thumb-1'])

  choose(first.container, shot)
  await waitFor(() => expect(status()).toContain('ready'))
  first.unmount()
  cleanup()

  setup()
  await screen.findByText('shot.png')
  const restored = thumbs()
  expect(restored).toHaveLength(1)
  expect(restored[0].getAttribute('src')).toMatch(
    /^\/api\/workspaces\/1\/spaces\/3\/docs\/attachments\/\d{4}-\d{2}-\d{2}\/shot\.png\?raw=true$/,
  )
})

test('an existing My Files upload is attached at the selected version without uploading it again', async () => {
  const path = 'attachments/.personal/figures/budget.csv'
  const locked = 'attachments/.personal/locked.md'
  const listing = '/api/workspaces/1/spaces/3/docs?limit=1000&collection=personal'
  const { calls } = setup({
    routes: {
      [`GET ${listing}`]: {
        body: {
          docs: [
            { path, version: 'v1', size: 7 },
            { path: locked, version: 'v2', size: 7 },
          ],
        },
      },
      'GET /api/workspaces/1/spaces/3/agent-private': { body: { paths: [{ path: locked, folder: false }] } },
    },
  })
  await ready()
  fireEvent.click(screen.getByRole('button', { name: 'Attach files' }))
  const dialog = await screen.findByRole('dialog', { name: 'Attach from My files' })
  const match = await within(dialog).findByRole('button', { name: 'figures/budget.csv' })
  expect(within(dialog).queryByRole('button', { name: 'locked.md' })).toBeNull()
  fireEvent.click(match)
  await screen.findByText('budget.csv')
  expect(posts(calls)).toHaveLength(0)
  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  expect(posts(calls)[0].body).toMatchObject({ attachments: [{ space: 3, path, version: 'v1' }] })
  expect(puts(calls)).toHaveLength(0)
})

test('a // note leaves ready files for the next message and accepts no pasted files', async () => {
  const { calls, container } = setup()
  await ready()
  choose(container, pdf())
  await waitFor(() => expect(status()).toContain('ready'))
  fireEvent.change(box(), { target: { value: '// private' } })
  fireEvent.paste(box(), { clipboardData: { files: [pdf('second.pdf')], types: ['Files'] } })
  expect(screen.queryByText('report.pdf')).toBeNull()
  fireEvent.keyDown(box(), { key: 'Enter' })
  await screen.findByText('report.pdf')
  expect(puts(calls)).toHaveLength(1)
  expect(posts(calls)).toMatchObject([{ path: `${base}/notes`, body: { content: 'private' } }])
  expect(posts(calls)[0].body).not.toHaveProperty('attachments')
  fireEvent.click(send())
  await waitFor(() => expect(posts(calls)).toHaveLength(2))
  expect(posts(calls)[1].body).toHaveProperty('attachments.0')
})
