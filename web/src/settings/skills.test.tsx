// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, Skill, Space, Workspace } from '../api'
import { PlaceContext } from '../router'
import { fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const skill = (id: number, name: string, over: Partial<Skill> = {}): Skill => ({
  id,
  scope: 'user',
  name,
  title: `Title of ${name}`,
  description: `when to use ${name}`,
  body: `# ${name}\n\nDo it well.`,
  enabled: true,
  origin: '',
  updated_at: '2026-11-27T10:00:00.000Z',
  ...over,
})

const space = (id: number, name: string, access: Space['access']): Space => ({
  id,
  workspace_id: 1,
  kind: 'shared',
  name,
  archived_at: null,
  role: access === 'write' ? 'editor' : 'viewer',
  access,
})

const MINE = 'GET /api/me/workspaces/1/skills'
const WIDE = 'GET /api/workspaces/1/skills'

function world(extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    [MINE]: { body: { skills: [skill(1, 'closing')] } },
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          { ...space(10, 'Private', 'write'), kind: 'private' },
          space(11, 'Team', 'write'),
          space(12, 'Reading', 'read'),
        ],
      },
    },
    'GET /api/workspaces/1/spaces/11/skills': {
      body: { skills: [skill(2, 'team-way', { scope: 'space', space_id: 11 })] },
    },
    'GET /api/workspaces/1/spaces/12/skills': {
      body: { skills: [skill(3, 'reading-way', { scope: 'space', space_id: 12 })] },
    },
    [WIDE]: { body: { skills: [skill(4, 'house-style', { scope: 'workspace' })] } },
    ...extra,
  })
}

const list = (name: string) => screen.getByRole('list', { name })

async function loaded() {
  for (const title of ['closing', 'team-way', 'reading-way', 'house-style'])
    await screen.findByText(`Title of ${title}`)
}

test('the tab lists a person’s own skills, each team space’s they can read, and the workspace’s', async () => {
  const calls = world()
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  expect(await screen.findByText('Title of closing')).toBeTruthy()
  expect(await screen.findByText('Title of team-way')).toBeTruthy()
  expect(await screen.findByText('Title of reading-way')).toBeTruthy()
  expect(await screen.findByText('Title of house-style')).toBeTruthy()
  expect(screen.getByText('when to use closing')).toBeTruthy()
  expect(screen.queryByText('Private')).toBeNull()
  expect(calls.map((c) => c.path).sort()).toEqual(
    [
      '/api/me/workspaces/1/skills',
      '/api/workspaces/1/skills',
      '/api/workspaces/1/spaces',
      '/api/workspaces/1/spaces/11/skills',
      '/api/workspaces/1/spaces/12/skills',
    ].sort(),
  )
})

test('people manage what they own: a member their own and the spaces they write, an admin the workspace’s too', async () => {
  world()
  const { unmount } = render(<SettingsPage me={me} workspace={member} tab="skills" />)
  await loaded()
  expect(within(list('Skills of My skills')).getByRole('switch', { name: 'On Title of closing' })).toBeTruthy()
  expect(within(list('Skills of Team')).getByRole('button', { name: 'Edit Title of team-way' })).toBeTruthy()
  expect(within(list('Skills of Reading')).queryByRole('switch')).toBeNull()
  expect(within(list('Skills of Reading')).queryByRole('button', { name: /^Edit/ })).toBeNull()
  expect(within(list('Skills of Reading')).getByRole('button', { name: 'View Title of reading-way' })).toBeTruthy()
  expect(within(list('Skills of Workspace skills')).queryByRole('switch')).toBeNull()
  expect(
    within(list('Skills of Workspace skills')).getByRole('button', { name: 'View Title of house-style' }),
  ).toBeTruthy()
  expect(screen.getAllByRole('button', { name: /^New skill/ }).map((b) => b.textContent)).toEqual([
    'New skill',
    'New skill in Team',
  ])
  unmount()

  world()
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="skills" />)
  await screen.findByText('Title of house-style')
  expect(
    within(list('Skills of Workspace skills')).getByRole('button', { name: 'Edit Title of house-style' }),
  ).toBeTruthy()
  expect(screen.getAllByRole('button', { name: /^New skill/ })).toHaveLength(1)
  expect(screen.queryByText('Title of closing')).toBeNull()
  expect(screen.queryByText('Title of team-way')).toBeNull()
})

