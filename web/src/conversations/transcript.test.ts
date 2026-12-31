import { applyImmutable, type Op } from '@earendil-works/chord/delta'
import { expect, test } from 'vitest'
import { turnChanges } from './changes'
import stream from './testdata/stream.json'
import turn from './testdata/turn-changes.json'
import { type ConversationView, pendingHelp, transcript } from './transcript'

const FAILED = {
  limit: 'This model’s usage limit was reached. Wait a little and try again, or answer with another model.',
  other: 'The model didn’t answer. Try again, or ask a different model to answer the same message.',
}

type Event = { type: string; value?: ConversationView; ops?: Op[] }

function views(): ConversationView[] {
  const out: ConversationView[] = []
  let view: ConversationView | undefined
  for (const event of stream as Event[]) {
    if (event.type === 'value') view = event.value
    else if (event.type === 'ops' && view) view = applyImmutable(view, event.ops ?? [])
    else continue
    if (view) out.push(view)
  }
  return out
}

test('follows a message and its reply through the stream', () => {
  const steps = views().map(transcript)
  expect(steps[0]).toEqual({ messages: [], turns: [], running: false, truncated: false })

  expect(steps[1].running).toBe(true)
  expect(steps[1].messages.map((m) => [m.role, m.text])).toEqual([['user', 'Hello there, agent']])

  expect(steps[2].messages).toHaveLength(1)

  expect(steps[4].messages.at(-1)).toMatchObject({ role: 'assistant', text: '', pending: true })
  expect(steps[5].messages.at(-1)).toMatchObject({ role: 'assistant', text: 'echo: Hello', pending: true })

  const done = steps[6]
  expect(done.running).toBe(false)
  expect(done.messages.map((m) => [m.role, m.text, m.pending ?? false])).toEqual([
    ['user', 'Hello there, agent', false],
    ['assistant', 'echo: Hello there, agent', false],
  ])
})

test('shows tool calls, failures, and that earlier entries are left out', () => {
  const t = transcript({
    before: 3,
    entries: [
      {
        id: 4,
        kind: 'pi.assistant',
        model: [
          { role: 'assistant', content: [{ type: 'toolCall', id: 'c1', name: 'search_docs', arguments: {} }] },
          { role: 'toolResult', content: [{ type: 'text', text: 'secret result' }] },
        ],
      },
      {
        id: 5,
        kind: 'pi.assistant',
        model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage: 'rate limited' }],
      },
      { id: 6, kind: 'something.new', model: [{ role: 'user', content: [{ type: 'image', data: '…' }] }] },
    ],
  })
  expect(t.truncated).toBe(true)
  expect(t.messages).toEqual([
    { key: '4.0', role: 'assistant', text: '', tools: [{ id: 'c1', key: '4.0.0', name: 'search_docs', input: {} }] },
    {
      key: '5.0',
      role: 'assistant',
      text: '',
      tools: [],
      error: FAILED.limit,
      detail: 'rate limited',
      failed: true,
      failure: 'limit',
    },
  ])
})

test('a reply that failed is marked, and one the person stopped is not', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'error' }] },
      { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'aborted' }] },
    ],
  })
  expect(t.messages.map((m) => [m.error, m.failed, m.stopped])).toEqual([
    [FAILED.other, true, undefined],
    [undefined, undefined, true],
  ])
})

test('passes over what it does not know', () => {
  expect(transcript(null).messages).toEqual([])
  expect(transcript({ entries: [{ id: 1, kind: 'x' }], docs: { 'pi.live': 'odd' } }).messages).toEqual([])
})

test('uses taskto input metadata and leaves old pi user entries unchanged', () => {
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'taskto.input',
        data: { v: 1, author: 7, text: 'what the person typed', attached: [{ conversation: 12, title: 'Earlier' }] },
        model: [{ role: 'user', content: [{ type: 'text', text: 'what the model saw' }] }],
      },
      {
        id: 2,
        kind: 'taskto.input',
        data: { author: 'bad', text: 3, attached: [{ conversation: 0, title: 4 }] },
        model: [{ role: 'user', content: 'fallback' }],
      },
      { id: 3, kind: 'pi.user', data: { text: 'ignored' }, model: [{ role: 'user', content: 'legacy' }] },
    ],
  })
  expect(t.messages).toEqual([
    {
      key: '1.0',
      role: 'user',
      text: 'what the person typed',
      tools: [],
      author: 7,
      attached: [{ conversation: 12, title: 'Earlier' }],
    },
    { key: '2.0', role: 'user', text: 'fallback', tools: [] },
    { key: '3.0', role: 'user', text: 'legacy', tools: [] },
  ])
})

