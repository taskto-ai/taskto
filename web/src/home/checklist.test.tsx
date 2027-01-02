// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Checklist, Me } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'

const admin: Me = {
  user: { id: 1, email: 'ann@example.com', name: 'Ann' },
  workspaces: [{ id: 1, name: 'Acme', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const member: Me = { ...admin, workspaces: [{ id: 1, name: 'Acme', role: 'member' }] }

const emptyHome = { widgets: [], pins: [], hidden: [], limits: { widgets: 24, pins: 20 } }

const list = (over: Partial<Checklist> = {}): Checklist => ({
  dismissed: false,
  complete: false,
  free_models: false,
  items: [
    { id: 'invite', state: 'todo', optional: false },
    { id: 'provider', state: 'done', optional: false },
    { id: 'space', state: 'todo', optional: false },
    { id: 'app', state: 'todo', optional: false },
    { id: 'starter_pack', state: 'todo', optional: true },
    { id: 'email', state: 'todo', optional: true },
    { id: 'backups', state: 'todo', optional: true },
  ],
  ...over,
})

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/home')
  localStorage.clear()
})
afterEach(() => {
  document.documentElement.dir = ''
  act(() => resetToasts())
  cleanup()
  vi.unstubAllGlobals()
})

test('an admin sees the required steps first and the optional ones under their own heading', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /healthz': { body: { status: 'ok', version: 'v1.2.3', database: 'ok', agent: 'off' } },
    'GET /api/workspaces/1/checklist': { body: list() },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  expect(within(panel).getByRole('status').textContent).toBe('3 steps left')
  expect(within(panel).queryByText(/required|not counted|how steps are counted/)).toBeNull()
  expect(within(panel).getAllByText('To do').length).toBeGreaterThan(0)

  const [required, optional] = within(panel).getAllByRole('list')
  expect(required.tagName).toBe('OL')
  expect(within(panel).getByRole('heading', { name: 'Optional', level: 3 })).toBeTruthy()
  expect(optional.getAttribute('aria-label')).toBe('Optional')
  const titles = (list: HTMLElement) =>
    within(list)
      .getAllByRole('listitem')
      .map((step) => step.querySelector('.ui-row-title')?.textContent)
  expect(titles(required)).toEqual([
    'Invite your team',
    'Connect an AI service',
    'Create a team space',
    'Install an app template',
  ])
  expect(titles(optional)).toEqual(['Start from a starter pack', 'Set up email', 'Set up backups'])
  expect(within(panel).queryByText('Optional, not counted')).toBeNull()

  const steps = within(panel).getAllByRole('listitem')
  const link = (name: string) => within(panel).getByRole('link', { name }).getAttribute('href')
  expect(link('Invite people')).toBe('/w/1/admin/members')
  expect(link('Create a space')).toBe('/w/1/admin/spaces')
  expect(link('Browse templates')).toBe('/w/1/apps/templates')
  expect(link('See starter packs')).toBe('/w/1/admin/starter-packs')
  expect(link('See email and address')).toBe('/w/1/server/email')
  expect(link('See the backups')).toBe('/w/1/server/status')
  await waitFor(() => {
    const guide = (step: HTMLElement) => within(step).getByRole('link', { name: 'install guide' }).getAttribute('href')
    expect(guide(steps[5])).toContain('/blob/v1.2.3/docs/install.md#email')
    expect(guide(steps[6])).toContain('/blob/v1.2.3/docs/install.md#backups')
  })
  expect(within(steps[1]).queryByRole('link')).toBeNull()
  expect(within(steps[1]).queryByRole('button')).toBeNull()
  expect(within(steps[1]).getByText('Done')).toBeTruthy()
  expect(within(panel).getByRole('link', { name: 'Invite people' }).className).toContain('ui-button-primary')
  expect(within(panel).getByRole('link', { name: 'Create a space' }).className).not.toContain('ui-button-primary')
  for (const step of [steps[4], steps[5], steps[6]]) {
    expect(within(step).getByRole('button', { name: /^Skip: / })).toBeTruthy()
    expect(within(step).queryByText('Optional')).toBeNull()
  }
})