test('a skill is read, not edited, by those who may only use it', async () => {
  world()
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'View Title of reading-way' }))
  const dialog = await screen.findByRole('dialog', { name: 'Title of reading-way' })
  expect(within(dialog).getByText('when to use reading-way')).toBeTruthy()
  expect(within(dialog).getByRole('heading', { name: 'reading-way' })).toBeTruthy()
  expect(within(dialog).queryByRole('textbox')).toBeNull()
  fireEvent.click(within(dialog).getAllByRole('button', { name: 'Close' }).at(-1) as HTMLElement)
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('adding a skill posts its fields to the owner’s route and shows the list again', async () => {
  let listed = 0
  const calls = world({
    [MINE]: () => {
      listed++
      return { body: { skills: listed > 1 ? [skill(1, 'closing'), skill(9, 'quote-writer')] : [skill(1, 'closing')] } }
    },
    'POST /api/me/workspaces/1/skills': { status: 201, body: skill(9, 'quote-writer') },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'New skill' }))
  const dialog = await screen.findByRole('dialog', { name: 'New skill' })
  fireEvent.change(within(dialog).getByLabelText(/Title/), { target: { value: 'How we write a quote' } })
  fireEvent.change(within(dialog).getByLabelText(/^Name/), { target: { value: 'quote-writer' } })
  fireEvent.change(within(dialog).getByLabelText(/When to use it/), { target: { value: 'Use for quotes' } })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: '# Quotes\n\nBe brief.' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Add skill' }))
  expect(await screen.findByText('Title of quote-writer')).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
  const post = calls.find((c) => c.method === 'POST')
  expect(post?.path).toBe('/api/me/workspaces/1/skills')
  expect(post?.body).toEqual({
    title: 'How we write a quote',
    name: 'quote-writer',
    description: 'Use for quotes',
    body: '# Quotes\n\nBe brief.',
  })
})

test('a refusal is said in the person’s language and keeps the form open', async () => {
  world({
    'POST /api/me/workspaces/1/skills': {
      status: 409,
      body: { error: 'a skill of this name exists already', code: 'skill_name_taken' },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'New skill' }))
  const dialog = await screen.findByRole('dialog', { name: 'New skill' })
  fireEvent.change(within(dialog).getByLabelText(/Title/), { target: { value: 'T' } })
  fireEvent.change(within(dialog).getByLabelText(/^Name/), { target: { value: 'closing' } })
  fireEvent.change(within(dialog).getByLabelText(/When to use it/), { target: { value: 'D' } })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: 'B' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Add skill' }))
  expect(await within(dialog).findByText('A skill with this name exists already.')).toBeTruthy()
  expect(screen.getByRole('dialog', { name: 'New skill' })).toBeTruthy()
})

async function fillNewSkill(name: string) {
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'New skill' }))
  const dialog = await screen.findByRole('dialog', { name: 'New skill' })
  fireEvent.change(within(dialog).getByLabelText(/Title/), { target: { value: 'T' } })
  fireEvent.change(within(dialog).getByLabelText(/^Name/), { target: { value: name } })
  fireEvent.change(within(dialog).getByLabelText(/When to use it/), { target: { value: 'D' } })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: 'B' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Add skill' }))
  return dialog
}

