// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { t } from '../i18n'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { forgetDrafts } from '../uiState'
import { ContinueBar } from './ContinueBar'
import { ConversationView } from './ConversationView'
import type { ModelProvider } from './ModelPicker'
import { READ_AGAIN_MS, READ_AGAIN_TIMES } from './useModelBeingRead'

const base = '/api/workspaces/1/conversations/7'
const owner = { id: 1, name: 'Ana' }
const HERE = 'u1-_computer7'
const service: ModelProvider = {
  provider: 'script',
  name: 'Script',
  scope: 'instance',
  state: 'ready',
  models: [{ id: 's', name: 's', state: 'ready' }],
}
const computer = (over: Partial<ModelProvider> = {}, tools_off = ''): ModelProvider => ({
  provider: HERE,
  name: 'Studio laptop',
  scope: 'computer',
  program: 'ollama',
  state: 'ready',
  models: [{ id: 'qwen', name: 'qwen', tools_off }],
  ...over,
})
const kept = { status: 409, body: { error: 'kept', code: 'computer_model_kept_text' } }
const on = { provider: HERE, model_id: 'qwen' }
const words = (key: string, params = {}) =>
  t(`conversations.model.${key}` as Parameters<typeof t>[0], { computer: 'Studio laptop', model: 'qwen', ...params })

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  forgetDrafts()
  localStorage.clear()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

let calls: Call[]
async function menu({
  provider = computer(),
  current = { provider: 'script', model_id: 's' },
  origin,
  members = [],
  routes = {},
}: {
  provider?: ModelProvider
  current?: object
  origin?: object
  members?: object[]
  routes?: Parameters<typeof fakeFetch>[0]
} = {}) {
  const conversation = { id: 7, workspace_id: 1, title: 'Talk 7', role: 'owner', owner, ...(origin && { origin }) }
  calls = fakeFetch({
    [`GET ${base}`]: { body: conversation },
    [`GET ${base}/members`]: { body: { members } },
    [`GET ${base}/model`]: { body: current },
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/models': { body: { providers: [service, provider] } },
    ...routes,
  })
  render(
    <ConversationView
      workspace={1}
      id={7}
      backHref="/w/1/conversations"
      onChanged={() => {}}
      streams={fakeStreams().factory}
    />,
  )
  const chip = await screen.findByRole('button', { name: new RegExp(`^${t('conversations.model.label')}`) })
  await waitFor(() => expect(calls.some((c) => c.path === `${base}/members`)).toBe(true))
  await act(async () => {})
  fireEvent.click(chip)
  return screen.findByRole('menu')
}
const group = (within_: HTMLElement) => within(within_).queryByRole('group', { name: words('yourComputer') })
const sent = () => calls.filter((c) => c.method === 'PUT').map((c) => c.body)
const choose = async (open: HTMLElement) =>
  fireEvent.click(within(group(open) as HTMLElement).getByRole('menuitemradio', { name: /qwen/ }))

test('a model on the person’s computer is marked as that, and is never offered for new chats', async () => {
  const open = await menu({ current: on, provider: computer({ program: 'lmstudio' }) })
  expect(group(open)?.textContent).toContain(words('computerHelp'))
  expect(group(open)?.textContent).toContain(words('linkHelp'))
  expect(screen.getAllByText(words('computerOption')).length).toBeGreaterThan(0)
  expect(within(open).queryByText(t('conversations.defaults.use'))).toBeNull()
  cleanup()
  const other = await menu()
  expect(group(other)?.textContent).not.toContain(words('linkHelp'))
  expect(within(other).getByText(t('conversations.defaults.use'))).toBeTruthy()
})

test.each(['computer_offline', 'computer_paused', 'computer_unsafe'] as const)(
  'a computer with %s says so in the menu and beside the choice',
  async (reason) => {
    const open = await menu({ current: on, provider: computer({ state: 'unavailable', reason }, 'context_small') })
    expect(group(open)?.textContent).toContain(words(`short.${reason}`))
    expect(screen.getByText(words(`note.${reason}`, { cli: 'Studio laptop' }))).toBeTruthy()
    expect(screen.queryByText(words('toolsOff.context_small.note'))).toBeNull()
  },
)

test.each(['unsupported', 'context_small', 'context_unknown'] as const)(
  'a model with no tools (%s) says so in the menu and beside the choice',
  async (why) => {
    const open = await menu({ current: on, provider: computer({}, why) })
    expect(group(open)?.textContent).toContain(words(`toolsOff.${why}.short`))
    expect(screen.getByText(words(`toolsOff.${why}.note`))).toBeTruthy()
  },
)

