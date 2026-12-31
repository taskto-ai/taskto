// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { ConversationListItem } from '../api'
import { fakeFetch } from '../test/fakes'
import { type Child, ChildResults, ChildStrip, useChildAccounts, useFamily } from './Children'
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
  fireEvent.change(screen.getByLabelText('Your answer: Plan'), { target: { value: 'Allow this request' } })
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
      jobs={[{ ...job, state: 'running', question: undefined }]}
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

test('a failed child says why and never shows as an answer', () => {
  const failed: Child = { ...job, state: 'failed', question: undefined, cli: 'claude', result: 'effects_unknown' }
  const { rerender } = render(<ChildResults jobs={[failed]} workspace={1} />)
  expect(screen.getByText('Failed')).toBeTruthy()
  expect(screen.getByText(/It may have done part of the work/)).toBeTruthy()
  rerender(<ChildResults jobs={[{ ...failed, result: 'something new' }]} workspace={1} />)
  expect(screen.queryByText(/conversations\.children/)).toBeNull()
  rerender(<ChildResults jobs={[{ ...failed, state: 'done', reply: 'Fixed it' }]} workspace={1} />)
  expect(screen.getByText('Fixed it')).toBeTruthy()
  expect(screen.queryByText(/part of the work/)).toBeNull()
})

test('every reason a coding child ended without a reply has words of its own', () => {
  const reasons = {
    login_required: /signed out or changed/,
    limit: /usage limit/,
    budget: /monthly spending limit/,
    unavailable: /was not available/,
    stopped: /reply was stopped/,
    approval_expired: /not answered in time/,
    effects_unknown: /may have done part of the work/,
    space_lost: /can no longer edit the space/,
    worker_outdated: /older than this server/,
    not_allowed: /sharing, access or the workspace rules/,
  }
  const child: Child = { ...job, question: undefined, cli: 'claude' }
  for (const [result, words] of Object.entries(reasons)) {
    const { unmount } = render(<ChildResults jobs={[{ ...child, state: 'failed', result }]} workspace={1} />)
    expect(screen.getByText(words)).toBeTruthy()
    unmount()
  }
  const { rerender } = render(
    <ChildResults jobs={[{ ...child, state: 'stopped', result: 'space_lost' }]} workspace={1} />,
  )
  expect(screen.getByText(reasons.space_lost)).toBeTruthy()
  rerender(<ChildResults jobs={[{ ...child, state: 'stopped', result: 'stopped' }]} workspace={1} />)
  expect(screen.queryByText(reasons.stopped)).toBeNull()
  rerender(<ChildResults jobs={[{ ...child, state: 'done', reply: 'Fixed it', result: 'limit' }]} workspace={1} />)
  expect(screen.queryByText(reasons.limit)).toBeNull()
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
      allowed={[{ delegation: 4, account: 'claude-2.96', message: 'Open one', chosen_at: '2026-01-05T10:00:00.000Z' }]}
      accounts={[account]}
    />,
  )
  expect(screen.getByText(/Child conversations of “Open one” .* may use your account .*Work/)).toBeTruthy()
  fireEvent.click(screen.getByText('Take back'))
  await waitFor(() => expect(reload).toHaveBeenCalledOnce())
  expect(calls).toEqual([{ method: 'POST', path: `${base}/children/withdraw-account`, body: { delegation: 4 } }])
})

test('two choices of one account are told apart, in the accessible name too', async () => {
  const calls = fakeFetch({ [`POST ${base}/children/withdraw-account`]: { status: 204 } })
  const allowed = [
    { delegation: 4, account: 'claude-2.96', message: 'Compare the drafts', chosen_at: '2026-01-05T10:00:00.000Z' },
    { delegation: 5, account: 'claude-2.96', message: 'Fix the tests', chosen_at: '2026-01-05T11:30:00.000Z' },
  ]
  render(<ChildStrip base={base} workspace={1} jobs={[]} reload={() => {}} allowed={allowed} accounts={[account]} />)
  const names = screen.getAllByRole('button').map((b) => b.getAttribute('aria-label') ?? '')
  expect(names[0]).toMatch(/^Take back .*Work.*“Compare the drafts” \(.*:00.*\)/)
  expect(names[1]).toMatch(/^Take back .*Work.*“Fix the tests” \(.*:30.*\)/)
  expect(screen.getByText(/“Compare the drafts”/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: /Fix the tests/ }))
  await waitFor(() => expect(calls).toHaveLength(1))
  expect(calls[0].body).toEqual({ delegation: 5 })
})