test('the provider step opens workspace admin', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': {
      body: list({ items: list().items.map((item) => (item.id === 'provider' ? { ...item, state: 'todo' } : item)) }),
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  expect((await screen.findByRole('link', { name: 'Connect a service' })).getAttribute('href')).toBe(
    '/w/1/admin/providers',
  )
})

test('a member never sees the checklist or asks for it', async () => {
  const calls = fakeFetch({ 'GET /api/workspaces/1/home': { body: emptyHome } })
  render(<Shell me={member} onLogout={() => {}} />)
  await screen.findByText('Start with Files & Docs')
  expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull()
  expect(calls.some((c) => c.path.includes('/checklist'))).toBe(false)
})

test('a checklist that is complete, or can’t be loaded, leaves Home as it is', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list({ complete: true, items: [] }) },
  })
  const { unmount } = render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())
  unmount()

  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { status: 500, body: { code: 'internal', error: 'internal error' } },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('an operator keeps optional steps after required setup, until they are skipped', async () => {
  const skipped = new Set<string>()
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': () => ({
      body: list({
        complete: true,
        items: list().items.map((i) => ({
          ...i,
          state: i.optional ? (skipped.has(i.id) ? 'skipped' : 'todo') : 'done',
        })),
      }),
    }),
    'PUT /api/workspaces/1/checklist/skipped/email': () => {
      skipped.add('email')
      return { status: 204 }
    },
    'PUT /api/workspaces/1/checklist/skipped/backups': () => {
      skipped.add('backups')
      return { status: 204 }
    },
  })
  render(<Shell me={{ ...admin, is_operator: true }} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  expect(within(panel).getByRole('status').textContent).toBe('Setup is complete')
  expect(within(panel).getAllByText('To do')).toHaveLength(3)
  expect(within(panel).getAllByRole('list')).toHaveLength(2)
  expect(within(panel).getByRole('link', { name: 'See the backups' }).getAttribute('href')).toBe('/w/1/server/status')
  fireEvent.click(within(panel).getByRole('button', { name: 'Skip: Set up email' }))
  await within(panel).findByRole('button', { name: 'Undo skip: Set up email' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Skip: Set up backups' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2)
})

test('the starter pack step opens the screen, is skipped on its own and is done once a pack was applied', async () => {
  let state: 'todo' | 'skipped' | 'done' = 'todo'
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': () => ({
      body: list({ items: list().items.map((i) => (i.id === 'starter_pack' ? { ...i, state } : i)) }),
    }),
    'PUT /api/workspaces/1/checklist/skipped/starter_pack': () => {
      state = 'skipped'
      return { status: 204 }
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  const step = within(panel).getByText('Start from a starter pack').closest('li') as HTMLElement
  expect(within(step).getByText(/^A ready-made space, board, glossary, skills and apps/)).toBeTruthy()
  expect(within(step).getByRole('link', { name: 'See starter packs' }).getAttribute('href')).toBe(
    '/w/1/admin/starter-packs',
  )
  fireEvent.click(within(step).getByRole('button', { name: 'Skip: Start from a starter pack' }))
  await within(step).findByRole('button', { name: 'Undo skip: Start from a starter pack' })
  expect(within(step).getByText('Skipped')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([
    '/api/workspaces/1/checklist/skipped/starter_pack',
  ])
  cleanup()

  state = 'done'
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': {
      body: list({ items: list().items.map((i) => (i.id === 'starter_pack' ? { ...i, state } : i)) }),
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const done = (await screen.findByText('Start from a starter pack')).closest('li') as HTMLElement
  expect(within(done).getByText('Done')).toBeTruthy()
  expect(within(done).queryByRole('link')).toBeNull()
  expect(within(done).queryByRole('button')).toBeNull()
})

test('a starter pack step still to do never keeps a complete checklist on Home', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': {
      body: list({
        complete: true,
        items: list()
          .items.filter((i) => i.id !== 'email' && i.id !== 'backups')
          .map((i) => ({ ...i, state: i.optional ? 'todo' : 'done' })),
      }),
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())
})

