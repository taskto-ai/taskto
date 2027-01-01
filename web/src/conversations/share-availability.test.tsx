// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { ShareDialog } from './ShareDialog'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

for (const attached of [true, false]) {
  test(`sharing guidance and availability with attachments ${attached}`, async () => {
    const url = '/api/workspaces/1/conversations/2'
    fakeFetch({
      [`GET ${url}/members`]: { body: { members: [] } },
      [`GET ${url}/share-availability`]: {
        body: { private_attachments: attached, private_reads: 'none', private_reads_causes: [] },
      },
      'GET /api/workspaces/1/members': { body: { members: [{ id: 2, name: 'Bea' }] } },
    })
    render(<ShareDialog workspace={1} url={url} owner={1} open onClose={() => {}} />)
    const select = await screen.findByRole('combobox', { name: 'Add a person' })
    await screen.findByRole('option', { name: 'Bea' })
    if (attached) {
      expect(await screen.findByText(/uses folder skills, contains private attachments/)).toBeTruthy()
      expect((select as HTMLSelectElement).disabled).toBe(true)
      expect((screen.getByRole('button', { name: 'Share' }) as HTMLButtonElement).disabled).toBe(true)
    } else {
      await waitFor(() => expect((select as HTMLSelectElement).disabled).toBe(false))
    }
  })
}

test('mentioned people are offered only while attachments allow sharing', async () => {
  const url = '/api/workspaces/1/conversations/2'
  fakeFetch({
    [`GET ${url}/members`]: { body: { members: [] } },
    [`GET ${url}/share-availability`]: {
      body: { private_attachments: true, private_reads: 'none', private_reads_causes: [] },
    },
    'GET /api/workspaces/1/members': { body: { members: [{ id: 2, name: 'Bea' }] } },
  })
  render(<ShareDialog workspace={1} url={url} owner={1} open suggested={[2]} onClose={() => {}} />)
  await screen.findByText(/You mentioned Bea/)
  await screen.findByText(/uses folder skills, contains private attachments/)
  expect((screen.getByRole('button', { name: 'Share with them' }) as HTMLButtonElement).disabled).toBe(true)
})

