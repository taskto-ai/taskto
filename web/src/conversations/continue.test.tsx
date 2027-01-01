// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { isNonPresencePost, isNonPresenceWrite } from '../test/chatRequests'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { modelKey, modelPicker, type PickerModel, queryModelChip } from '../test/modelPicker'
import { ConversationView } from './ConversationView'
import { transcript } from './transcript'

const BASE = '/api/workspaces/1/conversations/7'

const conversation = (archived = false) => ({
  id: 7,
  workspace_id: 1,
  title: 'Talk',
  archived_at: archived ? '2026-11-18T10:00:00.000Z' : null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
})

const models = {
  providers: [
    {
      provider: 'script',
      name: 'Scripted',
      scope: 'instance',
      models: [
        { id: 's', name: 'S' },
        { id: 't', name: 'T' },
      ],
    },
    { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'Default' }] },
  ],
}

const PICKER: PickerModel[] = [
  { key: modelKey('script', 's'), group: 'Scripted', item: 'S', shown: 'S' },
  { key: modelKey('script', 't'), group: 'Scripted', item: 'T', shown: 'T' },
  {
    key: modelKey('cli-claude', 'default'),
    group: 'Claude Code',
    item: 'Default model',
    shown: 'Claude Code: default model',
  },
]

const continuable = {
  providers: [
    models.providers[0],
    { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'Default' }] },
  ],
}

const HINT = 'Another model answers the same message again. The conversation’s history is kept.'

const asked = { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan the week' }] }
const failed = {
  id: 2,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage: 'rate limit reached' }],
}
const answered = {
  id: 3,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [{ type: 'text', text: 'Done' }] }],
}
const stopped = { id: 4, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'aborted' }] }

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

type Extra = Record<string, Parameters<typeof fakeFetch>[0][string]>

let stream: { send: (m: unknown) => void } | undefined

async function show(entries: unknown[], extra: Extra = {}, options: { archived?: boolean; running?: boolean } = {}) {
  const calls = fakeFetch({
    [`GET ${BASE}`]: { body: conversation(options.archived) },
    'GET /api/workspaces/1/models': { body: models },
    [`GET ${BASE}/model`]: { body: { provider: 'script', model_id: 's' } },
    'GET /api/me/cli-accounts': { body: { enabled: true, accounts: [] } },
    [`GET ${BASE}/continue-models`]: { body: continuable },
    ...extra,
  })
  const { sources, factory } = fakeStreams()
  render(<ConversationView workspace={1} id={7} backHref="/w/1/conversations" onChanged={() => {}} streams={factory} />)
  await screen.findByRole('heading', { name: 'Talk' })
  await waitFor(() => expect(sources).toHaveLength(1))
  stream = sources[0]
  act(() => sources[0].open())
  const docs = options.running ? { 'pi.live': { run: { taskId: 9 } } } : {}
  act(() => sources[0].send({ type: 'value', value: { entries, docs } }))
  await modelPicker(PICKER)
  await calls.filter((c) => c.path === `${BASE}/model`).at(-1)?.read
  return calls
}

const note = () => document.querySelector('.ui-chat-continue-note')?.textContent
const writes = (calls: Call[]) => calls.filter(isNonPresenceWrite).map((c) => `${c.method} ${c.path}`)
const continues = (calls: Call[]) => calls.filter(isNonPresencePost).map((c) => c.body)
const choose = async (label: string) => {
  const select = screen.getByLabelText('Answer with another model…') as HTMLSelectElement
  const option = await within(select).findByRole<HTMLOptionElement>('option', { name: label })
  fireEvent.change(select, { target: { value: option.value } })
}
const accepted = (call: Call) => ({
  status: 202,
  body: { submission_id: 5, model: (call.body as { model: unknown }).model },
})

