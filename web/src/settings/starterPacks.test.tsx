// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, StarterPackItem, StarterPackPlan, StarterPackResult, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { areasFor, navTabsOf } from './areas'
import { StarterPacksTab } from './StarterPacksTab'

afterEach(async () => {
  cleanup()
  endSession()
  window.localStorage.clear()
  await act(() => setPreferences({ user: null }))
  vi.unstubAllGlobals()
})

const BASE = '/api/workspaces/1/starter-packs'

const LIST = {
  locale: 'en',
  packs: [
    {
      id: 'team-basics',
      version: 1,
      name: 'Team basics',
      description: 'A shared space and its first things.',
      counts: { spaces: 1, boards: 1, glossaries: 0, skills: 1, apps: 0 },
      items: [
        { key: 'team', kind: 'space', applied: false },
        { key: 'team-tasks', kind: 'board', applied: false },
        { key: 'meeting-notes', kind: 'skill', applied: false },
      ],
    },
  ],
}

const SKILL_TEXT = 'Turn the notes into decisions and owners.'

const item = (extra: Partial<StarterPackItem> & Pick<StarterPackItem, 'key' | 'kind' | 'name'>): StarterPackItem => ({
  state: 'not_selected',
  selected: false,
  needs: [],
  missing: [],
  ...extra,
})

function plan(selected: string[], taken: string[] = []): StarterPackPlan {
  const on = (key: string) => selected.includes(key)
  const state = (key: string) => (taken.includes(key) ? 'skipped_exists' : on(key) ? 'create' : 'not_selected')
  return {
    pack_id: 'team-basics',
    pack_version: 1,
    locale: 'en',
    name: 'Team basics',
    description: 'A shared space and its first things.',
    digest: `digest-${selected.join('+') || 'none'}`,
    items: [
      item({ key: 'team', kind: 'space', name: 'Team', state: state('team'), selected: on('team') }),
      item({
        key: 'team-tasks',
        kind: 'board',
        name: 'Team tasks',
        parent: 'team',
        needs: ['team'],
        state: state('team-tasks'),
        selected: on('team-tasks'),
      }),
      item({
        key: 'meeting-notes',
        kind: 'skill',
        name: 'meeting-notes',
        title: 'Meeting notes',
        description: 'Summarise a meeting.',
        body: SKILL_TEXT,
        starts_disabled: true,
        state: state('meeting-notes'),
        selected: on('meeting-notes'),
      }),
    ],
  }
}

const RESULT: StarterPackResult = {
  pack_id: 'team-basics',
  pack_version: 1,
  locale: 'en',
  created: 2,
  applied_before: 0,
  skipped: 1,
  refused: 0,
  items: [
    { key: 'team', kind: 'space', state: 'created' },
    { key: 'team-tasks', kind: 'board', state: 'created' },
    { key: 'meeting-notes', kind: 'skill', state: 'skipped_exists' },
  ],
}

function server(routes: Record<string, object> = {}, taken: string[] = []) {
  return fakeFetch({
    [`GET ${BASE}?locale=en`]: { body: LIST },
    [`POST ${BASE}/team-basics/preview`]: (call) => ({
      body: plan((call.body as { selected: string[] }).selected, taken),
    }),
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ id: 9, workspace_id: 1, kind: 'shared', name: 'Team' }] } },
    ...routes,
  })
}

async function open() {
  render(<StarterPacksTab workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Choose items from Team basics' }))
  return await screen.findByRole('dialog')
}

const previews = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.path.endsWith('/preview'))
const applies = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.path.endsWith('/apply'))

test('a member has no starter packs entry and an admin does', () => {
  const me = { user: { id: 1, email: 'a@example.com', name: 'A' }, is_operator: false } as unknown as Me
  const workspace = (role: Workspace['role']): Workspace => ({ id: 1, name: 'Home', role })
  const entry = (role: Workspace['role']) =>
    areasFor(me, workspace(role)).flatMap((area) => navTabsOf(area, me).map((x) => x.tab))
  expect(entry('member')).not.toContain('starter-packs')
  expect(entry('admin')).toContain('starter-packs')
})

test('the admin sees each pack with what it holds and how much of it is applied', async () => {
  server()
  render(<StarterPacksTab workspace={1} />)
  const list = await screen.findByRole('list', { name: 'Starter packs' })
  expect(within(list).getByRole('heading', { name: 'Team basics' })).toBeTruthy()
  expect(within(list).getByText('1 shared space')).toBeTruthy()
  expect(within(list).getByText('1 board')).toBeTruthy()
  expect(within(list).queryByText(/glossar/)).toBeNull()
  expect(within(list).getByText('0 of 3 already applied')).toBeTruthy()
})

