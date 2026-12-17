// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import type { AgentChoice } from './agentMention'
import { Composer } from './Composer'

afterEach(() => {
  cleanup()
  resetSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const BASE = '/api/workspaces/1/conversations/7'

const agent: AgentChoice = {
  ref: { provider: 'cli-codex', model_id: 'default' },
  label: 'Codex',
  menu: 'Codex',
  cli: true,
}

const doc = (title: string, path = 'notes/plan.md', space = 3) => ({
  space_id: space,
  space_name: 'Team',
  path,
  title,
  snippet: [],
  score: 1,
  match: 'text',
  version: 'v',
  commit: 'c',
})

const talk = (id: number, title: string) => ({
  conversation_id: id,
  title,
  archived: false,
  updated_at: '2026-12-01T10:00:00Z',
  snippet: [],
})

function setUp(
  routes: Parameters<typeof fakeFetch>[0] = {},
  props: Partial<Parameters<typeof Composer>[0]> = {},
  base = BASE,
) {
  const calls = fakeFetch({
    'GET /api/workspaces/1/search': { body: { results: [] } },
    'GET /api/workspaces/1/search/conversations': { body: { results: [] } },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 1 } },
    ...routes,
  })
  const element = (b: string, extra: Partial<Parameters<typeof Composer>[0]> = {}) => (
    <Composer workspace={1} base={b} archived={false} running={false} onSent={() => {}} {...props} {...extra} />
  )
  const view = render(element(base))
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  return { calls, box, view, element }
}

const type = (box: HTMLTextAreaElement, value: string) => fireEvent.change(box, { target: { value } })

const labels = () => screen.queryAllByRole('option').map((o) => o.textContent)

test.each([
  ['a person', 'see @b', [{ id: 2, name: 'Bo' }], /^Bo$/, 'see @[Bo](user:2) ', 'see @[Bo](user:2) '],
  [
    'a document',
    'see @pla',
    [],
    /Quarterly plan/,
    'see [Quarterly plan](/w/1/knowledge/3%3Anotes%2Fplan.md) ',
    'see \u2003Quarterly plan ',
  ],
  [
    'a conversation',
    'see @lau',
    [],
    /Launch notes/,
    'see [Launch notes](/w/1/conversations/5) ',
    'see [Launch notes](/w/1/conversations/5) ',
  ],
])(
  'choosing %s writes the token the server reads and keeps the text around it',
  async (_, typed, people, name, want, shown) => {
    const { box, calls } = setUp(
      {
        'GET /api/workspaces/1/search': { body: { results: [doc('Quarterly plan')] } },
        'GET /api/workspaces/1/search/conversations': { body: { results: [talk(5, 'Launch notes')] } },
      },
      { agents: [agent], people },
    )
    type(box, typed)
    fireEvent.click(await screen.findByRole('option', { name }))
    expect(box.value).toBe(shown)
    expect(screen.queryByRole('listbox')).toBeNull()
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ content: want.trim() }))
  },
)

test('a chosen agent is a tag before the text, the box keeps only what was typed, and the send carries the token', async () => {
  const { box, calls } = setUp({}, { agents: [agent] })
  type(box, '@co')
  fireEvent.click(await screen.findByRole('option', { name: /^Codex$/ }))
  expect(box.value).toBe('')
  expect(screen.getByText('@Codex')).toBeTruthy()
  expect(box.getAttribute('aria-describedby')).toContain('-agent')

  type(box, 'review @')
  expect(labels()).not.toContain('Codex')
  type(box, 'review this')
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({
      content: '@[Codex](agent:cli-codex/default) review this',
    }),
  )
})

test('backspace at the start of the box removes the agent tag and keeps the text', async () => {
  const { box } = setUp({}, { agents: [agent] })
  type(box, '@co')
  fireEvent.click(await screen.findByRole('option', { name: /^Codex$/ }))
  type(box, 'hello')
  box.setSelectionRange(2, 2)
  fireEvent.keyDown(box, { key: 'Backspace' })
  expect(screen.getByText('@Codex')).toBeTruthy()
  box.setSelectionRange(0, 0)
  fireEvent.keyDown(box, { key: 'Backspace' })
  expect(screen.queryByText('@Codex')).toBeNull()
  expect(box.value).toBe('hello')
})

