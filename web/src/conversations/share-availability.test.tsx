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
      [`GET ${url}/share-availability`]: { body: { private_attachments: attached } },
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
    [`GET ${url}/share-availability`]: { body: { private_attachments: true } },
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
    [`GET ${url}/share-availability`]: { body: { private_attachments: false } },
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
  expect(turnsOff.closest('details')).toBeNull()
  expect(select.compareDocumentPosition(lead) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

  const disclosure = screen.getByText('What they see').closest('details') as HTMLDetailsElement
  expect(disclosure.open).toBe(false)
  fireEvent.click(screen.getByText('What they see'))
  expect(disclosure.open).toBe(true)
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
    [`GET ${url}/share-availability`]: { body: { private_attachments: false } },
    'GET /api/workspaces/1/members': { body: { members: [{ id: 1, name: 'Ana' }] } },
  })
  render(<ShareDialog workspace={1} url={url} owner={1} open onClose={() => {}} />)
  expect(await screen.findByText('There is no one to share it with.')).toBeTruthy()
  expect(screen.queryByText('There is no one else to add.')).toBeNull()
  expect(screen.queryByText('It isn’t shared with anyone.')).toBeNull()
})