test('a refused name is said at the name field, which is marked, described and focused', async () => {
  world({
    'POST /api/me/workspaces/1/skills': {
      status: 400,
      body: { error: 'bad name', code: 'skill_name_invalid' },
    },
  })
  const dialog = await fillNewSkill('Bad Name!!')
  const message = await within(dialog).findByText(/starts with a lowercase letter/)
  const name = within(dialog).getByLabelText(/^Name/)
  expect(name.getAttribute('aria-invalid')).toBe('true')
  expect(name.getAttribute('aria-describedby')?.split(' ')).toContain(message.closest('p')?.id)
  expect(document.activeElement).toBe(name)
  expect(within(dialog).getAllByText(/starts with a lowercase letter/)).toHaveLength(1)
  expect(within(dialog).getByLabelText(/Title/).getAttribute('aria-invalid')).toBeNull()
})

test('a refusal that belongs to no field stays an alert and marks no field', async () => {
  world({
    'POST /api/me/workspaces/1/skills': { status: 403, body: { error: 'no', code: 'forbidden' } },
  })
  const dialog = await fillNewSkill('closing')
  await waitFor(() => expect(dialog.querySelector('.ui-notice[data-tone="danger"]')).toBeTruthy())
  expect(dialog.querySelector('[aria-invalid="true"]')).toBeNull()
})

test('editing sends only what changed, and a form left as it was sends nothing', async () => {
  const calls = world({
    'PATCH /api/workspaces/1/spaces/11/skills/2': { body: skill(2, 'team-way', { scope: 'space', space_id: 11 }) },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit Title of team-way' }))
  let dialog = await screen.findByRole('dialog', { name: 'Edit skill' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save skill' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Edit Title of team-way' }))
  dialog = await screen.findByRole('dialog', { name: 'Edit skill' })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: 'New instructions' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save skill' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  const patch = calls.find((c) => c.method === 'PATCH')
  expect(patch?.path).toBe('/api/workspaces/1/spaces/11/skills/2')
  expect(patch?.body).toEqual({ body: 'New instructions' })
})

test('the preview shows the instructions as they will read, without leaving the form', async () => {
  world()
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'New skill' }))
  const dialog = await screen.findByRole('dialog', { name: 'New skill' })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: '# Quotes\n\nBe **brief**.' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
  const preview = within(dialog).getByLabelText('Preview')
  expect(within(preview).getByRole('heading', { name: 'Quotes' })).toBeTruthy()
  expect(within(preview).getByText('brief').tagName).toBe('STRONG')
  expect(screen.getByRole('dialog', { name: 'New skill' })).toBeTruthy()
})

