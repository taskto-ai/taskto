// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { claimDrafts, forgetDrafts, forgetDraftsOf } from '../uiState'
import { useAttachments } from './Attach'
import { Composer } from './Composer'
import { ShareDialog } from './ShareDialog'

const base = '/api/workspaces/1/conversations/7'
const privateSpace = { id: 3, workspace_id: 1, kind: 'private', name: 'Ana', archived_at: null, access: 'write' }
const pdf = (name = 'report.pdf') => new File(['%PDF'], name, { type: 'application/pdf' })

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  window.localStorage.clear()
  claimDrafts(1)
})
afterEach(() => {
  cleanup()
  forgetDrafts()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

function Box() {
  const attachments = useAttachments({ workspace: 1, base, owner: true, shared: false })
  return (
    <Composer workspace={1} base={base} archived={false} running={false} onSent={() => {}} attachments={attachments} />
  )
}

function serve(failing = false) {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } } })
  const others = globalThis.fetch
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method !== 'PUT') return others(input, init)
    if (failing) return Promise.resolve(new Response('{"error":"x","code":"space_read_only"}', { status: 403 }))
    return Promise.resolve(new Response('{"path":"x","version":"v"}', { status: 201 }))
  })
}

async function attach(container: HTMLElement, ...files: File[]) {
  await waitFor(() =>
    expect(screen.getByRole('button', { name: /^Attach files/ }).getAttribute('aria-disabled')).toBeNull(),
  )
  const input = container.querySelector('input[type="file"]') as HTMLInputElement
  fireEvent.change(input, { target: { files } })
  await screen.findByText(files[0].name)
}

const lines = () => Array.from(document.querySelectorAll('.ui-chat-attach p')).map((p) => p.textContent)

test('the first file adds one short line and its chip, and no paragraph or disclosure', async () => {
  serve()
  const view = render(<Box />)
  await attach(view.container, pdf())

  expect(lines()).toEqual(['Saved in My files under Chat uploads.'])
  expect(document.querySelector('.ui-chat-attach details')).toBeNull()
  expect(screen.queryByText(/count against your quota/)).toBeNull()
  expect(screen.queryByText('What the agent can read')).toBeNull()
  expect(document.querySelector('.ui-chat-attach')?.textContent).not.toMatch(/Up to 10 files/)
})

test('the line is said once for a person in a browser: not again for the next file, a reload or a new conversation', async () => {
  serve()
  const view = render(<Box />)
  await attach(view.container, pdf())
  expect(lines()).toHaveLength(1)

  fireEvent.click(screen.getByRole('button', { name: 'Remove report.pdf' }))
  await waitFor(() => expect(screen.queryByText('report.pdf')).toBeNull())
  await attach(view.container, pdf('second.pdf'))
  expect(lines()).toEqual([])

  view.unmount()
  const again = render(<Box />)
  await attach(again.container, pdf('third.pdf'))
  expect(lines()).toEqual([])
})

test('another person in the same browser gets the line once too', async () => {
  serve()
  const first = render(<Box />)
  await attach(first.container, pdf())
  expect(lines()).toHaveLength(1)
  first.unmount()

  claimDrafts(2)
  const second = render(<Box />)
  await attach(second.container, pdf('other.pdf'))
  expect(lines()).toEqual(['Saved in My files under Chat uploads.'])
})