test('a tool use names the app only from a saved result, never from its arguments', () => {
  const call = (id: string, name: string, args: unknown = { space_id: 9, app_id: 9 }) => ({
    type: 'toolCall',
    id,
    name,
    arguments: args,
  })
  const result = (toolCallId: string, toolName: string, text: string, isError = false) => ({
    role: 'toolResult',
    toolCallId,
    toolName,
    content: [{ type: 'text', text }],
    isError,
  })
  const saved = JSON.stringify({ id: 1, space_id: 2, name: 'Expenses', version: 1 })
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [
              call('ok', 'create_app'),
              call('refused', 'create_app'),
              call('odd', 'update_app'),
              call('other', 'show_app'),
            ],
          },
          result('refused', 'create_app', 'error: the definition has no root', true),
          result('odd', 'update_app', 'not JSON'),
          result('other', 'show_app', saved),
        ],
      },
      { id: 2, kind: 'pi.tool', model: [result('ok', 'create_app', saved)] },
    ],
  })
  expect(t.messages[0].tools).toEqual([
    {
      id: 'ok',
      input: { space_id: 9, app_id: 9 },
      key: '1.0.0',
      name: 'create_app',
      app: { space: 2, app: 1 },
      changed: { kind: 'app', space: 2, app: 1, name: 'Expenses', change: 'created' },
    },
    {
      id: 'refused',
      input: { space_id: 9, app_id: 9 },
      key: '1.0.1',
      name: 'create_app',
      failed: true,
      reason: 'error: the definition has no root',
    },
    { id: 'odd', input: { space_id: 9, app_id: 9 }, key: '1.0.2', name: 'update_app' },
    { id: 'other', input: { space_id: 9, app_id: 9 }, key: '1.0.3', name: 'show_app' },
  ])
})

test('a result answers the latest call with its id: ids can repeat across turns', () => {
  const call = (name: string) => ({ type: 'toolCall', id: 'call_0', name, arguments: {} })
  const result = (name: string, app: number) => ({
    role: 'toolResult',
    toolCallId: 'call_0',
    toolName: name,
    content: [{ type: 'text', text: JSON.stringify({ id: app, space_id: 2, name: 'x', version: 1 }) }],
  })
  const t = transcript({
    entries: [
      { id: 1, kind: 'pi.assistant', model: [{ role: 'assistant', content: [call('create_app')] }] },
      { id: 2, kind: 'pi.tool', model: [result('create_app', 1)] },
      { id: 3, kind: 'pi.assistant', model: [{ role: 'assistant', content: [call('update_app')] }] },
      { id: 4, kind: 'pi.tool', model: [result('update_app', 5)] },
    ],
  })
  expect(t.messages.map((m) => m.tools)).toEqual([
    [
      {
        id: 'call_0',
        input: {},
        key: '1.0.0',
        name: 'create_app',
        app: { space: 2, app: 1 },
        changed: { kind: 'app', space: 2, app: 1, name: 'x', change: 'created' },
      },
    ],
    [
      {
        id: 'call_0',
        input: {},
        key: '3.0.0',
        name: 'update_app',
        app: { space: 2, app: 5 },
        changed: { kind: 'app', space: 2, app: 5, name: 'x', change: 'edited' },
      },
    ],
  ])
})

test('a call is named by where it is, so a repeated id is still another call', () => {
  const call = { role: 'assistant', content: [{ type: 'toolCall', id: 'call_0', name: 'create_app', arguments: {} }] }
  const t = transcript({
    entries: [
      { id: 1, kind: 'pi.assistant', model: [call] },
      { id: 3, kind: 'pi.assistant', model: [call] },
    ],
  })
  const keys = t.messages.flatMap((m) => m.tools.map((u) => u.key))
  expect(keys).toEqual(['1.0.0', '3.0.0'])
})