test('a missing model settles as a visible failure even without an assistant entry', () => {
  const entries = [{ id: 1, kind: 'taskto.input', model: [{ role: 'user', content: 'hello' }] }]
  const runFailure = { reason: 'no_model', detail: 'internal model identifier' }
  const failed = transcript({ entries, docs: { 'pi.live': { runFailure } } })
  expect(failed.running).toBe(false)
  expect(failed.messages).toHaveLength(2)
  expect(failed.messages.at(-1)).toMatchObject({
    role: 'assistant',
    failed: true,
    error: expect.stringContaining('selected model is unavailable'),
  })
  expect(JSON.stringify(failed.messages)).not.toContain(runFailure.detail)
  expect(transcript({ entries, docs: { 'pi.live': { runFailure, run: {} } } }).messages).toHaveLength(1)
})

test('a missing model explains the failure and lets the owner retry the unanswered message', async () => {
  const calls = await show([asked], { [`POST ${BASE}/continue`]: accepted }, { running: true })
  const docs = { 'pi.live': { runFailure: { reason: 'no_model' } } }
  act(() => stream?.send({ type: 'value', value: { entries: [asked], docs } }))
  await screen.findByText(/The selected model is unavailable/)
  await choose('Scripted: T')
  await waitFor(() =>
    expect(continues(calls)).toEqual([{ model: { provider: 'script', model_id: 't' }, after_entry: 1 }]),
  )
  act(() => stream?.send({ type: 'value', value: { entries: [asked, answered], docs: {} } }))
  await screen.findByText('Done')
  expect(screen.queryByText(/The selected model is unavailable/)).toBeNull()
})

test('a failed last reply offers to try again and to continue on another model', async () => {
  await show([asked, failed])
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
  const select = screen.getByLabelText('Answer with another model…') as HTMLSelectElement
  await waitFor(() =>
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual([
      'Answer with another model…',
      'Scripted: T',
      'Claude Code: default model',
    ]),
  )
})

test.each([
  ['the reply was answered', [asked, failed, answered], {}],
  ['the reply was stopped by the person', [asked, stopped], {}],
  ['the agent is working', [asked, failed], { running: true }],
  ['the conversation is archived', [asked, failed], { archived: true }],
])('nothing is offered when %s', async (_name, entries, options) => {
  await show(entries, {}, options)
  expect(screen.queryByText(HINT)).toBeNull()
  expect(screen.queryByLabelText('Answer with another model…')).toBeNull()
})

test('a person it is shared with to read is offered no way to continue a failed reply', async () => {
  const calls = fakeFetch({
    [`GET ${BASE}`]: { body: { ...conversation(), role: 'viewer', owner: { id: 5, name: 'Eve' } } },
    'GET /api/workspaces/1/models': { body: models },
    [`GET ${BASE}/model`]: { body: { provider: 'script', model_id: 's' } },
    [`GET ${BASE}/continue-models`]: { body: continuable },
  })
  const { sources, factory } = fakeStreams()
  render(<ConversationView workspace={1} id={7} backHref="/w/1/conversations" onChanged={() => {}} streams={factory} />)
  await screen.findByRole('heading', { name: 'Talk' })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: { entries: [asked, failed], docs: {} } }))
  await screen.findByText(/usage limit was reached/)
  expect(screen.queryByText(/rate limit reached/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
  expect(screen.queryByLabelText('Answer with another model…')).toBeNull()
  expect(queryModelChip()).toBeNull()
  expect(calls.filter((c) => c.path.endsWith('/continue-models'))).toEqual([])
  expect(writes(calls)).toEqual([])
})

test('Try again continues on the same model, tied to the failure it answers', async () => {
  const calls = await show([asked, failed], { [`POST ${BASE}/continue`]: accepted })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  expect(continues(calls)).toEqual([{ model: { provider: 'script', model_id: 's' }, after_entry: 2 }])
})

test('choosing another model sends it with the continue, in one request', async () => {
  const calls = await show([asked, failed], { [`POST ${BASE}/continue`]: accepted })
  await choose('Scripted: T')
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  expect(continues(calls)).toEqual([{ model: { provider: 'script', model_id: 't' }, after_entry: 2 }])
  expect((await modelPicker(PICKER)).value).toBe(JSON.stringify(['script', 't']))
})