test('the form comes first and every condition stays reachable', async () => {
  const url = '/api/workspaces/1/conversations/2'
  fakeFetch({
    [`GET ${url}/members`]: { body: { members: [] } },
    [`GET ${url}/share-availability`]: {
      body: { private_attachments: false, private_reads: 'none', private_reads_causes: [] },
    },
    'GET /api/workspaces/1/members': { body: { members: [{ id: 2, name: 'Bea' }] } },
  })
  render(<ShareDialog workspace={1} url={url} owner={1} open onClose={() => {}} />)
  const select = await screen.findByRole('combobox', { name: 'Add a person' })
  const dialog = screen.getByRole('dialog')
  expect(dialog.querySelector('.ui-dialog-description')).toBeNull()
  const lead = screen.getByText(/the agent gets it only if you send it/)
  expect(lead.previousElementSibling?.textContent).toBe('Read and suggest')
  const posting = screen.getByText(/the agent’s tools are off for everyone, including you/)
  expect(posting.previousElementSibling?.textContent).toBe('Post, agent’s tools off')
  const turnsOff = screen.getByText(/even only to read/)
  expect(turnsOff.textContent).toMatch(/your skills, your cloud files and the pages of your personal browser/)
  expect(turnsOff.closest('.ui-disclosure')).toBeNull()
  expect(select.compareDocumentPosition(lead) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

  const summary = screen.getByRole('button', { name: 'What they see' })
  const disclosure = summary.closest('.ui-disclosure') as HTMLElement
  expect(summary.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(summary)
  expect(summary.getAttribute('aria-expanded')).toBe('true')
  for (const line of [
    /read the conversation from the start, including notes, and watch the agent work live/,
    /Some tool output and diagnostics are filtered out/,
    /People who read can’t send messages or stop replies/,
    /you can’t attach files and your files aren’t sent to the agent/,
  ]) {
    expect(disclosure.textContent).toMatch(line)
  }
  expect(screen.queryByText(/uses folder skills, contains private attachments/)).toBeNull()
})

test('with no one to add and no one added there is a single empty line', async () => {
  const url = '/api/workspaces/1/conversations/2'
  fakeFetch({
    [`GET ${url}/members`]: { body: { members: [] } },
    [`GET ${url}/share-availability`]: {
      body: { private_attachments: false, private_reads: 'none', private_reads_causes: [] },
    },
    'GET /api/workspaces/1/members': { body: { members: [{ id: 1, name: 'Ana' }] } },
  })
  render(<ShareDialog workspace={1} url={url} owner={1} open onClose={() => {}} />)
  expect(await screen.findByText('There is no one to share it with.')).toBeTruthy()
  expect(screen.queryByText('There is no one else to add.')).toBeNull()
  expect(screen.queryByText('It isn’t shared with anyone.')).toBeNull()
})

const url = '/api/workspaces/1/conversations/2'
const readWarning = /the agent read documents or other content from your Personal space/
const filesWarning = /A coding agent had a copy of files from your Personal space/
const olderWarning = /This chat has text from before we recorded/
const unseen = /you haven’t seen that warning yet/

type Level = { private_reads: string; private_reads_causes: string[] }
const none: Level = { private_reads: 'none', private_reads_causes: [] }
const read: Level = { private_reads: 'read', private_reads_causes: ['files_sent', 'unrecorded'] }
const older: Level = { private_reads: 'possible', private_reads_causes: ['unrecorded'] }
const files: Level = { private_reads: 'possible', private_reads_causes: ['files_sent'] }
const both: Level = { private_reads: 'possible', private_reads_causes: ['files_sent', 'unrecorded'] }

const guarded = (reads: () => Level) => (call: { body: unknown }) =>
  (call.body as Level).private_reads === reads().private_reads
    ? { status: 200, body: {} }
    : { status: 409, body: { error: 'unseen', code: 'conversation_private_reads_unseen' } }

const shareRoutes = (reads: () => Level, blocked = false) => ({
  [`GET ${url}/members`]: {
    body: { members: [{ user: { id: 3, name: 'Cy' }, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }] },
  },
  [`GET ${url}/share-availability`]: () => ({ body: { private_attachments: blocked, ...reads() } }),
  'GET /api/workspaces/1/members': {
    body: {
      members: [
        { id: 1, name: 'Ana', role: 'admin' },
        { id: 2, name: 'Bea' },
        { id: 3, name: 'Cy' },
      ],
    },
  },
  [`PUT ${url}/members/2`]: guarded(reads),
  [`PUT ${url}/members/3`]: guarded(reads),
  [`GET ${url}/publication`]: { body: { enabled: true, version: 0 } },
  [`POST ${url}/publication/preview`]: { body: { proof: 'p', messages: [{ role: 'assistant', text: 'Hello' }] } },
  [`PUT ${url}/publication`]: guarded(reads),
})

const dialog = (suggested: number[] = [], onShared?: (done: number[]) => void) => (
  <ShareDialog workspace={1} url={url} owner={1} open suggested={suggested} onShared={onShared} onClose={() => {}} />
)

const ready = async () => {
  const select = await screen.findByRole('combobox', { name: 'Add a person' })
  await waitFor(() => expect((select as HTMLSelectElement).disabled).toBe(false))
  await screen.findByRole('option', { name: 'Bea' })
  return select
}

const publishButton = async () => (await screen.findByRole('button', { name: 'Publish snapshot' })) as HTMLButtonElement

for (const [name, reads, shown, tone] of [
  ['read', read, [readWarning], 'warning'],
  ['possible for an older chat', older, [olderWarning], 'info'],
  ['possible for a coding agent', files, [filesWarning], 'info'],
  ['possible for both', both, [filesWarning, olderWarning], 'info'],
  ['none', none, [], ''],
] as const) {
  test(`a chat already shared warns before adding someone when private reads are ${name}`, async () => {
    fakeFetch(shareRoutes(() => reads as Level))
    render(dialog())
    await ready()
    const all: readonly RegExp[] = [readWarning, filesWarning, olderWarning]
    for (const warning of all) {
      expect(screen.queryAllByText(warning).length).toBe((shown as readonly RegExp[]).includes(warning) ? 1 : 0)
    }
    for (const warning of shown) {
      expect(screen.getByText(warning).closest('.ui-notice')?.getAttribute('data-tone')).toBe(tone)
    }
  })
}

test('a chat that cannot be shared says only that', async () => {
  fakeFetch(shareRoutes(() => read, true))
  render(dialog())
  await screen.findByText(/uses folder skills, contains private attachments/)
  expect(screen.queryByText(readWarning)).toBeNull()
})

for (const [name, act] of [
  [
    'adding a person',
    async (select: HTMLElement) => {
      fireEvent.change(select, { target: { value: '2' } })
      fireEvent.click(screen.getByRole('button', { name: 'Share' }))
    },
  ],
  [
    'changing access',
    async () =>
      fireEvent.change(screen.getByRole('combobox', { name: 'Access for Cy' }), { target: { value: 'participant' } }),
  ],
  [
    'sharing with mentioned people',
    async () => fireEvent.click(screen.getByRole('button', { name: 'Share with them' })),
  ],
] as const) {
  test(`${name} after a read the owner has not seen shares nothing and shows the warning`, async () => {
    let reads = none
    const onShared = vi.fn()
    const calls = fakeFetch(shareRoutes(() => reads))
    render(dialog([2], onShared))
    const select = await ready()
    expect(screen.queryByText(readWarning)).toBeNull()
    reads = read
    await act(select)
    expect(await screen.findByText(readWarning)).toBeTruthy()
    expect(screen.getByText(unseen)).toBeTruthy()
    expect(onShared).not.toHaveBeenCalled()
    await ready()
    await act(select)
    await waitFor(() =>
      expect(calls.filter((c) => c.method === 'PUT').map((c) => (c.body as Level).private_reads)).toEqual([
        'none',
        'read',
      ]),
    )
    await waitFor(() => expect(screen.queryByText(unseen)).toBeNull())
  })
}

test('a snapshot is not published before what the agent read is known', async () => {
  let answer: (() => void) | undefined
  let first = true
  const calls = fakeFetch({
    ...shareRoutes(() => read),
    [`GET ${url}/share-availability`]: () => {
      if (first) {
        first = false
        return { body: { private_attachments: false, ...none } }
      }
      return new Promise((resolve) => {
        answer = () => resolve({ body: { private_attachments: false, ...read } })
      })
    },
  })
  render(dialog())
  await ready()
  fireEvent.click(await screen.findByRole('button', { name: 'Review snapshot' }))
  const publish = await publishButton()
  expect(publish.disabled).toBe(true)
  answer?.()
  await waitFor(() => expect(publish.disabled).toBe(false))
  expect(screen.getAllByText(readWarning).length).toBe(2)
  fireEvent.click(publish)
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { version: 0, proof: 'p', private_reads: 'read' },
    ]),
  )
})

