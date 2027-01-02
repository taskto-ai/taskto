// @vitest-environment jsdom

import { act, cleanup, createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { navigate, parseRoute, usePath } from '../router'
import { type Call, fakeFetch } from '../test/fakes'
import { hueClass, labelHue } from '../ui/Label'
import { BoardsPage } from './BoardsPage'
import { localToday } from './due'
import { lastBoard, rememberBoard } from './lastBoard'

afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
  vi.unstubAllGlobals()
  vi.useRealTimers()
  Reflect.deleteProperty(document, 'hidden')
})

const B = '/api/workspaces/1/spaces/3/boards'
const C = `${B}/7/cards`
const by = { id: 2, name: 'Ann', agent: false }

const space = (access: 'write' | 'read') => ({
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: access === 'write' ? 'editor' : 'viewer',
  access,
})
const board = { id: 7, space_id: 3, kind: 'team', name: 'Launch', archived_at: null as string | null, version: 1 }
const conversation = (id: number, title: string, archived = false) => ({
  id,
  workspace_id: 1,
  title,
  archived_at: archived ? '2026-01-03T00:00:00Z' : null,
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
})

type TestCard = ReturnType<typeof card>
const card = (id: number, title: string, column: string, extra: Record<string, unknown> = {}) => ({
  id,
  board_id: 7,
  title,
  body: '',
  column,
  rank: 'V',
  archived_from: null as string | null,
  assignee: null as { kind: string; id?: number; name?: string } | null,
  blocked: false,
  blocked_reason: null as string | null,
  blocked_by: [] as number[],
  docs: [] as string[],
  conversations: [] as string[],
  due: null as string | null,
  labels: [] as string[],
  version: 1,
  updated_at: '2026-01-01T00:00:00Z',
  updated_by: by,
  ...extra,
})

type Hook = (call: Call) => Promise<{ status: number; body?: unknown } | undefined> | undefined

function server(access: 'write' | 'read', tweak?: (cards: TestCard[]) => void, hook?: Hook) {
  const cards: TestCard[] = [
    card(1, 'Write the post', 'todo', {
      body: 'Some **notes**',
      docs: ['launch/post.md'],
      conversations: ['7', '99'],
    }),
    card(2, 'Get approval', 'doing'),
  ]
  tweak?.(cards)
  const boards = [{ ...board }]
  const comments: Record<number, unknown[]> = {
    1: [
      {
        id: 1,
        card_id: 1,
        author: { ...by, agent: true, via: 'laptop' },
        body: 'Started *it*',
        created_at: '2026-01-01T00:00:00Z',
        mentions: [],
      },
    ],
    2: [],
    3: [],
    4: [],
    5: [],
  }
  const update = (id: number, version: number, apply: (c: TestCard) => void) => {
    const c = cards.find((x) => x.id === id) as TestCard
    if (version !== c.version)
      return { status: 409, body: { error: 'it changed since you read it: reload and try again', current: c } }
    apply(c)
    c.version++
    return { body: c }
  }
  const routes: Parameters<typeof fakeFetch>[0] = {
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(access)] } },
    'GET /api/workspaces/1/spaces/3/members': {
      body: {
        members: [
          { id: 2, email: 'ann@example.com', name: 'Ann', role: 'editor', added_at: '2026-01-01T00:00:00Z' },
          { id: 5, email: 'bo@example.com', name: 'Bo', role: 'viewer', added_at: '2026-01-01T00:00:00Z' },
          { id: 6, email: 'cy@example.com', name: 'Cy\\', role: 'viewer', added_at: '2026-01-01T00:00:00Z' },
        ],
      },
    },
    'GET /api/workspaces/1/spaces/3/docs': {
      body: {
        docs: ['readme.md', 'notes/plan.md', 'notes/ideas.md', 'launch/post.md'].map((path) => ({
          path,
          version: 'v1',
          size: 10,
          versioned: true,
        })),
      },
    },
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Launch plans')] } },
    'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [conversation(8, 'Old', true)] } },
    [`GET ${B}`]: (call) => ({
      body: { boards: boards.filter((b) => call.path.endsWith('?archived=true') || !b.archived_at) },
    }),
    [`PATCH ${B}/7`]: (call) => {
      const { version, name, archived } = call.body as { version: number; name?: string; archived?: boolean }
      const b = boards[0]
      if (version !== b.version) return { status: 409, body: { error: 'it changed since you read it', current: b } }
      if (name !== undefined) b.name = name
      if (archived !== undefined) b.archived_at = archived ? '2026-01-04T00:00:00Z' : null
      b.version++
      return { body: b }
    },
    [`POST ${B}`]: (call) => ({ status: 201, body: { ...board, id: 8, name: (call.body as { name: string }).name } }),
    [`GET ${B}/8/cards`]: { body: { cards: [] } },
    [`GET ${C}`]: (call) => ({
      body: {
        cards: cards.filter((c) =>
          call.path.endsWith('?column=archived') ? c.column === 'archived' : c.column !== 'archived',
        ),
      },
    }),
    [`POST ${C}`]: (call) => {
      const { title, column } = call.body as { title: string; column: string }
      const c = card(cards.length + 1, title, column)
      cards.push(c)
      comments[c.id] = []
      return { status: 201, body: c }
    },
  }
  for (const id of [1, 2, 3, 4, 5]) {
    routes[`GET ${C}/${id}`] = () => ({ body: { ...cards.find((c) => c.id === id), comments: comments[id] } })
    routes[`PATCH ${C}/${id}`] = (call) => {
      const { version, ...fields } = call.body as { version: number } & Partial<TestCard>
      return update(id, version, (c) => {
        if (fields.labels)
          fields.labels = [...new Set(fields.labels.map((l) => l.trim().replace(/\s+/g, ' ').toLowerCase()))].sort()
        if (fields.assignee?.kind === 'user')
          fields.assignee = { ...fields.assignee, name: { 2: 'Ann', 5: 'Bo', 6: 'Cy\\' }[fields.assignee.id ?? 0] }
        Object.assign(c, fields)
        c.blocked = Boolean(c.blocked_reason) || c.blocked_by.length > 0
      })
    }
    routes[`POST ${C}/${id}/move`] = (call) => {
      const { version, column, position } = call.body as { version: number; column: string; position?: number }
      return update(id, version, (c) => {
        cards.splice(cards.indexOf(c), 1)
        c.column = column
        const others = cards.filter((x) => x.column === column)
        const at = position === undefined || position >= others.length ? -1 : cards.indexOf(others[position])
        if (at < 0) cards.push(c)
        else cards.splice(at, 0, c)
      })
    }
    routes[`POST ${C}/${id}/archive`] = (call) =>
      update(id, (call.body as { version: number }).version, (c) => {
        c.archived_from = c.column as TestCard['archived_from']
        c.column = 'archived'
      })
    routes[`POST ${C}/${id}/restore`] = (call) =>
      update(id, (call.body as { version: number }).version, (c) => {
        c.column = c.archived_from ?? 'backlog'
        c.archived_from = null
      })
    routes[`POST ${C}/${id}/comments`] = (call) => {
      const comment = {
        id: 9,
        card_id: id,
        author: by,
        body: (call.body as { body: string }).body,
        created_at: '2026-01-02T00:00:00Z',
        mentions: [...(call.body as { body: string }).body.matchAll(/\(user:5\)/g)]
          .slice(0, 1)
          .map(() => ({ id: 5, name: 'Bo' })),
      }
      comments[id].push(comment)
      return { status: 201, body: comment }
    }
  }
  if (hook) {
    for (const key of Object.keys(routes)) {
      const route = routes[key]
      routes[key] = async (call) => (await hook(call)) ?? (typeof route === 'function' ? route(call) : route)
    }
  }
  const calls = fakeFetch(routes)
  return {
    cards,
    boards,
    comments,
    calls,
    sent: (method: string, path: string) =>
      calls.filter((c) => c.method === method && c.path === path).map((c) => c.body),
  }
}

async function openCard(title: string) {
  fireEvent.click(await screen.findByRole('button', { name: new RegExp(`^${title}`) }))
  return screen.findByRole('region', { name: title })
}

async function choose(scope: HTMLElement, button: string | RegExp, item: string | RegExp) {
  fireEvent.click(await within(scope).findByRole('button', { name: button }))
  fireEvent.click(await within(scope).findByRole('menuitem', { name: item }))
}

async function menuItems(scope: HTMLElement, button: string | RegExp) {
  const opener = await within(scope).findByRole('button', { name: button })
  fireEvent.click(opener)
  const items = within(scope).getAllByRole('menuitem')
  const names = items.map((i) => {
    const copy = i.cloneNode(true) as HTMLElement
    for (const hidden of copy.querySelectorAll('[aria-hidden="true"]')) hidden.remove()
    return copy.textContent
  })
  fireEvent.keyDown(items[0], { key: 'Escape' })
  return { names, items }
}

function press(el: HTMLElement) {
  el.focus()
  fireEvent.click(el)
}

const boardMenu = (item: string) => choose(document.body, 'Board actions', item)

const filterButton = (count = 0) =>
  screen.findByRole('button', { name: count ? `Filter the cards: Filter (${count})` : 'Filter the cards: Filter' })

async function filterBy(role: 'menuitem' | 'menuitemradio' | 'menuitemcheckbox', name: string, count = 0) {
  fireEvent.click(await filterButton(count))
  fireEvent.click(await screen.findByRole(role, { name }))
}

async function filterItems(count = 0) {
  fireEvent.click(await filterButton(count))
  const items = [...document.querySelectorAll<HTMLElement>('[role^="menuitem"]')]
  const names = items.map((i) => i.textContent)
  fireEvent.keyDown(items[0], { key: 'Escape' })
  return names
}

test('a viewer reads the board, its cards and their threads, but changes nothing', async () => {
  server('read')
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  expect(within(todo).getByText('Write the post')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /New board/ })).toBeNull()
  expect(screen.queryByRole('button', { name: /Add a card/ })).toBeNull()

  const view = await openCard('Write the post')
  expect((await within(view).findByText('notes')).tagName).toBe('STRONG')
  expect(within(view).getByText('Started').parentElement?.textContent).toBe('Started it')
  expect(within(view).getByText(/Ann \(agent, laptop\)/)).toBeTruthy()
  expect(within(view).getByText('To do')).toBeTruthy()
  expect(within(view).queryByRole('button', { name: /^Status/ })).toBeNull()
  expect(within(view).queryByRole('button', { name: /^Assignee/ })).toBeNull()
  for (const name of ['Edit', 'Mark as blocked', 'Card actions', 'Comment', 'Add a label']) {
    expect(within(view).queryByRole('button', { name })).toBeNull()
  }
  expect(within(view).queryByLabelText('Comment')).toBeNull()

  expect(within(view).getByText('launch/post.md')).toBeTruthy()
  const own = await within(view).findByRole('link', { name: 'Launch plans' })
  expect(own.getAttribute('href')).toBe('/w/1/conversations/7')
  expect(within(view).getByText('A conversation only its owner can open')).toBeTruthy()
  expect(within(view).queryByRole('button', { name: /Unlink/ })).toBeNull()
  expect(within(view).queryByRole('form')).toBeNull()
  expect((await menuItems(document.body, 'Board actions')).names).toEqual(['Archived cards', 'Show archived boards'])
  const item = within(todo)
    .getByRole('button', { name: /^Write the post/ })
    .closest('li') as HTMLElement
  expect(item.draggable).toBe(false)
  expect(screen.queryByRole('button', { name: /^Move/ })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add a card' })).toBeNull()
})