function Offered() {
  const offered = useChildAccounts(1, true)
  return (
    <Composer
      base={base}
      workspace={1}
      canDelegate
      childAccounts={offered.accounts}
      reloadChildAccounts={offered.reload}
      onSent={() => {}}
    />
  )
}
const listUrl = '/api/workspaces/1/conversations/child-accounts'
const picker = () => screen.findByLabelText<HTMLSelectElement>('Coding agent account for child conversations')
const offeredNow = async () => Array.from((await picker()).options, (o) => o.value)

test('the accounts are read again when the window gets the focus', async () => {
  const routes = { [`GET ${listUrl}`]: { body: { accounts: [account] } } }
  fakeFetch(routes)
  render(<Offered />)
  allowChildren()
  expect(await offeredNow()).toEqual(['', 'claude-2.96'])
  routes[`GET ${listUrl}`] = { body: { accounts: [{ ...account, account: 'claude-2.97' }] } }
  fireEvent.focus(window)
  await waitFor(async () => expect(await offeredNow()).toEqual(['', 'claude-2.97']))
})

test('a refused account is replaced in the picker without leaving the page', async () => {
  const routes: Parameters<typeof fakeFetch>[0] = {
    [`GET ${listUrl}`]: { body: { accounts: [account] } },
    [`POST ${base}/messages`]: { status: 409, body: { error: 'x', code: 'child_account_unavailable' } },
  }
  fakeFetch(routes)
  render(<Offered />)
  write()
  allowChildren()
  fireEvent.change(await picker(), { target: { value: 'claude-2.96' } })
  routes[`GET ${listUrl}`] = { body: { accounts: [{ ...account, account: 'claude-2.97' }] } }
  submit()
  await waitFor(async () => expect(await offeredNow()).toEqual(['', 'claude-2.97']))
  expect((await picker()).value).toBe('')
  expect(box().value).toBe('Open one')
})

const coding: Child = {
  ...job,
  id: 5,
  conversation: 12,
  title: 'Fix',
  state: 'needs_permission',
  question: undefined,
  cli: 'claude',
  account: 'claude-2.96',
}
const permissionUrl = '/api/workspaces/1/conversations/12/cli-permissions'
const oneRequest = { body: { requests: [{ id: 'q', tool: 'Bash', input: 'make test' }] } }
const strip = (jobs: Child[], more: Partial<Parameters<typeof ChildStrip>[0]> = {}) => (
  <ChildStrip base={base} workspace={1} jobs={jobs} accounts={[account]} reload={vi.fn()} {...more} />
)

test('a question for information and one for permission are blocks of their own with their own answers', async () => {
  fakeFetch({ [`GET ${permissionUrl}`]: oneRequest })
  render(strip([job, coding]))
  const asks = within(screen.getByRole('region', { name: 'Question from Plan' }))
  const acts = within(screen.getByRole('region', { name: 'Claude Code asks for permission in Fix' }))
  expect(screen.getByText('Waiting for you (2)')).toBeTruthy()
  await acts.findByText('Allow this request')
  expect(acts.queryByRole('textbox')).toBeNull()
  expect(acts.getByText('Waits for your permission')).toBeTruthy()
  expect(acts.getByText(/Work/)).toBeTruthy()
  expect(asks.getByRole('textbox')).toBeTruthy()
  expect(asks.queryByText('Allow this request')).toBeNull()
  expect(asks.getByText('Waits for your answer')).toBeTruthy()
})

test('a running child names its coding agent and account while it works', () => {
  render(strip([{ ...coding, state: 'running' }]))
  const item = within(screen.getByRole('listitem'))
  expect(item.getByRole('link', { name: 'Fix' })).toBeTruthy()
  expect(item.getByText(/Claude Code.*Work/)).toBeTruthy()
})