test('a failed check leaves publishing off until it is tried again', async () => {
  let failing = false
  fakeFetch({
    ...shareRoutes(() => none),
    [`GET ${url}/share-availability`]: () =>
      failing ? { status: 500, body: { error: 'x' } } : { body: { private_attachments: false, ...none } },
  })
  render(dialog())
  await ready()
  failing = true
  fireEvent.click(await screen.findByRole('button', { name: 'Review snapshot' }))
  const publish = await publishButton()
  const retry = await screen.findByRole('button', { name: 'Try again' })
  expect(publish.disabled).toBe(true)
  failing = false
  fireEvent.click(retry)
  await waitFor(() => expect(publish.disabled).toBe(false))
})

test('publishing after a read the owner has not seen publishes nothing and shows the warning', async () => {
  let reads = none
  fakeFetch(shareRoutes(() => reads))
  render(dialog())
  await ready()
  fireEvent.click(await screen.findByRole('button', { name: 'Review snapshot' }))
  const publish = await publishButton()
  await waitFor(() => expect(publish.disabled).toBe(false))
  reads = read
  fireEvent.click(publish)
  await waitFor(() => expect(screen.getAllByText(readWarning).length).toBe(2))
  expect(screen.getByText(unseen)).toBeTruthy()
  expect(screen.getByText('Hello')).toBeTruthy()
})