test('a model the server refuses is not shown as chosen, and the list is read again', async () => {
  const calls = await show([asked, failed], {
    [`POST ${BASE}/continue`]: { status: 409, body: { error: 'no', code: 'model_unavailable' } },
  })
  const listings = () => calls.filter((c) => c.path === `${BASE}/continue-models`).length
  expect(listings()).toBe(1)
  await choose('Claude Code: default model')
  await waitFor(() => expect(note()).toBe('That model can’t be used right now: connect its account or choose another.'))
  expect((await modelPicker(PICKER)).value).toBe(JSON.stringify(['script', 's']))
  await waitFor(() => expect(listings()).toBe(2))
})

test('a continue from a failure the conversation has moved past says so and can be tried again', async () => {
  let moved = true
  const calls = await show([asked, failed], {
    [`POST ${BASE}/continue`]: (call) =>
      moved ? { status: 409, body: { error: 'moved', code: 'conversation_moved' } } : accepted(call),
  })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() =>
    expect(note()).toBe('This conversation changed while you were choosing: check its latest reply and try again.'),
  )
  moved = false
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(note()).toBeUndefined())
  expect(writes(calls)).toEqual([`POST ${BASE}/continue`, `POST ${BASE}/continue`])
})

test('a conversation that is busy says so and can be tried again', async () => {
  let busy = true
  const calls = await show([asked, failed], {
    [`POST ${BASE}/continue`]: (call) =>
      busy ? { status: 409, body: { error: 'busy', code: 'conversation_busy' } } : accepted(call),
  })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(note()).toBe('This conversation is working: try again when it has finished.'))
  busy = false
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(note()).toBeUndefined())
  expect(writes(calls)).toEqual([`POST ${BASE}/continue`, `POST ${BASE}/continue`])
})

test('a second click while the first continue is in flight sends nothing more', async () => {
  let release: () => void = () => {}
  const calls = await show([asked, failed], {
    [`POST ${BASE}/continue`]: (call) =>
      new Promise((done) => {
        release = () => done(accepted(call))
      }),
  })
  const button = screen.getByRole('button', { name: 'Try again' })
  fireEvent.click(button)
  fireEvent.click(button)
  fireEvent.click(button)
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  await act(async () => release())
  expect(writes(calls)).toEqual([`POST ${BASE}/continue`])
})

test('after the server accepts a continue the buttons stay disabled until the stream shows the new run', async () => {
  const calls = await show([asked, failed], { [`POST ${BASE}/continue`]: accepted })
  const button = screen.getByRole('button', { name: 'Try again' }) as HTMLButtonElement
  fireEvent.click(button)
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  await act(async () => {})
  expect(button.disabled).toBe(true)
  expect((screen.getByLabelText('Answer with another model…') as HTMLSelectElement).disabled).toBe(true)
  fireEvent.click(button)
  expect(writes(calls)).toEqual([`POST ${BASE}/continue`])
})

test('a new failure after the continue offers the buttons again, tied to the new failure', async () => {
  const calls = await show([asked, failed], { [`POST ${BASE}/continue`]: accepted })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  const again = { ...failed, id: 5 }
  act(() => stream?.send({ type: 'value', value: { entries: [asked, failed, again], docs: {} } }))
  const button = await screen.findByRole('button', { name: 'Try again' })
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(button)
  await waitFor(() => expect(continues(calls).at(-1)).toMatchObject({ after_entry: 5 }))
})

test('a sign-out while the continue is in flight does not mark the model as chosen', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const calls = await show([asked, failed], {
    [`POST ${BASE}/continue`]: (call) =>
      new Promise((done) => {
        release = () => done(accepted(call))
      }),
  })
  await choose('Scripted: T')
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  endSession()
  beginSession(2)
  await act(async () => release())
  expect((await modelPicker(PICKER)).value).toBe(JSON.stringify(['script', 's']))
})