test('select all and backspace clears the tag with the text, so nothing is left to send', async () => {
  const { box } = setUp({}, { agents: [agent] })
  type(box, '@co')
  fireEvent.click(await screen.findByRole('option', { name: /^Codex$/ }))
  type(box, 'hello')
  box.setSelectionRange(0, 5)
  fireEvent.keyDown(box, { key: 'Backspace' })
  expect(screen.queryByText('@Codex')).toBeNull()
  expect(box.value).toBe('')
  expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(true)
})

test('text that starts with an agent token, pasted or restored, shows it as the tag', () => {
  const { box } = setUp({}, { agents: [agent] })
  type(box, '@[Codex](agent:cli-codex/default)\nline two')
  expect(box.value).toBe('line two')
  expect(screen.getByText('@Codex')).toBeTruthy()
})

test('an agent is offered only for an @ at the start of the text', async () => {
  const { box } = setUp({}, { agents: [agent], people: [{ id: 2, name: 'Bo' }] })
  type(box, '@')
  expect(labels()).toEqual(['Codex', 'Bo'])
  type(box, 'ask @')
  expect(labels()).toEqual(['Bo'])
  type(box, 'mail a@')
  expect(screen.queryByRole('listbox')).toBeNull()
})

test('leaving the field closes suggestions without losing the draft or inserting a choice', () => {
  const { box } = setUp({}, { agents: [agent] })
  fireEvent.focus(box)
  type(box, '@co')
  expect(screen.getByRole('option').textContent).toBe('Codex')
  fireEvent.blur(box)
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(box.getAttribute('aria-expanded')).toBe('false')
  expect(box.value).toBe('@co')
  fireEvent.focus(box)
  expect(screen.getByRole('option').textContent).toBe('Codex')
})

test('the menu reads only the two search routes of the workspace', async () => {
  const { box, calls } = setUp({
    'GET /api/workspaces/1/search': { body: { results: [doc('Quarterly plan')] } },
  })
  type(box, '@pla')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  const reads = calls.filter((c) => c.method === 'GET' && c.path.includes('/search')).map((c) => c.path.split('?')[0])
  expect(reads.sort()).toEqual(['/api/workspaces/1/search', '/api/workspaces/1/search/conversations'])
  expect(calls.filter((c) => c.path.includes('doc') || c.path.includes('knowledge')).length).toBe(0)
})

test('another person’s menu shows only what the search answers for them', async () => {
  let who: 'ana' | 'cy' = 'ana'
  const routes = {
    'GET /api/workspaces/1/search': () => ({
      body: { results: who === 'ana' ? [doc('Private plan', 'ana/plan.md', 9), doc('Team plan')] : [doc('Team plan')] },
    }),
  }
  const first = setUp(routes)
  type(first.box, '@plan')
  await screen.findByRole('option', { name: /Private plan/ })
  cleanup()
  who = 'cy'
  const second = setUp(routes)
  type(second.box, '@plan')
  await screen.findByRole('option', { name: /Team plan/ })
  expect(labels().some((l) => l?.includes('Private plan'))).toBe(false)
})

test('an answer for an older query never shows, and what showed goes at once when the query changes', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const { box } = setUp({
    'GET /api/workspaces/1/search': async (call) => {
      if (call.path.includes('q=pla&')) {
        await held
        return { body: { results: [doc('Old plan')] } }
      }
      return { body: { results: [doc('New plan', 'new.md')] } }
    },
  })
  type(box, '@pla')
  await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
  type(box, '@plan')
  await screen.findByRole('option', { name: /New plan/ })
  release()
  await act(async () => {
    await new Promise((r) => setTimeout(r, 50))
  })
  expect(labels().some((l) => l?.includes('Old plan'))).toBe(false)
  expect(labels().some((l) => l?.includes('New plan'))).toBe(true)
  type(box, '@plank')
  expect(screen.queryByRole('listbox')).toBeNull()
})

test('an answer held across a sign-in of someone else shows nothing', async () => {
  beginSession(1)
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const { box, calls } = setUp({
    'GET /api/workspaces/1/search': async () => {
      await held
      return { body: { results: [doc('Ana only')] } }
    },
  })
  type(box, '@ana')
  await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/search?'))).toBe(true))
  beginSession(2)
  release()
  await act(async () => {
    await new Promise((r) => setTimeout(r, 50))
  })
  expect(screen.queryByRole('listbox')).toBeNull()
})