test('the info button keeps every rule one press away: where files go, quota, deletion, sharing, owner, the limit and what the agent reads', async () => {
  serve()
  const view = render(<Box />)
  await attach(view.container, pdf())
  fireEvent.click(screen.getByRole('button', { name: 'About attached files' }))

  const dialog = await screen.findByRole('dialog', { name: 'Attached files' })
  const text = dialog.textContent ?? ''
  expect(text).toMatch(/saved in My files, under Chat uploads/)
  expect(text).toMatch(/count against your quota and stay if the conversation is deleted/)
  expect(text).toMatch(/Attaching a file stops you sharing the conversation/)
  expect(text).toMatch(/Only the conversation’s owner can attach files, and only while nobody else can read it/)
  expect(text).toMatch(/Up to 10 files per message/)
  expect(text).toMatch(/The agent reads supported text, Office, PDF and image files/)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

test('the info button is on the chip row, so a second note costs no height of its own', async () => {
  serve()
  const view = render(<Box />)
  await attach(view.container, pdf())
  const row = document.querySelector('.ui-chat-attach-row') as HTMLElement
  expect(row.querySelector('.ui-chat-attach-list')).not.toBeNull()
  expect(within(row).getByRole('button', { name: 'About attached files' })).toBeTruthy()
  expect(row.closest('.ui-chat-attach')?.querySelectorAll(':scope > p, :scope > details')).toHaveLength(1)
})

test('the paperclip describes where files go, the sharing limit and the number a message takes', async () => {
  serve()
  render(<Box />)
  const clip = await screen.findByRole('button', { name: /^Attach files/ })
  const described = clip.getAttribute('aria-describedby')?.split(' ').filter(Boolean) ?? []
  const text = described.map((id) => document.getElementById(id)?.textContent ?? '').join(' ')
  expect(text).toContain('Saved in My files under Chat uploads.')
  expect(text).toContain('Attaching a file stops you sharing the conversation.')
  expect(text).toContain('Up to 10 files per message.')
})

test('a failed upload still shows Retry and Remove on its chip, and the box holds at most the one line', async () => {
  serve(true)
  const view = render(<Box />)
  await attach(view.container, pdf())
  const chip = screen.getByText('report.pdf').closest('li') as HTMLElement
  await within(chip).findByRole('button', { name: 'Retry' })
  expect(within(chip).getByRole('button', { name: 'Remove report.pdf' })).toBeTruthy()
  expect(lines().length).toBeLessThanOrEqual(1)
})

test('the Share dialog still says that attached files stop sharing, and that sharing stops attaching', async () => {
  const url = '/api/workspaces/1/conversations/2'
  fakeFetch({
    [`GET ${url}/members`]: { body: { members: [] } },
    [`GET ${url}/share-availability`]: {
      body: { private_attachments: true, private_reads: 'none', private_reads_causes: [] },
    },
    'GET /api/workspaces/1/members': { body: { members: [{ id: 2, name: 'Bea' }] } },
  })
  render(<ShareDialog workspace={1} url={url} owner={1} open onClose={() => {}} />)
  expect(
    await screen.findByText(
      /uses folder skills, contains private attachments or holds text read from cloud files or from another conversation, and can’t be shared/,
    ),
  ).toBeTruthy()
  const summary = screen.getByRole('button', { name: 'What they see' })
  fireEvent.click(summary)
  expect(summary.closest('.ui-disclosure')?.textContent).toMatch(
    /you can’t attach files and your files aren’t sent to the agent/,
  )
})

test('the dialog is read from its title with the rules as its description', async () => {
  serve()
  const view = render(<Box />)
  await attach(view.container, pdf())
  fireEvent.click(screen.getByRole('button', { name: 'About attached files' }))
  const dialog = await screen.findByRole('dialog', { name: 'Attached files' })
  const described = dialog.getAttribute('aria-describedby') ?? ''
  expect(document.getElementById(described)?.textContent).toMatch(/Up to 10 files per message/)
  expect(document.activeElement).toBe(dialog)
})

test('signing out keeps the line as said, so it is not shown again at the next sign-in', async () => {
  serve()
  const view = render(<Box />)
  await attach(view.container, pdf())
  expect(lines()).toHaveLength(1)
  view.unmount()
  forgetDraftsOf(1)
  claimDrafts(1)
  const again = render(<Box />)
  await attach(again.container, pdf('later.pdf'))
  expect(lines()).toEqual([])
})