test('the model picker is disabled while a continue is in flight, so its model is the one shown', async () => {
  let release: () => void = () => {}
  const calls = await show([asked, failed], {
    [`POST ${BASE}/continue`]: (call) =>
      new Promise((done) => {
        release = () => done(accepted(call))
      }),
  })
  const picker = await modelPicker(PICKER)
  expect(picker.disabled).toBe(false)
  await choose('Scripted: T')
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  expect(picker.disabled).toBe(true)
  await act(async () => release())
  await waitFor(() => expect(picker.disabled).toBe(false))
  expect(picker.value).toBe(JSON.stringify(['script', 't']))
})

test('after a model chosen in the picker, a continue on another model is what the picker shows', async () => {
  const calls = await show([asked, failed], {
    [`PUT ${BASE}/model`]: (call) => ({ body: call.body }),
    [`POST ${BASE}/continue`]: accepted,
  })
  const picker = await modelPicker(PICKER)
  await picker.choose(JSON.stringify(['script', 't']))
  await waitFor(() => expect(writes(calls)).toEqual([`PUT ${BASE}/model`]))
  await waitFor(() => expect(picker.disabled).toBe(false))
  expect(picker.value).toBe(JSON.stringify(['script', 't']))
  await choose('Scripted: S')
  await waitFor(() =>
    expect(continues(calls)).toEqual([{ model: { provider: 'script', model_id: 's' }, after_entry: 2 }]),
  )
  await waitFor(() => expect(picker.value).toBe(JSON.stringify(['script', 's'])))
})

test('the picker shows the model the server says the run was admitted on, not the one that was sent', async () => {
  await show([asked, failed], {
    [`POST ${BASE}/continue`]: {
      status: 202,
      body: { submission_id: 5, model: { provider: 'script', model_id: 's' } },
    },
  })
  await choose('Scripted: T')
  const picker = await modelPicker(PICKER)
  await waitFor(() => expect(picker.disabled).toBe(false))
  expect(picker.value).toBe(JSON.stringify(['script', 's']))
})

const privateNote = { id: 3, kind: 'taskto.note', data: { v: 1, author: 1, text: 'for the record' } }