test('nothing is selected by default, the whole skill text is shown and Apply waits for a choice', async () => {
  const calls = server()
  const dialog = await open()
  await within(dialog).findByText(SKILL_TEXT)
  for (const box of within(dialog).getAllByRole('checkbox')) expect((box as HTMLInputElement).checked).toBe(false)
  expect(previews(calls)[0]?.body).toEqual({ locale: 'en', selected: [] })
  expect((within(dialog).getByRole('button', { name: 'Apply' }) as HTMLButtonElement).disabled).toBe(true)
  expect(within(dialog).getByText(/Nothing is sent anywhere, no member is added/)).toBeTruthy()
})

test('choosing a board chooses its space with a visible reason, and clearing the space clears the board', async () => {
  const calls = server()
  const dialog = await open()
  await within(dialog).findByText(SKILL_TEXT)
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Board: Team tasks' }))
  await waitFor(() => expect(previews(calls).at(-1)?.body).toEqual({ locale: 'en', selected: ['team', 'team-tasks'] }))
  const space = within(dialog).getByRole('checkbox', { name: 'Shared space: Team' }) as HTMLInputElement
  expect(space.checked).toBe(true)
  await within(dialog).findByText('Selected together because Team tasks needs it')
  fireEvent.click(space)
  await waitFor(() => expect(previews(calls).at(-1)?.body).toEqual({ locale: 'en', selected: [] }))
  expect((within(dialog).getByRole('checkbox', { name: 'Board: Team tasks' }) as HTMLInputElement).checked).toBe(false)
})

test('an item that cannot be created says why and cannot be chosen', async () => {
  server({}, ['meeting-notes'])
  const dialog = await open()
  await within(dialog).findByText('Already exists and will be left alone')
  expect((within(dialog).getByRole('checkbox', { name: 'Skill: meeting-notes' }) as HTMLInputElement).disabled).toBe(
    true,
  )
})

test('apply sends the digest of the plan that was shown and then lists what was made with its links', async () => {
  const calls = server({ [`POST ${BASE}/team-basics/apply`]: { body: RESULT } })
  const dialog = await open()
  await within(dialog).findByText(SKILL_TEXT)
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Board: Team tasks' }))
  const apply = within(dialog).getByRole('button', { name: 'Apply' }) as HTMLButtonElement
  await waitFor(() => expect(apply.disabled).toBe(false))
  fireEvent.click(apply)
  const status = await within(dialog).findByText(/Created 2, already applied 0, skipped 1/)
  expect(status.getAttribute('role')).toBe('status')
  expect(applies(calls)[0]?.body).toEqual({
    locale: 'en',
    selected: ['team', 'team-tasks'],
    digest: 'digest-team+team-tasks',
  })
  expect(within(dialog).getByRole('link', { name: 'Open the space Team' }).getAttribute('href')).toBe(
    '/w/1/knowledge/9',
  )
  expect(within(dialog).getByRole('link', { name: 'Open the board Team tasks' }).getAttribute('href')).toBe(
    '/w/1/boards/9',
  )
  expect(within(dialog).getByText('meeting-notes: Already exists and will be left alone')).toBeTruthy()
  expect(within(dialog).getByRole('link', { name: 'Add people to the new space' })).toBeTruthy()
})

test('a plan that changed is refused with a translated message and previewed again', async () => {
  const calls = server({
    [`POST ${BASE}/team-basics/apply`]: { status: 409, body: { error: 'x', code: 'starter_pack_changed' } },
  })
  const dialog = await open()
  await within(dialog).findByText(SKILL_TEXT)
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Skill: meeting-notes' }))
  const apply = within(dialog).getByRole('button', { name: 'Apply' }) as HTMLButtonElement
  await waitFor(() => expect(apply.disabled).toBe(false))
  const before = previews(calls).length
  fireEvent.click(apply)
  await within(dialog).findByText(/The workspace changed since this pack was previewed/)
  await waitFor(() => expect(previews(calls).length).toBeGreaterThan(before))
})

test('everything applied again leaves Apply unavailable', async () => {
  const calls = server({}, ['team', 'team-tasks', 'meeting-notes'])
  const dialog = await open()
  await within(dialog).findAllByText('Already exists and will be left alone')
  expect((within(dialog).getByRole('button', { name: 'Apply' }) as HTMLButtonElement).disabled).toBe(true)
  expect(applies(calls)).toHaveLength(0)
})