test('an answer to a question that is gone is kept on the screen and said not to be sent', async () => {
  fakeFetch({
    [`POST ${base}/children/answer`]: { status: 409, body: { error: 'x', code: 'child_question_gone' } },
  })
  const { rerender } = render(strip([job]))
  fireEvent.change(screen.getByLabelText('Your answer: Plan'), { target: { value: 'Blue sky' } })
  fireEvent.click(screen.getByText('Reply'))
  expect(await screen.findByText(/This question can no longer be answered/)).toBeTruthy()
  expect(screen.getByText('Blue sky')).toBeTruthy()
  expect(screen.queryByLabelText('Your answer: Plan')).toBeNull()
  rerender(strip([{ ...job, state: 'done', joined: true, question: undefined }]))
  expect(screen.getByText('Blue sky')).toBeTruthy()
  fireEvent.click(screen.getByText('Close'))
  expect(screen.queryByText('Blue sky')).toBeNull()
})

test('a question that disappears while its answer is typed says so, but a failed read is not that', () => {
  fakeFetch({})
  const { rerender } = render(strip([job]))
  fireEvent.change(screen.getByLabelText('Your answer: Plan'), { target: { value: 'Blue sky' } })
  rerender(strip([], { known: false }))
  expect(screen.queryByText(/can no longer be answered/)).toBeNull()
  rerender(strip([job]))
  expect((screen.getByLabelText('Your answer: Plan') as HTMLInputElement).value).toBe('Blue sky')
  rerender(strip([{ ...job, state: 'running', question: undefined }]))
  expect(screen.getByText(/can no longer be answered/)).toBeTruthy()
  expect(screen.getByText('Blue sky')).toBeTruthy()
})

test('a server error keeps the question open', async () => {
  fakeFetch({ [`POST ${base}/children/answer`]: { status: 500, body: { error: 'x', code: 'internal' } } })
  render(strip([job]))
  fireEvent.change(screen.getByLabelText('Your answer: Plan'), { target: { value: 'Blue sky' } })
  fireEvent.click(screen.getByText('Reply'))
  await screen.findByRole('alert')
  expect(screen.queryByText(/can no longer be answered/)).toBeNull()
  expect((screen.getByLabelText('Your answer: Plan') as HTMLInputElement).value).toBe('Blue sky')
})

test('a permission request that is gone says that the choice was not used', async () => {
  fakeFetch({
    [`GET ${permissionUrl}`]: oneRequest,
    [`POST ${permissionUrl}/q`]: { status: 404, body: { error: 'x' } },
  })
  render(strip([coding]))
  fireEvent.click(await screen.findByText('Allow this request'))
  expect(await screen.findByText(/your choice was not used/)).toBeTruthy()
})

test('after an answer the focus goes to the heading of the strip', async () => {
  fakeFetch({ [`POST ${base}/children/answer`]: { status: 204 } })
  const other = { ...job, id: 7, conversation: 13, title: 'Other' }
  const { rerender } = render(strip([job, other]))
  const one = within(screen.getByRole('region', { name: 'Question from Plan' })).getByText('One')
  one.closest('button')?.focus()
  fireEvent.click(one)
  await waitFor(() => expect((one.closest('button') as HTMLButtonElement).disabled).toBe(true))
  rerender(strip([{ ...job, state: 'running', question: undefined }, other]))
  await waitFor(() => expect(document.activeElement?.textContent).toBe('Waiting for you (1)'))
})

test('a child whose round has ended is not shown as asking, whatever runs in it now', async () => {
  const calls = fakeFetch({ [`GET ${permissionUrl}`]: oneRequest })
  const rows = [
    { id: 12, role: 'owner', pending_questions: 1, model: { provider: 'cli-codex', model_id: 'm' } },
  ] as ConversationListItem[]
  const { container } = render(strip([{ ...coding, state: 'done', joined: true }], { rows }))
  await act(async () => {})
  expect(container.textContent).toBe('')
  expect(calls).toEqual([])
})