test('adds a card to a column and opens it', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Add a card to Review' }))
  const form = screen.getByRole('form', { name: 'New card in Review' })
  fireEvent.change(within(form).getByLabelText('Card title'), { target: { value: '  Proofread  ' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add' }))
  await screen.findByRole('region', { name: 'Proofread' })
  expect(sent('POST', C)).toEqual([{ title: 'Proofread', column: 'review' }])
  const review = screen.getByRole('region', { name: 'Review' })
  await within(review).findByText('Proofread')
})

test('edits a card, moves it to another column, and comments', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(await within(view).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(view).getByLabelText('Card title'), { target: { value: 'Write the launch post' } })
  fireEvent.change(within(view).getByLabelText('Description'), { target: { value: 'Draft in `notes`' } })
  press(within(view).getByRole('button', { name: 'Save' }))
  await screen.findByRole('region', { name: 'Write the launch post' })
  expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 1, title: 'Write the launch post', body: 'Draft in `notes`' }])
  await waitFor(() => expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Edit' })))

  await choose(view, 'Status: To do', 'Doing')
  await within(screen.getByRole('region', { name: 'Doing' })).findByText('Write the launch post')
  expect(sent('POST', `${C}/1/move`)).toEqual([{ version: 2, column: 'doing' }])

  fireEvent.change(within(view).getByLabelText('Comment'), { target: { value: 'Ready for **review**' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Comment' }))
  expect((await within(view).findByText('review')).tagName).toBe('STRONG')
  expect(sent('POST', `${C}/1/comments`)).toEqual([{ body: 'Ready for **review**' }])
  expect((within(view).getByLabelText('Comment') as HTMLTextAreaElement).value).toBe('')
})

test('mentions a person from the comment box, where the cursor is, by their ID', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const field = (await within(view).findByLabelText('Comment')) as HTMLTextAreaElement
  fireEvent.change(field, { target: { value: 'Thanks, please look' } })
  field.setSelectionRange(7, 7)
  await choose(view, 'Mention someone', 'Bo')
  await waitFor(() => expect(field.value).toBe('Thanks, @[Bo](user:5)  please look'))
  fireEvent.click(within(view).getByRole('button', { name: 'Comment' }))
  await waitFor(() => expect(sent('POST', `${C}/1/comments`)).toEqual([{ body: 'Thanks, @[Bo](user:5)  please look' }]))
  const posted = await within(view).findByText('@Bo', { selector: 'span.tt-mention' })
  expect(posted.parentElement?.textContent).toContain('Thanks, @Bo')
  expect(view.textContent).not.toContain('user:5')
})

test('shows a mention by the name the server gives for its ID, never by the label in the text', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const field = (await within(view).findByLabelText('Comment')) as HTMLTextAreaElement
  fireEvent.change(field, {
    target: { value: '@[Bo](user:77) hi @[Bo](user:5), `@[Mal](user:5)` and \\@[Esc](user:5)' },
  })
  fireEvent.click(within(view).getByRole('button', { name: 'Comment' }))
  await waitFor(() => expect(sent('POST', `${C}/1/comments`)).toHaveLength(1))
  const thread = within(view).getByRole('region', { name: 'Comments' })
  await waitFor(() => expect(within(thread).getAllByRole('listitem')).toHaveLength(2))
  const text = within(thread).getAllByRole('listitem')[1].textContent ?? ''
  expect(text).toContain('@Someone hi @Bo,')
  expect(text).toContain('@[Mal](user:5)')
  expect(view.querySelectorAll('.tt-mention')).toHaveLength(2)
  expect(text).not.toContain('@Bo @Bo')
  expect(view.querySelector('.tt-markdown a')).toBeNull()
})

test('a poll replaces the names a held comment shows, and a leading zero in an ID finds the name', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { comments } = server('read')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByText(/Ann \(agent, laptop\)/)
  comments[1].push({ ...comment(20, 'Hi @[Bo](user:05)'), mentions: [{ id: 5, name: 'Bo' }] })
  await act(() => vi.advanceTimersByTimeAsync(10_000))
  await within(view).findByText('@Bo', { selector: 'span.tt-mention' })
  comments[1][1] = { ...comment(20, 'Hi @[Bo](user:05)'), mentions: [{ id: 5, name: 'Beatrice' }] }
  await act(() => vi.advanceTimersByTimeAsync(10_000))
  await within(view).findByText('@Beatrice', { selector: 'span.tt-mention' })
  expect(within(view).queryByText('@Bo')).toBeNull()
})

test('a name ending in a backslash is written into the mention without it', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await choose(view, 'Mention someone', 'Cy\\')
  fireEvent.click(within(view).getByRole('button', { name: 'Comment' }))
  await waitFor(() => expect(sent('POST', `${C}/1/comments`)).toHaveLength(1))
  expect(sent('POST', `${C}/1/comments`)[0]).toEqual({ body: '@[Cy](user:6) ' })
})

test('a comment and a change in flight together both stay', async () => {
  const { sent } = server('write')
  const answered = globalThis.fetch
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).endsWith('/comments') && init?.method === 'POST') await held
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(await within(view).findByLabelText('Comment'), { target: { value: 'On my way' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Comment' }))
  await choose(view, 'Status: To do', 'Doing')
  await within(screen.getByRole('region', { name: 'Doing' })).findByText('Write the post')
  await act(async () => release())
  await within(view).findByText('On my way')
  await choose(view, 'Status: Doing', 'Review')
  await within(screen.getByRole('region', { name: 'Review' })).findByText('Write the post')
  expect(sent('POST', `${C}/1/move`)).toEqual([
    { version: 1, column: 'doing' },
    { version: 2, column: 'review' },
  ])
  expect(within(view).getByText('On my way')).toBeTruthy()
})

test('sets a card blocked by a reason and another card, then unblocks it', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  expect(within(view).queryByText('Blocked', { selector: 'dt' })).toBeNull()
  press(within(view).getByRole('button', { name: 'Mark as blocked' }))
  const form = within(view).getByRole('form', { name: 'Mark as blocked' })
  fireEvent.change(within(form).getByLabelText('Why is it blocked?'), { target: { value: 'waiting for legal' } })
  fireEvent.click(within(form).getByLabelText('Get approval'))
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect((await within(view).findByText(/^waiting for legal \(/)).textContent).toBe(
    'waiting for legal (waiting for Get approval)',
  )
  const todo = screen.getByRole('region', { name: 'To do' })
  await waitFor(() =>
    expect(within(todo).getByRole('button', { name: /^Write the post/ }).textContent).toContain('Blocked'),
  )
  expect(within(todo).getByRole('button', { name: /^Write the post/ }).textContent).toContain('waiting for legal')

  press(within(view).getByRole('button', { name: 'Unblock' }))
  const again = await within(view).findByRole('button', { name: 'Mark as blocked' })
  expect(within(view).queryByText('Blocked', { selector: 'dt' })).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(again))
  expect(sent('PATCH', `${C}/1`)).toEqual([
    { version: 1, blocked_reason: 'waiting for legal', blocked_by: [2] },
    { version: 2, blocked_reason: null, blocked_by: [] },
  ])
})