test('a note after a failed reply keeps the failure offered and ties the continue to the failed reply', async () => {
  const calls = await show([asked, failed, privateNote], { [`POST ${BASE}/continue`]: accepted })
  fireEvent.click(await screen.findByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  expect(continues(calls)).toEqual([{ model: { provider: 'script', model_id: 's' }, after_entry: 2 }])
})

test('a note added after the buttons are shown does not take them away or move the failure they answer', async () => {
  const calls = await show([asked, failed], { [`POST ${BASE}/continue`]: accepted })
  act(() => stream?.send({ type: 'value', value: { entries: [asked, failed, privateNote], docs: {} } }))
  fireEvent.click(await screen.findByRole('button', { name: 'Try again' }))
  await waitFor(() =>
    expect(continues(calls)).toEqual([{ model: { provider: 'script', model_id: 's' }, after_entry: 2 }]),
  )
})

test('a picker response that arrives after a later continue does not replace the model the continue chose', async () => {
  let releasePut: () => void = () => {}
  const calls = await show([asked, failed], {
    [`PUT ${BASE}/model`]: (call) =>
      new Promise((done) => {
        releasePut = () => done({ body: call.body })
      }),
    [`POST ${BASE}/continue`]: accepted,
  })
  const picker = await modelPicker(PICKER)
  await picker.choose(JSON.stringify(['script', 't']))
  await waitFor(() => expect(writes(calls)).toEqual([`PUT ${BASE}/model`]))
  await choose('Claude Code: default model')
  await waitFor(() => expect(writes(calls)).toEqual([`PUT ${BASE}/model`, `POST ${BASE}/continue`]))
  await act(async () => releasePut())
  await waitFor(() => expect(picker.disabled).toBe(false))
  expect(picker.value).toBe(JSON.stringify(['cli-claude', 'default']))
})

test('a list of models that failed to load says so and can be loaded again', async () => {
  let down = true
  const calls = await show([asked, failed], {
    [`GET ${BASE}/continue-models`]: () => (down ? { status: 500, body: { error: 'down' } } : { body: continuable }),
  })
  const listings = () => calls.filter((c) => c.path === `${BASE}/continue-models`).length
  await waitFor(() => expect(note()).toContain('The other models couldn’t be loaded'))
  const select = screen.getByLabelText('Answer with another model…') as HTMLSelectElement
  expect(select.options).toHaveLength(1)
  down = false
  fireEvent.click(screen.getByRole('button', { name: 'Load the models again' }))
  await waitFor(() => expect(select.options).toHaveLength(3))
  expect(note()).toBeUndefined()
  expect(screen.queryByRole('button', { name: 'Load the models again' })).toBeNull()
  expect(listings()).toBe(2)
})

test('a model chosen in the picker stays when a later continue fails', async () => {
  const calls = await show([asked, failed], {
    [`PUT ${BASE}/model`]: (call) => ({ body: call.body }),
    [`POST ${BASE}/continue`]: { status: 409, body: { error: 'no', code: 'model_unavailable' } },
  })
  const picker = await modelPicker(PICKER)
  await picker.choose(JSON.stringify(['script', 't']))
  await waitFor(() => expect(writes(calls)).toEqual([`PUT ${BASE}/model`]))
  await waitFor(() => expect(picker.disabled).toBe(false))
  await choose('Claude Code: default model')
  await waitFor(() => expect(note()).toBe('That model can’t be used right now: connect its account or choose another.'))
  expect(picker.value).toBe(JSON.stringify(['script', 't']))
})

test('a picker change that lands while a continue is failing stays shown', async () => {
  let releasePut: () => void = () => {}
  let failContinue: () => void = () => {}
  const calls = await show([asked, failed], {
    [`PUT ${BASE}/model`]: (call) =>
      new Promise((done) => {
        releasePut = () => done({ body: call.body })
      }),
    [`POST ${BASE}/continue`]: () =>
      new Promise((done) => {
        failContinue = () => done({ status: 409, body: { error: 'no', code: 'model_unavailable' } })
      }),
  })
  const picker = await modelPicker(PICKER)
  await picker.choose(JSON.stringify(['script', 't']))
  await waitFor(() => expect(writes(calls)).toEqual([`PUT ${BASE}/model`]))
  await choose('Claude Code: default model')
  await waitFor(() => expect(writes(calls)).toEqual([`PUT ${BASE}/model`, `POST ${BASE}/continue`]))
  await act(async () => failContinue())
  await waitFor(() => expect(note()).toBeTruthy())
  await act(async () => releasePut())
  await waitFor(() => expect(picker.disabled).toBe(false))
  expect(picker.value).toBe(JSON.stringify(['script', 't']))
})

const mentionOfT = '@[Scripted](agent:script/t) hello'
const mentioned = { provider: 'script', model_id: 't' }
const send = async (text: string) => {
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: text } })
  fireEvent.keyDown(box, { key: 'Enter' })
}

test('a mention read back that arrives after a later continue does not replace the model the continue chose', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let reads = 0
  const calls = await show([asked, failed], {
    [`GET ${BASE}/model`]: async () => {
      reads++
      if (reads <= 2) return { body: { provider: 'script', model_id: 's' } }
      await held
      return { body: mentioned }
    },
    [`POST ${BASE}/messages`]: { status: 202, body: { submission_id: 8, model: mentioned } },
    [`POST ${BASE}/continue`]: accepted,
  })
  const picker = await modelPicker(PICKER)
  await send(mentionOfT)
  await waitFor(() => expect(reads).toBe(3))
  await choose('Claude Code: default model')
  await waitFor(() => expect(picker.value).toBe(JSON.stringify(['cli-claude', 'default'])))
  expect(writes(calls)).toEqual([`POST ${BASE}/messages`, `POST ${BASE}/continue`])
  await act(async () => {
    release()
    await held
  })
  await act(async () => {})
  expect(picker.value).toBe(JSON.stringify(['cli-claude', 'default']))
})