const solo = (provider: 'todo' | 'done'): Checklist => ({
  dismissed: false,
  complete: provider === 'done',
  free_models: false,
  items: [
    { id: 'invite', state: 'todo', optional: true },
    { id: 'provider', state: provider, optional: false },
    { id: 'space', state: 'todo', optional: true },
    { id: 'app', state: 'todo', optional: true },
  ],
})

test('in a workspace of one, the team steps stay listed and actionable but only the model is counted', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: solo('todo') },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  expect(within(panel).getByRole('status').textContent).toBe('1 step left')
  const steps = within(panel).getAllByRole('listitem')
  expect(steps).toHaveLength(4)
  for (const [index, name] of [
    [1, 'Invite people'],
    [2, 'Create a space'],
    [3, 'Browse templates'],
  ] as const) {
    expect(within(steps[index]).getByRole('link', { name })).toBeTruthy()
  }
  const [required, optional] = within(panel).getAllByRole('list')
  expect(within(required).getAllByRole('listitem')).toHaveLength(1)
  expect(within(required).getByText('Connect an AI service')).toBeTruthy()
  expect(within(optional).getAllByRole('listitem')).toHaveLength(3)
  expect(within(panel).getByRole('link', { name: 'Connect a service' }).className).toContain('primary')
})

test('a workspace of one with a model that can run is complete without the team steps', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: solo('done') },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())
})

test('a step that doesn’t apply is skipped and taken back, keeping the keyboard where it was', async () => {
  let skipped = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': () => ({
      body: list({ items: list().items.map((i) => (i.id === 'invite' && skipped ? { ...i, state: 'skipped' } : i)) }),
    }),
    'PUT /api/workspaces/1/checklist/skipped/invite': () => {
      skipped = true
      return { status: 204 }
    },
    'DELETE /api/workspaces/1/checklist/skipped/invite': () => {
      skipped = false
      return { status: 204 }
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  const skip = within(panel).getByRole('button', { name: 'Skip: Invite your team' })
  skip.focus()
  fireEvent.click(skip)
  const undo = await within(panel).findByRole('button', { name: 'Undo skip: Invite your team' })
  expect(within(panel).getByRole('status').textContent).toBe('2 steps left')
  expect(within(panel).getByText('Skipped')).toBeTruthy()
  expect(document.activeElement).toBe(undo)

  fireEvent.click(undo)
  await within(panel).findByRole('button', { name: 'Skip: Invite your team' })
  expect(within(panel).getByRole('status').textContent).toBe('3 steps left')
  expect(calls.filter((c) => c.method !== 'GET').map((c) => `${c.method} ${c.path}`)).toEqual([
    'PUT /api/workspaces/1/checklist/skipped/invite',
    'DELETE /api/workspaces/1/checklist/skipped/invite',
  ])
})

test('dismissing puts it away, moves the keyboard to the page, and Customize brings it back', async () => {
  let dismissed = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/checklist': () => ({ body: list({ dismissed }) }),
    'PUT /api/workspaces/1/checklist/dismissed': () => {
      dismissed = true
      return { status: 204 }
    },
    'DELETE /api/workspaces/1/checklist/dismissed': () => {
      dismissed = false
      return { status: 204 }
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())
  expect(document.activeElement).toBe(
    screen.getByRole('heading', { name: /^Good (morning|afternoon|evening), Ann$/, level: 1 }),
  )

  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Show the setup checklist' }))
  await waitFor(() => expect(document.activeElement?.id).toBe('ui-checklist-title'))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Show the setup checklist' })).toBeNull())
  expect(calls.filter((c) => c.method !== 'GET').map((c) => `${c.method} ${c.path}`)).toEqual([
    'PUT /api/workspaces/1/checklist/dismissed',
    'DELETE /api/workspaces/1/checklist/dismissed',
  ])
})