test('completed blockers remain editable, while other completed cards are not offered', async () => {
  server('write', (cards) => {
    cards[0].blocked = true
    cards[0].blocked_by = [2]
    cards[1].column = 'done'
    cards.push(card(3, 'Finished elsewhere', 'done'))
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Change' }))
  const blocker = within(view).getByLabelText<HTMLInputElement>('Get approval')
  expect(blocker.checked).toBe(true)
  fireEvent.click(blocker)
  const save = within(view).getByRole<HTMLButtonElement>('button', { name: 'Save' })
  expect(save.disabled).toBe(true)
  expect(
    within(view).getByRole('textbox', {
      name: 'Why is it blocked?',
      description: 'Enter a reason or choose a card.',
    }),
  ).toBeTruthy()
  fireEvent.click(within(view).getByLabelText('Get approval'))
  expect(save.disabled).toBe(false)
  expect(within(view).queryByLabelText('Finished elsewhere')).toBeNull()
  expect(within(view).getByText(/does not remove the dependency/)).toBeTruthy()
})

test('a stale change is shown, and redone over the current card only when asked', async () => {
  const { cards, sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByRole('button', { name: 'Edit' })
  Object.assign(cards[0], { title: 'Their title', version: 5 })

  await choose(view, 'Status: To do', 'Review')
  const alert = await within(view).findByRole('alert')
  expect(alert.textContent).toContain('Someone changed this card since you opened it.')
  expect(cards[0].column).toBe('todo')
  const { items } = await menuItems(view, 'Card actions')
  expect(items.find((i) => i.textContent === 'Archive')?.getAttribute('aria-disabled')).toBe('true')
  expect((within(view).getByRole('button', { name: /^Status/ }) as HTMLButtonElement).disabled).toBe(true)

  fireEvent.click(within(alert).getByRole('button', { name: 'Redo my change over it' }))
  await within(screen.getByRole('region', { name: 'Review' })).findByText('Their title')
  expect(sent('POST', `${C}/1/move`)).toEqual([
    { version: 1, column: 'review' },
    { version: 5, column: 'review' },
  ])
  expect(within(view).queryByRole('alert')).toBeNull()

  Object.assign(cards.find((c) => c.id === 1) as TestCard, { title: 'Newer title', version: 9 })
  fireEvent.click(within(view).getByRole('button', { name: 'Edit' }))
  fireEvent.change(within(view).getByLabelText('Card title'), { target: { value: 'Personal' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Save' }))
  fireEvent.click(await within(view).findByRole('button', { name: 'Load their version' }))
  await screen.findByRole('region', { name: 'Newer title' })
  expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 6, title: 'Personal', body: 'Some **notes**' }])
})

test('creates a team board and shows it', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await boardMenu('New board')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Ops' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(sent('POST', B)).toEqual([{ name: 'Ops' }]))
})

test('assigns a card to someone who can read the space, to the agent, and to nobody', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await waitFor(async () =>
    expect((await menuItems(view, 'Assignee: Nobody')).names).toEqual(['Nobody', 'Agent', 'Ann', 'Bo', 'Cy\\']),
  )
  await choose(view, 'Assignee: Nobody', 'Bo')
  await choose(view, 'Assignee: Bo', 'Agent')
  await choose(view, 'Assignee: Agent', 'Nobody')
  await within(view).findByRole('button', { name: 'Assignee: Nobody' })
  expect(sent('PATCH', `${C}/1`)).toEqual([
    { version: 1, assignee: { kind: 'user', id: 5 } },
    { version: 2, assignee: { kind: 'agent' } },
    { version: 3, assignee: null },
  ])
})

test('links documents and the writer’s own conversations, and unlinks any', async () => {
  const { cards, sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const links = view

  expect(within(links).queryByLabelText('Path of a document in this space')).toBeNull()
  fireEvent.click(within(links).getByRole('button', { name: 'Link a document…' }))
  const doc = within(links).getByRole('group', { name: 'Link a document' })
  fireEvent.click(await within(doc).findByRole('button', { name: 'Link notes/plan.md' }))
  await within(links).findByRole('link', { name: 'notes/plan.md' })
  await waitFor(() => expect(within(links).queryByRole('group', { name: 'Link a document' })).toBeNull())

  fireEvent.click(within(links).getByRole('button', { name: 'Link a conversation…' }))
  const conv = within(links).getByRole('group', { name: 'Link a conversation' })
  await within(conv).findByText('1 conversation')
  fireEvent.click(within(conv).getByRole('button', { name: 'Link Old (archived)' }))
  await within(links).findByRole('link', { name: 'Old' })

  fireEvent.click(within(links).getByRole('button', { name: 'Unlink this conversation' }))
  await waitFor(() => expect(within(links).queryByText('A conversation only its owner can open')).toBeNull())

  Object.assign(cards[0], { docs: [...cards[0].docs, 'theirs.md'], version: 8 })
  fireEvent.click(within(links).getByRole('button', { name: 'Unlink launch/post.md' }))
  const alert = await within(view).findByRole('alert')
  fireEvent.click(within(alert).getByRole('button', { name: 'Redo my change over it' }))
  await within(links).findByText('theirs.md')

  expect(sent('PATCH', `${C}/1`)).toEqual([
    { version: 1, docs: ['launch/post.md', 'notes/plan.md'] },
    { version: 2, conversations: ['7', '99', '8'] },
    { version: 3, conversations: ['7', '8'] },
    { version: 4, docs: ['notes/plan.md'] },
    { version: 8, docs: ['notes/plan.md', 'theirs.md'] },
  ])
})

const openPicker = async (view: HTMLElement) => {
  fireEvent.click(within(view).getByRole('button', { name: 'Link a document…' }))
  const picker = within(view).getByRole('group', { name: 'Link a document' })
  await within(picker).findByText('3 documents')
  return picker
}

test('the document picker lists the board’s space, narrows by what is typed, and leaves out what is linked', async () => {
  const { calls } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const picker = await openPicker(view)
  expect(
    within(picker)
      .getAllByRole('button', { name: /^Link / })
      .map((b) => b.getAttribute('aria-label')),
  ).toEqual(['Link notes/ideas.md', 'Link notes/plan.md', 'Link readme.md'])

  fireEvent.change(within(picker).getByLabelText('Find a document in this space'), { target: { value: 'NOTES pla' } })
  await within(picker).findByText('1 document')
  expect(within(picker).getAllByRole('button', { name: /^Link / })).toHaveLength(1)

  fireEvent.change(within(picker).getByLabelText('Find a document in this space'), { target: { value: 'launch' } })
  await within(picker).findByText('No document matches. Documents already linked aren’t listed.')

  const asked = calls.filter((c) => c.path.includes('/docs'))
  expect(asked.map((c) => c.path.split('?')[0])).toEqual(['/api/workspaces/1/spaces/3/docs'])
})

test('the linked documents are links to the document in Files & Docs', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const link = await within(view).findByRole('link', { name: 'launch/post.md' })
  expect(link.getAttribute('href')).toBe(`/w/1/knowledge/${encodeURIComponent('3:launch/post.md')}`)
})

test('a person who can only read a card sees its documents and no picker, and no list is asked for', async () => {
  const { calls } = server('read')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByRole('link', { name: 'launch/post.md' })
  expect(within(view).queryByRole('button', { name: 'Link a document…' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/docs'))).toEqual([])
})

test('a space whose documents the person cannot read offers nothing, and trying again asks again', async () => {
  let denied = true
  server('write', undefined, async (call) =>
    call.path.startsWith('/api/workspaces/1/spaces/3/docs') && denied
      ? { status: 403, body: { error: 'no access to this space', code: 'forbidden' } }
      : undefined,
  )
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Link a document…' }))
  const picker = within(view).getByRole('group', { name: 'Link a document' })
  await within(picker).findByRole('alert')
  expect(within(picker).queryAllByRole('button', { name: /^Link / })).toEqual([])
  denied = false
  fireEvent.click(within(picker).getByRole('button', { name: 'Try again' }))
  await within(picker).findByText('3 documents')
  expect(within(picker).queryByRole('alert')).toBeNull()
})

test('more matches than the picker shows say so', async () => {
  server('write', undefined, async (call) =>
    call.path.startsWith('/api/workspaces/1/spaces/3/docs')
      ? {
          status: 200,
          body: {
            docs: Array.from({ length: 60 }, (_, i) => ({
              path: `notes/n${String(i).padStart(2, '0')}.md`,
              version: 'v1',
              size: 1,
              versioned: true,
            })),
          },
        }
      : undefined,
  )
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Link a document…' }))
  const picker = within(view).getByRole('group', { name: 'Link a document' })
  await within(picker).findByText('60 documents')
  expect(within(picker).getAllByRole('button', { name: /^Link / })).toHaveLength(50)
  expect(within(picker).getByText('Showing the first 50. Type more to narrow the list.')).toBeTruthy()
})

test('Escape closes the picker, forgets the filter and puts the focus back on its button', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const picker = await openPicker(view)
  const filter = within(picker).getByLabelText('Find a document in this space')
  fireEvent.change(filter, { target: { value: 'plan' } })
  fireEvent.keyDown(filter, { key: 'Escape' })
  const opener = await within(view).findByRole('button', { name: 'Link a document…' })
  expect(within(view).queryByRole('group', { name: 'Link a document' })).toBeNull()
  expect(document.activeElement).toBe(opener)
  fireEvent.click(opener)
  expect((within(view).getByLabelText('Find a document in this space') as HTMLInputElement).value).toBe('')
  expect(sent('PATCH', `${C}/1`)).toEqual([])
})

test('a person made a viewer while the card is open is not offered the picker when they try it', async () => {
  let access: 'write' | 'read' = 'write'
  const { calls } = server('write', undefined, async (call) =>
    call.path === '/api/workspaces/1/spaces' ? { status: 200, body: { spaces: [space(access)] } } : undefined,
  )
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const opener = await within(view).findByRole('button', { name: 'Link a document…' })
  access = 'read'
  fireEvent.click(opener)
  await waitFor(() => expect(within(view).queryByRole('button', { name: 'Link a document…' })).toBeNull())
  expect(within(view).queryByRole('group', { name: 'Link a document' })).toBeNull()
  expect(within(view).queryByRole('button', { name: 'Unlink launch/post.md' })).toBeNull()
  expect(calls.filter((c) => c.method === 'PATCH')).toEqual([])
})

test('a link refused because the person became a viewer closes the picker and does not offer it again', async () => {
  let access: 'write' | 'read' = 'write'
  const { sent } = server('write', undefined, async (call) => {
    if (call.path === '/api/workspaces/1/spaces') return { status: 200, body: { spaces: [space(access)] } }
    if (call.method === 'PATCH' && call.path === `${C}/1`)
      return { status: 403, body: { error: 'you can only read this space', code: 'space_read_only' } }
    return undefined
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const picker = await openPicker(view)
  access = 'read'
  fireEvent.click(within(picker).getByRole('button', { name: 'Link notes/plan.md' }))
  await waitFor(() => expect(within(view).queryByRole('button', { name: 'Link a document…' })).toBeNull())
  expect(within(view).queryByRole('group', { name: 'Link a document' })).toBeNull()
  expect(sent('PATCH', `${C}/1`)).toHaveLength(1)
})

test('Cancel while a link is being saved leaves the focus on the button that opens the picker', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  server('write', undefined, async (call) => {
    if (call.method === 'PATCH' && call.path === `${C}/1`) await gate
    return undefined
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const picker = await openPicker(view)
  fireEvent.click(within(picker).getByRole('button', { name: 'Link notes/plan.md' }))
  const cancel = within(picker).getByRole('button', { name: 'Cancel' })
  cancel.focus()
  fireEvent.click(cancel)
  const opener = await within(view).findByRole('button', { name: 'Link a document…' })
  expect(document.activeElement).toBe(opener)
  await act(async () => release())
  await within(view).findByRole('link', { name: 'notes/plan.md' })
  expect(document.activeElement).toBe(opener)
  expect(within(view).queryByRole('group', { name: 'Link a document' })).toBeNull()
})

test('a picker opened again after Cancel stays open when the earlier link is saved', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  server('write', undefined, async (call) => {
    if (call.method === 'PATCH' && call.path === `${C}/1`) await gate
    return undefined
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const picker = await openPicker(view)
  fireEvent.click(within(picker).getByRole('button', { name: 'Link notes/plan.md' }))
  fireEvent.click(within(picker).getByRole('button', { name: 'Cancel' }))
  fireEvent.click(await within(view).findByRole('button', { name: 'Link a document…' }))
  const again = within(view).getByRole('group', { name: 'Link a document' })
  const filter = within(again).getByLabelText('Find a document in this space')
  await act(async () => release())
  await within(view).findByRole('link', { name: 'notes/plan.md' })
  expect(within(view).getByRole('group', { name: 'Link a document' })).toBeTruthy()
  expect(document.activeElement).toBe(filter)
})

test('a filter that is typed and not used asks before the card is left', async () => {
  server('write')
  window.history.replaceState(null, '', '/w/1/boards')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const picker = await openPicker(view)
  fireEvent.change(within(picker).getByLabelText('Find a document in this space'), { target: { value: 'plan' } })
  act(() => navigate('/w/1/settings'))
  await screen.findByRole('alertdialog', { name: 'Discard what you haven’t saved?' })
})

const bare = (cards: TestCard[]) => Object.assign(cards[0], { docs: [], conversations: [], body: '' })
const PART_LABELS = ['Labels', 'Blocked', 'Documents', 'Conversations']
const partRows = (view: HTMLElement) =>
  PART_LABELS.filter((name) => within(view).queryByText(name, { selector: 'dt' }) !== null)

test('a card with no optional properties gives them no row, only one line that offers to add each', async () => {
  server('write', bare)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByText('Add', { selector: 'dt' })
  expect(partRows(view)).toEqual([])
  for (const name of ['Add a label', 'Mark as blocked', 'Link a document', 'Link a conversation'])
    expect(within(view).getByRole('button', { name })).toBeTruthy()
})

for (const [button, row, field] of [
  ['Add a label', 'Labels', 'New label'],
  ['Mark as blocked', 'Blocked', 'Why is it blocked?'],
  ['Link a document', 'Documents', 'Find a document in this space'],
  ['Link a conversation', 'Conversations', 'Find one of your conversations'],
])
  test(`${row} opened from Add and cancelled takes its row away and gives the focus back to its button`, async () => {
    const { sent } = server('write', bare)
    render(<BoardsPage workspace={1} />)
    const view = await openCard('Write the post')
    for (const leave of ['Cancel', 'Escape']) {
      press(await within(view).findByRole('button', { name: button }))
      expect(partRows(view)).toEqual([row])
      expect(within(view).queryByRole('button', { name: button })).toBeNull()
      const input = within(view).getByLabelText(field)
      expect(document.activeElement).toBe(input)
      if (leave === 'Escape') fireEvent.keyDown(input, { key: 'Escape' })
      else press(within(view).getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(partRows(view)).toEqual([]))
      await waitFor(() => expect(document.activeElement).toBe(within(view).getByRole('button', { name: button })))
    }
    expect(sent('PATCH', `${C}/1`)).toEqual([])
  })

test('the first document gives its row the focus, and unlinking the last one gives it back to Add', async () => {
  server('write', bare)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  press(await within(view).findByRole('button', { name: 'Link a document' }))
  press(await within(view).findByRole('button', { name: 'Link notes/plan.md' }))
  await within(view).findByRole('link', { name: 'notes/plan.md' })
  await waitFor(() =>
    expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Link a document…' })),
  )
  expect(within(view).queryByRole('group', { name: 'Link a document' })).toBeNull()
  press(within(view).getByRole('button', { name: 'Unlink notes/plan.md' }))
  await waitFor(() => expect(partRows(view)).toEqual([]))
  await waitFor(() =>
    expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Link a document' })),
  )
})

test('removing the last label gives the focus to Add a label on the Add line', async () => {
  server('write', (cards) => {
    bare(cards)
    cards[0].labels = ['design']
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  press(await within(view).findByRole('button', { name: 'Remove the label design' }))
  await waitFor(() => expect(partRows(view)).toEqual([]))
  await waitFor(() => expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Add a label' })))
})

test('a first document saved after its picker was cancelled moves the focus from Add to its row', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  server('write', bare, async (call) => {
    if (call.method === 'PATCH' && call.path === `${C}/1`) await gate
    return undefined
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  press(await within(view).findByRole('button', { name: 'Link a document' }))
  press(await within(view).findByRole('button', { name: 'Link notes/plan.md' }))
  press(within(view).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Link a document' })),
  )
  await act(async () => release())
  await within(view).findByRole('link', { name: 'notes/plan.md' })
  await waitFor(() =>
    expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Link a document…' })),
  )
})

test('the conversation picker offers your own chats, archived too, without the linked ones, and narrows by title', async () => {
  const { sent } = server('write', undefined, async (call) =>
    call.path === '/api/workspaces/1/conversations'
      ? {
          status: 200,
          body: { conversations: [conversation(7, 'Launch plans'), conversation(9, 'Pricing for launch')] },
        }
      : undefined,
  )
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByRole('link', { name: 'Launch plans' })
  expect(within(view).getByText('A conversation only its owner can open')).toBeTruthy()
  press(within(view).getByRole('button', { name: 'Link a conversation…' }))
  const picker = within(view).getByRole('group', { name: 'Link a conversation' })
  await within(picker).findByText('2 conversations')
  const offered = () =>
    within(picker)
      .queryAllByRole('button', { name: /^Link / })
      .map((b) => b.getAttribute('aria-label'))
  expect(offered()).toEqual(['Link Pricing for launch', 'Link Old (archived)'])
  const find = within(picker).getByLabelText('Find one of your conversations')
  fireEvent.change(find, { target: { value: 'LAUNCH pri' } })
  expect(offered()).toEqual(['Link Pricing for launch'])
  fireEvent.change(find, { target: { value: 'plans' } })
  expect(offered()).toEqual([])
  expect(within(picker).getByText(/^No conversation matches/)).toBeTruthy()
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  fireEvent.change(find, { target: { value: 'pricing' } })
  press(within(picker).getByRole('button', { name: 'Link Pricing for launch' }))
  await within(view).findByRole('link', { name: 'Pricing for launch' })
  expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 1, conversations: ['7', '99', '9'] }])
  await waitFor(() => expect(within(view).queryByRole('group', { name: 'Link a conversation' })).toBeNull())
})

test('linking a conversation keeps the description being written', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(await within(view).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(view).getByLabelText('Description'), { target: { value: 'Half-written' } })
  press(within(view).getByRole('button', { name: 'Link a conversation…' }))
  press(await within(view).findByRole('button', { name: 'Link Old (archived)' }))
  await waitFor(() => expect(within(view).queryByRole('group', { name: 'Link a conversation' })).toBeNull())
  expect((within(view).getByLabelText('Description') as HTMLTextAreaElement).value).toBe('Half-written')
})

test('a conversation list that cannot be read says so in the picker, and trying again asks again', async () => {
  let failing = true
  server('write', bare, async (call) =>
    call.path === '/api/workspaces/1/conversations' && failing ? { status: 500, body: { error: 'no' } } : undefined,
  )
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  press(await within(view).findByRole('button', { name: 'Link a conversation' }))
  await within(view).findByRole('alert')
  failing = false
  fireEvent.click(within(view).getByRole('button', { name: 'Try again' }))
  await within(view).findByText('2 conversations')
})

test('an archived card still links documents and conversations, and offers no label or block', async () => {
  server('write', (cards) => {
    bare(cards)
    cards[0].column = 'archived'
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('button', { name: /^Get approval/ })
  await boardMenu('Archived cards')
  const view = await openCard('Write the post')
  expect(await within(view).findByRole('button', { name: 'Link a document' })).toBeTruthy()
  expect(within(view).getByRole('button', { name: 'Link a conversation' })).toBeTruthy()
  expect(within(view).queryByRole('button', { name: 'Add a label' })).toBeNull()
  expect(within(view).queryByRole('button', { name: 'Mark as blocked' })).toBeNull()
})

test('a viewer of a card with no optional properties sees no rows and nothing to add', async () => {
  const { calls } = server('read', bare)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByText('No description.')
  expect(partRows(view)).toEqual([])
  expect(within(view).queryByText('Add', { selector: 'dt' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/conversations'))).toEqual([])
})

test('renames and archives a team board, and finds it again among the archived', async () => {
  const { boards, sent } = server('write')
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await boardMenu('Rename')
  const form = screen.getByRole('form', { name: 'Rename the board' })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: ' Launch day ' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByRole('heading', { level: 1, name: 'Launch day' })
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Rename the board' })).toBeNull())

  await boardMenu('Archive the board')
  const asked = await screen.findByRole('alertdialog')
  expect(asked.textContent).toContain('Archive “Launch day”?')
  fireEvent.click(within(asked).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent('PATCH', `${B}/7`)).toHaveLength(1)

  Object.assign(boards[0], { name: 'Launch week', version: 6 })
  const archive = async () => {
    await boardMenu('Archive the board')
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Archive the board' }))
  }
  await archive()
  expect((await screen.findByRole('alert')).textContent).toContain('Someone changed this board')
  await screen.findByRole('heading', { level: 1, name: 'Launch week' })
  await archive()
  await screen.findByText('This space has no boards yet.')

  await boardMenu('Show archived boards')
  await screen.findByText('This board is archived: it is read-only.')
  expect(screen.queryByRole('button', { name: /Add a card/ })).toBeNull()
  expect((await menuItems(document.body, 'Board actions')).names).not.toContain('Rename')
  await boardMenu('Unarchive the board')
  await screen.findAllByRole('button', { name: /Add a card/ })

  expect(sent('PATCH', `${B}/7`)).toEqual([
    { version: 1, name: 'Launch day' },
    { version: 2, archived: true },
    { version: 6, archived: true },
    { version: 7, archived: false },
  ])
})

test('drags a card before another card, or to the end of a column', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const item = (title: string) =>
    screen.getByRole('button', { name: new RegExp(`^${title}`) }).closest('li') as HTMLElement
  expect(item('Write the post').draggable).toBe(true)

  fireEvent.dragStart(item('Write the post'))
  fireEvent.dragOver(screen.getByRole('region', { name: 'Doing' }))
  fireEvent.drop(item('Get approval'))
  const doing = screen.getByRole('region', { name: 'Doing' })
  await within(doing).findByText('Write the post')
  await within(view).findByRole('button', { name: 'Status: Doing' })

  fireEvent.dragStart(item('Get approval'))
  fireEvent.drop(screen.getByRole('region', { name: 'Done' }))
  await within(screen.getByRole('region', { name: 'Done' })).findByText('Get approval')

  fireEvent.dragStart(item('Get approval'))
  fireEvent.drop(screen.getByRole('region', { name: 'Done' }))

  await choose(view, 'Status: Doing', 'Review')
  await within(screen.getByRole('region', { name: 'Review' })).findByText('Write the post')
  expect(sent('POST', `${C}/1/move`)).toEqual([
    { version: 1, column: 'doing', position: 0 },
    { version: 2, column: 'review' },
  ])
  expect(sent('POST', `${C}/2/move`)).toEqual([{ version: 1, column: 'done' }])
})

function hide(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  act(() => {
    document.dispatchEvent(new Event('visibilitychange'))
  })
}

const reads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path === `${C}/1`).length

const comment = (id: number, body: string) => ({
  id,
  card_id: 1,
  author: { id: 5, name: 'Bo', agent: false },
  body,
  created_at: '2026-01-03T00:00:00Z',
  mentions: [],
})

test("the open card shows others' comments, read again only while the page is visible", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { calls, comments } = server('read')
  let held: Promise<void> | null = null
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (held && String(input) === `${C}/1`) await held
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByText(/Ann \(agent, laptop\)/)
  expect(reads(calls)).toBe(1)

  comments[1].push(comment(20, 'From **Bo**'))
  await act(() => vi.advanceTimersByTimeAsync(10_000))
  expect((await within(view).findByText('Bo', { selector: '.tt-markdown strong' })).tagName).toBe('STRONG')

  hide(true)
  comments[1].push(comment(21, 'While away'))
  await act(() => vi.advanceTimersByTimeAsync(60_000))
  expect(reads(calls)).toBe(2)
  expect(within(view).queryByText('While away')).toBeNull()

  hide(false)
  await within(view).findByText('While away')
  expect(reads(calls)).toBe(3)
  const thread = within(view).getByRole('region', { name: 'Comments' })
  expect(within(thread).getAllByRole('listitem')).toHaveLength(3)

  let release = () => {}
  held = new Promise((resolve) => {
    release = resolve
  })
  await act(() => vi.advanceTimersByTimeAsync(10_000))
  hide(true)
  await act(async () => release())
  await waitFor(() => expect(reads(calls)).toBe(4))
  await act(() => vi.advanceTimersByTimeAsync(60_000))
  expect(reads(calls)).toBe(4)
})

test('reading the thread backs off after failures, and stops for good when access is lost', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { calls } = server('read')
  let failing = 0
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (failing && String(input) === `${C}/1` && init?.method === 'GET') {
      calls.push({ method: 'GET', path: `${C}/1`, body: undefined, headers: {} })
      return new Response(JSON.stringify({ error: failing === 404 ? 'not found' : 'boom' }), { status: failing })
    }
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByText(/Ann \(agent, laptop\)/)
  const after = async (ms: number, count: number) => {
    await act(() => vi.advanceTimersByTimeAsync(ms))
    await waitFor(() => expect(reads(calls)).toBe(count))
  }

  failing = 500
  await after(10_000, 2)
  await after(10_000, 2)
  await after(10_000, 3)
  await after(30_000, 3)
  failing = 0
  await after(10_000, 4)
  await after(10_000, 5)

  failing = 404
  await after(10_000, 6)
  expect((await within(view).findByRole('alert')).textContent).toContain(
    'This card’s comments stopped updating: Something unexpected happened (error 404)',
  )
  await after(120_000, 6)
})

test('a link to a board archived since says so, and never opens another board in its place', async () => {
  const { boards } = server('write')
  boards[0].archived_at = '2026-01-04T00:00:00Z'
  boards.push({ ...board, id: 9, name: 'Other board', archived_at: null })
  render(<BoardsPage workspace={1} open="3:7:1" />)
  expect((await screen.findByRole('status')).textContent).toContain('archived or no longer available')
  expect(screen.queryByRole('heading', { name: 'Other board' })).toBeNull()
  expect(screen.queryByText('Write the post')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Show archived boards' }))
  await screen.findByText('This board is archived: it is read-only.')
  await screen.findByRole('region', { name: 'Write the post' })
})

test('a link to a board that is gone says so even among the archived', async () => {
  server('write')
  render(<BoardsPage workspace={1} open="3:55:1" />)
  await screen.findByText(/archived or no longer available/)
  await boardMenu('Show archived boards')
  await screen.findByText('The board this link points to is no longer available.')
  expect(screen.queryByRole('heading', { name: 'Launch' })).toBeNull()
})

const LATE = '2001-02-03'
const FAR = '2999-12-31'

const withPlanning = (cards: TestCard[]) => {
  Object.assign(cards[0], { due: LATE, labels: ['design', 'launch'] })
  Object.assign(cards[1], { due: FAR, labels: ['launch'] })
  cards.push(card(3, 'Ship it', 'done', { due: LATE, labels: ['design'] }), card(4, 'Plain card', 'backlog'))
}

test('the board shows due dates, late ones marked, and labels', async () => {
  server('read', withPlanning)
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  const late = within(todo).getByText('Overdue: Feb 3, 2001')
  expect(late.className).toContain('ui-badge-danger')
  expect(within(todo).getByText('design').className).toContain(hueClass(labelHue('design')))
  const doing = screen.getByRole('region', { name: 'Doing' })
  const far = within(doing).getByText('Due Dec 31, 2999')
  expect(far.className).not.toContain('ui-badge')
  const done = screen.getByRole('region', { name: 'Done' })
  expect(within(done).getByText('Due Feb 3, 2001').className).not.toContain('ui-badge')
  expect(within(screen.getByRole('region', { name: 'Backlog' })).queryByText(/Due|Overdue/)).toBeNull()
})

test('a card due today or tomorrow is due soon, in the warning tone', async () => {
  const today = localToday()
  server('read', (cards) => {
    cards[0].due = today
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  const soon = within(todo).getByText(/^Due /)
  expect(soon.className).toContain('ui-badge-warning')
})

test('filters the board by label, and to the overdue cards, with the count on the one Filter button', async () => {
  server('read', withPlanning)
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  expect(screen.queryByRole('group', { name: 'Filter the cards' })).toBeNull()
  expect(screen.queryByRole('checkbox')).toBeNull()
  const titlesShown = () =>
    screen
      .getAllByRole('button', { name: /^(Write the post|Get approval|Ship it|Plain card)/ })
      .map((b) => b.textContent?.slice(0, 8))
  expect(titlesShown()).toHaveLength(4)

  expect(await filterItems()).toEqual(['All labels', 'design', 'launch', 'Overdue only'])
  await filterBy('menuitemradio', 'design')
  expect(screen.getByRole('button', { name: /^Write the post/ })).toBeTruthy()
  expect(screen.getByRole('button', { name: /^Ship it/ })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Get approval/ })).toBeNull()
  expect(screen.queryByRole('button', { name: /^Plain card/ })).toBeNull()
  expect(within(screen.getByRole('region', { name: 'Doing' })).getByText('0')).toBeTruthy()
  expect(within(screen.getByRole('region', { name: 'Doing' })).getByText('No cards match.')).toBeTruthy()

  await filterBy('menuitemcheckbox', 'Overdue only', 1)
  await filterButton(2)
  expect(screen.getByRole('button', { name: /^Write the post/ })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Ship it/ })).toBeNull()
  expect(await filterItems(2)).toEqual(['All labels', 'design', 'launch', 'Overdue only', 'Clear filters'])

  await filterBy('menuitemradio', 'All labels', 2)
  await filterButton(1)
  expect(screen.queryByRole('button', { name: /^Get approval/ })).toBeNull()
  expect(screen.getByRole('button', { name: /^Write the post/ })).toBeTruthy()

  await filterBy('menuitemcheckbox', 'Overdue only', 1)
  await filterButton()
  expect(titlesShown()).toHaveLength(4)
})

test('Clear filters takes every filter off at once', async () => {
  server('read', withPlanning)
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await filterBy('menuitemradio', 'launch')
  await filterBy('menuitemcheckbox', 'Overdue only', 1)
  await filterButton(2)
  expect(screen.queryByRole('button', { name: /^Get approval/ })).toBeNull()
  await filterBy('menuitem', 'Clear filters', 2)
  await filterButton()
  expect(screen.getByRole('button', { name: /^Get approval/ })).toBeTruthy()
  expect(screen.getByRole('button', { name: /^Plain card/ })).toBeTruthy()
  expect(await filterItems()).not.toContain('Clear filters')
})

test('a label filter stays, with no cards, when its last card loses the label', async () => {
  server('write', (cards) => {
    withPlanning(cards)
    cards[2].labels = []
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await filterBy('menuitemradio', 'design')
  expect(screen.getByRole('button', { name: /^Write the post/ })).toBeTruthy()

  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Remove the label design' }))
  await waitFor(() => expect(within(view).queryByText('design')).toBeNull())
  await waitFor(() => expect(screen.queryByRole('button', { name: /^Write the post/ })).toBeNull())
  expect(await filterItems(1)).toContain('design')
  expect(screen.queryByRole('button', { name: /^Get approval/ })).toBeNull()
  await filterBy('menuitemradio', 'All labels', 1)
  expect(screen.getByRole('button', { name: /^Get approval/ })).toBeTruthy()
})

test('clearing the last filter keeps the focus in the header of that board in a split', async () => {
  server('write', (cards) => {
    cards[0].labels = ['design']
  })
  const { left, right } = sideBySide()
  await within(left).findByRole('button', { name: /^Filter the cards/ })
  press(await within(right).findByRole('button', { name: /^Filter the cards/ }))
  press(await screen.findByRole('menuitemradio', { name: 'design' }))
  press(within(right).getByRole('button', { name: /^Write the post/ }))
  const view = await screen.findByRole('region', { name: 'Write the post' })
  fireEvent.click(within(view).getByRole('button', { name: 'Remove the label design' }))
  await waitFor(() => expect(within(view).queryByText('design')).toBeNull())
  press(await within(right).findByRole('button', { name: 'Filter the cards: Filter (1)' }))
  press(await screen.findByRole('menuitem', { name: 'Clear filters' }))
  await waitFor(() => expect(within(right).queryByRole('button', { name: /^Filter the cards/ })).toBeNull())
  expect(document.activeElement).toBe(within(right).getByRole('button', { name: 'Board actions' }))
})

test('a board with no due dates or labels has no Filter button, and offers the archived cards in its menu', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  expect(screen.queryByRole('button', { name: /^Filter the cards/ })).toBeNull()
  expect(screen.queryByRole('checkbox')).toBeNull()
  expect((await menuItems(document.body, 'Board actions')).names).toContain('Archived cards')
})

test('a writer sets and clears the due date, and adds and removes labels, each over the latest card', async () => {
  const { sent } = server('write', withPlanning)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const due = within(view).getByLabelText('Due date') as HTMLInputElement
  expect(due.value).toBe(LATE)
  expect(due.getAttribute('aria-invalid')).toBeNull()
  expect(within(view).getByText('Overdue').className).toContain('ui-badge-danger')
  expect(within(view).queryByText(/Feb 3, 2001/)).toBeNull()

  const save = () => within(view).queryByRole('button', { name: 'Save the due date' }) as HTMLButtonElement | null
  expect(save()).toBeNull()
  fireEvent.change(due, { target: { value: '' } })
  expect(save()).toBeNull()
  fireEvent.change(due, { target: { value: '0002-01-02' } })
  fireEvent.change(due, { target: { value: '2999-01-02' } })
  expect(sent('PATCH', `${C}/1`)).toEqual([])
  expect(within(view).getByLabelText('Due date')).toBe(due)
  expect(due.disabled).toBe(false)
  expect(due.value).toBe('2999-01-02')
  expect(save()?.disabled).toBe(false)
  press(save() as HTMLButtonElement)
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 1, due: '2999-01-02' }]))
  await waitFor(() => expect((within(view).getByLabelText('Due date') as HTMLInputElement).value).toBe('2999-01-02'))
  await waitFor(() => expect(save()).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(due))

  fireEvent.click(within(view).getByRole('button', { name: 'Clear the due date' }))
  await waitFor(() => expect(sent('PATCH', `${C}/1`)[1]).toEqual({ version: 2, due: null }))
  await waitFor(() => expect(within(view).queryByRole('button', { name: 'Clear the due date' })).toBeNull())
  await waitFor(() => expect((within(view).getByLabelText('Due date') as HTMLInputElement).value).toBe(''))

  fireEvent.click(within(view).getByRole('button', { name: 'Add a label' }))
  const add = async (text: string) => {
    fireEvent.change(within(view).getByLabelText('New label'), { target: { value: text } })
    fireEvent.click(within(view).getByRole('button', { name: 'Add label' }))
  }
  await add('  Needs   REVIEW ')
  await waitFor(() =>
    expect(sent('PATCH', `${C}/1`)[2]).toEqual({ version: 3, labels: ['design', 'launch', 'Needs   REVIEW'] }),
  )
  await within(view).findByText('needs review')
  await add('DESIGN')
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toHaveLength(4))
  expect(sent('PATCH', `${C}/1`)[3]).toEqual({
    version: 4,
    labels: ['design', 'launch', 'needs review', 'DESIGN'],
  })

  fireEvent.click(within(view).getByRole('button', { name: 'Remove the label launch' }))
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toHaveLength(5))
  expect(sent('PATCH', `${C}/1`)[4]).toEqual({ version: 5, labels: ['design', 'needs review'] })
  await waitFor(() => expect(within(view).queryByText('launch')).toBeNull())
})

test('saving the due date keeps an unsaved title and description draft', async () => {
  const { sent } = server('write', withPlanning)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Edit' }))
  fireEvent.change(within(view).getByLabelText('Description'), { target: { value: 'Half-written' } })
  fireEvent.change(within(view).getByLabelText('Due date'), { target: { value: '2999-01-02' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Save the due date' }))
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 1, due: '2999-01-02' }]))
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toHaveLength(1))
  expect((within(view).getByLabelText('Description') as HTMLTextAreaElement).value).toBe('Half-written')
})