test('a continue reply that arrives after a later mention read back does not replace the model the mention chose', async () => {
  let release: () => void = () => {}
  let sent = false
  const calls = await show([asked, failed], {
    [`GET ${BASE}/model`]: () => ({ body: sent ? mentioned : { provider: 'script', model_id: 's' } }),
    [`POST ${BASE}/messages`]: () => {
      sent = true
      return { status: 202, body: { submission_id: 8, model: mentioned } }
    },
    [`POST ${BASE}/continue`]: (call) =>
      new Promise((done) => {
        release = () => done(accepted(call))
      }),
  })
  const picker = await modelPicker(PICKER)
  await choose('Claude Code: default model')
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/continue`]))
  await send(mentionOfT)
  await waitFor(() => expect(picker.value).toBe(JSON.stringify(['script', 't'])))
  await act(async () => release())
  await act(async () => {})
  expect(picker.value).toBe(JSON.stringify(['script', 't']))
})

const mentionOfS = '@[Scripted](agent:script/s) hello'
const modelValue = (provider: string, model_id: string) => JSON.stringify([provider, model_id])

test.each([
  ['a short label', mentionOfT],
  [
    'a label of 51 emoji, which the server counts as 51 characters',
    `@[${'\u{1F600}'.repeat(51)}](agent:script/t) hello`,
  ],
])(
  'a continue that succeeds after an older mention with %s shows its own model, not the mention read back',
  async (_name, text) => {
    let server = { provider: 'script', model_id: 's' }
    let releaseSend: () => void = () => {}
    let releaseContinue: () => void = () => {}
    let reads = 0
    const calls = await show([asked], {
      [`GET ${BASE}/model`]: () => {
        reads++
        return { body: server }
      },
      [`POST ${BASE}/messages`]: () =>
        new Promise((done) => {
          releaseSend = () => {
            server = mentioned
            done({ status: 202, body: { submission_id: 8, model: mentioned } })
          }
        }),
      [`POST ${BASE}/continue`]: (call) =>
        new Promise((done) => {
          releaseContinue = () => {
            server = { provider: 'cli-claude', model_id: 'default' }
            done(accepted(call))
          }
        }),
    })
    const picker = await modelPicker(PICKER)
    await send(text)
    await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/messages`]))
    act(() => stream?.send({ type: 'value', value: { entries: [asked, failed], docs: {} } }))
    await screen.findByLabelText('Answer with another model…')
    await choose('Claude Code: default model')
    await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/messages`, `POST ${BASE}/continue`]))
    await act(async () => releaseSend())
    await waitFor(() => expect(reads).toBe(3))
    await act(async () => {})
    await act(async () => releaseContinue())
    await waitFor(() => expect(picker.value).toBe(modelValue('cli-claude', 'default')))
  },
)

test('a second mention shows its own model although the first mention read back arrives while it is sent', async () => {
  let server = { provider: 'script', model_id: 's' }
  let releaseRead: () => void = () => {}
  let releaseSecond: () => void = () => {}
  let reads = 0
  let sends = 0
  const calls = await show([asked, answered], {
    [`GET ${BASE}/model`]: async () => {
      reads++
      const seen = server
      if (reads === 3) await new Promise<void>((done) => (releaseRead = done))
      return { body: seen }
    },
    [`POST ${BASE}/messages`]: () => {
      sends++
      if (sends === 1) {
        server = mentioned
        return { status: 202, body: { submission_id: 8, model: mentioned } }
      }
      return new Promise((done) => {
        releaseSecond = () => {
          server = { provider: 'script', model_id: 's' }
          done({ status: 202, body: { submission_id: 9, model: server } })
        }
      })
    },
  })
  const picker = await modelPicker(PICKER)
  await send(mentionOfT)
  await waitFor(() => expect(reads).toBe(3))
  await waitFor(() => expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe(''))
  await send(mentionOfS)
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/messages`, `POST ${BASE}/messages`]))
  await act(async () => releaseRead())
  await act(async () => releaseSecond())
  await waitFor(() => expect(reads).toBe(4))
  await waitFor(() => expect(picker.value).toBe(modelValue('script', 's')))
})

const refusedSend = { status: 503, body: { error: 'agent unavailable', code: 'agent_unavailable' } }