test('an answer on screen goes when a newer login of the same account starts', async () => {
  beginSession(1)
  const { box, view, element } = setUp({
    'GET /api/workspaces/1/search': { body: { results: [doc('Quarterly plan')] } },
  })
  type(box, '@pla')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  beginSession(1)
  view.rerender(element(BASE, { running: true }))
  expect(screen.queryByRole('listbox')).toBeNull()
})

test('an answer on screen goes when another tab records a newer login of the same account', async () => {
  beginSession(1)
  rememberLogin(1, 's1', 1)
  const { box, view, element } = setUp({
    'GET /api/workspaces/1/search': { body: { results: [doc('Old login only')] } },
  })
  type(box, '@old')
  await screen.findByRole('option', { name: /Old login only/ })
  rememberLogin(1, 's2', 2)
  view.rerender(element(BASE, { running: true }))
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(box.value).toBe('@old')
})

test('an answer held across another tab recording a newer login shows nothing', async () => {
  beginSession(1)
  rememberLogin(1, 's1', 1)
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const { box, calls } = setUp({
    'GET /api/workspaces/1/search': async () => {
      await held
      return { body: { results: [doc('Old login only')] } }
    },
  })
  type(box, '@old')
  await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/search?'))).toBe(true))
  rememberLogin(1, 's2', 2)
  release()
  await act(async () => {
    await new Promise((r) => setTimeout(r, 50))
  })
  expect(screen.queryByRole('listbox')).toBeNull()
})

test('another workspace never reuses an answer', async () => {
  const { box, view, element } = setUp({
    'GET /api/workspaces/1/search': { body: { results: [doc('Quarterly plan')] } },
  })
  type(box, '@pla')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  view.rerender(element('/api/workspaces/2/conversations/7', { workspace: 2 }))
  expect(screen.queryByRole('listbox')).toBeNull()
})

test('the conversation being written in is never offered, and the one just left is', async () => {
  const { box, view, element } = setUp({
    'GET /api/workspaces/1/search/conversations': { body: { results: [talk(7, 'Seven'), talk(5, 'Five')] } },
  })
  type(box, '@e')
  await screen.findByRole('option', { name: 'Five' })
  expect(labels()).toEqual(['Five'])
  view.rerender(element('/api/workspaces/1/conversations/5'))
  expect(labels()).toEqual(['Seven'])
})

test('a failed search leaves the rest working and the next search fills the menu', async () => {
  let failing = true
  const { box, calls } = setUp(
    {
      'GET /api/workspaces/1/search': () =>
        failing ? { status: 500, body: { error: 'down' } } : { body: { results: [doc('Quarterly plan')] } },
      'GET /api/workspaces/1/search/conversations': () =>
        failing ? { status: 400, body: { error: 'no words' } } : { body: { results: [] } },
    },
    { people: [{ id: 2, name: 'Platt' }] },
  )
  type(box, '@pla')
  await waitFor(() => expect(calls.filter((c) => c.path.startsWith('/api/workspaces/1/search?')).length).toBe(1))
  await act(async () => {
    await new Promise((r) => setTimeout(r, 30))
  })
  expect(labels()).toEqual(['Platt'])
  failing = false
  type(box, '')
  type(box, '@pla')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  expect(calls.filter((c) => c.path.startsWith('/api/workspaces/1/search?')).length).toBe(2)
})

