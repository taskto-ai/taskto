// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { GeneralTab } from './GeneralTab'

afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const workspace = { id: 1, name: 'Home', role: 'admin' as const }
const reads = {
  'GET /api/workspaces/1/publications': { body: { public_links: 'off', public_form_daily_cap: 500, publications: [] } },
}

test('saves a name with the name the admin read', async () => {
  beginSession(1)
  const calls = fakeFetch({ ...reads, 'PATCH /api/workspaces/1': { body: { ...workspace, name: 'Studio' } } })
  render(<GeneralTab workspace={workspace} user={1} computers={false} operator={false} />)
  fireEvent.change(screen.getByLabelText('Workspace name'), { target: { value: 'Studio' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ name: 'Studio', current_name: 'Home' }),
  )
})

test('a conflict shows the current name and keeps the draft', async () => {
  beginSession(1)
  fakeFetch({
    ...reads,
    'PATCH /api/workspaces/1': {
      status: 409,
      body: { error: 'changed', code: 'workspace_name_changed', current: 'Team' },
    },
  })
  render(<GeneralTab workspace={workspace} user={1} computers={false} operator={false} />)
  fireEvent.change(screen.getByLabelText('Workspace name'), { target: { value: 'Studio' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText('Another admin changed the name to Team. Review your name and save again.'),
  ).toBeTruthy()
  expect((screen.getByLabelText('Workspace name') as HTMLInputElement).value).toBe('Studio')
})

test('a refresh that renames the workspace keeps the name the draft was based on', async () => {
  beginSession(1)
  const calls = fakeFetch({
    ...reads,
    'PATCH /api/workspaces/1': {
      status: 409,
      body: { error: 'changed', code: 'workspace_name_changed', current: 'Team' },
    },
  })
  const { rerender } = render(<GeneralTab workspace={workspace} user={1} computers={false} operator={false} />)
  fireEvent.change(screen.getByLabelText('Workspace name'), { target: { value: 'Studio' } })
  rerender(<GeneralTab workspace={{ ...workspace, name: 'Team' }} user={1} computers={false} operator={false} />)
  expect((screen.getByLabelText('Workspace name') as HTMLInputElement).value).toBe('Studio')
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect(
    await screen.findByText('Another admin changed the name to Team. Review your name and save again.'),
  ).toBeTruthy()
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ name: 'Studio', current_name: 'Home' })
})

test('an unedited name follows a refresh', async () => {
  beginSession(1)
  fakeFetch(reads)
  const { rerender } = render(<GeneralTab workspace={workspace} user={1} computers={false} operator={false} />)
  rerender(<GeneralTab workspace={{ ...workspace, name: 'Team' }} user={1} computers={false} operator={false} />)
  await waitFor(() => expect((screen.getByLabelText('Workspace name') as HTMLInputElement).value).toBe('Team'))
})

test('a rename does not send the language it did not change', async () => {
  beginSession(1)
  const calls = fakeFetch({ ...reads, 'PATCH /api/workspaces/1': { body: { ...workspace, name: 'Studio' } } })
  render(<GeneralTab workspace={{ ...workspace, locale: 'pt-BR' }} user={1} computers={false} operator={false} />)
  fireEvent.change(screen.getByLabelText('Workspace name'), { target: { value: 'Studio' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ name: 'Studio', current_name: 'Home' })
})

test('a language change does not send the name', async () => {
  beginSession(1)
  const calls = fakeFetch({ ...reads, 'PATCH /api/workspaces/1': { body: { ...workspace, locale: 'pt-BR' } } })
  render(<GeneralTab workspace={workspace} user={1} computers={false} operator={false} />)
  fireEvent.change(screen.getByLabelText('Default language'), { target: { value: 'pt-BR' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ locale: 'pt-BR' })
})