test('a mention send that fails after the switch shows the server model, and a retry makes no second switch', async () => {
  let server = { provider: 'script', model_id: 's' }
  let sends = 0
  const calls = await show([asked, answered], {
    [`GET ${BASE}/model`]: () => ({ body: server }),
    [`POST ${BASE}/messages`]: () => {
      sends++
      if (sends === 1) {
        server = mentioned
        return refusedSend
      }
      return { status: 202, body: { submission_id: 8, model: mentioned } }
    },
  })
  const picker = await modelPicker(PICKER)
  await send(mentionOfT)
  await waitFor(() => expect(picker.value).toBe(modelValue('script', 't')))
  expect(calls.filter((c) => c.method === 'GET' && c.path === `${BASE}/model`)).toHaveLength(3)
  await send(mentionOfT)
  await waitFor(() => expect(sends).toBe(2))
  await waitFor(() => expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe(''))
  expect(writes(calls)).toEqual([`POST ${BASE}/messages`, `POST ${BASE}/messages`])
  expect(picker.value).toBe(modelValue('script', 't'))
})

test.each([
  ['a message with no mention', 'hello there', false],
  ['a note that starts with a mention', mentionOfT, true],
])('a failed send of %s reads no model', async (_name, text, asNote) => {
  const calls = await show([asked, answered], {
    [`POST ${BASE}/messages`]: refusedSend,
    [`POST ${BASE}/notes`]: refusedSend,
  })
  if (asNote) fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  await send(text)
  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  await act(async () => {})
  expect(calls.filter((c) => c.method === 'GET' && c.path === `${BASE}/model`)).toHaveLength(2)
})

test('a read after a failed mention send does not replace a model chosen while the send was in flight', async () => {
  let releaseSend: () => void = () => {}
  const calls = await show([asked, answered], {
    [`PUT ${BASE}/model`]: (call) => ({ body: call.body }),
    [`POST ${BASE}/messages`]: () =>
      new Promise((done) => {
        releaseSend = () => done(refusedSend)
      }),
  })
  const picker = await modelPicker(PICKER)
  await send(mentionOfT)
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/messages`]))
  await picker.choose(modelValue('cli-claude', 'default'))
  await waitFor(() => expect(picker.value).toBe(modelValue('cli-claude', 'default')))
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/messages`, `PUT ${BASE}/model`]))
  await act(async () => releaseSend())
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  await act(async () => {})
  expect(calls.filter((c) => c.method === 'GET' && c.path === `${BASE}/model`)).toHaveLength(2)
  expect(picker.value).toBe(modelValue('cli-claude', 'default'))
})

test('a read after a failed mention send that arrives after a later choice does not replace it', async () => {
  let release: () => void = () => {}
  let reads = 0
  const calls = await show([asked, answered], {
    [`GET ${BASE}/model`]: async () => {
      reads++
      if (reads <= 2) return { body: { provider: 'script', model_id: 's' } }
      await new Promise<void>((done) => (release = done))
      return { body: mentioned }
    },
    [`PUT ${BASE}/model`]: (call) => ({ body: call.body }),
    [`POST ${BASE}/messages`]: refusedSend,
  })
  const picker = await modelPicker(PICKER)
  await send(mentionOfT)
  await waitFor(() => expect(reads).toBe(3))
  await picker.choose(modelValue('cli-claude', 'default'))
  await waitFor(() => expect(writes(calls)).toEqual([`POST ${BASE}/messages`, `PUT ${BASE}/model`]))
  await waitFor(() => expect(picker.value).toBe(modelValue('cli-claude', 'default')))
  await act(async () => release())
  await act(async () => {})
  expect(picker.value).toBe(modelValue('cli-claude', 'default'))
})

