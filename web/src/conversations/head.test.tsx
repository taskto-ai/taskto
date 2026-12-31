// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'

const conversation = (over: Record<string, unknown> = {}) => ({
  id: 7,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  ...over,
})

const MODELS = {
  'GET /api/workspaces/1/models': {
    body: {
      providers: [
        { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 's', name: 'Scripted S' }] },
      ],
    },
  },
  'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 's' } },
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const view = (factory: ReturnType<typeof fakeStreams>['factory']) => (
  <ConversationView
    workspace={1}
    id={7}
    backHref="/w/1/conversations"
    onChanged={() => {}}
    streams={factory}
    embedApps={false}
  />
)

const hold = () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  return { held, release }
}

test('the title is the heading and the button that starts a rename, which describes itself as Rename', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  render(view(fakeStreams().factory))
  const heading = await screen.findByRole('heading', { level: 2, name: 'Plans' })
  const button = within(heading).getByRole('button', { name: 'Plans' })
  expect(button.getAttribute('title')).toBe('Rename')
})

test('the title shows that it can be edited, from the keyboard too, and the head has no Rename button', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  const { container } = render(view(fakeStreams().factory))
  const heading = await screen.findByRole('heading', { level: 2, name: 'Plans' })
  expect(screen.queryByRole('button', { name: 'Rename' })).toBeNull()
  expect(container.querySelector('.ui-chat-rename-action')).toBeNull()
  const button = within(heading).getByRole('button', { name: 'Plans' })
  expect(button.querySelector('.ui-chat-title-edit')).not.toBeNull()
  button.focus()
  fireEvent.click(button)
  expect((await screen.findByLabelText('Title')) as HTMLInputElement).toBeTruthy()
})

test('an emptied or unchanged title ends the edit with the old name and sends nothing', async () => {
  const calls = fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Plans' }))
  fireEvent.change(screen.getByLabelText('Title'), { target: { value: '  ' } })
  fireEvent.submit(screen.getByLabelText('Title').closest('form') as HTMLFormElement)
  await waitFor(() => expect(screen.queryByLabelText('Title')).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Plans' })))
  fireEvent.click(screen.getByRole('button', { name: 'Plans' }))
  fireEvent.submit(screen.getByLabelText('Title').closest('form') as HTMLFormElement)
  await waitFor(() => expect(screen.queryByLabelText('Title')).toBeNull())
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
})

test('a viewer and a participant get a plain title and none of the owner controls', async () => {
  for (const role of ['viewer', 'participant']) {
    fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation({ role }) } })
    const { unmount } = render(view(fakeStreams().factory))
    const heading = await screen.findByRole('heading', { level: 2, name: 'Plans' })
    expect(within(heading).queryByRole('button')).toBeNull()
    for (const name of ['Share', 'Talk to the agent', 'More actions']) {
      expect(screen.queryByRole('button', { name }), `${role}: ${name}`).toBeNull()
    }
    if (role === 'participant') expect(screen.getByLabelText('Message')).toBeTruthy()
    else expect(screen.queryByLabelText('Message')).toBeNull()
    unmount()
  }
})

test('the voice button keeps its pressed state across a toggle', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  render(view(fakeStreams().factory))
  const voice = await screen.findByRole('button', { name: 'Talk to the agent' })
  expect(voice.getAttribute('aria-pressed')).toBe('false')
  fireEvent.click(voice)
  expect(screen.getByRole('button', { name: 'Talk to the agent' }).getAttribute('aria-pressed')).toBe('true')
  fireEvent.click(screen.getByRole('button', { name: 'Talk to the agent' }))
  expect(screen.getByRole('button', { name: 'Talk to the agent' }).getAttribute('aria-pressed')).toBe('false')
})

test('archive and unarchive from the menu send one request each while a save is held', async () => {
  const gate = hold()
  let archivedAt: string | null = null
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': () => ({ body: conversation({ archived_at: archivedAt }) }),
    'PATCH /api/workspaces/1/conversations/7': async (call) => {
      await gate.held
      archivedAt = (call.body as { archived?: boolean }).archived ? '2026-11-18T11:00:00.000Z' : null
      return { body: conversation({ archived_at: archivedAt }) }
    },
  })
  render(view(fakeStreams().factory))
  await screen.findByRole('heading', { name: 'Plans' })
  const open = async (name: string) => {
    fireEvent.click(screen.getByRole('button', { name: 'More actions' }))
    return screen.findByRole('menuitem', { name })
  }

  fireEvent.click(await open('Archive'))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
  const again = await open('Archive')
  expect(again.getAttribute('aria-disabled')).toBe('true')
  fireEvent.click(again)
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  fireEvent.keyDown(again, { key: 'Escape' })
  gate.release()
  await screen.findByText(
    'This conversation is archived: it is out of the main list and nothing can be added. Unarchive it to write in it again.',
  )

  fireEvent.click(await open('Unarchive'))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(2))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([
    { archived: true },
    { archived: false },
  ])
})

