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
  expect(within(disclosure).getByText(input).textContent).toBe(input)
})
