// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { ConversationListItem } from '../api'
import { fakeFetch } from '../test/fakes'
import { type Child, ChildResults, ChildStrip } from './Children'
import { Composer } from './Composer'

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

const account = { account: 'claude-2.96', cli: 'claude', label: 'Work', number: 2 }
const composer = (accounts = [account]) => (
  <Composer base={base} workspace={1} canDelegate childAccounts={accounts} onSent={() => {}} />
)
const sent = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.path === `${base}/messages`)
const box = () => document.querySelector('textarea') as HTMLTextAreaElement
const write = () => fireEvent.change(box(), { target: { value: 'Open one' } })
const allowChildren = () => fireEvent.click(screen.getByLabelText('Allow child conversations for this message'))
const submit = () => fireEvent.submit(box().closest('form') as HTMLFormElement)

test('allowing child conversations chooses no account, and an account is a choice of its own', async () => {
  const calls = fakeFetch({ [`POST ${base}/messages`]: { status: 202, body: { submission_id: 1 } } })
  render(composer())
  expect(screen.queryByLabelText('Coding agent account for child conversations')).toBeNull()
  write()
  allowChildren()
  submit()
  await waitFor(() => expect(sent(calls)).toHaveLength(1))
  expect(sent(calls)[0].body).toMatchObject({ delegate: true })
  expect(sent(calls)[0].body).not.toHaveProperty('coding_account')

  await waitFor(() => expect(box().value).toBe(''))
  write()
  allowChildren()
  fireEvent.change(screen.getByLabelText('Coding agent account for child conversations'), {
    target: { value: 'claude-2.96' },
  })
  submit()
  await waitFor(() => expect(sent(calls)).toHaveLength(2))
  expect(sent(calls)[1].body).toMatchObject({ delegate: true, coding_account: 'claude-2.96' })

  await waitFor(() => expect(box().value).toBe(''))
  allowChildren()
  const again = screen.getByLabelText('Coding agent account for child conversations') as HTMLSelectElement
  expect(again.value).toBe('')
})

test('with no account offered by the server the message box says nothing about coding agents', () => {
  fakeFetch({})
  render(composer([]))
  allowChildren()
  expect(screen.queryByLabelText('Coding agent account for child conversations')).toBeNull()
  expect(screen.queryByText(/coding agent/i)).toBeNull()
})

test('an allowed account is named and can be taken back with no child running', async () => {
  const calls = fakeFetch({ [`POST ${base}/children/withdraw-account`]: { status: 204 } })
  const reload = vi.fn()
  render(
    <ChildStrip
      base={base}
      workspace={1}
      jobs={[]}
      reload={reload}
      allowed={[{ delegation: 4, account: 'claude-2.96' }]}
      accounts={[account]}
    />,
  )
  expect(screen.getByText(/Child conversations may use your account .*Work/)).toBeTruthy()
  fireEvent.click(screen.getByText('Take back'))
  await waitFor(() => expect(reload).toHaveBeenCalledOnce())
  expect(calls).toEqual([{ method: 'POST', path: `${base}/children/withdraw-account`, body: { delegation: 4 } }])
})
