// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { CliQuestions, type useCliQuestions } from './CliPermissions'

afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

test.each([
  ['en', 'Bash', 'echo hello', 'Claude Code wants to run a command.', 'Details', 'Tool: Bash'],
  [
    'en',
    'Edit',
    '{"file_path":"note.txt","new_string":"hello"}',
    'Claude Code wants to change a file.',
    'Details',
    'Tool: Edit',
  ],
  ['en', 'OtherTool', '{"value":"hello"}', 'Claude Code wants to use a tool.', 'Details', 'Tool: OtherTool'],
  ['pt-BR', 'Bash', 'echo hello', 'Claude Code quer executar um comando.', 'Detalhes', 'Ferramenta: Bash'],
  [
    'pt-BR',
    'Edit',
    '{"file_path":"note.txt","new_string":"hello"}',
    'Claude Code quer alterar um arquivo.',
    'Detalhes',
    'Ferramenta: Edit',
  ],
  [
    'pt-BR',
    'OtherTool',
    '{"value":"hello"}',
    'Claude Code quer usar uma ferramenta.',
    'Detalhes',
    'Ferramenta: OtherTool',
  ],
])('%s describes %s and retains its input', async (locale, tool, input, lead, details, toolLabel) => {
  await act(() => setPreferences({ user: locale }))
  const questions = { data: { requests: [{ id: 'q1', tool, input }] }, reload: vi.fn() } as unknown as ReturnType<
    typeof useCliQuestions
  >
  render(<CliQuestions url="/test" cli="claude" questions={questions} />)
  const region = screen.getByRole('region')
  expect(within(region).getByText(lead)).toBeTruthy()
  const disclosure = within(region).getByText(details).closest('details')
  if (!disclosure) throw new Error('Missing disclosure')
  expect(disclosure.open).toBe(false)
  fireEvent.click(within(region).getByText(details))
  expect(disclosure.open).toBe(true)
  expect(within(disclosure).getByText(toolLabel)).toBeTruthy()
  const shown = within(region).getByText(input)
  expect(shown.textContent).toBe(input)
  expect(disclosure.contains(shown)).toBe(tool !== 'Bash')
})

function renderQuestion(request: Record<string, unknown>) {
  const questions = { data: { requests: [{ id: 'q1', ...request }] }, reload: vi.fn() } as unknown as ReturnType<
    typeof useCliQuestions
  >
  render(<CliQuestions url="/test" cli="opencode" questions={questions} />)
  return screen.getByRole('region')
}

test('an OpenCode command request shows the command before the buttons', () => {
  const region = renderQuestion({ tool: 'Run a tool', kind: 'command', input: 'pwd' })
  expect(within(region).getByText('OpenCode wants to run a command.')).toBeTruthy()
  const command = within(region).getByText('pwd')
  expect(command.closest('details')).toBeNull()
  const allow = within(region).getByRole('button', { name: 'Allow this request' })
  expect(command.compareDocumentPosition(allow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

test('the kind decides the prompt over the tool name', () => {
  const region = renderQuestion({ tool: 'Bash', kind: 'web', input: 'https://example.com' })
  expect(within(region).getByText('OpenCode wants to open a web page.')).toBeTruthy()
  expect(within(region).getByText('https://example.com').closest('details')).not.toBeNull()
})

test('a request with no kind falls back to the tool name', () => {
  const region = renderQuestion({ tool: 'Read', input: 'a.txt' })
  expect(within(region).getByText('OpenCode wants to read a file.')).toBeTruthy()
})

test('one line of help comes before the buttons, and the rest of it is in Details', () => {
  const region = renderQuestion({ tool: 'Bash', kind: 'command', input: 'ls' })
  const explanation = within(region).getByText('Allow permits it once; Deny refuses it.')
  const allow = within(region).getByRole('button', { name: 'Allow this request' })
  expect(explanation.compareDocumentPosition(allow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(explanation.closest('details')).toBeNull()
  const setting = within(region).getByText("The conversation's permission setting is separate.")
  expect(setting.closest('details')).not.toBeNull()
})

test('Allow is the one primary button and Deny the quiet one', () => {
  const region = renderQuestion({ tool: 'Bash', kind: 'command', input: 'ls' })
  const primary = within(region)
    .getAllByRole('button')
    .filter((b) => b.classList.contains('ui-button-primary'))
  expect(primary.map((b) => b.textContent)).toEqual(['Allow this request'])
  expect(within(region).getByRole('button', { name: 'Deny' }).classList.contains('ui-button-secondary')).toBe(true)
})

test('the buttons sit after the command and Details, in a row of their own', () => {
  const region = renderQuestion({ tool: 'Bash', kind: 'command', input: 'ls' })
  const row = within(region).getByRole('button', { name: 'Allow this request' }).parentElement
  expect(row?.className).toBe('ui-chat-question-actions')
  const details = within(region).getByText('Details').closest('details')
  if (!details) throw new Error('Missing disclosure')
  expect(details.compareDocumentPosition(row as Element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})