test('an app a CLI turn saved is the app of its cli_turn call, from the result it kept', () => {
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'c', name: 'cli_turn', arguments: { cli: 'claude' } }],
          },
          {
            role: 'toolResult',
            toolCallId: 'c',
            toolName: 'cli_turn',
            content: [{ type: 'text', text: 'Saved.' }],
            details: {
              transcript: '▸ mcp__taskto__create_app',
              apps: [{ space: 2, app: 1 }, { space: 'x', app: 3 }, { space: 2, app: 4 }, null],
            },
          },
        ],
      },
    ],
  })
  expect(t.messages[0].tools[0].app).toEqual({ space: 2, app: 4 })
  const none = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'c', name: 'cli_turn', arguments: { cli: 'claude' } }],
          },
          { role: 'toolResult', toolCallId: 'c', toolName: 'cli_turn', content: [], details: { apps: 'nope' } },
        ],
      },
    ],
  })
  expect(none.messages[0].tools[0].app).toBeUndefined()
})

test('shows a note between the messages around it, in entry order, and never as a model message', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'What are the numbers?' }] },
      { id: 2, kind: 'taskto.note', data: { v: 1, author: 7, text: 'checked with finance' } },
      { id: 3, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'Fine.' }] }] },
      { id: 4, kind: 'taskto.note', data: { v: 1, author: 7, text: 'second' } },
    ],
  })
  expect(t.messages.map((m) => [m.role, m.text])).toEqual([
    ['user', 'What are the numbers?'],
    ['note', 'checked with finance'],
    ['assistant', 'Fine.'],
    ['note', 'second'],
  ])
  expect(t.messages[1]).toMatchObject({ key: '2', author: 7, tools: [] })
})

test('leaves out a note entry that has no text', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'taskto.note', data: { v: 1, author: 7, text: '   ' } },
      { id: 2, kind: 'taskto.note', data: { v: 1, author: 7 } },
      { id: 3, kind: 'taskto.note' },
      { id: 4, kind: 'other.note', data: { text: 'not ours' } },
    ],
  })
  expect(t.messages).toEqual([])
})

test('a note does not clear what the agent is waiting for', () => {
  const entries = [
    {
      id: 1,
      kind: 'pi.assistant',
      model: [
        {
          role: 'assistant',
          content: [
            { type: 'toolCall', id: 'h1', name: 'browser_help', arguments: { reason: 'captcha', message: 'Solve it' } },
          ],
        },
      ],
    },
    { id: 2, kind: 'taskto.note', data: { v: 1, author: 1, text: 'on it' } },
  ]
  expect(pendingHelp(transcript({ entries }).messages)).toEqual({ reason: 'captcha', message: 'Solve it' })
})

test('an entry that is not a note never becomes one, whatever its data holds', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'hi' }], data: { text: 'sneaky', author: 1 } },
    ],
  })
  expect(t.messages.map((m) => [m.role, m.text])).toEqual([['user', 'hi']])
})

test('keeps what each call that changed something changed, and nothing for readers or failed calls', () => {
  const t = transcript({ entries: turn })
  const used = t.messages.flatMap((m) => m.tools).map((u) => [u.name, u.changed])
  expect(used).toEqual([
    ['list_docs', undefined],
    ['write_doc', { kind: 'doc', space: 3, path: 'notes/a.md', change: 'created' }],
    ['create_card', { kind: 'card', space: 3, board: 4, card: 9, title: 'Call the bank', change: 'created' }],
    ['write_doc', undefined],
    ['run_app_action', { kind: 'record', space: 2, app: 5, record: 12, change: 'created' }],
  ])
  expect([...turnChanges(t.messages)]).toEqual([
    [
      '9.0',
      [
        { kind: 'doc', space: 3, path: 'notes/a.md', change: 'created' },
        { kind: 'card', space: 3, board: 4, card: 9, title: 'Call the bank', change: 'created' },
        { kind: 'record', space: 2, app: 5, record: 12, change: 'created' },
      ],
    ],
  ])
})

test('a result that arrives for a call of another name is not taken for a change', () => {
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'x', name: 'read_doc', arguments: { space_id: 3, path: 'a.md' } }],
          },
          {
            role: 'toolResult',
            toolCallId: 'x',
            toolName: 'write_doc',
            content: [{ type: 'text', text: '{"commit":"c"}' }],
          },
        ],
      },
    ],
  })
  expect(t.messages.flatMap((m) => m.tools).map((u) => u.changed)).toEqual([undefined])
})

