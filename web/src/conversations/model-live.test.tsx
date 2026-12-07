// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'

const base = '/api/workspaces/1/conversations/7'
const model = (id: string) => ({ provider: 'script', model_id: id })
const entry = (id: number) => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [{ type: 'text', text: `Reply ${id}` }] }],
})
const conversation = { id: 7, workspace_id: 1, title: 'Talk', role: 'owner', owner: { id: 1, name: 'Ana' } }
const providers = {
  providers: [
    { provider: 'script', name: 'Script', scope: 'instance', models: ['s', 't', 'u'].map((id) => ({ id, name: id })) },
  ],
}
type Answer = { status?: number; body: unknown }
const deferred = () => {
  let resolve!: (answer: Answer) => void
  const promise = new Promise<Answer>((done) => {
    resolve = done
  })
  return { promise, resolve }
}
const chip = () => screen.getByRole('button', { name: /^Model:/ })
const selected = () => chip().querySelector('.ui-menu-button-value')?.textContent
const pick = async (id: string) => {
  fireEvent.click(chip())
  fireEvent.click(await screen.findByRole('menuitemradio', { name: id }))
}
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function setup(read: () => Answer | Promise<Answer>, extra: Parameters<typeof fakeFetch>[0] = {}) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: conversation },
    'GET /api/workspaces/1/models': { body: providers },
    [`GET ${base}/model`]: read,
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
    ...extra,
  })
  const streams = fakeStreams()
  const props = { workspace: 1, backHref: '/', onChanged: () => {}, streams: streams.factory }
  const rendered = render(<ConversationView {...props} id={7} />)
  return { calls, streams, props, ...rendered }
}
const snapshot = (source: ReturnType<typeof fakeStreams>['sources'][number], id: number, running = false) => {
  act(() =>
    source.send({ type: 'value', value: { entries: [entry(id)], docs: running ? { 'pi.live': { run: {} } } : {} } }),
  )
}

test('the first idle snapshot wins over an initial model read that is still in flight', async () => {
  const initial = deferred()
  let count = 0
  const { streams } = setup(() => (++count === 1 ? initial.promise : { body: model('t') }))
  await waitFor(() => expect(streams.sources).toHaveLength(1))
  snapshot(streams.sources[0], 1)
  await waitFor(() => expect(selected()).toBe('t'))
  await act(async () => initial.resolve({ body: model('s') }))
  expect(selected()).toBe('t')
})

test('idle snapshots read the model on first view, turn end, and a later snapshot', async () => {
  let current = 's'
  const { streams } = setup(() => ({ body: model(current) }))
  await screen.findByRole('button', { name: /^Model:/ })
  current = 't'
  snapshot(streams.sources[0], 1)
  await waitFor(() => expect(selected()).toBe('t'))
  snapshot(streams.sources[0], 2, true)
  current = 'u'
  snapshot(streams.sources[0], 3)
  await waitFor(() => expect(selected()).toBe('u'))
  current = 's'
  snapshot(streams.sources[0], 4)
  await waitFor(() => expect(selected()).toBe('s'))
})

test('an older or failed read cannot undo a pick, while a newer successful read can', async () => {
  const old = deferred()
  let count = 0
  const { streams } = setup(() => {
    count++
    if (count === 2) return old.promise
    if (count === 3) return { status: 500, body: { error: 'failed' } }
    return { body: model(count === 1 ? 's' : 'u') }
  })
  await screen.findByRole('button', { name: /^Model:/ })
  snapshot(streams.sources[0], 1)
  await waitFor(() => expect(count).toBe(2))
  await pick('t')
  await waitFor(() => expect(selected()).toBe('t'))
  await act(async () => old.resolve({ body: model('s') }))
  expect(selected()).toBe('t')
  snapshot(streams.sources[0], 2)
  await waitFor(() => expect(count).toBe(3))
  expect(selected()).toBe('t')
  snapshot(streams.sources[0], 3)
  await waitFor(() => expect(selected()).toBe('u'))
})

test('a read issued during a pending pick cannot hide the successful pick', async () => {
  const save = deferred()
  const stale = deferred()
  let count = 0
  const { streams } = setup(() => (++count === 3 ? stale.promise : { body: model('s') }), {
    [`PUT ${base}/model`]: () => save.promise,
  })
  await screen.findByRole('button', { name: /^Model:/ })
  await pick('t')
  snapshot(streams.sources[0], 1)
  await waitFor(() => expect(count).toBe(2))
  snapshot(streams.sources[0], 2)
  await waitFor(() => expect(count).toBe(3))
  await act(async () => save.resolve({ body: model('t') }))
  expect(selected()).toBe('t')
  await act(async () => stale.resolve({ body: model('s') }))
  expect(selected()).toBe('t')
})

test('a held mention read cannot replace a newer turn-end read', async () => {
  const held = deferred()
  let count = 0
  const { streams } = setup(
    () => {
      count++
      return count === 2 ? held.promise : { body: model(count === 1 ? 's' : 'u') }
    },
    { [`POST ${base}/messages`]: { body: { model: model('t') } } },
  )
  await screen.findByRole('button', { name: /^Model:/ })
  fireEvent.change(screen.getByLabelText('Message'), { target: { value: '@[t](agent:script/t) hello' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(count).toBe(2))
  snapshot(streams.sources[0], 1)
  await waitFor(() => expect(selected()).toBe('u'))
  await act(async () => held.resolve({ body: model('t') }))
  expect(selected()).toBe('u')
})

test('a pick that completes after moving to another conversation is ignored', async () => {
  const held = deferred()
  const { rerender, props } = setup(() => ({ body: model('s') }), {
    [`PUT ${base}/model`]: () => held.promise,
    'GET /api/workspaces/1/conversations/8': { body: { ...conversation, id: 8 } },
    'GET /api/workspaces/1/conversations/8/model': { body: model('u') },
  })
  await screen.findByRole('button', { name: /^Model:/ })
  await pick('t')
  rerender(<ConversationView {...props} id={8} />)
  await waitFor(() => expect(selected()).toBe('u'))
  await act(async () => held.resolve({ body: model('t') }))
  expect(selected()).toBe('u')
})
