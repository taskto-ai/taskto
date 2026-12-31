// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import type { ActivityDisplay } from '../api'
import { Message } from './Message'
import { shownTools } from './ToolLine'
import { type ChatMessage, CLI_TOOL, type ToolUse } from './transcript'

afterEach(cleanup)

const tool = (id: string, extra: Partial<ToolUse> = {}): ToolUse => ({ id, key: id, name: 'search_docs', ...extra })
const work = (running: boolean) => tool('w', { name: CLI_TOOL, cli: 'codex', running, output: '▸ shell ls\n' })
const reply = (extra: Partial<ChatMessage>): ChatMessage => ({
  key: 'm',
  role: 'assistant',
  text: '',
  tools: [],
  ...extra,
})
const view = (message: ChatMessage, activity?: ActivityDisplay) => (
  <Message message={message} workspace={1} apps={new Set()} activity={activity} />
)
const open = () => [...document.querySelectorAll('details')].map((d) => d.open)

test.each([
  [undefined, false],
  ['collapsed', false],
  ['while_working', true],
] as const)('one output and grouped tools follow the choice (%s)', (activity, opens) => {
  const single = render(view(reply({ pending: true, tools: [work(true)] }), activity))
  expect((document.querySelector('.ui-chat-tool-output') as HTMLDetailsElement).open).toBe(opens)
  single.unmount()
  render(view(reply({ pending: true, tools: [tool('a'), tool('b', { running: true })] }), activity))
  expect((document.querySelector('.ui-chat-fold') as HTMLDetailsElement).open).toBe(opens)
})

test('opening or closing by hand wins over the choice while the work goes on', () => {
  const tools = (n: number) => [tool('a'), tool('b', { running: true, input: { n } })]
  const { rerender } = render(view(reply({ pending: true, tools: tools(1) }), 'collapsed'))
  fireEvent.click(document.querySelector('.ui-chat-fold summary') as HTMLElement)
  rerender(view(reply({ pending: true, tools: tools(2) }), 'collapsed'))
  expect(open()[0]).toBe(true)
  cleanup()
  const closing = render(view(reply({ pending: true, tools: tools(1) }), 'while_working'))
  fireEvent.click(document.querySelector('.ui-chat-fold summary') as HTMLElement)
  closing.rerender(view(reply({ pending: true, tools: tools(2) }), 'while_working'))
  expect(open()[0]).toBe(false)
})

test('hidden activity leaves the answer and says that work goes on', () => {
  const { rerender } = render(view(reply({ pending: true, text: 'Let me look', tools: [work(true)] }), 'hidden'))
  expect(document.querySelector('.ui-chat-tool')).toBeNull()
  expect(screen.getByText('Let me look')).toBeTruthy()
  expect(screen.getByText('The agent is working…')).toBeTruthy()
  expect(document.querySelector('.ui-plane')).not.toBeNull()
  rerender(view(reply({ text: 'Done', tools: [work(false)] }), 'hidden'))
  expect(screen.getByText('Done')).toBeTruthy()
  expect(document.querySelector('.ui-plane')).toBeNull()
})

test('hidden activity leaves nothing of a step that only used tools', () => {
  render(view(reply({ tools: [tool('a'), tool('b')] }), 'hidden'))
  expect(document.querySelector('.ui-chat-msg')).toBeNull()
})

test('hidden activity still shows failures, apps, routine proposals, proposed notes and requests for help', () => {
  const failed = tool('f', { failed: true })
  const app = tool('p', { name: 'create_app', app: { space: 1, app: 2 } })
  const routine = tool('r', { name: 'propose_routine', routine: { id: 3 } })
  const note = tool('m', { name: 'propose_memory', memory: { id: 4 } })
  const help = tool('h', { name: 'browser_help', help: { reason: 'other', message: 'Sign in for me' } })
  const all = [tool('a'), failed, app, tool('b', { running: true }), routine, note, help]
  expect(shownTools(all, 'hidden')).toEqual([failed, app, routine, note, help])
  expect(shownTools(all, 'collapsed')).toEqual(all)
  expect(shownTools(all, 'while_working')).toEqual(all)
  render(view(reply({ tools: [tool('a'), failed] }), 'hidden'))
  expect(document.querySelectorAll('.ui-chat-tool')).toHaveLength(1)
  expect(document.querySelector('span.ui-chat-tool-failed')).toBeTruthy()
})

test('hidden activity still shows a stopped reply and an error', () => {
  render(view(reply({ stopped: true, tools: [tool('a')] }), 'hidden'))
  expect(document.querySelector('.ui-chat-stopped')).toBeTruthy()
  cleanup()
  render(view(reply({ error: 'It broke', tools: [tool('a')] }), 'hidden'))
  expect(document.querySelector('.ui-chat-msg')).toBeTruthy()
})

test('hidden activity still shows the files a turn changed', () => {
  render(
    <Message
      message={reply({ tools: [tool('a')] })}
      workspace={1}
      apps={new Set()}
      activity="hidden"
      changes={[{ space: 2, path: 'notes/plan.md', kind: 'doc', change: 'edited' }]}
    />,
  )
  expect(document.querySelector('.ui-chat-msg')?.textContent).toMatch(/plan/)
})