test('switching a skill off patches only that, and a switched-off skill says so', async () => {
  let listed = 0
  const calls = world({
    [MINE]: () => {
      listed++
      return { body: { skills: [skill(1, 'closing', { enabled: listed === 1 })] } }
    },
    'PATCH /api/me/workspaces/1/skills/1': { body: skill(1, 'closing', { enabled: false }) },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  const toggle = await screen.findByRole('switch', { name: 'On Title of closing' })
  expect((toggle as HTMLInputElement).checked).toBe(true)
  fireEvent.click(toggle)
  await waitFor(() => expect(screen.getByText('Off')).toBeTruthy())
  const patch = calls.find((c) => c.method === 'PATCH')
  expect(patch?.path).toBe('/api/me/workspaces/1/skills/1')
  expect(patch?.body).toEqual({ enabled: false })
})

test('the switch stays blocked until the list says what the skill now is, so a second click cannot repeat the change', async () => {
  let listed = 0
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = world({
    [MINE]: async () => {
      listed++
      if (listed === 2) await held
      return { body: { skills: [skill(1, 'closing', { enabled: listed === 1 })] } }
    },
    'PATCH /api/me/workspaces/1/skills/1': { body: skill(1, 'closing', { enabled: false }) },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  const toggle = (await screen.findByRole('switch', { name: 'On Title of closing' })) as HTMLInputElement
  fireEvent.click(toggle)
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/me/workspaces/1/skills').length).toBe(2),
  )
  await waitFor(() => expect(toggle.disabled).toBe(true))
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  release()
  await waitFor(() => expect(screen.getByText('Off')).toBeTruthy())
  await waitFor(() => expect(toggle.disabled).toBe(false))
})

test('after a change whose list could not be read again the controls stay blocked until it is read', async () => {
  let listed = 0
  const calls = world({
    [MINE]: () => {
      listed++
      if (listed === 2) return { status: 500, body: { error: 'down', code: 'internal' } }
      return { body: { skills: [skill(1, 'closing', { enabled: listed === 1 })] } }
    },
    'PATCH /api/me/workspaces/1/skills/1': { body: skill(1, 'closing', { enabled: false }) },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  const toggle = (await screen.findByRole('switch', { name: 'On Title of closing' })) as HTMLInputElement
  fireEvent.click(toggle)
  const again = await screen.findByRole('button', { name: 'Try again' })
  expect(toggle.disabled).toBe(true)
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  fireEvent.click(again)
  await waitFor(() => expect(screen.getByText('Off')).toBeTruthy())
  await waitFor(() => expect(toggle.disabled).toBe(false))
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
})

test('removing a skill asks first, and only then deletes it', async () => {
  let listed = 0
  const calls = world({
    [MINE]: () => {
      listed++
      return { body: { skills: listed === 1 ? [skill(1, 'closing')] : [] } }
    },
    'DELETE /api/me/workspaces/1/skills/1': { status: 204 },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Remove Title of closing' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText('Remove the skill Title of closing?')).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Remove Title of closing' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Remove skill' }))
  await waitFor(() =>
    expect(calls.some((c) => c.method === 'DELETE' && c.path === '/api/me/workspaces/1/skills/1')).toBe(true),
  )
  expect(await screen.findByText(/No skills yet/)).toBeTruthy()
})

test('a person who is in no team space is told so', async () => {
  world({
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ ...space(10, 'Private', 'write'), kind: 'private' }] } },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  expect(await screen.findByText('You are not in a team space.')).toBeTruthy()
})

test('while the list could not be read again after a change, New and Edit stay blocked too', async () => {
  let listed = 0
  world({
    [MINE]: () => {
      listed++
      if (listed === 2) return { status: 500, body: { error: 'down', code: 'internal' } }
      return { body: { skills: [skill(1, 'closing', { enabled: listed === 1 })] } }
    },
    'PATCH /api/me/workspaces/1/skills/1': { body: skill(1, 'closing', { enabled: false }) },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  const toggle = (await screen.findByRole('switch', { name: 'On Title of closing' })) as HTMLInputElement
  fireEvent.click(toggle)
  const again = await screen.findByRole('button', { name: 'Try again' })
  const edit = screen.getByRole('button', { name: 'Edit Title of closing' }) as HTMLButtonElement
  const add = screen.getAllByRole('button', { name: 'New skill' })[0] as HTMLButtonElement
  expect(edit.disabled).toBe(true)
  expect(add.disabled).toBe(true)
  fireEvent.click(again)
  await waitFor(() => expect(edit.disabled).toBe(false))
  expect(add.disabled).toBe(false)
})

test('a removal refused because the skill is gone reads the list again, so the row goes and says why', async () => {
  let listed = 0
  const calls = world({
    [MINE]: () => {
      listed++
      return { body: { skills: listed === 1 ? [skill(1, 'closing')] : [] } }
    },
    'DELETE /api/me/workspaces/1/skills/1': { status: 404, body: { error: 'gone', code: 'skill_not_found' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Remove Title of closing' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Remove skill' }))
  expect(
    await screen.findByText('That skill isn’t there any more: it may have been deleted. Reload the list.'),
  ).toBeTruthy()
  await waitFor(() => expect(screen.queryByText('Title of closing')).toBeNull())
  expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/me/workspaces/1/skills')).toHaveLength(2)
})

test('a save refused because the skill is gone keeps the form open and reads the list again', async () => {
  let listed = 0
  const calls = world({
    [MINE]: () => {
      listed++
      return { body: { skills: listed === 1 ? [skill(1, 'closing')] : [] } }
    },
    'PATCH /api/me/workspaces/1/skills/1': { status: 404, body: { error: 'gone', code: 'skill_not_found' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit Title of closing' }))
  const dialog = await screen.findByRole('dialog', { name: 'Edit skill' })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: 'Changed' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save skill' }))
  expect(
    await within(dialog).findByText('That skill isn’t there any more: it may have been deleted. Reload the list.'),
  ).toBeTruthy()
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/me/workspaces/1/skills')).toHaveLength(2),
  )
  expect(screen.getByRole('dialog', { name: 'Edit skill' })).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Edit Title of closing' })).toBeNull())
})

test('recommended skills preview before personal opt-in, then toggle the installed skill', async () => {
  const name = 'taskto-meeting-notes'
  const item = { name, title: 'Meeting notes', description: 'Decisions and actions', body: 'Use supplied notes only.' }
  let mine: Skill[] = []
  const calls = world({
    [MINE]: () => ({ body: { skills: mine } }),
    [`${MINE}/recommended`]: { body: { skills: [item] } },
    'POST /api/me/workspaces/1/skills/recommended': () => {
      mine = [skill(18, name, { ...item, origin: `recommended:en:${name}` })]
      return { status: 201, body: mine[0] }
    },
    'PATCH /api/me/workspaces/1/skills/18': () => {
      mine = [{ ...mine[0], enabled: false }]
      return { body: mine[0] }
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  await screen.findByText('No skills yet. Add one to teach the agent how you do things.')
  fireEvent.click(screen.getByRole('button', { name: 'Recommended skills' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Recommended skills' }))
  const toggle = (await dialog.findByRole('switch', { name: 'On Meeting notes' })) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  fireEvent.click(dialog.getByText('Instructions'))
  expect(dialog.getByText(item.body)).toBeTruthy()
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(calls.find((c) => c.method === 'POST')).toMatchObject({
    path: '/api/me/workspaces/1/skills/recommended',
    body: { locale: 'en', name },
  })
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(false))
  expect(calls.find((c) => c.method === 'PATCH')).toMatchObject({
    path: '/api/me/workspaces/1/skills/18',
    body: { enabled: false },
  })
  fireEvent.click(dialog.getAllByRole('button', { name: 'Close' }).at(-1) as HTMLElement)
  expect(screen.getByText('Updates with taskto.ai')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Edit Meeting notes' }))
  expect(screen.getByText(/Saving edits makes this your own copy/)).toBeTruthy()
})

test('recommendations cannot take over an existing personal skill or be installed for the workspace', async () => {
  const calls = world({
    [`${MINE}/recommended`]: { body: { skills: [skill(9, 'closing')] } },
  })
  const { unmount } = render(<SettingsPage me={me} workspace={admin} tab="skills" />)
  await loaded()
  fireEvent.click(screen.getByRole('button', { name: 'Recommended skills' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Recommended skills' }))
  await dialog.findByText('Name already in use')
  expect(dialog.queryByRole('switch')).toBeNull()
  unmount()
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="skills" />)
  await screen.findByText('Title of house-style')
  expect(screen.queryByRole('button', { name: 'Recommended skills' })).toBeNull()
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
})

test('a change refused because the space can no longer be written reads the spaces again, and its skills turn read-only', async () => {
  let spacesRead = 0
  const calls = world({
    'GET /api/workspaces/1/spaces': () => {
      spacesRead++
      return { body: { spaces: [space(11, 'Team', spacesRead === 1 ? 'write' : 'read')] } }
    },
    'PATCH /api/workspaces/1/spaces/11/skills/2': { status: 403, body: { error: 'no', code: 'forbidden' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit Title of team-way' }))
  const dialog = await screen.findByRole('dialog', { name: 'Edit skill' })
  fireEvent.change(within(dialog).getByLabelText(/Instructions/), { target: { value: 'Changed' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save skill' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/workspaces/1/spaces')).toHaveLength(2),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(await screen.findByRole('button', { name: 'View Title of team-way' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Edit Title of team-way' })).toBeNull()
  expect(screen.queryByRole('switch', { name: 'On Title of team-way' })).toBeNull()
})

test('a switch or removal refused because the space can no longer be written reads the spaces again, and its skills turn read-only', async () => {
  for (const refused of ['switch', 'remove'] as const) {
    cleanup()
    let spacesRead = 0
    const calls = world({
      'GET /api/workspaces/1/spaces': () => {
        spacesRead++
        return { body: { spaces: [space(11, 'Team', spacesRead === 1 ? 'write' : 'read')] } }
      },
      'PATCH /api/workspaces/1/spaces/11/skills/2': { status: 403, body: { error: 'no', code: 'forbidden' } },
      'DELETE /api/workspaces/1/spaces/11/skills/2': { status: 403, body: { error: 'no', code: 'forbidden' } },
    })
    render(<SettingsPage me={me} workspace={member} tab="skills" />)
    if (refused === 'switch') {
      fireEvent.click(await screen.findByRole('switch', { name: 'On Title of team-way' }))
    } else {
      fireEvent.click(await screen.findByRole('button', { name: 'Remove Title of team-way' }))
      fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Remove skill' }))
    }
    await waitFor(() =>
      expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/workspaces/1/spaces')).toHaveLength(2),
    )
    expect(await screen.findByRole('button', { name: 'View Title of team-way' })).toBeTruthy()
    expect(screen.queryByRole('switch', { name: 'On Title of team-way' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Remove Title of team-way' })).toBeNull()
    vi.unstubAllGlobals()
  }
})

const GALLERY = {
  'GET /api/workspaces/1/skill-gallery': {
    body: {
      skills: [
        {
          id: 'tidy',
          title: 'Tidy notes',
          description: 'Keeps notes short',
          version: 1,
          categories: ['Writing'],
          updates: [],
        },
      ],
    },
  },
  'POST /api/workspaces/1/skill-gallery/tidy/install': { status: 201, body: {} },
}

test('the gallery in Settings installs for the person or a space they write, never for the workspace', async () => {
  const calls = world(GALLERY)
  render(<SettingsPage me={me} workspace={admin} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Browse the gallery' }))
  const dialog = await screen.findByRole('dialog', { name: 'Skill gallery' })
  const target = within(dialog).getByLabelText('Install to') as HTMLSelectElement
  expect([...target.options].map((o) => o.textContent)).toEqual(['Me', 'Team', 'Folder in Private', 'Folder in Team'])
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Install' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ scope: 'user' }]))
})

test('the gallery in Workspace admin installs for the workspace, with no other place and no read of the spaces', async () => {
  const calls = world(GALLERY)
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Browse the gallery' }))
  const dialog = await screen.findByRole('dialog', { name: 'Skill gallery' })
  expect(within(dialog).queryByLabelText('Install to')).toBeNull()
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Install' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ scope: 'workspace' }]),
  )
  expect(calls.some((c) => c.path === '/api/workspaces/1/spaces')).toBe(false)
})

test('search filters installed skills locally by name, description, origin and space', async () => {
  const calls = world({ [MINE]: { body: { skills: [skill(1, 'closing', { origin: 'gallery:finance@1' })] } } })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  await loaded()
  const search = screen.getByRole('searchbox', { name: 'Search installed skills' })
  const before = calls.length
  for (const [value, title] of [
    ['FINANCE', 'closing'],
    ['use team-way', 'team-way'],
    ['Reading', 'reading-way'],
    ['house-style', 'house-style'],
  ]) {
    fireEvent.change(search, { target: { value } })
    expect(screen.getAllByRole('list', { name: /^Skills of / })).toHaveLength(1)
    expect(screen.getByText(`Title of ${title}`)).toBeTruthy()
  }
  fireEvent.change(search, { target: { value: '' } })
  await loaded()
  expect(calls).toHaveLength(before)
})

test('gallery search and category combine without changing the installation target', async () => {
  const calls = world({
    ...GALLERY,
    'GET /api/workspaces/1/skill-gallery': {
      body: {
        skills: [
          ...GALLERY['GET /api/workspaces/1/skill-gallery'].body.skills,
          {
            id: 'summarize',
            title: 'Summarize',
            description: 'Short reports',
            version: 1,
            categories: ['Reports'],
            updates: [],
          },
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  await loaded()
  fireEvent.click(screen.getByRole('button', { name: 'Browse the gallery' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Skill gallery' }))
  fireEvent.change(dialog.getByLabelText('Install to'), { target: { value: 'space:11' } })
  const category = await dialog.findByLabelText('Category')
  fireEvent.change(category, { target: { value: 'Reports' } })
  const search = dialog.getByRole('searchbox')
  fireEvent.change(search, { target: { value: 'TIDY short' } })
  expect(dialog.getByText('No matching skills.')).toBeTruthy()
  expect(dialog.queryByRole('button', { name: 'Install' })).toBeNull()
  fireEvent.change(category, { target: { value: '' } })
  fireEvent.click(dialog.getByRole('button', { name: 'Install' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')).toMatchObject({
      path: '/api/workspaces/1/skill-gallery/tidy/install',
      body: { scope: 'space', space_id: 11 },
    }),
  )
})

test('a folder scan is inert and a private chat gets a draft only after review', async () => {
  const { claimDrafts, forgetDrafts, draftKey, readDraft } = await import('../uiState')
  claimDrafts(1)
  const url = '/api/workspaces/1/spaces/11/folder-skills'
  const origin = 'repo/.agents/skills/example/SKILL.md'
  let enabled = false
  const calls = world({
    [`GET ${url}`]: () => ({
      body: [skill(0, 'example', { origin, enabled, body: 'Review me' })].map((s) => ({
        ...s,
        digest: 'pin',
        folder: 'repo',
      })),
    }),
    [`POST ${url}`]: () => {
      enabled = true
      return { status: 204 }
    },
    'POST /api/workspaces/1/conversations': { body: { id: 37 } },
    'GET /api/me/workspaces/1/folder-skills': { body: { approvals: [] } },
  })
  const place = { id: 'skills', path: '/w/1/settings/skills', navigate: vi.fn(), setTitle: vi.fn() }
  render(
    <PlaceContext.Provider value={place}>
      <SettingsPage me={me} workspace={member} tab="skills" />
    </PlaceContext.Provider>,
  )
  await loaded()
  fireEvent.click(screen.getByRole('button', { name: 'Folder skills' }))
  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '11' } })
  fireEvent.click(screen.getByRole('button', { name: 'Scan folders' }))
  expect(await screen.findByText('Review me')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Enable for this folder' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Use in chat' }))
  await waitFor(() => expect(readDraft(draftKey('message', '/api/workspaces/1/conversations/37'))).toContain('example'))
  expect(place.navigate).toHaveBeenCalledExactlyOnceWith('/w/1/conversations/37')
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    { path: origin, digest: 'pin', enabled: true },
    { defaults: 'model' },
    { path: origin, digest: 'pin', conversation: 37 },
  ])
  forgetDrafts()
})

test('an approval can be revoked from the list even when its source is gone', async () => {
  const url = '/api/me/workspaces/1/folder-skills'
  let approvals = [
    { id: 5, space_id: 11, folder: 'repo', path: 'repo/.agents/skills/example/SKILL.md', name: 'example' },
  ]
  const calls = world({
    [`GET ${url}`]: () => ({ body: { approvals } }),
    [`DELETE ${url}/5`]: () => {
      approvals = []
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  await loaded()
  fireEvent.click(screen.getByRole('button', { name: 'Folder skills' }))
  expect(await screen.findByText(/repo\/\.agents\/skills\/example\/SKILL\.md/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Revoke approval' }))
  expect(await screen.findByText('No folder skills are approved.')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.path)).toEqual([`${url}/5`])
})

test('gallery discloses mentions and updates an older copy in the selected scope only', async () => {
  const calls = world({
    ...GALLERY,
    [MINE]: { body: { skills: [skill(22, 'tidy', { origin: 'gallery:tidy@1' })] } },
    'GET /api/workspaces/1/skill-gallery': {
      body: {
        skills: [
          {
            ...GALLERY['GET /api/workspaces/1/skill-gallery'].body.skills[0],
            version: 2,
            revision: 'reviewed',
            updates: [22],
            body: 'Run a script. Visit a site with a key.',
          },
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Browse the gallery' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Skill gallery' }))
  expect(await dialog.findByText(/scripts and commands, web access, keys and credentials/)).toBeTruthy()
  fireEvent.click(await dialog.findByRole('button', { name: 'Update tidy' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
      { scope: 'user', revision: 'reviewed', replace: 22 },
    ]),
  )
})

test('gallery offers Update only for copies the server says can be updated', async () => {
  const calls = world({
    ...GALLERY,
    [MINE]: {
      body: {
        skills: [
          skill(22, 'tidy', { origin: 'gallery:tidy@1' }),
          skill(23, 'tidy-2', { origin: 'gallery:tidy@1' }),
          skill(24, 'tidy-3', { origin: 'gallery:tidy@1' }),
        ],
      },
    },
    'GET /api/workspaces/1/skill-gallery': {
      body: {
        skills: [
          {
            ...GALLERY['GET /api/workspaces/1/skill-gallery'].body.skills[0],
            version: 2,
            revision: 'reviewed',
            updates: [23],
          },
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Browse the gallery' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Skill gallery' }))
  expect(await dialog.findByRole('button', { name: 'Update tidy-2' })).toBeTruthy()
  expect(dialog.queryByRole('button', { name: 'Update tidy' })).toBeNull()
  expect(dialog.queryByRole('button', { name: 'Update tidy-3' })).toBeNull()
  expect(dialog.getByRole('button', { name: 'Install' })).toBeTruthy()
  expect(calls.filter((c) => c.path.startsWith('/api/workspaces/1/skill-gallery')).map((c) => c.path)).toEqual([
    '/api/workspaces/1/skill-gallery?scope=user',
  ])
})

test('gallery asks again for the chosen scope and shows no Update when the server lists none', async () => {
  const calls = world({
    ...GALLERY,
    'GET /api/workspaces/1/skill-gallery?scope=space&space_id=11': {
      body: {
        skills: [
          {
            ...GALLERY['GET /api/workspaces/1/skill-gallery'].body.skills[0],
            version: 2,
            revision: 'reviewed',
            updates: [],
          },
        ],
      },
    },
    'GET /api/workspaces/1/spaces/11/skills': {
      body: { skills: [skill(2, 'tidy', { scope: 'space', space_id: 11, origin: 'gallery:tidy@1' })] },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="skills" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Browse the gallery' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Skill gallery' }))
  fireEvent.change(await dialog.findByLabelText('Install to'), { target: { value: 'space:11' } })
  expect(await dialog.findByText('Tidy notes')).toBeTruthy()
  await waitFor(() =>
    expect(calls.map((c) => c.path)).toContain('/api/workspaces/1/skill-gallery?scope=space&space_id=11'),
  )
  expect(dialog.queryByRole('button', { name: /^Update/ })).toBeNull()
  expect(dialog.getByRole('button', { name: 'Install' })).toBeTruthy()
})