test('saving a title twice in a row sends one request', async () => {
  const gate = hold()
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'PATCH /api/workspaces/1/conversations/7': async () => {
      await gate.held
      return { body: conversation({ title: 'New' }) }
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Plans' }))
  fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'New' } })
  const form = screen.getByLabelText('Title').closest('form') as HTMLFormElement
  fireEvent.submit(form)
  fireEvent.submit(form)
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  gate.release()
  await waitFor(() => expect(screen.queryByLabelText('Title')).toBeNull())
})

test('Rename in the menu is unavailable while a title draft is open and keeps the draft', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Plans' }))
  fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Launch plan' } })
  fireEvent.click(screen.getByRole('button', { name: 'More actions' }))
  const rename = await screen.findByRole('menuitem', { name: 'Rename' })
  expect(rename.getAttribute('aria-disabled')).toBe('true')
  fireEvent.click(rename)
  expect((screen.getByLabelText('Title') as HTMLInputElement).value).toBe('Launch plan')
})

test('a failed rename keeps the field open with the error and can be tried again', async () => {
  let fail = true
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'PATCH /api/workspaces/1/conversations/7': () =>
      fail ? { status: 500, body: { error: 'could not save' } } : { body: conversation({ title: 'New' }) },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Plans' }))
  fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'New' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText(/Something unexpected happened \(error 500\)/)).toBeTruthy()
  expect((screen.getByLabelText('Title') as HTMLInputElement).value).toBe('New')
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByLabelText('Title')).toBeNull())
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(2)
})

test('the menu opens from the keyboard, Rename focuses the field and Escape returns to the title', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  render(view(fakeStreams().factory))
  await screen.findByRole('heading', { name: 'Plans' })
  const more = screen.getByRole('button', { name: 'More actions' })
  more.focus()
  fireEvent.keyDown(more, { key: 'ArrowDown' })
  const rename = await screen.findByRole('menuitem', { name: 'Rename' })
  await waitFor(() => expect(document.activeElement).toBe(rename))
  fireEvent.click(rename)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText('Title')))
  fireEvent.keyDown(screen.getByLabelText('Title'), { key: 'Escape' })
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Plans' })))

  fireEvent.keyDown(more, { key: 'ArrowUp' })
  const last = await screen.findAllByRole('menuitem')
  await waitFor(() => expect(document.activeElement).toBe(last.at(-1)))
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  await waitFor(() => expect(document.activeElement).toBe(more))
})

test('the stream state shows a badge only while it is not live and says the recovery', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  const { sources, factory } = fakeStreams()
  const { container } = render(view(factory))
  await screen.findByRole('heading', { name: 'Plans' })
  const slot = container.querySelector('.ui-chat-status-slot') as HTMLElement
  expect(slot.getAttribute('aria-live')).toBe('polite')
  expect(slot.querySelector('.ui-chat-status')?.textContent).toBe('Connecting…')
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  expect(slot.textContent).toBe('')
  act(() => sources[0].fail(false))
  expect(slot.querySelector('.ui-chat-status')?.textContent).toBe('Reconnecting…')
  act(() => sources[0].open())
  expect(slot.querySelector('.ui-chat-status')).toBeNull()
  expect(slot.textContent).toBe('Live')
})

test('the head shows the conversation model and where it came from, and no model before it is known', async () => {
  let model: { provider: string; model_id: string } | null = null
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ origin: { kind: 'routine', routine_id: 3 } }) },
    'GET /api/workspaces/1/conversations/7/model': () =>
      model ? { body: model } : { status: 404, body: { error: 'none', code: 'not_found' } },
  })
  const { container } = render(view(fakeStreams().factory))
  await screen.findByRole('heading', { name: 'Plans' })
  const chips = () => [...container.querySelectorAll('.ui-chat-chip')].map((c) => c.textContent)
  expect(chips()).toEqual(['Routine'])
  model = { provider: 'script', model_id: 's' }
  cleanup()
  const next = render(view(fakeStreams().factory))
  await waitFor(() =>
    expect([...next.container.querySelectorAll('.ui-chat-chip')].map((c) => c.textContent)).toEqual([
      'Scripted S',
      'Routine',
    ]),
  )
})

