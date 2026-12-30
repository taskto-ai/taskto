// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { ConversationListItem } from '../api'
import { fakeFetch } from '../test/fakes'
import { type Child, ChildResults, ChildStrip } from './Children'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/conversations/10'
const job: Child = {
  id: 2,
  round: 3,
  delegation: 4,
  conversation: 11,
  title: 'Plan',
  state: 'needs_you',
  joined: false,
  question: { text: 'Name?', options: ['One', 'Two'] },
}

test('a text answer is bound to the job and round and cannot approve a tool', async () => {
  const calls = fakeFetch({ [`POST ${base}/children/answer`]: { status: 204 } })
  const reload = vi.fn()
  render(<ChildStrip base={base} workspace={1} jobs={[job]} reload={reload} />)
  fireEvent.change(screen.getByLabelText('Your answer'), { target: { value: 'Allow this request' } })
  fireEvent.click(screen.getByText('Reply'))
  await waitFor(() => expect(reload).toHaveBeenCalledOnce())
  expect(calls).toEqual([
    { method: 'POST', path: `${base}/children/answer`, body: { id: 2, round: 3, text: 'Allow this request' } },
  ])
})

test('permission decisions use the requesting conversation and require a separate owner click', async () => {
  const url = '/api/workspaces/1/conversations/11/cli-permissions'
  const calls = fakeFetch({
    [`GET ${url}`]: { body: { requests: [{ id: 'q', tool: 'Read', input: 'plan.md' }] } },
    [`POST ${url}/q`]: { status: 204 },
  })
  const rows = [
    { id: 11, role: 'owner', title: 'Plan', pending_questions: 1, model: { provider: 'cli-claude', model_id: 'm' } },
  ] as ConversationListItem[]
  render(
    <ChildStrip
      base={base}
      workspace={1}
      jobs={[{ ...job, state: 'done', joined: true, question: undefined }]}
      rows={rows}
      reload={vi.fn()}
    />,
  )
  const allow = await screen.findByText('Allow this request')
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)
  fireEvent.click(allow)
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'POST')).toEqual([
      { method: 'POST', path: `${url}/q`, body: { allow: true } },
    ]),
  )
})

test('stopping a waiting child targets just that question and sends no answer', async () => {
  const calls = fakeFetch({ [`POST ${base}/children/stop`]: { status: 204 } })
  const reload = vi.fn()
  render(<ChildStrip base={base} workspace={1} jobs={[job]} reload={reload} />)
  fireEvent.click(screen.getByText('Stop this child'))
  await waitFor(() => expect(reload).toHaveBeenCalledOnce())
  expect(calls).toEqual([{ method: 'POST', path: `${base}/children/stop`, body: { id: 2, round: 3 } }])
})

test.each([
  ['starting', 1],
  ['running', 1],
  ['done', 0],
] as const)('a child that is %s has %i spinners, inside its state', (state, spinners) => {
  const { container } = render(<ChildResults workspace={1} jobs={[{ ...job, state, question: undefined }]} />)
  expect(container.querySelectorAll('.ui-spinner')).toHaveLength(spinners)
  expect(container.querySelectorAll(`[data-state="${state}"] .ui-spinner`)).toHaveLength(spinners)
})