test('dismissing keeps optional steps restorable after required setup is complete', async () => {
  let dismissed = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/checklist': () => ({
      body: list({
        complete: true,
        dismissed,
        items: list().items.map((i) => ({ ...i, state: i.optional ? 'todo' : 'done' })),
      }),
    }),
    'PUT /api/workspaces/1/checklist/dismissed': () => {
      dismissed = true
      return { status: 204 }
    },
    'DELETE /api/workspaces/1/checklist/dismissed': () => {
      dismissed = false
      return { status: 204 }
    },
  })
  render(<Shell me={{ ...admin, is_operator: true }} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())

  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Show the setup checklist' }))
  await screen.findByRole('region', { name: 'Set up your workspace' })
  expect(calls.filter((c) => c.method !== 'GET').map((c) => `${c.method} ${c.path}`)).toEqual([
    'PUT /api/workspaces/1/checklist/dismissed',
    'DELETE /api/workspaces/1/checklist/dismissed',
  ])
})

test('a refused change is said, in words the person can read', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/skipped/space': {
      status: 403,
      body: { code: 'admin_only', error: 'only a workspace admin can do this' },
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Skip: Create a team space' }))
  const alert = await within(panel).findByRole('alert')
  expect(alert.textContent).not.toBe('')
  expect(alert.textContent).not.toContain('admin_only')
})

test('while the list loads again after a change, the button being used stays, and Home isn’t asked for again', async () => {
  let skipped = false
  let release: (() => void) | undefined
  let hold = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': async () => {
      if (hold) await new Promise<void>((resolve) => (release = resolve))
      return {
        body: list({ items: list().items.map((i) => (i.id === 'invite' && skipped ? { ...i, state: 'skipped' } : i)) }),
      }
    },
    'PUT /api/workspaces/1/checklist/skipped/invite': () => {
      skipped = true
      return { status: 204 }
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  const skip = within(panel).getByRole('button', { name: 'Skip: Invite your team' })
  skip.focus()
  const homeLoads = calls.filter((c) => c.path === '/api/workspaces/1/home').length
  hold = true
  fireEvent.click(skip)
  await waitFor(() => expect(release).toBeDefined())
  expect(screen.getByRole('region', { name: 'Set up your workspace' })).toBeTruthy()
  expect(document.activeElement).toBe(skip)
  release?.()
  await within(panel).findByRole('button', { name: 'Undo skip: Invite your team' })
  expect(calls.filter((c) => c.path === '/api/workspaces/1/home')).toHaveLength(homeLoads)
})

test('a failed bringing back keeps its message, even while the list loads again', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/checklist': { body: list({ dismissed: true }) },
    'DELETE /api/workspaces/1/checklist/dismissed': {
      status: 403,
      body: { code: 'admin_only', error: 'only a workspace admin can do this' },
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Show the setup checklist' }))
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).not.toBe('')
  await waitFor(() => expect(calls.filter((c) => c.path === '/api/workspaces/1/checklist')).toHaveLength(4))
  expect(screen.getByRole('button', { name: 'Show the setup checklist' })).toBeTruthy()
  expect(screen.getByRole('alert')).toBe(alert)
})

