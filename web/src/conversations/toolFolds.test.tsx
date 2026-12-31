// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useLayoutEffect, useRef } from 'react'
import { afterEach, expect, test } from 'vitest'
import { setPreferences } from '../i18n'
import { ToolRuns, toolRuns } from './ToolLine'
import { CLI_TOOL, type ToolUse } from './transcript'

afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const tool = (id: string, extra: Partial<ToolUse> = {}): ToolUse => ({ id, key: id, name: 'search_docs', ...extra })
const cli = (id: string, extra: Partial<ToolUse> = {}): ToolUse => tool(id, { name: CLI_TOOL, cli: 'codex', ...extra })

const show = (tools: ToolUse[], apps = new Set<ToolUse>()) =>
  render(<ToolRuns tools={tools} workspace={1} apps={apps} activity="while_working" />)

test('one tool stays as the one line it was', () => {
  show([tool('a')])
  expect(document.querySelector('.ui-chat-fold')).toBeNull()
  expect(document.querySelectorAll('.ui-chat-tool')).toHaveLength(1)
})

test('several tools fold into one line that says how many', () => {
  show([tool('a'), tool('b')])
  const fold = document.querySelector('.ui-chat-fold') as HTMLDetailsElement
  expect(fold.querySelector('summary')?.textContent).toBe('Used 2 tools, Search Files & Docs')
  expect(fold.open).toBe(false)
  expect(fold.querySelectorAll('.ui-chat-tool')).toHaveLength(2)
  fireEvent.click(screen.getByText('Used 2 tools'))
})

test('several CLI runs are commands', () => {
  show([cli('a'), cli('b'), cli('c')])
  expect(document.querySelector('.ui-chat-fold summary')?.textContent).toBe('Ran 3 commands, Codex worked')
})

test('folded commands from different coding agents show a combined count', () => {
  show([cli('a'), cli('b', { cli: 'claude' })])
  expect(document.querySelector('.ui-chat-fold summary')?.textContent).toBe('Ran 2 commands')
})

