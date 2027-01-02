// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import { WorkspaceAdmin } from '../apps/admin'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { AgentSetupHint } from './AgentSetupHint'
import { ConversationStart } from './ConversationStart'
import { ConversationsPage } from './ConversationsPage'
import type { ModelProvider } from './ModelPicker'

const ready: ModelProvider = {
  provider: 'ws1-a',
  name: 'A',
  scope: 'workspace',
  state: 'ready',
  models: [{ id: 'm', name: 'm', state: 'ready' }],
}
const unusable: ModelProvider = {
  provider: 'cli-claude',
  name: 'Claude Code',
  scope: 'cli',
  state: 'needs_setup',
  reason: 'cli_not_connected',
  models: [{ id: 'default', name: 'default', state: 'needs_setup', reason: 'cli_not_connected' }],
}

const MEMBER = 'No agent is available yet. Ask a workspace admin to connect one.'

const asRole = (admin: boolean, providers: ModelProvider[]) =>
  render(
    <WorkspaceAdmin value={admin}>
      <AgentSetupHint workspace={1} providers={providers} />
    </WorkspaceAdmin>,
  )

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations'))
afterEach(cleanup)

test('an admin without any agent reads what to set up, with links to AI services and coding agents', () => {
  asRole(true, [])
  expect(screen.getByText(/No agent is available yet\./).textContent).toContain('Workspace admin → AI services')
  expect(screen.getByRole('link', { name: 'Connect an AI service' }).getAttribute('href')).toBe('/w/1/admin/providers')
  expect(screen.getByRole('link', { name: 'coding agent' }).getAttribute('href')).toBe('/w/1/admin/cli-accounts')
  expect(screen.queryByText(MEMBER)).toBeNull()
})

test('a member without any agent reads whom to ask and gets no link', () => {
  asRole(false, [])
  expect(screen.getByText(MEMBER)).toBeTruthy()
  expect(screen.queryByRole('link')).toBeNull()
})

test.each([true, false])('a configured but unusable service does not count as ready (admin: %s)', (admin) => {
  asRole(admin, [unusable])
  expect(screen.getByText(/No agent is available yet\./)).toBeTruthy()
})

test.each([true, false])('when an agent is ready nothing is shown (admin: %s)', (admin) => {
  const { container } = asRole(admin, [unusable, ready])
  expect(container.textContent).toBe('')
})

const byRole = (admin: boolean) =>
  render(
    <WorkspaceAdmin value={admin}>
      <AgentSetupHint workspace={1} providers={[]} policy />
    </WorkspaceAdmin>,
  )

test('an admin whose agent policy leaves no agent reads why and where to change it', () => {
  const { container } = byRole(true)
  expect(container.textContent).toContain('agent policy doesn’t allow any of the agents')
  expect(screen.getByRole('link', { name: 'Connect an AI service' }).getAttribute('href')).toBe('/w/1/admin/providers')
  expect(screen.getByRole('link', { name: 'agent policy' }).getAttribute('href')).toBe('/w/1/admin/agent-policy')
  expect(screen.queryByRole('link', { name: 'coding agent' })).toBeNull()
})

test('a member whose agent policy leaves no agent reads why and whom to ask', () => {
  const { container } = byRole(false)
  expect(container.textContent).toContain('agent policy doesn’t allow any of the agents')
  expect(container.textContent).toContain('Ask a workspace admin')
  expect(screen.queryByRole('link')).toBeNull()
})

const pending = (workspace: number, expected?: boolean, providers?: ModelProvider[]) => (
  <WorkspaceAdmin value={true}>
    <AgentSetupHint workspace={workspace} providers={providers} expected={expected} />
  </WorkspaceAdmin>
)

test('before the answer its room is kept only when it is expected, and is given back when an agent is ready', () => {
  const { container, rerender } = render(pending(71))
  expect(container.textContent).toBe('')
  rerender(pending(71, true))
  const held = container.querySelector('p')
  expect(held?.getAttribute('aria-hidden')).toBe('true')
  expect(held?.className).toBe('agent-setup-held')
  rerender(pending(71, true, []))
  expect(container.querySelector('p')?.hasAttribute('aria-hidden')).toBe(false)
  rerender(pending(71, true, [ready]))
  expect(container.textContent).toBe('')
})

test('the last answer of this session decides whether its room is kept', () => {
  render(pending(72, false, [])).unmount()
  const lacking = render(pending(72))
  expect(lacking.container.querySelector('.agent-setup-held')).toBeTruthy()
  lacking.unmount()
  render(pending(72, true, [ready])).unmount()
  expect(render(pending(72, true)).container.textContent).toBe('')
})

const emptyList = (admin: boolean, providers: ModelProvider[], policy = false) => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/models': { body: { providers, default: null, policy_leaves_none: policy } },
  })
  render(
    <WorkspaceAdmin value={admin}>
      <ConversationsPage workspace={1} streams={fakeStreams().factory} />
    </WorkspaceAdmin>,
  )
}

test('the empty conversations page tells an admin what to set up when no agent is usable', async () => {
  emptyList(true, [unusable])
  expect(await screen.findByRole('link', { name: 'Connect an AI service' })).toBeTruthy()
  expect(screen.queryByText(MEMBER)).toBeNull()
})

test('the empty conversations page says that the agent policy leaves no agent', async () => {
  emptyList(false, [], true)
  expect(await screen.findByText(/agent policy doesn’t allow any of the agents/)).toBeTruthy()
  expect(screen.queryByText(MEMBER)).toBeNull()
})

test('the empty conversations page tells a member to ask an admin when no agent is usable', async () => {
  emptyList(false, [])
  expect(await screen.findByText(MEMBER)).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Connect an AI service' })).toBeNull()
})

test.each([true, false])(
  'the empty conversations page shows no setup sentence once an agent is ready (admin: %s)',
  async (admin) => {
    emptyList(admin, [ready])
    await screen.findByText('Ask the agent')
    await waitFor(() => expect(screen.queryByText(/No agent is available yet/)).toBeNull())
    expect(screen.queryByRole('link', { name: 'Connect an AI service' })).toBeNull()
  },
)

test('a new conversation with only a service that needs sign-in keeps its examples, as the choices rule has it', () => {
  render(
    <WorkspaceAdmin value>
      <ConversationStart
        reader={false}
        workspace={1}
        providers={[unusable]}
        buildApps={false}
        browse={false}
        attach={false}
      />
    </WorkspaceAdmin>,
  )
  expect(screen.getByText('Find something in Files & Docs and summarise it')).toBeTruthy()
  expect(screen.queryByText(/No agent is available yet/)).toBeNull()
})