test('skipping the last step moves the keyboard to the page and says the list is complete', async () => {
  let skipped = false
  const items = (): Checklist['items'] =>
    list().items.map((i) => ({
      ...i,
      state: i.optional ? 'done' : i.id === 'space' && skipped ? 'skipped' : i.id === 'space' ? i.state : 'done',
    }))
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': () => ({ body: list({ complete: skipped, items: items() }) }),
    'PUT /api/workspaces/1/checklist/skipped/space': () => {
      skipped = true
      return { status: 204 }
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  const skip = within(panel).getByRole('button', { name: 'Skip: Create a team space' })
  skip.focus()
  fireEvent.click(skip)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Set up your workspace' })).toBeNull())
  const done = await screen.findByText('The setup checklist is complete.')
  expect(done.closest('[role="status"]')).toBeTruthy()
  expect(document.activeElement).toBe(
    screen.getByRole('heading', { name: /^Good (morning|afternoon|evening), Ann$/, level: 1 }),
  )
})

test('a dismissal that fails leaves the checklist, and the keyboard, where they were', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/dismissed': {
      status: 403,
      body: { code: 'admin_only', error: 'only a workspace admin can do this' },
    },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  const dismiss = within(panel).getByRole('button', { name: 'Dismiss checklist' })
  dismiss.focus()
  fireEvent.click(dismiss)
  await within(panel).findByRole('alert')
  expect(document.activeElement).toBe(dismiss)
})

test('a list that can’t be loaded again says so under what is shown', async () => {
  let loads = 0
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': () =>
      ++loads > 1 ? { status: 500, body: { code: 'internal', error: 'x' } } : { body: list() },
    'PUT /api/workspaces/1/checklist/skipped/invite': { status: 204 },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Skip: Invite your team' }))
  const alert = await within(panel).findByRole('alert')
  expect(alert.textContent).not.toBe('')
  expect(within(panel).getAllByRole('listitem')).toHaveLength(7)
})

const withWidget = {
  ...emptyHome,
  built_ins: [],
  widgets: [
    {
      id: 10,
      source: 'personal',
      kind: 'widget',
      space_id: 2,
      app_id: 1,
      app_name: 'Expenses',
      widget_id: 'spend',
      widget: { id: 'spend', title: 'Spending', kind: 'shortcut', size: 'small' },
      state: 'ready',
    },
  ],
}

const toasts = () => document.querySelector('.ui-toaster')?.textContent ?? ''
const hidden = 'Setup checklist hidden for all admins. Get it back with Customize.'

test('dismissing says it is hidden for every admin and how to get it back', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/dismissed': { status: 204 },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  expect(toasts()).not.toContain(hidden)
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await waitFor(() => expect(toasts()).toContain(hidden))
})

test('a dismissal that fails says nothing is hidden', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/dismissed': { status: 500, body: { code: 'internal', error: 'internal error' } },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await screen.findByText(/internal|went wrong|failed/i)
  expect(toasts()).not.toContain(hidden)
})

test('a dismissal that finishes after the person signed out and another signed in shows no toast to the next person', async () => {
  let release: (() => void) | undefined
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/dismissed': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 204 }
    },
  })
  beginSession(1)
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await waitFor(() => expect(release).toBeDefined())
  act(() => {
    endSession()
    beginSession(2)
  })
  release?.()
  await new Promise((resolve) => setTimeout(resolve, 50))
  expect(toasts()).not.toContain(hidden)
  act(() => endSession())
})

test('a dismissal that finishes after the same account signed in again shows no toast', async () => {
  let release: (() => void) | undefined
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/dismissed': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 204 }
    },
  })
  beginSession(1)
  rememberLogin(1, 'first', 1000)
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss checklist' }))
  await waitFor(() => expect(release).toBeDefined())
  rememberLogin(1, 'second', 2000)
  release?.()
  await new Promise((resolve) => setTimeout(resolve, 50))
  expect(toasts()).not.toContain(hidden)
  act(() => endSession())
})

test('a skip that finishes after the same account signed in again loads nothing again', async () => {
  let release: (() => void) | undefined
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/skipped/invite': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 204 }
    },
  })
  beginSession(1)
  rememberLogin(1, 'first', 1000)
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Skip: Invite your team' }))
  await waitFor(() => expect(release).toBeDefined())
  const loads = () => calls.filter((c) => c.method === 'GET').length
  const before = loads()
  rememberLogin(1, 'second', 2000)
  release?.()
  await new Promise((resolve) => setTimeout(resolve, 50))
  expect(loads()).toBe(before)
  act(() => endSession())
})