test('a text that was typed is kept when a suggested answer comes too late', async () => {
  fakeFetch({
    [`POST ${base}/children/answer`]: { status: 409, body: { error: 'x', code: 'child_question_gone' } },
  })
  const { unmount } = render(strip([job]))
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'Blue sky' } })
  fireEvent.click(screen.getByText('One'))
  await screen.findByText(/can no longer be answered/)
  expect(screen.getByText('Blue sky')).toBeTruthy()
  unmount()
  render(strip([job]))
  fireEvent.click(screen.getByText('One'))
  await screen.findByText(/can no longer be answered/)
  expect(screen.getByText('One')).toBeTruthy()
})

const working: Child = { ...job, state: 'running', question: undefined }
const headingHasFocus = () => {
  expect(document.activeElement?.getAttribute('role')).toBe('status')
  expect(document.activeElement?.textContent).toMatch(/^(Waiting for you|Child conversations in progress)/)
}

test('the focus goes to the heading when the block it was in is answered elsewhere', () => {
  fakeFetch({})
  const other = { ...job, id: 7, conversation: 13, title: 'Other' }
  const { rerender } = render(strip([job, other]))
  within(screen.getByRole('region', { name: 'Question from Plan' }))
    .getByRole('textbox')
    .focus()
  rerender(strip([working, other]))
  headingHasFocus()
})

test('the focus goes to the heading when a permission request is answered elsewhere', async () => {
  const routes: Parameters<typeof fakeFetch>[0] = { [`GET ${permissionUrl}`]: oneRequest }
  fakeFetch(routes)
  const { rerender } = render(strip([coding]))
  ;(await screen.findByText('Allow this request')).closest('button')?.focus()
  expect(document.activeElement?.tagName).toBe('BUTTON')
  rerender(strip([{ ...coding, state: 'running' }]))
  headingHasFocus()
})

test('the focus is left alone when it was not in the block that went away', async () => {
  fakeFetch({})
  const other = { ...job, id: 7, conversation: 13, title: 'Other' }
  const { rerender } = render(strip([job, other]))
  const kept = within(screen.getByRole('region', { name: 'Question from Other' })).getByRole('textbox')
  kept.focus()
  rerender(strip([working, other]))
  expect(document.activeElement).toBe(kept)
  await act(async () => kept.blur())
  rerender(strip([working]))
  expect(document.activeElement).toBe(document.body)
})

test('every control of a child is told apart by its accessible name', async () => {
  const approval = { id: 'ta_1', tool: 'write_doc', class: 'write', input: '{}', input_cut: true }
  fakeFetch({ [`GET ${permissionUrl}`]: { body: { requests: [...oneRequest.body.requests, approval] } } })
  const { container } = render(strip([job, { ...job, id: 7, conversation: 13, title: 'Other' }, coding]))
  await screen.findByText('Allow this request')
  const named = Array.from(container.querySelectorAll('section button, section input, section summary'))
  expect(named.length).toBeGreaterThan(15)
  for (const control of named) {
    const name = control.getAttribute('aria-label') ?? ''
    expect(name).toMatch(/: (Plan|Other|Fix)$/)
    expect(name.startsWith(control.textContent ?? '')).toBe(true)
  }
  expect(screen.getByRole('button', { name: 'Reply: Plan' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Reply: Other' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Allow this request: Fix' })).toBeTruthy()
})

function Asked() {
  const family = useFamily(base, true, true, () => {})
  return strip(family.jobs, { known: family.known, reload: family.reload })
}

test('a children list that answers slower than it is asked for is still shown', async () => {
  vi.useFakeTimers()
  try {
    const calls = fakeFetch({
      [`GET ${base}/children`]: () =>
        new Promise((resolve) => setTimeout(() => resolve({ body: { children: [job] } }), 3200)),
    })
    render(<Asked />)
    await act(() => vi.advanceTimersByTimeAsync(3000))
    fireEvent.focus(window)
    expect(calls).toHaveLength(1)
    await act(() => vi.advanceTimersByTimeAsync(300))
    expect(screen.getByRole('region', { name: 'Question from Plan' })).toBeTruthy()
    expect(calls).toHaveLength(1)
    await act(() => vi.advanceTimersByTimeAsync(2600))
    expect(calls).toHaveLength(2)
    await act(() => vi.advanceTimersByTimeAsync(3300))
    fireEvent.focus(window)
    expect(calls).toHaveLength(3)
  } finally {
    vi.useRealTimers()
  }
})
