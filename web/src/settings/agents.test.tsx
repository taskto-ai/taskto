// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { AgentProfile } from '../api.gen'
import { setPreferences, t } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { AgentsTab } from './AgentsTab'

const mine = '/api/me/workspaces/1/agents'
const company = '/api/workspaces/1/agents'
const spaces = '/api/workspaces/1/spaces'
const team = `${spaces}/2/agents`
const profile: AgentProfile = {
  id: 11,
  updated_at: '2026-12-01T00:00:00Z',
  scope: 'user',
  title: 'Writer',
  name: 'writer',
  icon: 'file',
  description: 'Draft quotes',
  instructions: '**Check prices**',
  skills_mode: 'all',
  skill_ids: [],
  enabled: true,
}

function setup(extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    [`GET ${spaces}`]: { body: { spaces: [] } },
    [`GET ${mine}`]: { body: { agents: [] } },
    [`GET ${company}`]: { body: { agents: [] } },
    'GET /api/workspaces/1/skills': {
      body: {
        skills: [
          { id: 4, name: 'quote', title: 'Shared', scope: 'workspace', enabled: true },
          { id: 5, name: 'disabled', title: 'Disabled', scope: 'workspace', enabled: false },
        ],
      },
    },
    [`GET ${spaces}/2/skills`]: {
      body: {
        skills: [
          { id: 2, name: 'quote', title: 'Group', scope: 'space', space_id: 2, enabled: true },
          { id: 6, name: 'retired', title: 'Retired', scope: 'space', space_id: 2, enabled: false },
        ],
      },
    },
    'GET /api/me/workspaces/1/skills/available': {
      body: {
        skills: [
          { id: 1, name: 'own', title: 'Own', scope: 'user' },
          { id: 2, name: 'team', title: 'Group', scope: 'space', space_id: 2 },
          { id: 3, name: 'other', title: 'Elsewhere', scope: 'space', space_id: 3 },
          { id: 4, name: 'company', title: 'Shared', scope: 'workspace' },
          { id: 5, name: 'folder', title: 'Pinned', scope: 'folder', space_id: 2 },
        ],
      },
    },
    ...extra,
  })
}

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: 'en' })
})

const button = (name: string) => screen.getByRole('button', { name })
const click = (name: string) => fireEvent.click(button(name))
const field = (name: string) => screen.getByRole('textbox', { name }) as HTMLInputElement
const fill = (name: string, value: string) => fireEvent.change(field(name), { target: { value } })
async function start() {
  const name = t('settings.agents.add')
  await waitFor(() => expect((button(name) as HTMLButtonElement).disabled).toBe(false))
  click(name)
}

test.each(['en', 'pt-BR'])('all five starters preview in %s and cancel without writes', async (locale) => {
  await setPreferences({ user: locale })
  const calls = setup()
  render(<AgentsTab workspace={1} scope="mine" />)
  for (const [index, key] of (['sales', 'support', 'hr', 'project', 'personalPlan'] as const).entries()) {
    await start()
    const title = t(`settings.agents.${key}.title`)
    if (index === 0) expect(title).toBe(locale === 'en' ? 'Sales assistant' : 'Assistente de vendas')
    click(title)
    expect(field(t('settings.skills.fields.title')).value).toBe(title)
    expect(field(t('settings.agents.name')).value).toBe(
      ['sales-assistant', 'customer-support', 'hr-assistant', 'project-manager', 'personal-assistant'][index],
    )
    expect(field(t('settings.agents.description')).value).toBeTruthy()
    const guidance = field(t('settings.skills.fields.body')).value
    expect(guidance.length).toBeGreaterThan(150)
    if (key === 'sales') {
      expect(guidance).toContain(
        locale === 'en' ? 'What is the unit price and currency?' : 'Qual é o preço unitário e em qual moeda?',
      )
      expect(guidance).toContain(locale === 'en' ? 'wait for the answer' : 'aguarde a resposta')
    }
    expect(screen.getByRole('radio', { checked: true })).toBeTruthy()
    expect(screen.getByRole('option', { selected: true }).textContent).toBe(t('settings.agents.all'))
    click(t('settings.skills.preview'))
    expect(screen.getByRole('dialog').querySelector('strong')).toBeTruthy()
    click(t('common.cancel'))
  }
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
})