function write(...rest: unknown[]): ConversationView {
  return {
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'w', name: 'write_doc', arguments: { space_id: 3, path: 'a.md' } }],
          },
          ...rest,
        ],
      },
    ],
  }
}

const saved = { content: [{ type: 'text', text: '{"commit":"c","doc":{"path":"a.md"}}' }] }

test('a failed call lists nothing, even when its text reads like a result', () => {
  const t = transcript(write({ role: 'toolResult', toolCallId: 'w', toolName: 'write_doc', isError: true, ...saved }))
  expect(t.messages.flatMap((m) => m.tools).map((u) => u.changed)).toEqual([undefined])
  const ok = transcript(write({ role: 'toolResult', toolCallId: 'w', toolName: 'write_doc', ...saved }))
  expect(ok.messages.flatMap((m) => m.tools).map((u) => u.changed)).toEqual([
    { kind: 'doc', space: 3, path: 'a.md', change: 'created' },
  ])
})

test('a CLI turn lists the taskto changes it kept, and ignores an entry that is not a change', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'write it' }] },
      {
        id: 2,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'c', name: 'cli_turn', arguments: { cli: 'claude' } }],
          },
          {
            role: 'toolResult',
            toolCallId: 'c',
            toolName: 'cli_turn',
            content: [{ type: 'text', text: 'Done' }],
            details: {
              changes: [
                { kind: 'doc', space: 3, path: 'notes/a.md', change: 'created' },
                { kind: 'file', space: 3, path: 'local.txt', change: 'edited' },
                { kind: 'card', space: 3, board: 4, card: 9, title: 'Call the bank', change: 'created' },
                { kind: 'board', space: 3, board: 4, title: 'Plans', change: 'edited' },
                { kind: 'doc', space: 0, path: 'x.md', change: 'created' },
                { kind: 'doc', change: 'created', space: 3 },
              ],
            },
          },
        ],
      },
    ],
  })
  expect([...turnChanges(t.messages)]).toEqual([
    [
      '2.0',
      [
        { kind: 'doc', space: 3, path: 'notes/a.md', change: 'created' },
        { kind: 'card', space: 3, board: 4, card: 9, title: 'Call the bank', change: 'created' },
        { kind: 'board', space: 3, board: 4, name: 'Plans', change: 'edited' },
      ],
    ],
  ])
  const bare = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'c', name: 'cli_turn', arguments: { cli: 'codex' } }],
          },
          {
            role: 'toolResult',
            toolCallId: 'c',
            toolName: 'cli_turn',
            content: [],
            details: { transcript: 'edited a.txt' },
          },
        ],
      },
    ],
  })
  expect([...turnChanges(bare.messages)]).toEqual([])
})

test('a result for a call the transcript has not seen is not given to another call', () => {
  const t = transcript(write({ role: 'toolResult', toolCallId: 'other', toolName: 'write_doc', ...saved }))
  expect(t.messages.flatMap((m) => m.tools).map((u) => u.changed)).toEqual([undefined])
})

test('a proposed note is named only by a successful propose_memory', () => {
  const call = (id: string, name: string) => ({ type: 'toolCall', id, name, arguments: {} })
  const result = (toolCallId: string, toolName: string, text: string, isError = false) => ({
    role: 'toolResult',
    toolCallId,
    toolName,
    content: [{ type: 'text', text }],
    isError,
  })
  const proposed = JSON.stringify({ proposal: 4, needs_confirmation: true })
  const calls = ['new', 'refused', 'odd', 'bad-id'].map((id) => call(id, 'propose_memory'))
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          { role: 'assistant', content: [...calls, call('other', 'read_doc')] },
          result('new', 'propose_memory', proposed),
          result('refused', 'propose_memory', proposed, true),
          result('odd', 'propose_memory', 'not JSON'),
          result('bad-id', 'propose_memory', JSON.stringify({ proposal: '4' })),
          result('other', 'read_doc', proposed),
        ],
      },
    ],
  })
  expect(t.messages[0].tools.map((tool) => tool.memory ?? null)).toEqual([{ id: 4 }, null, null, null, null])
})