test('the box is a combobox with only documents to offer, and Enter chooses instead of sending', async () => {
  const { box, calls } = setUp({
    'GET /api/workspaces/1/search': { body: { results: [doc('Quarterly plan')] } },
  })
  expect(box.getAttribute('role')).toBe('combobox')
  expect(box.getAttribute('aria-expanded')).toBe('false')
  type(box, '@pla')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  expect(box.getAttribute('aria-expanded')).toBe('true')
  const list = document.getElementById(box.getAttribute('aria-controls') ?? '')
  expect(list?.getAttribute('role')).toBe('listbox')
  const active = document.getElementById(box.getAttribute('aria-activedescendant') ?? '')
  expect(active?.getAttribute('role')).toBe('option')
  expect(screen.getAllByRole('option')).toHaveLength(1)
  fireEvent.keyDown(box, { key: 'Enter', isComposing: true })
  expect(box.value).toBe('@pla')
  fireEvent.keyDown(box, { key: 'Escape' })
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(box.getAttribute('aria-expanded')).toBe('false')
  type(box, '@plan')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(box.value).toBe('\u2003Quarterly plan ')
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('the arrow keys move through every group and Tab chooses', async () => {
  const { box } = setUp(
    {
      'GET /api/workspaces/1/search': { body: { results: [doc('Plan A')] } },
      'GET /api/workspaces/1/search/conversations': { body: { results: [talk(5, 'Plan talk')] } },
    },
    { people: [{ id: 2, name: 'Plank' }] },
  )
  type(box, 'x @plan')
  await screen.findByRole('option', { name: /Plan talk/ })
  expect(labels().length).toBe(3)
  fireEvent.keyDown(box, { key: 'ArrowUp' })
  expect(screen.getByRole('option', { selected: true }).textContent).toContain('Plan talk')
  fireEvent.keyDown(box, { key: 'Tab' })
  expect(box.value).toBe('x [Plan talk](/w/1/conversations/5) ')
})

test('a note takes no mention: no menu, no @ button, no combobox, no search', async () => {
  const { box, calls } = setUp({}, { people: [{ id: 2, name: 'Bo' }], agents: [agent] })
  expect(screen.getByRole('button', { name: 'Mention a person, agent, document or conversation' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  type(box, '@bo')
  await act(async () => {
    await new Promise((r) => setTimeout(r, 250))
  })
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Mention a person, agent, document or conversation' })).toBeNull()
  expect(box.getAttribute('role')).toBeNull()
  expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/search'))).toBe(false)
})

test('the @ button writes an @ at the caret and opens the menu', async () => {
  const { box } = setUp({}, { people: [{ id: 2, name: 'Bo' }] })
  type(box, 'hello world')
  box.setSelectionRange(5, 5)
  fireEvent.click(screen.getByRole('button', { name: 'Mention a person, agent, document or conversation' }))
  expect(box.value).toBe('hello @ world')
  expect(labels()).toEqual(['Bo'])
})

test('the documents show while the conversations are still being searched', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const { box } = setUp({
    'GET /api/workspaces/1/search': { body: { results: [doc('Quarterly plan')] } },
    'GET /api/workspaces/1/search/conversations': async () => {
      await held
      return { body: { results: [talk(5, 'Launch plan')] } }
    },
  })
  type(box, '@pla')
  await screen.findByRole('option', { name: /Quarterly plan/ })
  expect(labels().some((l) => l?.includes('Launch plan'))).toBe(false)
  release()
  await screen.findByRole('option', { name: 'Launch plan' })
  expect(labels().some((l) => l?.includes('Quarterly plan'))).toBe(true)
})

test('an option that has the focus is chosen with Enter or Space', async () => {
  const { box } = setUp(
    {},
    {
      people: [
        { id: 2, name: 'Bo' },
        { id: 3, name: 'Bea' },
      ],
    },
  )
  type(box, '@b')
  fireEvent.keyDown(screen.getByRole('option', { name: 'Bea' }), { key: ' ' })
  expect(box.value).toBe('@[Bea](user:3) ')
  type(box, '@b')
  fireEvent.keyDown(screen.getByRole('option', { name: 'Bo' }), { key: 'Enter' })
  expect(box.value).toBe('@[Bo](user:2) ')
})

const available = 'GET /api/me/workspaces/1/skills/available'
const skills = [
  { id: 5, name: 'quote', title: 'Write a quote', description: 'Estimate a project', scope: 'user' },
  { id: 7, name: 'support', title: 'Reply', description: 'Handle returns', scope: 'space', space_id: 11 },
]

test('slash lists skill summaries, navigates with arrows and inserts only a named request at the caret', async () => {
  const { box, calls } = setUp({ [available]: { body: { skills } } })
  fireEvent.change(box, { target: { value: 'Hi / today', selectionStart: 4, selectionEnd: 4 } })
  const list = await screen.findByRole('listbox', { name: 'Skills' })
  expect(box.getAttribute('aria-controls')).toBe(list.id)
  expect(screen.getByRole('option', { selected: true }).textContent).toContain('/quote')
  fireEvent.keyDown(box, { key: 'ArrowDown' })
  const second = screen.getByRole('option', { selected: true })
  expect(second.textContent).toContain('Space 11')
  expect(box.getAttribute('aria-activedescendant')).toBe(second.id)
  fireEvent.keyDown(box, { key: 'Enter', isComposing: true })
  expect(box.value).toBe('Hi / today')
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(box.value).toBe('Hi Use the support skill. today'))
  expect(box.selectionStart).toBe('Hi Use the support skill. '.length)
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(
    calls
      .filter((c) => c.method === 'POST' || c.path.endsWith('/skills/available?conversation=7'))
      .map((c) => c.method),
  ).toEqual(['GET', 'GET'])
})

test('slash filters locally, Tab chooses, and Escape dismisses without sending', async () => {
  const { box, calls } = setUp({ [available]: { body: { skills } } })
  type(box, '/')
  await screen.findByRole('listbox')
  type(box, '/ESTI')
  expect(labels()).toHaveLength(1)
  expect(labels()[0]).toContain('/quote')
  fireEvent.keyDown(box, { key: 'Escape' })
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(box.value).toBe('/ESTI')
  type(box, '/reply')
  await screen.findByRole('option', { name: /support/ })
  fireEvent.keyDown(box, { key: 'Tab' })
  await waitFor(() => expect(box.value).toBe('Use the support skill. '))
  expect(
    calls
      .filter((c) => c.method === 'POST' || c.path.endsWith('/skills/available?conversation=7'))
      .map((c) => c.method),
  ).toEqual(['GET', 'GET', 'GET'])
})

test.each([{ replacement: [] }, { replacement: [{ ...skills[0], id: 55, scope: 'workspace' }] }])(
  'a revoked skill or a different winner is not inserted (%#)',
  async ({ replacement }) => {
    let first = true
    const { box, calls } = setUp({
      [available]: () => {
        const current = first ? skills : replacement
        first = false
        return { body: { skills: current } }
      },
    })
    type(box, '/quo')
    fireEvent.click(await screen.findByRole('option', { name: /quote/ }))
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect(box.value).toBe('/quo')
    expect(
      calls
        .filter((c) => c.method === 'POST' || c.path.endsWith('/skills/available?conversation=7'))
        .map((c) => c.method),
    ).toEqual(['GET', 'GET'])
  },
)

test('a pending skill choice cannot replace a newer draft', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let requests = 0
  const { box, calls } = setUp({
    [available]: async () => {
      if (++requests === 2) await held
      return { body: { skills } }
    },
  })
  type(box, '/')
  fireEvent.click(await screen.findByRole('option', { name: /quote/ }))
  type(box, '/sup')
  expect(calls.at(-1)?.signal?.aborted).toBe(true)
  await act(async () => release())
  expect(box.value).toBe('/sup')
})

test('slashes in URLs, paths and notes never load skills', () => {
  const { box, calls } = setUp()
  for (const value of ['https://example.com/quote', './quote', '/tmp/quote', 'text/']) type(box, value)
  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  type(box, '/')
  expect(calls.some((c) => c.path.endsWith('/skills/available?conversation=7'))).toBe(false)
})

test.each([true, false])('Enter sends a literal path without selecting a skill (loaded %s)', async (loaded) => {
  const { box, calls } = setUp({ [available]: { body: { skills } } })
  type(box, 'Check /estimate')
  if (loaded) await screen.findByRole('option', { name: /quote/ })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ content: 'Check /estimate' }),
  )
})