const settle = () =>
  act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 50))
  })

test('a refused change that is answered after the same account signed in again shows no message and loads nothing again', async () => {
  let release: (() => void) | undefined
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
    'PUT /api/workspaces/1/checklist/skipped/invite': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 403, body: { code: 'admin_only', error: 'only a workspace admin can do this' } }
    },
  })
  beginSession(1)
  rememberLogin(1, 'first', 1000)
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Skip: Invite your team' }))
  await waitFor(() => expect(release).toBeDefined())
  const loads = () => calls.filter((c) => c.method === 'GET').length
  const before = loads()
  rememberLogin(1, 'second', 2000)
  release?.()
  await settle()
  expect(within(panel).queryByRole('alert')).toBeNull()
  expect(loads()).toBe(before)
  act(() => endSession())
})

const dismissedHome = (over: Parameters<typeof fakeFetch>[0] = {}) =>
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/checklist': { body: list({ dismissed: true }) },
    ...over,
  })

test('bringing the checklist back, answered after the same account signed in again, loads nothing again', async () => {
  let release: (() => void) | undefined
  const calls = dismissedHome({
    'DELETE /api/workspaces/1/checklist/dismissed': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 204 }
    },
  })
  beginSession(1)
  rememberLogin(1, 'first', 1000)
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Show the setup checklist' }))
  await waitFor(() => expect(release).toBeDefined())
  const loads = () => calls.filter((c) => c.path === '/api/workspaces/1/checklist').length
  const before = loads()
  rememberLogin(1, 'second', 2000)
  release?.()
  await settle()
  expect(loads()).toBe(before)
  act(() => endSession())
})

test('a refused bringing back, answered after the same account signed in again, shows no message and loads nothing', async () => {
  let release: (() => void) | undefined
  const calls = dismissedHome({
    'DELETE /api/workspaces/1/checklist/dismissed': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { status: 403, body: { code: 'admin_only', error: 'only a workspace admin can do this' } }
    },
  })
  beginSession(1)
  rememberLogin(1, 'first', 1000)
  render(<Shell me={admin} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Show the setup checklist' }))
  await waitFor(() => expect(release).toBeDefined())
  const loads = () => calls.filter((c) => c.path === '/api/workspaces/1/checklist').length
  const before = loads()
  rememberLogin(1, 'second', 2000)
  release?.()
  await settle()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(loads()).toBe(before)
  act(() => endSession())
})

test.each(['ltr', 'rtl'])(
  'when widgets arrive and the steps fold away, the keyboard stays in the checklist (%s)',
  async (dir) => {
    document.documentElement.dir = dir
    let release: (() => void) | undefined
    fakeFetch({
      'GET /api/workspaces/1/home': async () => {
        await new Promise<void>((resolve) => (release = resolve))
        return { body: withWidget }
      },
      'GET /api/workspaces/1/checklist': { body: list() },
      'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: { screen: 'main', components: [] } },
    })
    render(<Shell me={admin} onLogout={() => {}} />)
    const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
    const step = (await within(panel).findAllByRole('button', { name: /^Skip/ }))[0]
    step.focus()
    expect(document.activeElement).toBe(step)
    await waitFor(() => expect(release).toBeDefined())
    release?.()
    await within(panel).findByRole('button', { name: 'Show steps' })
    expect(within(panel).queryByRole('list')).toBeNull()
    expect(document.activeElement).not.toBe(document.body)
    expect(panel.contains(document.activeElement)).toBe(true)
  },
)