test('a conflict keeps the draft and a second copy starts fresh without a skill or model', async () => {
  let attempts = 0
  const calls = setup({
    [`POST ${mine}`]: ({ body }) =>
      ++attempts === 1 ? { status: 409, body: { code: 'agent_profile_name_taken' } } : { body },
  })
  render(<AgentsTab workspace={1} scope="mine" />)
  await start()
  click('Sales assistant')
  const original = field('Instructions').value
  fill('Instructions', 'Custom')
  click('Save agent')
  await screen.findByRole('alert')
  expect(field('Instructions').value).toBe('Custom')
  fill('Short name', 'my-copy')
  click('Save agent')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  await start()
  click('Sales assistant')
  expect(field('Instructions').value).toBe(original)
  click('Save agent')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  const writes = calls.filter((c) => c.method !== 'GET')
  expect(writes.map((c) => c.method)).toEqual(['POST', 'POST', 'POST'])
  expect(writes[1].body).toEqual({
    name: 'my-copy',
    title: 'Sales assistant',
    description: t('settings.agents.sales.description'),
    icon: 'file',
    instructions: 'Custom',
    skills_mode: 'all',
    skill_ids: [],
  })
  expect(writes[2].body).toMatchObject({ name: 'sales-assistant', instructions: original })
})

test('shared readers inspect guidance and only active writers can create in their team', async () => {
  const calls = setup({
    [`GET ${spaces}`]: {
      body: {
        spaces: [
          { kind: 'private', id: 1, name: 'Private', access: 'write' },
          { kind: 'shared', id: 2, name: 'Design', access: 'write' },
          { kind: 'shared', id: 3, name: 'Archive', access: 'write', archived_at: 'yesterday' },
          { kind: 'shared', id: 4, name: 'Read', access: 'read' },
        ],
      },
    },
    [`GET ${team}`]: { body: { agents: [] } },
    [`GET ${spaces}/3/agents`]: { body: { agents: [{ ...profile, title: 'Old' }] } },
    [`GET ${spaces}/4/agents`]: { body: { agents: [profile] } },
    [`GET ${company}`]: { body: { agents: [{ ...profile, title: 'Wide' }] } },
    [`POST ${team}`]: { body: profile },
  })
  render(<AgentsTab workspace={1} scope="mine" />)
  await screen.findByText('Writer')
  expect(screen.getAllByRole('button', { name: 'New agent' })).toHaveLength(2)
  expect(button('View Old')).toBeTruthy()
  expect(button('View Wide')).toBeTruthy()
  expect(screen.queryByRole('switch')).toBeNull()
  expect(calls.some((c) => c.path === `${spaces}/1/agents`)).toBe(false)
  click('View Writer')
  expect(screen.getByText('Check prices')).toBeTruthy()
  expect(screen.queryByRole('textbox')).toBeNull()
  click('Close')
  fireEvent.click(
    within(screen.getByRole('region', { name: 'Team — Design' })).getByRole('button', { name: 'New agent' }),
  )
  click('Start blank')
  expect(field('Title').value).toBe('')
  expect(field('Instructions').value).toBe('')
  expect(screen.getByRole('dialog').textContent).toContain('Team — Design')
  fill('Title', 'Team plan')
  fill('Short name', 'team-plan')
  fill('Description', 'Plan')
  fill('Instructions', 'é'.repeat(8193))
  expect((button('Save agent') as HTMLButtonElement).disabled).toBe(true)
  fill('Instructions', 'é'.repeat(8192))
  fireEvent.change(screen.getByRole('combobox'), { target: { value: 'selected' } })
  expect(await screen.findAllByRole('checkbox')).toHaveLength(2)
  fireEvent.click(screen.getByRole('checkbox', { name: /Group/ }))
  expect(screen.getByRole('checkbox', { name: /Shared/ })).toBeTruthy()
  click('Save agent')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(calls.find((c) => c.method === 'POST')).toMatchObject({
    path: team,
    body: { skills_mode: 'selected', skill_ids: [2] },
  })
})