test('a failed due date save leaves the draft to save again', async () => {
  const { sent } = server('write', withPlanning)
  const answered = globalThis.fetch
  let failing = true
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (failing && init?.method === 'PATCH') {
      failing = false
      return new Response(JSON.stringify({ error: 'no' }), {
        status: 500,
        headers: { 'Content-Type': 'application/json' },
      })
    }
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(within(view).getByLabelText('Due date'), { target: { value: '2999-01-02' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Save the due date' }))
  await within(view).findByRole('alert')
  expect((within(view).getByLabelText('Due date') as HTMLInputElement).value).toBe('2999-01-02')
  await waitFor(() =>
    expect((within(view).getByRole('button', { name: 'Save the due date' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(view).getByRole('button', { name: 'Save the due date' }))
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 1, due: '2999-01-02' }]))
})

test('a date or label typed while a save is pending is kept', async () => {
  const { sent } = server('write', withPlanning)
  const answered = globalThis.fetch
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === 'PATCH') await held
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(within(view).getByLabelText('Due date'), { target: { value: '2999-01-02' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Save the due date' }))
  fireEvent.change(within(view).getByLabelText('Due date'), { target: { value: '2999-03-04' } })
  release()
  await waitFor(() => expect(sent('PATCH', `${C}/1`)).toHaveLength(1))
  await within(view).findByRole('button', { name: 'Clear the due date' })
  await act(async () => {})
  expect((within(view).getByLabelText('Due date') as HTMLInputElement).value).toBe('2999-03-04')
  expect((within(view).getByRole('button', { name: 'Save the due date' }) as HTMLButtonElement).disabled).toBe(false)
})

test('a label typed while a label is being added is kept', async () => {
  const { sent } = server('write', withPlanning)
  const answered = globalThis.fetch
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method === 'PATCH') await held
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Add a label' }))
  const field = within(view).getByLabelText('New label') as HTMLInputElement
  fireEvent.change(field, { target: { value: 'first' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Add label' }))
  fireEvent.change(field, { target: { value: 'second' } })
  release()
  await within(view).findByText('first')
  expect(sent('PATCH', `${C}/1`)).toHaveLength(1)
  expect((within(view).getByLabelText('New label') as HTMLInputElement).value).toBe('second')
})

test('a viewer sees the due date and labels but cannot change them', async () => {
  server('read', withPlanning)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  expect(within(view).getByText('Feb 3, 2001')).toBeTruthy()
  const due = within(view).getByText('Overdue')
  expect(due.className).toContain('ui-badge-danger')
  expect(within(view).getByText('design')).toBeTruthy()
  expect(within(view).queryByLabelText('Due date')).toBeNull()
  expect(within(view).queryByRole('button', { name: 'Add a label' })).toBeNull()
  expect(within(view).queryByRole('button', { name: /Remove the label/ })).toBeNull()
  const plain = await openCard('Plain card')
  expect(within(plain).getByText('No due date.')).toBeTruthy()
  expect(within(plain).queryByText('Labels')).toBeNull()
  expect(within(plain).queryByText('Add')).toBeNull()
})

test('a card moves by its Move menu, without a mouse, as a drop there would, and the move is said', async () => {
  const { sent } = server('write', (cards) => {
    cards.push(card(3, 'Draft the email', 'todo'), card(4, 'Book the call', 'todo'))
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })

  expect((await menuItems(todo, 'Move “Write the post”')).names).toEqual([
    'To the bottom of “To do”',
    'To the “Backlog” column',
    'To the “Doing” column',
    'To the “Review” column',
    'To the “Done” column',
  ])
  expect((await menuItems(todo, 'Move “Book the call”')).names[0]).toBe('To the top of “To do”')
  expect((await menuItems(todo, 'Move “Book the call”')).names).not.toContain('To the bottom of “To do”')

  await choose(todo, 'Move “Book the call”', 'To the top of “To do”')
  await waitFor(() => expect(sent('POST', `${C}/4/move`)).toEqual([{ version: 1, column: 'todo', position: 0 }]))
  expect((await screen.findByRole('status')).textContent).toBe('Moved “Book the call” to the top of “To do”.')

  await choose(todo, 'Move “Draft the email”', 'To the “Review” column')
  const review = screen.getByRole('region', { name: 'Review' })
  const moved = await within(review).findByRole('button', { name: /^Draft the email/ })
  expect(sent('POST', `${C}/3/move`)).toEqual([{ version: 1, column: 'review' }])
  await waitFor(() =>
    expect(screen.getByRole('status').textContent).toBe('Moved “Draft the email” to the bottom of “Review”.'),
  )
  await waitFor(() => expect(document.activeElement).toBe(moved))
})

test('closing the card gives the focus back to it on the board, wherever it moved', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await choose(view, 'Status: To do', 'Doing')
  const doing = screen.getByRole('region', { name: 'Doing' })
  await within(doing).findByRole('button', { name: /^Write the post/ })
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())
  await waitFor(() =>
    expect(document.activeElement).toBe(within(doing).getByRole('button', { name: /^Write the post/ })),
  )
})

test('closing the card as the board refreshes still gives the focus back to it', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const doing = screen.getByRole('region', { name: 'Doing' })
  const landed = new Promise<void>((resolve) => {
    const watch = new MutationObserver(() => {
      if (!doing.querySelector('[data-card-open="1"]')) return
      watch.disconnect()
      fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
      resolve()
    })
    watch.observe(doing, { subtree: true, childList: true })
  })
  await choose(view, 'Status: To do', 'Doing')
  await landed
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())
  await waitFor(() =>
    expect(document.activeElement).toBe(within(doing).getByRole('button', { name: /^Write the post/ })),
  )
})

function sideBySide() {
  render(
    <>
      <section aria-label="Left pane">
        <BoardsPage workspace={1} />
      </section>
      <section aria-label="Right pane">
        <BoardsPage workspace={1} />
      </section>
    </>,
  )
  return {
    left: screen.getByRole('region', { name: 'Left pane' }),
    right: screen.getByRole('region', { name: 'Right pane' }),
  }
}

test('with two boards side by side, closing a card gives the focus back to its tile in its own board', async () => {
  server('write')
  const { right } = sideBySide()
  fireEvent.click(await within(right).findByRole('button', { name: /^Write the post/ }))
  const view = await screen.findByRole('region', { name: 'Write the post' })
  fireEvent.keyDown(view, { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())
  await waitFor(() =>
    expect(document.activeElement).toBe(within(right).getByRole('button', { name: /^Write the post/ })),
  )
})

test('with two boards side by side, closing a card just archived gives the focus to its column in its own board', async () => {
  server('write')
  const { left, right } = sideBySide()
  await within(left).findByRole('button', { name: /^Write the post/ })
  fireEvent.click(await within(right).findByRole('button', { name: /^Write the post/ }))
  const view = await screen.findByRole('region', { name: 'Write the post' })
  await choose(view, 'Card actions', 'Archive')
  const todo = within(right).getByRole('region', { name: 'To do' })
  await waitFor(() => expect(within(todo).queryByRole('button', { name: /^Write the post/ })).toBeNull())
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())
  await waitFor(() => expect(todo.contains(document.activeElement)).toBe(true))
})

test('with a card open in each of two boards side by side, each drawer keeps the focus in itself', async () => {
  server('write', withPlanning)
  const { left, right } = sideBySide()
  fireEvent.click(await within(left).findByRole('button', { name: /^Write the post/ }))
  const first = await screen.findByRole('region', { name: 'Write the post' })
  fireEvent.click(await within(right).findByRole('button', { name: /^Get approval/ }))
  const second = await screen.findByRole('region', { name: 'Get approval' })
  expect(first.isConnected).toBe(true)
  for (const view of [second, first]) {
    press(within(view).getByRole('button', { name: 'Add a label' }))
    press(within(view).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Add a label' })))
  }
})

test('with two boards side by side, opening a card brings its tile into view in its own board', async () => {
  server('read')
  const seen: Element[] = []
  Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
    seen.push(this)
  })
  try {
    const { left, right } = sideBySide()
    const other = await within(left).findByRole('button', { name: /^Get approval/ })
    const tile = await within(right).findByRole('button', { name: /^Get approval/ })
    fireEvent.click(tile)
    await screen.findByRole('region', { name: 'Get approval' })
    await waitFor(() => expect(seen).toContain(tile))
    expect(seen).not.toContain(other)
  } finally {
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  }
})

test('the card being viewed is marked on the board', async () => {
  server('read')
  render(<BoardsPage workspace={1} />)
  await openCard('Write the post')
  expect(screen.getByRole('button', { name: /^Write the post/ }).getAttribute('aria-current')).toBe('true')
  expect(screen.getByRole('button', { name: /^Get approval/ }).getAttribute('aria-current')).toBeNull()
})

test('a column’s add button opens its form, and Escape closes it with the focus back on the button', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const add = await screen.findByRole('button', { name: 'Add a card to Done' })
  press(add)
  const form = screen.getByRole('form', { name: 'New card in Done' })
  fireEvent.keyDown(within(form).getByLabelText('Card title'), { key: 'Escape' })
  expect(screen.queryByRole('form', { name: 'New card in Done' })).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(add))
  fireEvent.click(screen.getByRole('button', { name: 'Add a card' }))
  expect(screen.getByRole('form', { name: 'New card in Backlog' })).toBeTruthy()
  expect(sent('POST', C)).toEqual([])
})

