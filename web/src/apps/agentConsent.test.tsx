// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { useAgentConsent } from './AgentConsent'

const base = '/api/workspaces/1/spaces/2/apps/1'
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
function Harness() {
  const consent = useAgentConsent(base, 1, true)
  return (
    <>
      {consent.dialog}
      <button
        type="button"
        onClick={async () => {
          if (await consent.ask()) await fetch('/submit', { method: 'POST' })
        }}
      >
        Submit
      </button>
      <button
        type="button"
        onClick={async () => {
          if (await consent.ask(true)) await fetch('/retry', { method: 'POST' })
        }}
      >
        Retry
      </button>
      <button type="button" onClick={consent.revoke}>
        Revoke
      </button>
    </>
  )
}
function setup() {
  return fakeFetch({
    [`GET ${base}/agent-consent`]: { body: { granted: false } },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          {
            provider: 'u1-_computer7',
            scope: 'computer',
            name: 'Laptop',
            models: [{ id: 'own', name: 'Laptop model' }],
          },
          { provider: 'cli-codex', scope: 'cli', name: 'CLI', models: [{ id: 'cli', name: 'CLI model' }] },
          { provider: 'user-1', scope: 'user', name: 'Account', models: [{ id: 'model', name: 'Model' }] },
          { provider: 'ws-1', scope: 'workspace', name: 'Team', models: [{ id: 'team', name: 'Team model' }] },
          { provider: 'server', scope: 'instance', name: 'Server', models: [{ id: 'server', name: 'Server model' }] },
        ],
      },
    },
    [`PUT ${base}/agent-consent`]: { body: { granted: true, provider: 'user-1', model_id: 'model' } },
    [`DELETE ${base}/agent-consent`]: { status: 204 },
    'POST /submit': { body: {} },
    'POST /retry': { body: {} },
  })
}
test('allow chooses a non-CLI model before submitting, and revoke deletes consent', async () => {
  const calls = setup()
  render(<Harness />)
  fireEvent.click(screen.getByText('Submit'))
  expect(await screen.findByRole('option', { name: 'Model' })).toBeTruthy()
  expect(screen.queryByText('CLI model')).toBeNull()
  expect(screen.queryByText('Laptop model')).toBeNull()
  expect(screen.getByText('Uses your AI service account “Account”. Any charges go to that account.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Model and account'), { target: { value: JSON.stringify(['ws-1', 'team']) } })
  expect(screen.getByText('Uses the workspace AI service account “Team”. Any charges go to that account.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Model and account'), {
    target: { value: JSON.stringify(['server', 'server']) },
  })
  expect(
    screen.getByText('Uses the server AI service “Server”. Any charges go to its configured account.'),
  ).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Model and account'), {
    target: { value: JSON.stringify(['user-1', 'model']) },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Allow' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/submit')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ provider: 'user-1', model_id: 'model' })
  expect(calls.findIndex((c) => c.method === 'PUT')).toBeLessThan(calls.findIndex((c) => c.path === '/submit'))
  fireEvent.click(screen.getByText('Revoke'))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
})
test('retry asks for consent and cancel does not retry', async () => {
  const calls = setup()
  render(<Harness />)
  fireEvent.click(screen.getByText('Retry'))
  await screen.findByRole('option', { name: 'Model' })
  fireEvent.click(screen.getByText('Cancel'))
  expect(calls.some((c) => c.path === '/retry')).toBe(false)
  fireEvent.click(screen.getByText('Retry'))
  await screen.findByRole('option', { name: 'Model' })
  fireEvent.click(screen.getByRole('button', { name: 'Allow and retry' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/retry')).toBe(true))
})