test('it is offered only where the server takes it: the owner’s own chats and routines, with nobody else in', async () => {
  for (const [offered, given] of [
    [true, {}],
    [true, { origin: { kind: 'routine' } }],
    [false, { origin: { kind: 'app' } }],
    [false, { origin: { kind: 'child' } }],
    [false, { origin: { kind: 'assistant' } }],
    [false, { members: [{ user: { id: 2, name: 'Bo' }, role: 'participant' }] }],
  ] as const) {
    const open = await menu(given as Parameters<typeof menu>[0])
    expect(group(open) !== null, JSON.stringify(given)).toBe(offered)
    cleanup()
  }
})

test('text kept off devices is asked about, and only a yes sends the same choice again', async () => {
  const put = (c: Call) => ((c.body as { accept_computer?: boolean }).accept_computer ? { body: on } : kept)
  const open = await menu({ routes: { [`PUT ${base}/model`]: put } })
  await choose(open)
  const question = await screen.findByRole('alertdialog', { name: words('keptText.title') })
  expect(question.textContent).toContain(words('keptText.body'))
  expect(sent()).toEqual([on])
  fireEvent.click(within(question).getByRole('button', { name: words('keptText.confirm') }))
  await waitFor(() => expect(screen.getAllByText(words('computerOption')).length).toBeGreaterThan(0))
  expect(sent()).toEqual([on, { ...on, accept_computer: true }])
})

test('a no leaves the chat on its model, with no error', async () => {
  const open = await menu({ routes: { [`PUT ${base}/model`]: kept } })
  await choose(open)
  const question = await screen.findByRole('alertdialog')
  fireEvent.click(within(question).getByRole('button', { name: t('common.cancel') }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent()).toEqual([on])
  expect(screen.queryByText(words('computerOption'))).toBeNull()
  expect(screen.queryByText(t('errors.computer_model_kept_text'))).toBeNull()
})

test('trying a failed reply again on the computer asks the same question', async () => {
  calls = fakeFetch({
    [`GET ${base}/limit-wait`]: { body: {} },
    [`GET ${base}/continue-models`]: { body: { providers: [computer()] } },
    [`POST ${base}/continue`]: (c) =>
      (c.body as { model: { accept_computer?: boolean } }).model.accept_computer ? { body: { model: on } } : kept,
  })
  const onContinued = vi.fn()
  const chosen = vi.fn()
  render(
    <ContinueBar
      base={base}
      current={{ provider: 'script', model_id: 's' }}
      accounts={[]}
      reload={() => {}}
      afterEntry={3}
      claim={() => chosen}
      onContinued={onContinued}
      onPending={() => {}}
    />,
  )
  const option = await screen.findByRole('option', {
    name: t('conversations.continueComputer', { computer: 'Studio laptop', model: 'qwen' }),
  })
  fireEvent.change(option.closest('select') as HTMLSelectElement, {
    target: { value: (option as HTMLOptionElement).value },
  })
  fireEvent.click(await screen.findByRole('button', { name: words('keptText.confirm') }))
  await waitFor(() => expect(onContinued).toHaveBeenCalledOnce())
  expect(chosen).toHaveBeenCalledExactlyOnceWith(on)
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    { model: on, after_entry: 3 },
    { model: { ...on, accept_computer: true }, after_entry: 3 },
  ])
})

test('another program says it may use a cloud, and where to state what its models can do', async () => {
  for (const why of ['unsupported', 'context_unknown']) {
    const open = await menu({ current: on, provider: computer({ program: 'other' }, why) })
    expect(group(open)?.textContent).toContain(words('cloudHelp'))
    expect(group(open)?.textContent).toContain(words(`toolsOffOther.${why}.short`))
    expect(screen.getByText(words(`toolsOffOther.${why}.note`))).toBeTruthy()
    cleanup()
  }
})

test('a chosen model whose context isn’t known is read again until it is, and not for ever', async () => {
  let why = 'context_unknown'
  const reads = () => calls.filter((c) => c.path === '/api/workspaces/1/models').length
  const shown = () =>
    menu({
      current: on,
      routes: { 'GET /api/workspaces/1/models': () => ({ body: { providers: [service, computer({}, why)] } }) },
    })
  vi.useFakeTimers({ shouldAdvanceTime: true, toFake: ['setInterval', 'clearInterval'] })
  await shown()
  const note = words('toolsOff.context_unknown.note')
  expect(screen.getByText(note)).toBeTruthy()
  why = ''
  await act(() => vi.advanceTimersByTimeAsync(READ_AGAIN_MS))
  await waitFor(() => expect(screen.queryByText(note)).toBeNull())
  const known = reads()
  await act(() => vi.advanceTimersByTimeAsync(READ_AGAIN_MS * 3))
  expect(reads()).toBe(known)
  cleanup()
  why = 'context_unknown'
  await shown()
  const first = reads()
  for (let i = 0; i < READ_AGAIN_TIMES + 10; i++) {
    await act(() => vi.advanceTimersByTimeAsync(READ_AGAIN_MS))
    await act(() => new Promise((done) => setTimeout(done, 0)))
  }
  expect(reads() - first).toBe(READ_AGAIN_TIMES)
})