test('the board shows its shape while its cards load', async () => {
  server('read')
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input) === C) await held
    return answered(input, init)
  })
  const { container } = render(<BoardsPage workspace={1} />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  expect(container.querySelector('[aria-busy="true"]')?.textContent).toBe('Loading…')
  expect(screen.queryByRole('region', { name: 'To do' })).toBeNull()
  await act(async () => release())
  await screen.findByRole('region', { name: 'To do' })
  expect(container.querySelector('[aria-busy="true"]')).toBeNull()
})

test('a team space with no boards offers a writer to create one, and a viewer nothing', async () => {
  server('write')
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) =>
    String(input) === B ? Response.json({ boards: [] }) : answered(input, init),
  )
  render(<BoardsPage workspace={1} />)
  await screen.findByText('This space has no boards yet.')
  fireEvent.click(screen.getByRole('button', { name: 'New board' }))
  expect(screen.getByRole('form', { name: 'New board' })).toBeTruthy()
  cleanup()

  server('read')
  const readerFetch = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) =>
    String(input) === B ? Response.json({ boards: [] }) : readerFetch(input, init),
  )
  render(<BoardsPage workspace={1} />)
  await screen.findByText('This space has no boards yet.')
  expect(screen.queryByRole('button', { name: 'New board' })).toBeNull()
})

test('another board of the space is chosen from the menu beside the board’s name', async () => {
  const { boards } = server('write')
  boards.push({ ...board, id: 8, name: 'Ops' })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  expect((await menuItems(document.body, 'Switch board: Launch in Team')).names).toEqual(['Launch', 'Ops'])
  await choose(document.body, 'Switch board: Launch in Team', 'Ops')
  await screen.findByRole('heading', { level: 1, name: 'Ops' })
  await screen.findByRole('region', { name: 'To do' })
})