test('the same view switched to another conversation never shows the first one’s model while the second is read', async () => {
  const second = hold()
  fakeFetch({
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          {
            provider: 'script',
            name: 'Scripted',
            scope: 'instance',
            models: [
              { id: 's', name: 'Scripted S' },
              { id: 'o', name: 'Scripted O' },
            ],
          },
        ],
      },
    },
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 's' } },
    'GET /api/workspaces/1/conversations/8': { body: conversation({ id: 8, title: 'Other' }) },
    'GET /api/workspaces/1/conversations/8/model': async () => {
      await second.held
      return { body: { provider: 'script', model_id: 'o' } }
    },
  })
  const { factory } = fakeStreams()
  const at = (id: number) => (
    <ConversationView
      workspace={1}
      id={id}
      backHref="/w/1/conversations"
      onChanged={() => {}}
      streams={factory}
      embedApps={false}
    />
  )
  const { container, rerender } = render(at(7))
  const chips = () => [...container.querySelectorAll('.ui-chat-chip')].map((c) => c.textContent)
  await waitFor(() => expect(chips()).toEqual(['Scripted S']))
  rerender(at(8))
  await screen.findByRole('heading', { name: 'Other' })
  expect(chips()).not.toContain('Scripted S')
  second.release()
  await waitFor(() => expect(chips()).toEqual(['Scripted O']))
})

test('an app conversation is marked with its origin and an ordinary one has no origin chip', async () => {
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ origin: { kind: 'app', app_id: 2 } }) },
  })
  const { container } = render(view(fakeStreams().factory))
  await waitFor(() =>
    expect([...container.querySelectorAll('.ui-chat-chip')].map((c) => c.textContent)).toContain('App'),
  )
  cleanup()
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  const ordinary = render(view(fakeStreams().factory))
  await waitFor(() =>
    expect([...ordinary.container.querySelectorAll('.ui-chat-chip')].map((c) => c.textContent)).toEqual(['Scripted S']),
  )
})

test('a reader sets, changes and cancels their own reminder in local time', async () => {
  const path = '/api/workspaces/1/conversations/7/reminder'
  let at = ''
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'viewer' }) },
    [`GET ${path}`]: () => ({ body: { at } }),
    [`PUT ${path}`]: () => ({ body: { at } }),
    [`DELETE ${path}`]: { status: 204 },
  })
  render(view(fakeStreams().factory))
  const open = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'Remind me about this chat' }))
    return (await screen.findByLabelText('Local date and time')) as HTMLInputElement
  }
  for (const [label, value] of [
    ['Set reminder', '2098-01-15T14:00'],
    ['Change reminder', '2098-07-15T15:00'],
  ] as const) {
    const input = await open()
    if (at) expect(new Date(input.value).toISOString()).toBe(at)
    fireEvent.change(input, { target: { value } })
    fireEvent.click(screen.getByRole('button', { name: label }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    at = new Date(value).toISOString()
    expect(calls.filter((c) => c.method === 'PUT').at(-1)?.body).toEqual({ at })
  }
  await open()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel reminder' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === path)).toBe(true))
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('the owner turns mail and calendar on for one chat, and a refusal stays on screen', async () => {
  const path = '/api/workspaces/1/conversations/7'
  let state = 'off'
  let refuse = true
  const calls = fakeFetch({
    ...MODELS,
    [`GET ${path}`]: () => ({ body: conversation({ account_tools: state }) }),
    [`PUT ${path}/account-tools`]: () => {
      if (refuse) return { status: 409, body: { error: 'x', code: 'conversation_account_tools_ask' } }
      state = 'on'
      return { body: conversation({ account_tools: state }) }
    },
  })
  render(view(fakeStreams().factory))
  const open = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'More actions' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Mail and calendar' }))
  }
  await open()
  expect(await screen.findByText(/even if it found nothing, this chat can’t be shared/)).toBeTruthy()
  fireEvent.click(await screen.findByRole('button', { name: 'Turn on' }))
  expect(await screen.findByText(/always asks before the agent acts/)).toBeTruthy()
  refuse = false
  fireEvent.click(screen.getByRole('button', { name: 'Turn on' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(calls.filter((c) => c.method === 'PUT').at(-1)?.body).toEqual({ enabled: true })
})

test.each([
  ['a chat with no account to read', conversation()],
  ['a chat someone else owns', conversation({ role: 'viewer', account_tools: 'off' })],
])('%s offers no mail and calendar', async (_, body) => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body } })
  render(view(fakeStreams().factory))
  const more = await screen.findByRole('button', { name: /More actions|Remind me/ })
  fireEvent.click(more)
  expect(screen.queryByRole('menuitem', { name: 'Mail and calendar' })).toBeNull()
})