test('a tool that is running keeps its fold open, and it stays as the person leaves it once they touch it', () => {
  const { rerender } = show([tool('a'), tool('b', { running: true })])
  const fold = () => document.querySelector('.ui-chat-fold') as HTMLDetailsElement
  expect(fold().open).toBe(true)
  rerender(<ToolRuns tools={[tool('a'), tool('b')]} workspace={1} apps={new Set()} activity="while_working" />)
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
      <ToolRuns tools={tools} workspace={1} apps={new Set()} activity="while_working" />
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

test('work that should not open by itself starts folded while it runs, and opening it by hand wins', async () => {
  const tools = (running: boolean) => [cli('a', { running, output: '▸ Bash {"command":"ls"}\n' })]
  const runs = (running: boolean) => <ToolRuns tools={tools(running)} workspace={1} apps={new Set()} />
  const { rerender } = render(runs(true))
  const work = () => document.querySelector('.ui-chat-tool-output') as HTMLDetailsElement
  expect(work().open).toBe(false)
  fireEvent.click(screen.getByText('Codex is working'))
  expect(await screen.findByRole('region', { name: 'Steps: Codex is working' })).toBeTruthy()
  rerender(runs(false))
  expect(work().open).toBe(true)
})

test('grouped tools follow the same choice', () => {
  render(<ToolRuns tools={[tool('a'), tool('b', { running: true })]} workspace={1} apps={new Set()} />)
  expect((document.querySelector('.ui-chat-fold') as HTMLDetailsElement).open).toBe(false)
})

test('a long command folds to one line and keeps the whole command inside', () => {
  const command = `npm test -- ${'importer '.repeat(20)}`.trim()
  show([cli('a', { running: true, output: `▸ shell ${command}\n▸ shell ls\n` })])
  const folds = document.querySelectorAll('.ui-chat-step-fold')
  expect(folds).toHaveLength(1)
  expect((folds[0] as HTMLDetailsElement).open).toBe(false)
  expect(folds[0].querySelector('summary code')?.textContent).toBe(command)
  expect(folds[0].querySelector('pre')?.textContent).toBe(command)
})

test('what the output says of an approval or a problem is told as what it says', () => {
  const output = '? Codex asks to use shell: ls\n  ✓ allowed\n  ✗ shell: no such file\n'
  show([cli('a', { running: true, output })])
  const steps = document.querySelector('.ui-chat-steps') as HTMLElement
  expect(steps.textContent).toContain('The output says it was allowed')
  expect(steps.textContent).toContain('The output mentions a problem')
  expect(steps.querySelector('.ui-chat-tool-check, .ui-chat-tool-failed')).toBeNull()
})

const LOG = [
  '⚠ Codex needs you to sign in again.',
  '✓ Codex is signed in again: continuing.',
  '· Codex reached its usage limit: continuing on Claude Code (work)',
  '? Codex asks to use shell: echo allowed',
  '  ✗ not allowed (the user denied it)',
  'The user denied it, so I stop.',
  '',
].join('\n')

test.each([
  [
    'pt-BR',
    [
      'A saída diz que você precisa entrar de novo no Codex',
      'A saída diz que o acesso ao Codex voltou e o trabalho continua',
      'Codex atingiu o limite de uso. O trabalho continua com Claude Code (work).',
      'Pediu permissão',
      'A saída diz que não foi permitido',
      'Motivo informado: a pessoa não permitiu',
    ],
  ],
  [
    'en',
    [
      'The output says Codex needs you to sign in again',
      'The output says Codex is signed in again and goes on',
      'Codex reached its usage limit. The work goes on with Claude Code (work).',
      'Asked for permission',
      'The output says it wasn’t allowed',
      'Reason given: the user denied it',
    ],
  ],
])(
  'in %s the lines the product writes are translated, and the agent’s words, the command and the raw output are not',
  async (locale, said) => {
    await act(() => setPreferences({ user: locale }))
    show([cli('a', { running: true, output: LOG })])
    const steps = document.querySelector('.ui-chat-steps') as HTMLElement
    for (const text of said) expect(steps.textContent).toContain(text)
    expect(steps.textContent).toContain('echo allowed')
    expect(steps.textContent).toContain('The user denied it, so I stop.')
    if (locale !== 'en') expect(steps.textContent).not.toContain('sign in again')
    fireEvent.click(document.querySelector('.ui-chat-work > .ui-chat-tool-output > summary') as HTMLElement)
    await screen.findByRole('region', { name: /^(?:Output|Saída):/ }).catch(() => null)
    expect(document.querySelector('.ui-chat-output')?.textContent).toContain(LOG)
  },
)

test.each([
  ['pt-BR', "it did not continue on this workspace's account: your monthly spending limit is reached", 'limite mensal'],
  [
    'en',
    'não continuou na conta deste espaço de trabalho: o seu limite mensal de gastos foi atingido',
    'monthly spending limit',
  ],
])('in %s a notice stored in another language is read in the reader’s', async (locale, line, said) => {
  await act(() => setPreferences({ user: locale }))
  show([cli('a', { running: true, output: `· ${line}\n` })])
  expect(document.querySelector('.ui-chat-steps')?.textContent).toContain(said)
})

test.each(['2026-99-99 99:99', '2026-02-31 10:00'])(
  'a limit that ends on the impossible date %s is shown as it was written',
  (until) => {
    const line = `Codex reached its usage limit until ${until} UTC: continuing on Claude Code`
    show([cli('a', { running: true, output: `· ${line}\n` })])
    expect(document.querySelector('.ui-chat-steps')?.textContent).toBe(line)
  },
)

test.each([
  '▸ constructor x',
  '▸ __proto__ x',
  '▸ toString x',
  '▸ mcp__taskto__constructor {}',
  '▸ mcp__taskto____proto__ {}',
  '? Codex asks to use valueOf: x\n  ✗ not allowed (constructor)',
  '· retrying the request: {error} <b>x</b> $&',
  '· Codex ({to}) reached its usage limit: continuing on {from}',
])('%s in the output of a coding agent does not break the page', (output) => {
  show([cli('a', { running: true, output: `${output}\n` })])
  expect(document.querySelectorAll('.ui-chat-step').length).toBeGreaterThan(0)
})

test('commands read left to right whatever the page', () => {
  show([cli('a', { running: true, output: '▸ shell ls -la\n' })])
  expect(document.querySelector('.ui-chat-step-detail')?.getAttribute('dir')).toBe('ltr')
})

test('raw details of a CLI hide its input from anyone but the owner', async () => {
  const work = cli('a', { running: true, output: 'Hi\n', input: { model: 'secret-model' } })
  const { rerender } = show([work])
  fireEvent.click(screen.getByText('Show raw output'))
  const details = await screen.findByRole('region', { name: 'Details: Codex is working' })
  expect(details.textContent).not.toContain('secret-model')
  rerender(<ToolRuns tools={[work]} workspace={1} apps={new Set()} activity="while_working" showToolInput />)
  expect(details.textContent).toContain('secret-model')
})
