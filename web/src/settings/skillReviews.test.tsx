// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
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

test('authors see their feedback without operator controls', async () => {
  setup(false)
  expect(screen.queryByRole('tab', { name: 'Review queue' })).toBeNull()
  fireEvent.click(screen.getByRole('tab', { name: 'My submissions' }))
  fireEvent.click(await screen.findByText(/Refused · skill-anonymous/))
  expect(screen.getByText('Needs more detail')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
})

test('operators must complete the checklist and give feedback before approval', async () => {
  const writes = setup(true)
  fireEvent.click(screen.getByRole('tab', { name: 'Review queue' }))
  fireEvent.click(await screen.findByText(/Pending · skill-anonymous/))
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
