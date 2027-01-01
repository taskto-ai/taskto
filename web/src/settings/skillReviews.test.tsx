// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { pick } from '../test/select'
import { SkillsTab } from './SkillsTab'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const base = '/api/me/workspaces/1/skills'
const reviews = '/api/workspaces/1/skill-reviews'
const copy = {
  id: 'skill-anonymous',
  title: 'A clear summary',
  version: 2,
  description: 'Summarize',
  body: 'Use only the supplied text.',
  entry: '{}',
}
const item = { id: 18, state: 'pending', mine: false, message: '', package: copy }
function setup(operator: boolean) {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/skills': { body: { skills: [] } },
    [`GET ${base}`]: {
      body: {
        skills: [
          {
            id: 7,
            name: 'notes',
            title: 'Private notes',
            description: 'PrivateCo',
            body: 'original',
            enabled: true,
            scope: 'user',
            origin: '',
          },
        ],
      },
    },
    [`GET ${base}/7/submission`]: { body: { package: copy, revision: 'checked', pending: false } },
    [`POST ${base}/7/submission`]: { status: 204 },
    [`GET ${reviews}?queue=0`]: {
      body: { reviews: [{ ...item, mine: true, state: 'refused', message: 'Needs more detail' }], more: false },
    },
    [`GET ${reviews}?queue=1`]: { body: { reviews: [item], more: false } },
    [`POST ${reviews}/18`]: { status: 204 },
  })
  render(<SkillsTab workspace={1} scope="mine" operator={operator} />)
  return () => calls.filter((c) => c.method === 'POST')
}

test('community preview is local until checked and sends only its revision', async () => {
  const writes = setup(false)
  fireEvent.click(await screen.findByRole('button', { name: /Submit skill/ }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText(copy.body)).toBeTruthy()
  expect(dialog.queryByText('PrivateCo')).toBeNull()
  const send = dialog.getByRole('button', { name: 'Send for review' })
  fireEvent.click(send)
  expect(writes()).toEqual([])
  fireEvent.click(dialog.getByRole('checkbox'))
  fireEvent.click(send)
  expect(await dialog.findByText(/Waiting for review/)).toBeTruthy()
  expect(writes()).toMatchObject([
    { path: `${base}/7/submission?locale=en`, body: { revision: 'checked', confirm: true } },
  ])
  expect(Object.keys(writes()[0].body as object).sort()).toEqual(['confirm', 'revision'])
})

test('a stale preview reloads the copy and asks for the confirmation again', async () => {
  let revision = 'old'
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/skills': { body: { skills: [] } },
    [`GET ${base}`]: {
      body: {
        skills: [
          {
            id: 7,
            name: 'notes',
            title: 'Notes',
            description: '',
            body: 'x',
            enabled: true,
            scope: 'user',
            origin: '',
          },
        ],
      },
    },
    [`GET ${base}/7/submission?locale=en`]: () => ({
      body: { package: { ...copy, body: `Copy ${revision}` }, revision, pending: false },
    }),
    [`POST ${base}/7/submission?locale=en`]: () => {
      const stale = revision === 'old'
      revision = 'new'
      return stale
        ? { status: 409, body: { error: 'review the current copy', code: 'skill_preview_stale' } }
        : { status: 204 }
    },
    [`GET ${reviews}?queue=0`]: { body: { reviews: [], more: false } },
  })
  render(<SkillsTab workspace={1} scope="mine" operator={false} />)
  fireEvent.click(await screen.findByRole('button', { name: /Submit skill/ }))
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByText('Copy old')
  const checkbox = dialog.getByRole('checkbox') as HTMLInputElement
  fireEvent.click(checkbox)
  fireEvent.click(dialog.getByRole('button', { name: 'Send for review' }))
  expect(await dialog.findByText('Copy new')).toBeTruthy()
  await waitFor(() => expect(checkbox.checked).toBe(false))
  expect(dialog.getByText(/changed after the copy you checked/)).toBeTruthy()
  const send = dialog.getByRole('button', { name: 'Send for review' }) as HTMLButtonElement
  expect(send.disabled).toBe(true)
  fireEvent.click(checkbox)
  fireEvent.click(send)
  expect(await dialog.findByText(/Waiting for review/)).toBeTruthy()
  const posts = calls.filter((c) => c.method === 'POST')
  expect(posts.map((c) => (c.body as { revision: string }).revision)).toEqual(['old', 'new'])
})

test('a transient failure leaves Send available to try again', async () => {
  let failures = 1
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/skills': { body: { skills: [] } },
    [`GET ${base}`]: {
      body: {
        skills: [
          {
            id: 7,
            name: 'notes',
            title: 'Notes',
            description: '',
            body: 'x',
            enabled: true,
            scope: 'user',
            origin: '',
          },
        ],
      },
    },
    [`GET ${base}/7/submission?locale=en`]: { body: { package: copy, revision: 'checked', pending: false } },
    [`POST ${base}/7/submission?locale=en`]: () =>
      failures-- > 0 ? { status: 500, body: { error: 'boom', code: 'internal' } } : { status: 204 },
    [`GET ${reviews}?queue=0`]: { body: { reviews: [], more: false } },
  })
  render(<SkillsTab workspace={1} scope="mine" operator={false} />)
  fireEvent.click(await screen.findByRole('button', { name: /Submit skill/ }))
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByText(copy.body)
  fireEvent.click(dialog.getByRole('checkbox'))
  const send = dialog.getByRole('button', { name: 'Send for review' }) as HTMLButtonElement
  fireEvent.click(send)
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
  expect(dialog.queryByText(/Waiting for review/)).toBeNull()
  await waitFor(() => expect(send.disabled).toBe(false))
  fireEvent.click(send)
  expect(await dialog.findByText(/Waiting for review/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(2)
})

test('authors see their feedback without operator controls', async () => {
  setup(false)
  expect(screen.queryByRole('option', { name: 'Review queue' })).toBeNull()
  pick(screen.getByRole('option', { name: 'My submissions' }))
  fireEvent.click(await screen.findByText(/Refused, skill-anonymous/))
  expect(screen.getByText('Needs more detail')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
})

test('operators must complete the checklist and give feedback before approval', async () => {
  const writes = setup(true)
  pick(screen.getByRole('option', { name: 'Review queue' }))
  fireEvent.click(await screen.findByText(/Pending, skill-anonymous/))
  const approve = screen.getByRole('button', { name: 'Approve' })
  fireEvent.click(approve)
  fireEvent.change(screen.getByLabelText('Feedback for the author'), { target: { value: 'Ready' } })
  fireEvent.click(approve)
  expect(writes()).toEqual([])
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(approve)
  await waitFor(() =>
    expect(writes()).toMatchObject([
      { path: `${reviews}/18`, body: { message: 'Ready', checked: true, state: 'approved' } },
    ]),
  )
})