test('a tool use names a routine only from a successful propose or update result', () => {
  const call = (id: string, name: string) => ({ type: 'toolCall', id, name, arguments: { routine_id: 9 } })
  const result = (toolCallId: string, toolName: string, text: string, isError = false) => ({
    role: 'toolResult',
    toolCallId,
    toolName,
    content: [{ type: 'text', text }],
    isError,
  })
  const proposed = JSON.stringify({ routine: { id: 4, title: 'Overdue' }, needs_confirmation: true })
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [
              call('new', 'propose_routine'),
              call('changed', 'update_routine'),
              call('refused', 'propose_routine'),
              call('odd', 'update_routine'),
              call('bad-id', 'propose_routine'),
              call('listed', 'list_routines'),
              call('paused', 'pause_routine'),
            ],
          },
          result('new', 'propose_routine', proposed),
          result('changed', 'update_routine', JSON.stringify({ routine: { id: 7 }, needs_confirmation: true })),
          result('refused', 'propose_routine', proposed, true),
          result('odd', 'update_routine', 'not JSON'),
          result('bad-id', 'propose_routine', JSON.stringify({ routine: { id: '4' } })),
          result('listed', 'list_routines', proposed),
          result('paused', 'pause_routine', proposed),
        ],
      },
    ],
  })
  expect(t.messages[0].tools.map((tool) => [tool.id, tool.routine ?? null])).toEqual([
    ['new', { id: 4 }],
    ['changed', { id: 7 }],
    ['refused', null],
    ['odd', null],
    ['bad-id', null],
    ['listed', null],
    ['paused', null],
  ])
})

const failedAttempt = (id: number, errorMessage = 'boom') => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage }],
})

const said = (id: number, text: string) => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [{ type: 'text', text }], stopReason: 'stop' }],
})

test('a tool whose result was an error is failed, one still waiting for its result is not', () => {
  const t = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [
              { type: 'toolCall', id: 'bad', name: 'search_docs', arguments: {} },
              { type: 'toolCall', id: 'good', name: 'search_docs', arguments: {} },
              { type: 'toolCall', id: 'waiting', name: 'search_docs', arguments: {} },
            ],
          },
          {
            role: 'toolResult',
            toolCallId: 'bad',
            toolName: 'search_docs',
            isError: true,
            content: [{ type: 'text', text: 'Validation failed' }],
          },
          { role: 'toolResult', toolCallId: 'good', toolName: 'search_docs', content: [{ type: 'text', text: 'ok' }] },
        ],
      },
    ],
  })
  expect(t.messages[0].tools.map((tool) => [tool.id, tool.failed, tool.reason])).toEqual([
    ['bad', true, 'Validation failed'],
    ['good', undefined, undefined],
    ['waiting', undefined, undefined],
  ])
})

test('failed attempts of one reply in a row are one message that counts them', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'taskto.input', model: [{ role: 'user', content: 'hi' }] },
      failedAttempt(2, '500: first'),
      failedAttempt(3, '500: second'),
      failedAttempt(4, '500: third'),
      failedAttempt(5, '500: fourth'),
    ],
  })
  const replies = t.messages.filter((m) => m.role === 'assistant')
  expect(replies).toHaveLength(1)
  expect(replies[0]).toMatchObject({
    key: '5.0',
    failed: true,
    failure: 'unavailable',
    tries: 4,
    detail: '500: fourth',
    earlier: ['500: first', '500: second', '500: third'],
  })
})

test('an attempt that succeeds after failures leaves no failure behind', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'taskto.input', model: [{ role: 'user', content: 'hi' }] },
      failedAttempt(2),
      failedAttempt(3),
      said(4, 'Here you go'),
    ],
  })
  expect(t.messages.map((m) => [m.role, m.text, m.failed])).toEqual([
    ['user', 'hi', undefined],
    ['assistant', 'Here you go', undefined],
  ])
})

test('failures are not joined across the person’s own message', () => {
  const t = transcript({
    entries: [
      { id: 1, kind: 'taskto.input', model: [{ role: 'user', content: 'hi' }] },
      failedAttempt(2),
      { id: 3, kind: 'taskto.input', model: [{ role: 'user', content: 'again' }] },
      failedAttempt(4),
    ],
  })
  expect(t.messages.filter((m) => m.failed).map((m) => m.tries)).toEqual([undefined, undefined])
})