const card = { space_id: 3, space_name: 'Team', board_id: 4, board_name: 'Launch', card_id: 9, title: 'Fix login' }

test('hash searches cards and inserts a link to the card; Enter alone still sends', async () => {
  const { box, calls } = setUp({ 'GET /api/workspaces/1/search/cards': { body: { results: [card] } } })
  type(box, '#')
  expect((await screen.findByRole('status')).textContent).toBe('Type to search cards')
  expect(fireEvent.keyDown(box, { key: 'ArrowDown' })).toBe(true)
  type(box, 'see #fix')
  const option = await screen.findByRole('option', { name: /Fix login/ })
  expect(option.textContent).toContain('Team / Launch')
  expect(screen.getByRole('listbox', { name: 'Cards' })).toBeTruthy()
  expect(calls.some((c) => c.path === '/api/workspaces/1/search/cards?q=fix&limit=8')).toBe(true)
  fireEvent.keyDown(box, { key: 'Tab' })
  expect(box.value).toBe('see \u2003Fix login ')

  type(box, 'issue #fix')
  await screen.findByRole('option', { name: /Fix login/ })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ content: 'issue #fix' }))
})

test('hash says when no card matches, and notes never search cards', async () => {
  const { box, calls } = setUp({ 'GET /api/workspaces/1/search/cards': { body: { results: [] } } })
  type(box, '#zzz')
  expect((await screen.findByRole('status')).textContent).toBe('No cards match')
  fireEvent.keyDown(box, { key: 'Escape' })
  expect(screen.queryByRole('status')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  type(box, '#abc')
  await new Promise((r) => setTimeout(r, 200))
  expect(calls.filter((c) => c.path.includes('/search/cards')).map((c) => c.path)).toEqual([
    '/api/workspaces/1/search/cards?q=zzz&limit=8',
  ])
})

test('a bare @ lists recent files from my space and shared ones, newest first', async () => {
  const space = (id: number, kind: 'private' | 'shared', name: string) => ({
    id,
    workspace_id: 1,
    kind,
    name,
    archived_at: null,
    access: 'write',
  })
  const recent = (path: string, time: string) => ({ path, version: 'v', size: 1, versioned: true, time })
  const { box, calls } = setUp({
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          space(3, 'shared', 'Team'),
          space(2, 'private', 'Me'),
          { ...space(5, 'shared', 'Old'), archived_at: 'x' },
        ],
      },
    },
    'GET /api/workspaces/1/spaces/2/recent-documents': {
      body: { docs: [recent('notes/mine.md', '2026-12-02T00:00:00Z')] },
    },
    'GET /api/workspaces/1/spaces/3/recent-documents': { body: { docs: [recent('plan.md', '2026-12-03T00:00:00Z')] } },
    'GET /api/workspaces/1/spaces/5/recent-documents': { body: { docs: [recent('gone.md', '2026-12-04T00:00:00Z')] } },
  })
  type(box, '@')
  await waitFor(() => expect(labels()).toHaveLength(2))
  expect(labels()[0]).toContain('Team / plan.md')
  expect(labels()[1]).toContain('notes/mine.md')
  fireEvent.click(screen.getAllByRole('option')[0])
  expect(box.value).toBe('\u2003plan.md ')
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({
      content: '[plan.md](/w/1/knowledge/3%3Aplan.md)',
    }),
  )
})

