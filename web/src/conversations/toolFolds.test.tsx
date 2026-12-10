// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useLayoutEffect, useRef } from 'react'
import { afterEach, expect, test } from 'vitest'
import { ToolRuns, toolRuns } from './ToolLine'
import { CLI_TOOL, type ToolUse } from './transcript'

afterEach(cleanup)

const tool = (id: string, extra: Partial<ToolUse> = {}): ToolUse => ({ id, key: id, name: 'search_docs', ...extra })
const cli = (id: string, extra: Partial<ToolUse> = {}): ToolUse => tool(id, { name: CLI_TOOL, cli: 'codex', ...extra })

const show = (tools: ToolUse[], apps = new Set<ToolUse>()) =>
  render(<ToolRuns tools={tools} workspace={1} apps={apps} />)

test('one tool stays as the one line it was', () => {
  show([tool('a')])
  expect(document.querySelector('.ui-chat-fold')).toBeNull()
  expect(document.querySelectorAll('.ui-chat-tool')).toHaveLength(1)
})

test('several tools fold into one line that says how many', () => {
  show([tool('a'), tool('b')])
  const fold = document.querySelector('.ui-chat-fold') as HTMLDetailsElement
  expect(fold.querySelector('summary')?.textContent).toBe('Used 2 tools · Search the Library')
  expect(fold.open).toBe(false)
  expect(fold.querySelectorAll('.ui-chat-tool')).toHaveLength(2)
  fireEvent.click(screen.getByText('Used 2 tools · Search the Library'))
})

test('several CLI runs are commands', () => {
  show([cli('a'), cli('b'), cli('c')])
  expect(document.querySelector('.ui-chat-fold summary')?.textContent).toBe('Ran 3 commands · Codex worked')
})

test('folded commands from different coding agents show a combined count', () => {
  show([cli('a'), cli('b', { cli: 'claude' })])
  expect(document.querySelector('.ui-chat-fold summary')?.textContent).toBe('Ran 2 commands')
})

test('a tool that is running keeps its fold open, and it stays as the person leaves it once they touch it', () => {
  const { rerender } = show([tool('a'), tool('b', { running: true })])
  const fold = () => document.querySelector('.ui-chat-fold') as HTMLDetailsElement
  expect(fold().open).toBe(true)
  rerender(<ToolRuns tools={[tool('a'), tool('b')]} workspace={1} apps={new Set()} />)
  expect(fold().open).toBe(false)
})

test('an app, a routine and a request for help are never folded away', () => {
  const app = tool('c', { name: 'create_app', app: { space: 1, app: 2 } })
  const routine = tool('d', { name: 'propose_routine', routine: { id: 3 } })
  const help = tool('e', { name: 'browser_help', help: { reason: 'other', message: 'Sign in for me' } })
  const runs = toolRuns([tool('a'), tool('b'), app, tool('f'), routine, tool('g'), tool('h'), help])
  expect(runs.map((r) => (Array.isArray(r) ? r.map((t) => t.id) : r.id))).toEqual([
    ['a', 'b'],
    'c',
    'f',
    'd',
    ['g', 'h'],
    'e',
  ])
})

test('an app tool that has not saved yet is not folded either', () => {
  const runs = toolRuns([tool('a'), tool('b', { name: 'create_app', running: true }), tool('c')])
  expect(runs.map((r) => (Array.isArray(r) ? r.map((t) => t.id) : r.id))).toEqual(['a', 'b', 'c'])
})

test('a CLI run that built an app keeps the app in view', () => {
  const built = cli('b', { app: { space: 1, app: 2 } })
  const runs = toolRuns([cli('a'), built, cli('c')])
  expect(runs.map((r) => (Array.isArray(r) ? r.map((t) => t.id) : r.id))).toEqual(['a', 'b', 'c'])
})

function Probe({ tools, seen }: { tools: ToolUse[]; seen: boolean[] }) {
  const box = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const fold = box.current?.querySelector('details')
    if (fold) seen.push(fold.open)
  }, [seen])
  return (
    <div ref={box}>
      <ToolRuns tools={tools} workspace={1} apps={new Set()} />
    </div>
  )
}

function firstCommitOpen(tools: ToolUse[]) {
  const seen: boolean[] = []
  render(<Probe tools={tools} seen={seen} />)
  return seen
}

test('a fold with a running tool is open in its very first commit, before any effect runs', () => {
  expect(firstCommitOpen([tool('a'), tool('b', { running: true })])).toEqual([true])
  cleanup()
  expect(firstCommitOpen([tool('a'), tool('b')])).toEqual([false])
})