const personalAccounts = {
  'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own' } },
  'GET /api/me/cli-accounts': {
    body: {
      enabled: true,
      accounts: [1, 2].map((slot) => ({
        id: slot === 1 ? 'claude' : 'claude-2',
        cli: 'claude',
        slot,
        selection: slot === 1 ? 'claude.7' : 'claude-2.8',
        state: 'connected',
        available: true,
        name: 'Claude Code',
        label: slot === 1 ? 'Personal' : 'Work',
        limits: [],
      })),
    },
  },
  [`GET ${BASE}/model`]: { body: { provider: 'cli-claude', model_id: 'default', last_account: 'claude.7' } },
}
test('continuing after a limit keeps the failed entry guard and hands the request to the chosen account', async () => {
  const calls = await show([asked, failed], { ...personalAccounts, [`POST ${BASE}/continue`]: accepted })
  expect(await screen.findByRole('button', { name: /^Account: Last used Claude Code \(Personal\)/ })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: /^Account: Continue on another account$/ }))
  expect(screen.queryByRole('menuitemradio', { name: /Personal/ })).toBeNull()
  fireEvent.click(screen.getByRole('menuitemradio', { name: /Work/ }))
  await waitFor(() =>
    expect(continues(calls)).toEqual([
      { after_entry: 2, model: { provider: 'cli-claude', model_id: 'default', account: 'claude-2.8' } },
    ]),
  )
  expect(writes(calls)).toEqual([`POST ${BASE}/continue`])
})
test('a manual account change updates the model without submitting a message', async () => {
  const calls = await show([asked, answered], { ...personalAccounts, [`PUT ${BASE}/model`]: (c) => ({ body: c.body }) })
  fireEvent.click(await screen.findByRole('button', { name: /^Account: Last used/ }))
  fireEvent.click(screen.getByRole('menuitemradio', { name: /Work/ }))
  expect(await screen.findByRole('button', { name: /^Account: Claude Code \(Work\)/ })).toBeTruthy()
  expect(writes(calls)).toEqual([`PUT ${BASE}/model`])
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({
    provider: 'cli-claude',
    model_id: 'default',
    account: 'claude-2.8',
  })
})
const sharedOnlyPinned = {
  ...personalAccounts,
  'GET /api/workspaces/1/cli-accounts': { body: { mode: 'shared' } },
  [`GET ${BASE}/model`]: { body: { provider: 'cli-claude', model_id: 'default', account: 'claude-2.8' } },
  [`PUT ${BASE}/model`]: (c: Call) => ({ body: c.body }),
}
test('a conversation pinned to a personal account can go back to Automatic when the workspace is shared only', async () => {
  const calls = await show([asked, answered], sharedOnlyPinned)
  fireEvent.click(await screen.findByRole('button', { name: /^Account: Account unavailable/ }))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Automatic' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ provider: 'cli-claude', model_id: 'default' }),
  )
  await waitFor(() => expect(screen.queryByRole('button', { name: /^Account:/ })).toBeNull())
})
test('picking another model of the same CLI drops an account the workspace no longer allows', async () => {
  const claude = {
    provider: 'cli-claude',
    name: 'Claude Code',
    scope: 'cli',
    models: [
      { id: 'default', name: 'Default' },
      { id: 'opus', name: 'Opus' },
    ],
  }
  const calls = await show([asked, answered], {
    ...sharedOnlyPinned,
    'GET /api/workspaces/1/models': { body: { providers: [models.providers[0], claude] } },
  })
  const picker = await modelPicker([
    { key: modelKey('cli-claude', 'opus'), group: 'Claude Code', item: 'Opus', shown: 'Claude Code: Opus' },
  ])
  await picker.choose(modelKey('cli-claude', 'opus'))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ provider: 'cli-claude', model_id: 'opus' }),
  )
})

test('the owner can cancel the automatic retry without continuing the failed reply', async () => {
  let at = '2027-03-04T16:00:00.000Z'
  const calls = await show([asked, failed], {
    [`GET ${BASE}/limit-wait`]: () => ({ body: { at } }),
    [`DELETE ${BASE}/limit-wait`]: () => {
      at = ''
      return { status: 204 }
    },
  })
  expect(await screen.findByText(/Waiting for the usage limit to reset/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel wait' }))
  await waitFor(() => expect(screen.queryByText(/Waiting for the usage limit/)).toBeNull())
  expect(writes(calls)).toEqual([`DELETE ${BASE}/limit-wait`])
})