const discardAsked = () => screen.queryByRole('alertdialog', { name: 'Discard what you haven’t saved?' })

test('Escape asks before it closes a card over an unsaved description, and Cancel keeps the draft', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(await within(view).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(view).getByLabelText('Description'), { target: { value: 'Half-written' } })
  const preview = within(view).getByRole('radio', { name: 'Preview' })
  fireEvent.click(preview)
  fireEvent.keyDown(preview, { key: 'Escape' })
  const asked = await screen.findByRole('alertdialog', { name: 'Discard what you haven’t saved?' })
  expect(document.activeElement).toBe(within(asked).getByRole('button', { name: 'Cancel' }))
  fireEvent.click(within(asked).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(discardAsked()).toBeNull())
  expect(screen.getByRole('region', { name: 'Write the post' })).toBeTruthy()
  fireEvent.click(within(view).getByRole('radio', { name: 'Write' }))
  expect((within(view).getByLabelText('Description') as HTMLTextAreaElement).value).toBe('Half-written')

  fireEvent.keyDown(within(view).getByRole('radio', { name: 'Write' }), { key: 'Escape' })
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Discard' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())
  expect(sent('PATCH', `${C}/1`)).toEqual([])
})

test('the close button and another card ask first over a comment being written; nothing unsaved closes at once', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  let view = await openCard('Write the post')
  fireEvent.change(await within(view).findByLabelText('Comment'), { target: { value: 'Half a thought' } })

  fireEvent.click(screen.getByRole('button', { name: /^Get approval/ }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(discardAsked()).toBeNull())
  expect((within(view).getByLabelText('Comment') as HTMLTextAreaElement).value).toBe('Half a thought')
  expect(screen.queryByRole('region', { name: 'Get approval' })).toBeNull()

  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  expect(await screen.findByRole('alertdialog')).toBeTruthy()
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Discard' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())

  view = await openCard('Get approval')
  fireEvent.keyDown(within(view).getByRole('button', { name: 'Close' }), { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Get approval' })).toBeNull())
  expect(discardAsked()).toBeNull()
})

test('a label typed into its form, or a reason into the blocked form, is asked about before the card closes', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(within(view).getByRole('button', { name: 'Add a label' }))
  fireEvent.change(within(view).getByLabelText('New label'), { target: { value: 'half' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(discardAsked()).toBeNull())
  fireEvent.click(within(view).getByRole('button', { name: 'Cancel' }))

  fireEvent.click(within(view).getByRole('button', { name: 'Mark as blocked' }))
  fireEvent.change(within(view).getByLabelText('Why is it blocked?'), { target: { value: 'waiting' } })
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  expect(await screen.findByRole('alertdialog')).toBeTruthy()
})

test('moving a card to the top and then the bottom of its column says each place', async () => {
  server('write', (cards) => {
    cards.push(card(3, 'Draft the email', 'todo'), card(4, 'Book the call', 'todo'))
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  await choose(todo, 'Move “Book the call”', 'To the top of “To do”')
  await waitFor(() =>
    expect(screen.getByRole('status').textContent).toBe('Moved “Book the call” to the top of “To do”.'),
  )
  await choose(todo, 'Move “Book the call”', 'To the bottom of “To do”')
  await waitFor(() =>
    expect(screen.getByRole('status').textContent).toBe('Moved “Book the call” to the bottom of “To do”.'),
  )
})

test('a drop onto a card in the middle of a column says before which card it went', async () => {
  server('write', (cards) => {
    cards.push(card(3, 'Draft the email', 'todo'), card(4, 'Book the call', 'todo'))
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  const item = (title: string) =>
    screen.getByRole('button', { name: new RegExp(`^${title}`) }).closest('li') as HTMLElement
  fireEvent.dragStart(item('Book the call'))
  fireEvent.drop(item('Draft the email'))
  await waitFor(() =>
    expect(screen.getByRole('status').textContent).toBe('Moved “Book the call” before “Draft the email” in “To do”.'),
  )
})

function dragAt(type: 'dragOver' | 'drop', el: HTMLElement, clientY: number) {
  const event = createEvent[type](el)
  Object.defineProperty(event, 'clientY', { value: clientY })
  fireEvent(el, event)
}

function laidOut(items: HTMLElement[]) {
  items.forEach((el, i) => {
    el.getBoundingClientRect = () => new DOMRect(0, i * 100, 200, 80)
  })
}

test('while a card is dragged, an insertion mark shows above or below the card under the pointer and Escape removes it', async () => {
  const { sent } = server('write', (cards) => {
    cards.push(
      card(3, 'Draft the email', 'todo'),
      card(4, 'Book the call', 'todo'),
      card(5, 'Send the invoice', 'todo'),
    )
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  const item = (title: string) =>
    screen.getByRole('button', { name: new RegExp(`^${title}`) }).closest('li') as HTMLElement
  const marked = () =>
    [...todo.querySelectorAll<HTMLElement>('[data-landing]')].map((el) => [el.textContent, el.dataset.landing])
  laidOut(['Draft the email', 'Book the call', 'Send the invoice'].map(item))
  expect(marked()).toEqual([])

  fireEvent.dragStart(item('Draft the email'))
  dragAt('dragOver', item('Send the invoice'), 210)
  expect(marked()).toEqual([[expect.stringContaining('Send the invoice'), 'before']])

  dragAt('dragOver', item('Send the invoice'), 270)
  expect(marked()).toEqual([[expect.stringContaining('Send the invoice'), 'after']])

  dragAt('dragOver', item('Book the call'), 120)
  expect(marked()).toEqual([])

  dragAt('dragOver', item('Book the call'), 180)
  expect(marked()).toEqual([[expect.stringContaining('Send the invoice'), 'before']])

  const pressed = createEvent.keyDown(window, { key: 'Escape', cancelable: true })
  fireEvent(window, pressed)
  expect(pressed.defaultPrevented).toBe(true)
  expect(marked()).toEqual([])
  expect(todo.hasAttribute('data-drop')).toBe(false)
  expect(sent('POST', `${C}/3/move`)).toEqual([])
})

test('the mark goes when the pointer leaves the column, and a drop on the dragged card follows the pointer past it', async () => {
  const { sent } = server('write', (cards) => {
    cards.push(card(3, 'Draft the email', 'todo'), card(4, 'Book the call', 'todo'))
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  const item = (title: string) =>
    screen.getByRole('button', { name: new RegExp(`^${title}`) }).closest('li') as HTMLElement
  laidOut(['Draft the email', 'Book the call'].map(item))
  fireEvent.dragStart(item('Draft the email'))
  dragAt('dragOver', item('Book the call'), 190)
  expect(todo.querySelector('[data-landing]')).not.toBeNull()
  const out = createEvent.dragLeave(todo)
  Object.defineProperty(out, 'relatedTarget', { value: document.body })
  fireEvent(todo, out)
  expect(todo.querySelector('[data-landing]')).toBeNull()
  expect(todo.hasAttribute('data-drop')).toBe(false)
  dragAt('dragOver', item('Book the call'), 190)
  const inside = createEvent.dragLeave(item('Book the call'))
  Object.defineProperty(inside, 'relatedTarget', { value: item('Book the call').firstElementChild })
  fireEvent(item('Book the call'), inside)
  expect(todo.querySelector('[data-landing]')).not.toBeNull()
  dragAt('drop', item('Draft the email'), 190)
  await waitFor(() => expect(sent('POST', `${C}/3/move`)).toEqual([{ version: 1, column: 'todo' }]))
})

test('a card dropped on the lower half of another card lands after it, and the mark goes when the drag ends', async () => {
  const { sent } = server('write', (cards) => {
    cards.push(
      card(3, 'Draft the email', 'todo'),
      card(4, 'Book the call', 'todo'),
      card(5, 'Send the invoice', 'todo'),
    )
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  const item = (title: string) =>
    screen.getByRole('button', { name: new RegExp(`^${title}`) }).closest('li') as HTMLElement
  laidOut(['Draft the email', 'Book the call', 'Send the invoice'].map(item))

  fireEvent.dragStart(item('Send the invoice'))
  dragAt('dragOver', item('Draft the email'), 70)
  expect(todo.querySelector('[data-landing]')?.textContent).toContain('Book the call')
  fireEvent.dragEnd(item('Send the invoice'))
  expect(todo.querySelector('[data-landing]')).toBeNull()

  fireEvent.dragStart(item('Send the invoice'))
  dragAt('drop', item('Draft the email'), 70)
  await waitFor(() => expect(sent('POST', `${C}/5/move`)).toEqual([{ version: 1, column: 'todo', position: 2 }]))
})

test('with a filter hiding the first card of a column, its top is the top of what is shown, as a drop there', async () => {
  const { sent } = server('write', (cards) => {
    cards.push(
      card(3, 'Draft the email', 'todo', { labels: ['x'] }),
      card(4, 'Book the call', 'todo', { labels: ['x'] }),
    )
  })
  render(<BoardsPage workspace={1} />)
  await filterBy('menuitemradio', 'x')
  const todo = screen.getByRole('region', { name: 'To do' })
  await choose(todo, 'Move “Book the call”', 'To the top of “To do”')
  await waitFor(() => expect(sent('POST', `${C}/4/move`)).toEqual([{ version: 1, column: 'todo', position: 1 }]))
  const item = (title: string) =>
    screen.getByRole('button', { name: new RegExp(`^${title}`) }).closest('li') as HTMLElement
  await waitFor(() => expect(within(todo).getAllByRole('listitem')[0].textContent).toContain('Book the call'))
  fireEvent.dragStart(item('Draft the email'))
  fireEvent.drop(item('Book the call'))
  await waitFor(() => expect(sent('POST', `${C}/3/move`)).toEqual([{ version: 1, column: 'todo', position: 1 }]))
})

test('the Move menu moves a card into a column that has cards, last there, with no position', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  await choose(todo, 'Move “Write the post”', 'To the “Doing” column')
  const doing = screen.getByRole('region', { name: 'Doing' })
  await waitFor(() =>
    expect(
      within(doing)
        .getAllByRole('listitem')
        .map((li) => li.textContent?.slice(0, 12)),
    ).toEqual(['Get approval', 'Write the po']),
  )
  expect(sent('POST', `${C}/1/move`)).toEqual([{ version: 1, column: 'doing' }])
})

test('after sending a comment the focus is back in the comment box', async () => {
  const { sent } = server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const box = (await within(view).findByLabelText('Comment')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'Done' } })
  press(within(view).getByRole('button', { name: 'Comment' }))
  await waitFor(() => expect(sent('POST', `${C}/1/comments`)).toHaveLength(1))
  await waitFor(() => expect(box.value).toBe(''))
  expect(document.activeElement).toBe(box)
})

test('moving the open card with its Move menu on the board keeps the focus on it there', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  await openCard('Write the post')
  const todo = screen.getByRole('region', { name: 'To do' })
  await choose(todo, 'Move “Write the post”', 'To the “Review” column')
  const review = screen.getByRole('region', { name: 'Review' })
  const moved = await within(review).findByRole('button', { name: /^Write the post/ })
  await waitFor(() => expect(document.activeElement).toBe(moved))
})

test('a board shows its archived cards on request, and a card comes back from there', async () => {
  const { sent } = server('write', (cards) => {
    cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
  })
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'To do' })
  expect(screen.queryByText('Old plan')).toBeNull()

  const view = await openCard('Write the post')
  await choose(view, 'Card actions', 'Archive')
  await waitFor(() => expect(within(todo).queryByRole('button', { name: /^Write the post/ })).toBeNull())
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())

  await boardMenu('Archived cards')
  const archived = await screen.findByRole('region', { name: 'Archived cards' })
  const names = () =>
    within(archived)
      .getAllByRole('button', { name: /^(Old plan|Write the post)/ })
      .map((b) => b.textContent)
  await waitFor(() => expect(names().sort()).toEqual(['Old planFrom Doing', 'Write the postFrom To do']))
  expect(screen.queryByRole('region', { name: 'To do' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add a card' })).toBeNull()

  const old = await openCard('Old plan')
  await choose(old, 'Card actions', 'Restore')
  await waitFor(() => expect(sent('POST', `${C}/5/restore`)).toEqual([{ version: 1 }]))
  await waitFor(() => expect(within(archived).queryByRole('button', { name: /^Old plan/ })).toBeNull())

  fireEvent.click(screen.getByRole('button', { name: 'Back to the board' }))
  const doing = await screen.findByRole('region', { name: 'Doing' })
  expect(within(doing).getByRole('button', { name: /^Old plan/ })).toBeTruthy()
})

const archivedGet = (call: Call) => call.method === 'GET' && call.path === `${C}?column=archived`

test('opening the archive while a card is being archived still lists that card', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  server('write', undefined, (call) =>
    call.method === 'POST' && call.path === `${C}/1/archive` ? gate.then(() => undefined) : undefined,
  )
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.click(await within(view).findByRole('button', { name: 'Card actions' }))
  fireEvent.click(await within(view).findByRole('menuitem', { name: 'Archive' }))
  await boardMenu('Archived cards')
  const archived = await screen.findByRole('region', { name: 'Archived cards' })
  await within(archived).findByText('No archived cards.')
  await act(async () => release())
  await waitFor(() => expect(within(archived).getByRole('button', { name: /^Write the post/ })).toBeTruthy())
})

test('a refresh of the archive that fails after a restore says so and offers to try again', async () => {
  let failing = true
  const { sent } = server(
    'write',
    (cards) => {
      cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
      cards.push(card(6, 'Older plan', 'archived', { archived_from: 'todo' }))
    },
    (call) => {
      if (!archivedGet(call) || !failing) return undefined
      if (!sent('POST', `${C}/5/restore`).length) return undefined
      return Promise.resolve({ status: 503, body: { error: 'The archive could not be read' } })
    },
  )
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await boardMenu('Archived cards')
  const old = await openCard('Old plan')
  await choose(old, 'Card actions', 'Restore')
  const archived = screen.getByRole('region', { name: 'Archived cards' })
  const alert = await within(archived).findByRole('alert')
  expect(alert.textContent).toContain('the service is unavailable')
  failing = false
  fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(within(archived).queryByRole('button', { name: /^Old plan/ })).toBeNull())
  expect(within(archived).getByRole('button', { name: /^Older plan/ })).toBeTruthy()
  expect(within(archived).queryByRole('alert')).toBeNull()
})

test('closing the card just restored from the archive gives the focus to another archived card', async () => {
  server('write', (cards) => {
    cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
    cards.push(card(6, 'Older plan', 'archived', { archived_from: 'todo' }))
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await boardMenu('Archived cards')
  const tile = await screen.findByRole('button', { name: /^Old plan/ })
  press(tile)
  const view = await screen.findByRole('region', { name: 'Old plan' })
  await choose(view, 'Card actions', 'Restore')
  const archived = screen.getByRole('region', { name: 'Archived cards' })
  await waitFor(() => expect(within(archived).queryByRole('button', { name: /^Old plan/ })).toBeNull())
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Old plan' })).toBeNull())
  await waitFor(() =>
    expect(document.activeElement).toBe(within(archived).getByRole('button', { name: /^Older plan/ })),
  )
})

test('closing the last card restored from the archive gives the focus to the archive switch', async () => {
  server('write', (cards) => {
    cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await boardMenu('Archived cards')
  press(await screen.findByRole('button', { name: /^Old plan/ }))
  const view = await screen.findByRole('region', { name: 'Old plan' })
  await choose(view, 'Card actions', 'Restore')
  const archived = screen.getByRole('region', { name: 'Archived cards' })
  await within(archived).findByText('No archived cards.')
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Old plan' })).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Board actions' })))
})

test('the archive is a view of the board: the Filter button is gone, the way back is there, and the filters wait', async () => {
  server('write', (cards) => {
    withPlanning(cards)
    cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await filterBy('menuitemradio', 'design')
  expect(screen.queryByRole('button', { name: 'Back to the board' })).toBeNull()
  await boardMenu('Archived cards')
  await screen.findByRole('region', { name: 'Archived cards' })
  expect(screen.queryByRole('button', { name: /^Filter the cards/ })).toBeNull()
  expect(screen.queryByRole('checkbox')).toBeNull()
  expect((await menuItems(document.body, 'Board actions')).names).toContain('Back to the board')

  fireEvent.click(screen.getByRole('button', { name: 'Back to the board' }))
  await screen.findByRole('region', { name: 'To do' })
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Board actions' })))
  await filterButton(1)
  expect(screen.queryByRole('button', { name: /^Get approval/ })).toBeNull()
  expect(screen.getByRole('button', { name: /^Write the post/ })).toBeTruthy()

  await boardMenu('Archived cards')
  await screen.findByRole('region', { name: 'Archived cards' })
  await boardMenu('Back to the board')
  await screen.findByRole('region', { name: 'To do' })
  expect(screen.queryByRole('region', { name: 'Archived cards' })).toBeNull()
})

test('the Move menu names its columns plainly in Brazilian Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  server('write')
  render(<BoardsPage workspace={1} />)
  const todo = await screen.findByRole('region', { name: 'A fazer' })
  fireEvent.click(await within(todo).findByRole('button', { name: 'Mover “Write the post”' }))
  const names = within(todo)
    .getAllByRole('menuitem')
    .map((i) => i.textContent)
  expect(names).toContain('Para a coluna “Fazendo”')
  expect(names).not.toContain('Para Fazendo')
})

for (const another of [true, false]) {
  test(`closing the card restored from the archive before the list is refreshed keeps the focus ${another ? 'on another archived card' : 'on the archive switch'}`, async () => {
    let release = () => {}
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    const { sent } = server(
      'write',
      (cards) => {
        cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
        if (another) cards.push(card(6, 'Older plan', 'archived', { archived_from: 'todo' }))
      },
      (call) => (archivedGet(call) && sent('POST', `${C}/5/restore`).length ? gate.then(() => undefined) : undefined),
    )
    render(<BoardsPage workspace={1} />)
    await screen.findByRole('region', { name: 'To do' })
    const toggle = screen.getByRole('button', { name: 'Board actions' })
    await boardMenu('Archived cards')
    const archived = await screen.findByRole('region', { name: 'Archived cards' })
    const tile = await within(archived).findByRole('button', { name: /^Old plan/ })
    press(tile)
    const view = await screen.findByRole('region', { name: 'Old plan' })
    await choose(view, 'Card actions', 'Restore')
    await waitFor(() => expect(sent('GET', `${C}?column=archived`)).toHaveLength(2))
    fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Old plan' })).toBeNull())
    await act(async () => release())
    await waitFor(() => expect(tile.isConnected).toBe(false))
    const target = another ? within(archived).getByRole('button', { name: /^Older plan/ }) : toggle
    await waitFor(() => expect(document.activeElement).toBe(target))
  })
}

test('a board with no archived cards says so', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await boardMenu('Archived cards')
  const archived = await screen.findByRole('region', { name: 'Archived cards' })
  expect(within(archived).getByText('No archived cards.')).toBeTruthy()
})

test('a viewer reads the archived cards but cannot restore one', async () => {
  server('read', (cards) => {
    cards.push(card(5, 'Old plan', 'archived', { archived_from: 'doing' }))
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  await boardMenu('Archived cards')
  const view = await openCard('Old plan')
  expect(within(view).queryByRole('button', { name: 'Card actions' })).toBeNull()
})

test('closing a card just archived gives the focus to the column it was in', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await choose(view, 'Card actions', 'Archive')
  const todo = screen.getByRole('region', { name: 'To do' })
  await waitFor(() => expect(within(todo).queryByRole('button', { name: /^Write the post/ })).toBeNull())
  fireEvent.click(within(view).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Write the post' })).toBeNull())
  await waitFor(() => expect(todo.contains(document.activeElement)).toBe(true))
})

test('cancelling the label form, or removing a label, puts the focus on Add a label, not on a remove button', async () => {
  server('write', withPlanning)
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  press(within(view).getByRole('button', { name: 'Add a label' }))
  press(within(view).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Add a label' })))
  press(within(view).getByRole('button', { name: 'Remove the label design' }))
  await waitFor(() => expect(within(view).queryByRole('button', { name: 'Remove the label design' })).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(within(view).getByRole('button', { name: 'Add a label' })))
})

test('opening a card brings its tile into view beside the drawer', async () => {
  server('read')
  const seen: Element[] = []
  const scroll = vi.fn(function (this: Element) {
    seen.push(this)
  })
  Element.prototype.scrollIntoView = scroll
  try {
    render(<BoardsPage workspace={1} />)
    await openCard('Get approval')
    await waitFor(() => expect(seen).toContain(screen.getByRole('button', { name: /^Get approval/ })))
  } finally {
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  }
})

test('a personal space’s board menu has no New board and no archiving', async () => {
  server('write')
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) =>
    String(input) === '/api/workspaces/1/spaces'
      ? Response.json({ spaces: [{ ...space('write'), kind: 'private', name: 'Private' }] })
      : String(input) === B
        ? Response.json({ boards: [{ ...board, kind: 'personal', name: 'Personal' }] })
        : answered(input, init),
  )
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  expect((await menuItems(document.body, 'Board actions')).names).toEqual(['Rename', 'Archived cards'])
})

test('a card’s name for a screen reader is short: its title, whether it is blocked, and when it is due', async () => {
  server('read', (cards) => {
    withPlanning(cards)
    Object.assign(cards[0], { blocked: true, blocked_reason: 'a long reason that the open card says' })
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  expect(screen.getByRole('button', { name: 'Write the post: blocked and overdue since Feb 3, 2001' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Plain card' })).toBeTruthy()
})

test('a card due tomorrow says so in words, in the warning tone', async () => {
  const now = new Date()
  const tomorrow = localToday(new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1))
  server('read', (cards) => {
    cards[0].due = tomorrow
    cards[1].due = localToday()
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  expect(screen.getByText('Due tomorrow').className).toContain('ui-badge-warning')
  expect(screen.getByText('Due today').className).toContain('ui-badge-warning')
})

test('a card opened from its address is brought into view once the board’s cards arrive', async () => {
  server('read')
  const seen: Element[] = []
  Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
    seen.push(this)
  })
  try {
    render(<BoardsPage workspace={1} open="3:7:2" />)
    await screen.findByRole('region', { name: 'Get approval' })
    await waitFor(() => expect(seen).toContain(screen.getByRole('button', { name: /^Get approval/ })))
  } finally {
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  }
})

test('a link to a board that is gone still offers the space’s one board in the switcher', async () => {
  server('write')
  render(<BoardsPage workspace={1} open="3:55:1" />)
  await screen.findByText(/archived or no longer available/)
  await choose(document.body, 'Switch board: Team', 'Launch')
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
})

test('a card added in one column doesn’t close the form opened meanwhile in another', async () => {
  const { sent } = server('write')
  const answered = globalThis.fetch
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input) === C && init?.method === 'POST') await held
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Add a card to Review' }))
  const first = screen.getByRole('form', { name: 'New card in Review' })
  fireEvent.change(within(first).getByLabelText('Card title'), { target: { value: 'Proofread' } })
  fireEvent.click(within(first).getByRole('button', { name: 'Add' }))
  fireEvent.click(screen.getByRole('button', { name: 'Add a card to Done' }))
  const second = screen.getByRole('form', { name: 'New card in Done' })
  fireEvent.change(within(second).getByLabelText('Card title'), { target: { value: 'Half typed' } })
  await act(async () => release())
  await waitFor(() => expect(sent('POST', C)).toHaveLength(1))
  await screen.findByRole('region', { name: 'Proofread' })
  const kept = screen.getByRole('form', { name: 'New card in Done' })
  expect((within(kept).getByLabelText('Card title') as HTMLInputElement).value).toBe('Half typed')
})

test('a card with only labels is named by its title, not by its labels and who it’s for', async () => {
  server('read', (cards) => {
    cards[1].labels = ['design']
    cards[1].assignee = { kind: 'user', id: 5, name: 'Bo' }
  })
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('region', { name: 'To do' })
  expect(screen.getByRole('button', { name: 'Get approval' })).toBeTruthy()
})

test('a slow comment leaves the focus where the person went meanwhile', async () => {
  const { sent } = server('write')
  const answered = globalThis.fetch
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input).endsWith('/comments') && init?.method === 'POST') await held
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(await within(view).findByLabelText('Comment'), { target: { value: 'On my way' } })
  press(within(view).getByRole('button', { name: 'Comment' }))
  const path = within(view).getByRole('button', { name: 'Link a document…' })
  path.focus()
  await act(async () => release())
  await waitFor(() => expect(sent('POST', `${C}/1/comments`)).toHaveLength(1))
  await within(view).findByText('On my way')
  expect(document.activeElement).toBe(path)
})

test('a card whose assignee’s account was deleted says so, and choosing someone replaces it', async () => {
  const { sent } = server('write', (cards) => {
    cards[0].assignee = { kind: 'deleted' }
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await waitFor(async () =>
    expect((await menuItems(view, 'Assignee: Deleted user')).names).toEqual(['Nobody', 'Agent', 'Ann', 'Bo', 'Cy\\']),
  )
  expect(sent('PATCH', `${C}/1`)).toEqual([])
  await choose(view, 'Assignee: Deleted user', 'Bo')
  await within(view).findByRole('button', { name: 'Assignee: Bo' })
  expect(sent('PATCH', `${C}/1`)).toEqual([{ version: 1, assignee: { kind: 'user', id: 5 } }])
})

test('another section (the switcher, the router) asks first over a comment being written, and goes on when it is discarded', async () => {
  server('write')
  window.history.replaceState(null, '', '/w/1/boards')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(within(view).getByLabelText('Comment'), { target: { value: 'Half a thought' } })
  const from = window.location.pathname
  act(() => navigate('/w/1/settings'))
  const question = await screen.findByRole('alertdialog', { name: 'Discard what you haven’t saved?' })
  expect(window.location.pathname).toBe(from)
  fireEvent.click(within(question).getByRole('button', { name: 'Discard' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings'))
})

async function back() {
  await act(async () => {
    const done = new Promise((r) => window.addEventListener('popstate', () => setTimeout(r, 0), { once: true }))
    window.history.back()
    await done
  })
  await act(() => new Promise((r) => setTimeout(r, 20)))
}

test('keeping a comment being written stays: the address, the comment and the history as they were', async () => {
  server('write')
  window.history.replaceState(null, '', '/w/1/boards')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(within(view).getByLabelText('Comment'), { target: { value: 'Half a thought' } })
  const length = window.history.length
  act(() => navigate('/w/1/settings'))
  const question = await screen.findByRole('alertdialog', { name: 'Discard what you haven’t saved?' })
  fireEvent.click(within(question).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await act(() => new Promise((r) => setTimeout(r, 20)))
  expect(window.location.pathname).toBe('/w/1/boards')
  expect(window.history.length).toBe(length)
  expect((within(view).getByLabelText('Comment') as HTMLTextAreaElement).value).toBe('Half a thought')
})

test('Back over a comment being written asks: keeping undoes it, discarding goes back', async () => {
  server('write')
  act(() => navigate('/w/1/home'))
  act(() => navigate('/w/1/boards'))
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  fireEvent.change(within(view).getByLabelText('Comment'), { target: { value: 'Half a thought' } })
  await back()
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Discard what you haven’t saved?' })).getByRole('button', {
      name: 'Cancel',
    }),
  )
  await act(() => new Promise((r) => setTimeout(r, 20)))
  expect(window.location.pathname).toBe('/w/1/boards')
  expect((within(view).getByLabelText('Comment') as HTMLTextAreaElement).value).toBe('Half a thought')
  await back()
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Discard what you haven’t saved?' })).getByRole('button', {
      name: 'Discard',
    }),
  )
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/home'))
})

test('an open card with nothing unsaved lets Back go as one move of the history', async () => {
  server('write')
  act(() => navigate('/w/1/home'))
  act(() => navigate('/w/1/boards'))
  render(<BoardsPage workspace={1} />)
  await openCard('Write the post')
  const moves: string[] = []
  const seen = () => moves.push(window.location.pathname)
  window.addEventListener('popstate', seen)
  try {
    await back()
    await act(() => new Promise((r) => setTimeout(r, 50)))
  } finally {
    window.removeEventListener('popstate', seen)
  }
  expect(moves).toEqual(['/w/1/home'])
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test('closing or reloading the tab over a comment being written gets the browser’s question, until it is gone', async () => {
  server('write')
  window.history.replaceState(null, '', '/w/1/boards')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const unload = () => {
    const e = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(e)
    return e.defaultPrevented
  }
  expect(unload()).toBe(false)
  fireEvent.change(within(view).getByLabelText('Comment'), { target: { value: 'Half a thought' } })
  await waitFor(() => expect(unload()).toBe(true))
  fireEvent.change(within(view).getByLabelText('Comment'), { target: { value: '' } })
  await waitFor(() => expect(unload()).toBe(false))
})

test('a linked whiteboard shows its name without the suffix and still links to its real path', async () => {
  server('write', (cards) => {
    cards[0].docs = ['launch/Roadmap.whiteboard.json', 'launch/post.md']
  })
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const board = await within(view).findByRole('link', { name: 'launch/Roadmap' })
  expect(board.getAttribute('href')).toContain(encodeURIComponent('Roadmap.whiteboard.json'))
  expect(within(view).getByRole('link', { name: 'launch/post.md' })).toBeTruthy()
  expect(within(view).getByRole('button', { name: 'Unlink launch/Roadmap' })).toBeTruthy()
})

const personal = { ...space('write'), id: 4, kind: 'private', name: 'Ann' }

function twoSpaces(name = 'Personal') {
  const made = server('write')
  const answered = globalThis.fetch
  const own = { ...board, id: 9, space_id: 4, kind: 'personal', name }
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    if (url === '/api/workspaces/1/spaces') return Response.json({ spaces: [personal, space('write')] })
    if (url === '/api/workspaces/1/spaces/4/boards') return Response.json({ boards: [own] })
    if (url === '/api/workspaces/1/spaces/4/boards/9/cards') return Response.json({ cards: [] })
    if (url === '/api/workspaces/1/spaces/4/members') return Response.json({ members: [] })
    return answered(input, init)
  })
  return made
}

const header = () => document.querySelector('.ui-page-header') as HTMLElement

test('a personal board says its name once, and its switch leads to the other spaces and keeps the focus', async () => {
  twoSpaces()
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  await screen.findByRole('region', { name: 'To do' })
  expect(within(header()).getAllByText(/Personal/)).toHaveLength(1)
  const { names } = await menuItems(document.body, 'Switch board')
  expect(names).toEqual(['Personal', 'Team'])
  await choose(document.body, 'Switch board', 'Team')
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await screen.findByRole('region', { name: 'To do' })
  const there = screen.getByRole('button', { name: 'Switch board: Launch in Team' })
  await waitFor(() => expect(document.activeElement).toBe(there))
  await choose(document.body, 'Switch board: Launch in Team', 'Personal')
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Switch board' })))
})

test('a renamed personal board says which space it is in', async () => {
  twoSpaces('Errands')
  render(<BoardsPage workspace={1} />)
  await screen.findByRole('heading', { level: 1, name: 'Errands' })
  expect(await screen.findByRole('button', { name: 'Switch board: Errands in Personal' })).toBeTruthy()
})

test('a card tells its due date, then that it is blocked and why, then its labels; only what is late is red', async () => {
  server('read', (cards) => {
    Object.assign(cards[0], {
      due: '2001-02-03',
      blocked: true,
      blocked_reason: 'waiting for legal',
      labels: ['launch', 'writing'],
    })
  })
  render(<BoardsPage workspace={1} />)
  const tile = await screen.findByRole('button', { name: /^Write the post/ })
  const facts = [...(tile.querySelector('.ui-board-card-meta')?.children ?? [])].map((e) => e.textContent)
  expect(facts).toEqual(['Overdue: Feb 3, 2001Blocked', 'waiting for legal', 'launchwriting'])
  expect([...tile.querySelectorAll('.ui-badge-danger')].map((e) => e.textContent)).toEqual(['Overdue: Feb 3, 2001'])
  const blocked = within(tile).getByText('Blocked')
  expect(blocked.className).toContain('ui-badge-neutral')
  expect(blocked.querySelector('svg')).toBeTruthy()
})

test('the fields of an open card are one list, with what can be added last', async () => {
  server('write', (cards) => Object.assign(cards[0], { labels: ['launch'], conversations: [] }))
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  await within(view).findByText('Add', { selector: 'dt' })
  expect(view.querySelectorAll('dl')).toHaveLength(1)
  expect([...view.querySelectorAll('dt')].map((e) => e.textContent)).toEqual([
    'Status',
    'Assignee',
    'Due date',
    'Labels',
    'Documents',
    'Add',
  ])
})

test('the empty comment box says what it is for, and keeps its name', async () => {
  server('write')
  render(<BoardsPage workspace={1} />)
  const view = await openCard('Write the post')
  const box = await within(view).findByRole('textbox', { name: 'Comment' })
  expect(box.getAttribute('placeholder')).toBe('Write a comment…')
})

test('another space chosen over a board opened from its address shows that space’s board, not a missing link', async () => {
  twoSpaces()
  render(<BoardsPage workspace={1} open="3:7" />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await choose(document.body, 'Switch board: Launch in Team', 'Personal')
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  expect(screen.queryByText(/no longer available/)).toBeNull()
})

test('a card leaves the year out of a date less than half a year away, and its name keeps it', async () => {
  const near = localToday(new Date(Date.now() - 5 * 86_400_000))
  server('read', (cards) => Object.assign(cards[0], { due: near }))
  render(<BoardsPage workspace={1} />)
  const tile = await screen.findByRole('button', { name: /^Write the post/ })
  const year = near.slice(0, 4)
  expect(tile.querySelector('.ui-badge-danger')?.textContent).toMatch(/^Overdue: \w{3} \d+$/)
  expect(tile.getAttribute('aria-label')).toContain(year)
})

test('choosing another space asks for its own boards only, never for the board left behind in it', async () => {
  twoSpaces()
  const seen: string[] = []
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push(String(input))
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} user={2} />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  await choose(document.body, 'Switch board', 'Team')
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await screen.findByRole('button', { name: /^Write the post/ })
  expect(seen).toContain(`${B}/7/cards`)
  expect(seen.filter((url) => url.startsWith(`${B}/9`))).toEqual([])
})

test('the chosen space is open again the next time, for that person in that workspace only', async () => {
  twoSpaces()
  render(<BoardsPage workspace={1} user={2} />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  await choose(document.body, 'Switch board', 'Team')
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  cleanup()
  render(<BoardsPage workspace={1} user={2} />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  cleanup()
  render(<BoardsPage workspace={1} user={5} />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  expect(lastBoard(2, 1)).toEqual({ space: 3 })
  expect(lastBoard(2, 2)).toBeUndefined()
  expect(lastBoard(5, 1)).toBeUndefined()
})

test('the chosen board of a space is open again the next time, and its address wins over it', async () => {
  twoSpaces()
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input) === B) return Response.json({ boards: [board, { ...board, id: 8, name: 'Retro' }] })
    if (String(input) === `${B}/8/cards`) return Response.json({ cards: [] })
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} user={2} open="3" />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await choose(document.body, 'Switch board: Launch in Team', 'Retro')
  await screen.findByRole('heading', { level: 1, name: 'Retro' })
  cleanup()
  render(<BoardsPage workspace={1} user={2} />)
  await screen.findByRole('heading', { level: 1, name: 'Retro' })
  cleanup()
  render(<BoardsPage workspace={1} user={2} open="3:7" />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
})

test('a remembered space or board the person can’t open any more falls back with no notice and no request for it', async () => {
  rememberBoard(2, 1, { space: 77, board: 78 })
  twoSpaces()
  const seen: string[] = []
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push(String(input))
    return answered(input, init)
  })
  render(<BoardsPage workspace={1} user={2} />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  await screen.findByRole('region', { name: 'To do' })
  expect(document.querySelector('.ui-notice')).toBeNull()
  expect(seen.filter((url) => url.includes('/77') || url.includes('/78'))).toEqual([])
  cleanup()
  rememberBoard(2, 1, { space: 3, board: 78 })
  render(<BoardsPage workspace={1} user={2} />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await screen.findByRole('region', { name: 'To do' })
  expect(document.querySelector('.ui-notice')).toBeNull()
  expect(seen.filter((url) => url.includes('/78'))).toEqual([])
})

test('what is stored for the last board is read only when it is whole', () => {
  for (const broken of ['{', 'null', '7', '{"space":"3"}', '{"space":-1}', '{"board":7}']) {
    localStorage.setItem('taskto:last-board:2:1', broken)
    expect(lastBoard(2, 1), broken).toBeUndefined()
  }
  localStorage.setItem('taskto:last-board:2:1', '{"space":3,"board":"7"}')
  expect(lastBoard(2, 1)).toEqual({ space: 3 })
})

function Addressed() {
  const route = parseRoute(usePath())
  return <BoardsPage workspace={1} user={2} open={route?.item} />
}

test('a space chosen over a linked board takes its place in the address, in the same history entry, and keeps the focus', async () => {
  twoSpaces()
  window.history.replaceState(null, '', '/w/1/boards/3:7')
  const entries = window.history.length
  render(<Addressed />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await choose(document.body, 'Switch board: Launch in Team', 'Personal')
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Switch board' })))
  expect(window.location.pathname).toBe('/w/1/boards/4')
  expect(window.history.length).toBe(entries)
  cleanup()
  render(<Addressed />)
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
  act(() => navigate('/w/1/boards/3:7'))
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  act(() => navigate('/w/1/boards/4'))
  await screen.findByRole('heading', { level: 1, name: 'Personal' })
})

function Anywhere() {
  return parseRoute(usePath())?.section === 'boards' ? <Addressed /> : <h1>Elsewhere</h1>
}

function heldCreate() {
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const boards = [board]
  const answered = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (String(input) !== B) return answered(input, init)
    if (init?.method !== 'POST') return Response.json({ boards })
    await held
    const made = { ...board, id: 8, name: 'Ops' }
    boards.push(made)
    return Response.json(made, { status: 201 })
  })
  return release
}

async function submitNewBoard() {
  await boardMenu('New board')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Ops' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
}

test('a board created after the person left stays created and pulls nobody back', async () => {
  twoSpaces()
  const release = heldCreate()
  window.history.replaceState(null, '', '/w/1/boards/3:7')
  render(<Anywhere />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await submitNewBoard()
  act(() => navigate('/w/1/home'))
  await screen.findByRole('heading', { name: 'Elsewhere' })
  await act(async () => {
    release()
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(window.location.pathname).toBe('/w/1/home')
  expect(lastBoard(2, 1)).toBeUndefined()
  act(() => navigate('/w/1/boards/3:7'))
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  expect((await menuItems(document.body, 'Switch board: Launch in Team')).names).toContain('Ops')
})

test('a board created after its form was cancelled joins the list and leaves the open board and the address', async () => {
  twoSpaces()
  const release = heldCreate()
  window.history.replaceState(null, '', '/w/1/boards/3:7')
  render(<Addressed />)
  await screen.findByRole('heading', { level: 1, name: 'Launch' })
  await submitNewBoard()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await act(async () => {
    release()
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(window.location.pathname).toBe('/w/1/boards/3:7')
  expect(screen.getByRole('heading', { level: 1, name: 'Launch' })).toBeTruthy()
  expect((await menuItems(document.body, 'Switch board: Launch in Team')).names).toContain('Ops')
})