test('with widgets on Home the checklist shows its title and required count, and Show steps opens the steps', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: withWidget },
    'GET /api/workspaces/1/checklist': { body: list() },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: { screen: 'main', components: [] } },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  const toggle = within(panel).getByRole('button', { name: 'Show steps' })
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  expect(within(panel).getByRole('status').textContent).toBe('3 steps left')
  expect(within(panel).queryByRole('list')).toBeNull()
  expect(within(panel).queryByText(/A few steps to get this workspace ready/)).toBeNull()
  expect(within(panel).getByRole('button', { name: 'Dismiss checklist' })).toBeTruthy()

  fireEvent.click(toggle)
  expect(within(panel).getByRole('button', { name: 'Hide steps' }).getAttribute('aria-expanded')).toBe('true')
  expect(within(panel).getAllByRole('listitem')).toHaveLength(7)
  fireEvent.click(within(panel).getByRole('button', { name: 'Hide steps' }))
  expect(within(panel).queryByRole('list')).toBeNull()
})

test('with nothing on Home yet the checklist shows every step and has no Show steps button', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/checklist': { body: list() },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const panel = await screen.findByRole('region', { name: 'Set up your workspace' })
  await within(panel).findAllByRole('list')
  expect(within(panel).getAllByRole('listitem')).toHaveLength(7)
  expect(within(panel).queryByRole('button', { name: /steps$/ })).toBeNull()
})

test('an admin’s recent conversations wait for the checklist that goes above them, also when it fails', async () => {
  for (const reply of [{ body: list() }, { status: 500, body: { error: 'no', code: 'internal' } }]) {
    let resolve = () => {}
    const promise = new Promise<void>((done) => {
      resolve = done
    })
    const at = '2026-01-01T10:00:00Z'
    fakeFetch({
      'GET /api/workspaces/1/home': { body: { ...emptyHome, built_ins: ['conversations'] } },
      'GET /api/workspaces/1/conversations/recent': {
        body: {
          conversations: [{ id: 1, workspace_id: 1, title: 'Plan', role: 'owner', created_at: at, updated_at: at }],
        },
      },
      'GET /api/workspaces/1/checklist': () => promise.then(() => reply),
    })
    const { container, unmount } = render(<Shell me={admin} onLogout={() => {}} />)
    await screen.findByRole('link', { name: 'Continue “Plan”' })
    expect(screen.queryByRole('region', { name: 'Recent conversations' })).toBeNull()
    expect(container.querySelector('.ui-home-cell-skeleton')).toBeTruthy()
    await act(async () => resolve())
    expect(await screen.findByRole('region', { name: 'Recent conversations' })).toBeTruthy()
    expect(container.querySelector('.ui-home-cell-skeleton')).toBeNull()
    unmount()
  }
})

test('on the free models the service step stays open and says where chats go, and the chat asks for nothing', async () => {
  const items = list().items.map((item) => (item.id === 'provider' ? { ...item, state: 'todo' as const } : item))
  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/models': () => new Promise<never>(() => {}),
    'GET /api/workspaces/1/checklist': { body: list({ free_models: true, items }) },
  })
  const { unmount } = render(<Shell me={admin} onLogout={() => {}} />)
  const link = await screen.findByRole('link', { name: 'Connect a service' })
  const step = link.closest('li') as HTMLElement
  expect(within(step).getByText('To do')).toBeTruthy()
  expect(step.textContent).toContain('OpenCode’s free models, an outside service')
  expect(document.querySelector('.agent-setup-held')).toBeNull()
  unmount()

  fakeFetch({
    'GET /api/workspaces/1/home': { body: emptyHome },
    'GET /api/workspaces/1/models': () => new Promise<never>(() => {}),
    'GET /api/workspaces/1/checklist': { body: list({ items }) },
  })
  render(<Shell me={admin} onLogout={() => {}} />)
  const plain = (await screen.findByRole('link', { name: 'Connect a service' })).closest('li') as HTMLElement
  expect(plain.textContent).not.toContain('free models')
  expect(document.querySelector('.agent-setup-held')).toBeTruthy()
})