test('workspace admins edit company fields, toggle availability and confirm deletion', async () => {
  let agent = { ...profile, scope: 'workspace' }
  const calls = setup({
    [`GET ${company}`]: () => ({ body: { agents: [agent] } }),
    [`PATCH ${company}/11`]: ({ body }) => {
      agent = { ...agent, ...(body as Partial<AgentProfile>) }
      return { body: agent }
    },
    [`DELETE ${company}/11`]: { status: 204 },
  })
  render(<AgentsTab workspace={1} scope="workspace" />)
  await screen.findByText('Writer')
  click('Edit Writer')
  fill('Title', 'Planner')
  fireEvent.change(screen.getByRole('combobox'), { target: { value: 'selected' } })
  expect(await screen.findAllByRole('checkbox')).toHaveLength(1)
  fireEvent.click(screen.getByRole('checkbox', { name: /Shared/ }))
  click('Save agent')
  await screen.findByText('Planner')
  fireEvent.click(screen.getByRole('switch'))
  await screen.findByText('Disabled')
  fireEvent.click(screen.getByRole('switch'))
  await waitFor(() => expect(screen.queryByText('Disabled')).toBeNull())
  click('Delete agent Planner')
  click('Cancel')
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  click('Delete agent Planner')
  click('Delete agent')
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([
    { title: 'Planner', skills_mode: 'selected', skill_ids: [4] },
    { enabled: false },
    { enabled: true },
  ])
  expect(calls.some((c) => c.path === mine || c.path === spaces)).toBe(false)
})

test.each(['workspace', 'space'] as const)(
  'a personal skill with the same name does not hide saved %s attachments',
  async (scope) => {
    const group = scope === 'workspace' ? company : team
    const ids = scope === 'workspace' ? [4] : [4, 2]
    const calls = setup({
      [`GET ${spaces}`]: { body: { spaces: [{ kind: 'shared', id: 2, name: 'Design', access: 'write' }] } },
      [`GET ${group}`]: {
        body: { agents: [{ ...profile, scope, skills_mode: 'selected', skill_ids: ids }] },
      },
      'GET /api/me/workspaces/1/skills/available': {
        body: { skills: [{ id: 1, name: 'quote', title: 'Own', scope: 'user' }] },
      },
    })
    render(<AgentsTab workspace={1} scope={scope === 'workspace' ? 'workspace' : 'mine'} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Edit Writer' }))
    expect(await screen.findAllByRole('checkbox', { checked: true })).toHaveLength(ids.length)
    expect(screen.getAllByRole('checkbox')).toHaveLength(ids.length)
    expect(screen.queryByText('Remove unavailable skills')).toBeNull()
    expect(calls.some((call) => call.path.endsWith('/skills/available'))).toBe(false)
    expect(calls.some((call) => call.path === `${spaces}/2/skills`)).toBe(scope === 'space')
  },
)

test('a personal agent can select across readable scopes and clear the set', async () => {
  const calls = setup({
    [`GET ${mine}`]: { body: { agents: [{ ...profile, skills_mode: 'selected', skill_ids: [2, 99] }] } },
    [`PATCH ${mine}/11`]: { body: profile },
  })
  render(<AgentsTab workspace={1} scope="mine" />)
  await screen.findByText('Writer')
  click('Edit Writer')
  expect(await screen.findAllByRole('checkbox')).toHaveLength(4)
  click('Remove unavailable skills')
  fireEvent.click(screen.getByRole('checkbox', { name: /Group/ }))
  click('Save agent')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ skills_mode: 'selected', skill_ids: [] })
})