test('slash with no skills at all says where to add one', async () => {
  const { box } = setUp({ [available]: { body: { skills: [] } } })
  type(box, '/')
  expect((await screen.findByRole('status')).textContent).toContain('Settings → AI and voice → Skills')
  type(box, '/abc')
  await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
})

test('a failed card search says so instead of no match', async () => {
  setUp({ 'GET /api/workspaces/1/search/cards': { status: 500, body: { error: 'x' } } })
  type(screen.getByLabelText('Message') as HTMLTextAreaElement, '#fix')
  expect((await screen.findByRole('status')).textContent).toBe('Couldn’t search cards. Keep typing to retry.')
})

test('a card query in a draft that looks like a credential is never searched', async () => {
  const { box, calls } = setUp({ 'GET /api/workspaces/1/search/cards': { body: { results: [card] } } })
  type(box, 'password: #hunter22x9')
  await new Promise((r) => setTimeout(r, 200))
  expect(calls.some((c) => c.path.includes('/search/cards'))).toBe(false)
  expect(screen.queryByRole('status')).toBeNull()
})

test('a failed skill load says so, and typing more tries again', async () => {
  let fail = true
  const { box } = setUp({
    [available]: () => (fail ? { status: 500, body: { error: 'x' } } : { body: { skills } }),
  })
  type(box, '/')
  expect((await screen.findByRole('status')).textContent).toBe('Couldn’t load your skills. Keep typing to retry.')
  fail = false
  type(box, '/q')
  expect(await screen.findByRole('option', { name: /quote/ })).toBeTruthy()
})

test('a bare @ reads my space and six shared spaces', async () => {
  const space = (id: number, kind: 'private' | 'shared') => ({
    id,
    workspace_id: 1,
    kind,
    name: `S${id}`,
    archived_at: null,
    access: 'read',
  })
  const shared = [11, 12, 13, 14, 15, 16, 17].map((id) => space(id, 'shared'))
  const { box, calls } = setUp({
    'GET /api/workspaces/1/spaces': { body: { spaces: [...shared, space(2, 'private')] } },
  })
  type(box, '@')
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/recent-documents'))).toHaveLength(7))
  const read = calls.filter((c) => c.path.endsWith('/recent-documents')).map((c) => c.path.split('/')[5])
  expect(read.sort()).toEqual(['11', '12', '13', '14', '15', '16', '2'])
})
