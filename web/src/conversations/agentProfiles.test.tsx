// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AgentProfile } from '../api.gen'
import { setPreferences, t } from '../i18n'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { AgentsTab } from '../settings/AgentsTab'
import { isNonPresenceWrite } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { ConversationsPage } from './ConversationsPage'

const base = '/api/workspaces/1/conversations'
const available = 'GET /api/workspaces/1/agents/available'
const saved = { name: 'sales-assistant', title: 'Original guidance', icon: 'shield', scope: 'user' }
const agent = { ...saved, id: 42, title: 'Current guidance', description: 'Prepare proposals' }
const streams = fakeStreams()

function Page() {
  const route = parseRoute(usePath())
  return route?.section === 'settings' ? (
    <AgentsTab workspace={1} scope="mine" />
  ) : (
    <ConversationsPage workspace={1} open={route?.item} streams={streams.factory} />
  )
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  beginSession(1)
  claimDrafts(1)
})

afterEach(async () => {
  cleanup()
  endSession()
  forgetDrafts()
  vi.unstubAllGlobals()
  await setPreferences({ user: 'en' })
})

function openChat(role: string, deleted = false, skillIds: number[] | null = [1, 3]) {
  const row = {
    id: 7,
    workspace_id: 1,
    role,
    title: 'Budget',
    owner: { id: role === 'owner' ? 1 : 2, name: 'Writer' },
    archived_at: null,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    agent: deleted ? saved : { ...saved, id: 42 },
  }
  const calls = fakeFetch({
    [`GET ${base}`]: { body: { conversations: [row] } },
    [`GET ${base}/7`]: {
      body: {
        ...row,
        agent: {
          ...row.agent,
          instructions: '**Private instructions**',
          skills_mode: 'selected',
          skill_ids: skillIds ?? undefined,
        },
      },
    },
    [`GET ${base}/7/members`]: { body: { members: [{ user: { id: 2, name: 'Guest' }, role: 'viewer' }] } },
    [available]: { body: { agents: deleted ? [] : [agent] } },
    'GET /api/me/workspaces/1/skills/available': {
      body: {
        skills: [
          { scope: 'user', id: 1, title: 'Readable', name: 'quote' },
          { scope: 'workspace', id: 2, title: 'Unrelated', name: 'other' },
        ],
      },
    },
    'GET /api/workspaces/1/models': { body: { providers: [] } },
  })
  render(<Page />)
  return calls
}

test.each([true, false])(
  'the owner sees the captured title and guidance while shared even after edits or deletion (deleted %s)',
  async (deleted) => {
    const calls = openChat('owner', deleted)
    const button = await screen.findByRole('button', { name: 'Saved agent details for Original guidance' })
    expect(document.querySelector('.ui-chat-rows')?.textContent).toContain(saved.title)
    fireEvent.click(button)
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.getByText('Private instructions')).toBeTruthy()
    expect(dialog.queryByRole('textbox')).toBeNull()
    expect(await dialog.findByText(/Readable/)).toBeTruthy()
    expect(dialog.queryByText(/Unrelated/)).toBeNull()
    expect(screen.queryByText(agent.title)).toBeNull()
    expect(calls.some((c) => c.path.includes('/agents'))).toBe(false)
  },
)

test.each(['participant', 'viewer'])(
  'a %s never sees private badges, details or a switch control even with stray metadata',
  async (role) => {
    const calls = openChat(role)
    await waitFor(() => expect(screen.getAllByText('Budget').length).toBeGreaterThanOrEqual(2))
    expect(document.body.textContent).not.toContain(saved.title)
    expect(document.body.textContent).not.toContain('Private instructions')
    expect(screen.queryByRole('button', { name: /Choose an agent|Saved agent details/ })).toBeNull()
    expect(calls.some((c) => c.path.includes('/skills') || c.path.includes('/agents'))).toBe(false)
  },
)

test('choosing another agent in a created chat opens a separate unsent draft', async () => {
  const calls = openChat('owner')
  fireEvent.click(await screen.findByRole('button', { name: 'Choose an agent for a new chat' }))
  fireEvent.click(await screen.findByRole('button', { name: agent.title }))
  await screen.findByRole('button', { name: 'Choose an agent, currently Current guidance' })
  expect(window.location.pathname).toMatch(/\/conversations\/new-/)
  expect(calls.filter(isNonPresenceWrite)).toEqual([])
})

test.each(['en', 'pt-BR'])(
  'a saved starter opens once in a preselected draft, ignoring cancelled and unused starters (%s)',
  async (locale) => {
    await setPreferences({ user: locale })
    window.history.replaceState(null, '', '/w/1/settings/agent-profiles')
    const profiles: AgentProfile[] = []
    const mine = '/api/me/workspaces/1/agents'
    const calls = fakeFetch({
      'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
      [`GET ${mine}`]: () => ({ body: { agents: profiles } }),
      [`POST ${mine}`]: ({ body }) => {
        const created = {
          ...(body as AgentProfile),
          id: 42,
          scope: 'user',
          updated_at: '2026-12-01T00:00:00Z',
          enabled: true,
        }
        profiles.push(created)
        return { body: created }
      },
      'GET /api/workspaces/1/agents': { body: { agents: [] } },
      [available]: () => ({
        body: {
          agents: profiles.map(({ id, title, icon, description, name, scope }) => ({
            id,
            title,
            icon,
            description,
            name,
            scope,
          })),
        },
      }),
      [`GET ${base}`]: { body: { conversations: [] } },
      'GET /api/workspaces/1/models': { body: { providers: [] } },
    })
    render(<Page />)
    const button = (name: string) => screen.getByRole('button', { name })
    await waitFor(() => expect((button(t('settings.agents.add')) as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(button(t('settings.agents.add')))
    fireEvent.click(button(t('settings.agents.hr.title')))
    fireEvent.click(button(t('common.cancel')))
    expect(profiles).toHaveLength(0)
    const title = t('settings.agents.sales.title')
    fireEvent.click(button(t('settings.agents.add')))
    fireEvent.click(button(title))
    fireEvent.click(button(t('settings.agents.save')))
    fireEvent.click(
      await screen.findByRole('button', {
        name: t('common.labelFor', { label: t('conversations.profile.new'), name: title }),
      }),
    )
    fireEvent.click(await screen.findByRole('button', { name: t('conversations.profile.with', { title }) }))
    const dialog = within(screen.getByRole('dialog'))
    expect(await dialog.findAllByRole('button', { name: title })).toHaveLength(1)
    expect(dialog.getByRole('button', { name: title }).getAttribute('aria-current')).toBe('true')
    expect(dialog.queryByText(t('settings.agents.hr.title'))).toBeNull()
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  },
)

test('selected mode without an array has no attached skills', async () => {
  const calls = openChat('owner', false, null)
  fireEvent.click(await screen.findByRole('button', { name: 'Saved agent details for Original guidance' }))
  expect(screen.getByText(t('settings.agents.noSkills'))).toBeTruthy()
  expect(calls.some((c) => c.path.includes('/skills'))).toBe(false)
})
