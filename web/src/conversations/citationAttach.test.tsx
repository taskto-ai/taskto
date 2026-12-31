// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { isNonPresencePost } from '../test/chatRequests'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { ConversationView } from './ConversationView'
import { citeInConversation } from './citation'

const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'Talk',
  archived_at: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}
const privateSpace = { id: 3, workspace_id: 1, kind: 'private', name: 'Ana', archived_at: null, access: 'write' }
const file = { path: 'attachments/.personal/plan.md', version: 'v'.repeat(40) }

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

const commit: Parameters<typeof citeInConversation>[0] = (_path, opts) => opts?.onCommit?.()

function open(id = 7, members: unknown[] = []) {
  const conv = `/api/workspaces/1/conversations/${id}`
  const calls: Call[] = fakeFetch({
    [`GET ${conv}`]: { body: { ...conversation, id } },
    [`GET ${conv}/members`]: { body: { members } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } },
    [`POST ${conv}/messages`]: { status: 202, body: { submission_id: 1 } },
  })
  const streams = fakeStreams()
  render(<ConversationView workspace={1} id={id} backHref="/" onChanged={() => {}} streams={streams.factory} />)
  return calls
}

const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement

test('a My Files citation becomes an attached file with its version, which the send carries', async () => {
  citeInConversation(commit, 1, 7, { file })
  const calls = open()

  await screen.findByText('plan.md')
  expect(box().value).toBe('')
  fireEvent.change(box(), { target: { value: 'read it' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Send' }))

  await waitFor(() => expect(calls.filter(isNonPresencePost)).toHaveLength(1))
  expect(calls.find(isNonPresencePost)?.body).toMatchObject({
    content: 'read it',
    attachments: [{ space: 3, path: file.path, version: file.version }],
  })
})

test('a text citation is added to the draft', async () => {
  citeInConversation(commit, 1, 7, { text: '[a](/w/1/knowledge/3%3Aa.md?v=x)' })
  open()

  await waitFor(() => expect(box().value).toBe('[a](/w/1/knowledge/3%3Aa.md?v=x) '))
})

test('a citation for another conversation is not added here', async () => {
  citeInConversation(commit, 1, 8, { file })
  open()

  await screen.findByRole('heading', { name: 'Talk' })
  expect(screen.queryByText('plan.md')).toBeNull()
  expect(box().value).toBe('')
})
