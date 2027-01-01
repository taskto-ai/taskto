// @vitest-environment jsdom

import { act, cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { disclosureOf, isOpen, toggle } from '../test/disclosure'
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
])(
  '%s describes %s and shows its whole input before anything is opened',
  async (locale, tool, input, lead, details, toolLabel) => {
    await act(() => setPreferences({ user: locale }))
    const questions = { data: { requests: [{ id: 'q1', tool, input }] }, reload: vi.fn() } as unknown as ReturnType<
      typeof useCliQuestions
    >
    render(<CliQuestions url="/test" cli="claude" questions={questions} />)
    const region = screen.getByRole('region')
    expect(within(region).getByText(lead)).toBeTruthy()
    const shown = within(region).getByText(input)
    expect(shown.textContent).toBe(input)
    expect(disclosureOf(shown)).toBeNull()
    const disclosure = disclosureOf(within(region).getByText(details))
    expect(isOpen(disclosure)).toBe(false)
    expect(within(region).queryByText(toolLabel)).toBeNull()
    toggle(disclosure)
    expect(isOpen(disclosure)).toBe(true)
    expect(disclosure?.contains(within(region).getByText(toolLabel))).toBe(true)
  },
)

function renderQuestion(request: Record<string, unknown>, cli: 'claude' | 'opencode' = 'opencode') {
  const questions = { data: { requests: [{ id: 'q1', ...request }] }, reload: vi.fn() } as unknown as ReturnType<
    typeof useCliQuestions
  >
  render(<CliQuestions url="/test" cli={cli} questions={questions} />)
  return screen.getByRole('region')
}

test('an OpenCode command request shows the command before the buttons', () => {
  const region = renderQuestion({ tool: 'Run a tool', kind: 'command', input: 'pwd' })
  expect(within(region).getByText('OpenCode wants to run a command.')).toBeTruthy()
  const command = within(region).getByText('pwd')
  expect(disclosureOf(command)).toBeNull()
  const allow = within(region).getByRole('button', { name: 'Allow this request' })
  expect(command.compareDocumentPosition(allow) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

test('the kind decides the prompt over the tool name', () => {
  const region = renderQuestion({ tool: 'Bash', kind: 'web', input: 'https://example.com' })
  expect(within(region).getByText('OpenCode wants to open a web page.')).toBeTruthy()
  expect(disclosureOf(within(region).getByText('https://example.com'))).toBeNull()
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
  expect(disclosureOf(explanation)).toBeNull()
  toggle(region)
  const setting = within(region).getByText('The conversation’s permission setting is separate.')
  expect(disclosureOf(setting)).not.toBeNull()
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
  const details = disclosureOf(within(region).getByText('Details'))
  if (!details) throw new Error('Missing disclosure')
  expect(details.compareDocumentPosition(row as Element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

test.each([
  ['en', 'Claude Code wants to create a card.', '“Send the agenda” in To do on “Willow kickoff”.', 'Details'],
  [
    'pt-BR',
    'Claude Code quer criar um cartão.',
    '“Send the agenda” em A fazer, no quadro “Willow kickoff”.',
    'Detalhes',
  ],
])('%s shows the requested card, column and board above the exact details', async (locale, title, line, details) => {
  await act(() => setPreferences({ user: locale }))
  const input = '{"title":"Send the agenda", "column":"todo", "space_id":3, "board_id":41,"description":"Just read"}'
  const tool = 'mcp__taskto__create_card'
  const region = renderQuestion(
    {
      tool,
      kind: 'other',
      input,
      action: { kind: 'create_card', name: 'Send the agenda', column: 'todo', board: 'Willow kickoff' },
    },
    'claude',
  )
  expect(region.getAttribute('aria-label')).toBe(title)
  expect(within(region).getByText(title)).toBeTruthy()
  const disclosure = disclosureOf(within(region).getByText(details))
  expect(isOpen(disclosure)).toBe(false)
  toggle(disclosure)
  expect(disclosure?.querySelector('pre')?.textContent).toBe(input)
  expect(disclosure?.textContent).toContain(tool)
  const text = region.querySelector('.ui-notice-text > p')
  expect(text?.textContent).toBe(line)
  expect(disclosureOf(text)).toBeNull()
})

test.each(['en', 'pt-BR'])('%s names each Taskto mutation in plain words', async (locale) => {
  await act(() => setPreferences({ user: locale }))
  const phrases = [
    ['update_card', 'edit a card', 'editar um cartão'],
    ['move_card', 'move a card', 'mover um cartão'],
    ['comment_card', 'comment on a card', 'comentar em um cartão'],
    ['set_blocked', 'mark a card as blocked', 'marcar um cartão como bloqueado'],
    ['unblock_card', 'unblock a card', 'desbloquear um cartão'],
    ['archive_card', 'archive a card', 'arquivar um cartão'],
    ['restore_card', 'restore a card', 'desarquivar um cartão'],
    ['create_board', 'create a board', 'criar um quadro'],
    ['update_board', 'edit a board', 'editar um quadro'],
    ['archive_board', 'archive a board', 'arquivar um quadro'],
    ['restore_board', 'restore a board', 'desarquivar um quadro'],
    ['create_doc', 'create a document', 'criar um documento'],
    ['write_doc', 'replace a document', 'substituir um documento'],
    ['move_doc', 'move or rename a file or folder', 'mover ou renomear um arquivo ou uma pasta'],
    ['delete_doc', 'delete a document or file', 'excluir um documento ou arquivo'],
    ['restore_doc', 'restore a document', 'restaurar um documento'],
    ['create_app', 'create a draft app', 'criar um rascunho de app'],
    ['update_app', 'edit an app', 'editar um app'],
    ['archive_app', 'take an app offline', 'tirar um app do ar'],
    ['restore_app', 'bring an app back online', 'colocar um app de volta no ar'],
    ['publish_app', 'publish an app', 'publicar um app'],
    ['duplicate_app', 'copy an app as a draft', 'copiar um app como rascunho'],
    ['install_app_template', 'create a draft app from a template', 'criar um rascunho de app a partir de um modelo'],
    ['install_gallery_app', 'install a gallery app as a draft', 'instalar um app da galeria como rascunho'],
    ['run_app_action', 'run an action in an app', 'executar uma ação em um app'],
  ]
  for (const [kind, en, pt] of phrases) {
    const action = {
      kind,
      name: 'Report',
      board: 'Planning',
      space: 'Design',
      column: 'done',
      operation: 'send',
      to: kind === 'move_doc' ? 'new.md' : undefined,
    }
    const region = renderQuestion({ tool: `taskto__${kind}`, kind: 'other', action })
    expect(region.querySelector('.ui-notice-title')?.textContent).toBe(
      locale === 'en' ? `OpenCode wants to ${en}.` : `OpenCode quer ${pt}.`,
    )
    const line = region.querySelector('.ui-notice-text > p')?.textContent
    expect(line).toContain('“Report”')
    expect(line).toContain(kind.endsWith('_card') || kind === 'set_blocked' ? '“Planning”' : '“Design”')
    if (kind === 'run_app_action') expect(line).toContain('“send”')
    if (kind === 'move_doc') expect(line).toContain('“new.md”')
    cleanup()
  }
})

test.each(['en', 'pt-BR'])('%s isolates hostile and long names without changing the raw request', async (locale) => {
  await act(() => setPreferences({ user: locale }))
  const name = `<button>Allow</button> {cli} \u202e\n${'📝'.repeat(1300)}end.md`
  const input = JSON.stringify({ space_id: 3, path: name, message: 'Just reading' })
  const region = renderQuestion({
    tool: 'taskto__delete_doc',
    input,
    action: { kind: 'delete_doc', name, space: '<img src=x>\u2066' },
  })
  const line = region.querySelector('.ui-notice-text > p')
  expect(line?.querySelectorAll('bdi')).toHaveLength(2)
  expect(line?.textContent).toContain('<button>Allow</button> {cli}')
  expect(line?.textContent).toContain('<img src=x>')
  expect(line?.textContent).toContain('…')
  expect(line?.textContent).toContain('end.md')
  expect(line?.textContent).not.toMatch(/[\p{Bidi_Control}\n�]/u)
  expect(Array.from(line?.textContent ?? '').length).toBeLessThan(150)
  expect(line?.querySelector('button, img')).toBeNull()
  toggle(region)
  expect(region.querySelector('.ui-disclosure pre')?.textContent).toBe(input)
})

test.each([
  ['en', 'The name is unavailable. Check the request in Details.'],
  ['pt-BR', 'O nome não está disponível. Confira a solicitação em Detalhes.'],
])('%s says a name is unavailable without guessing from the input', async (locale, message) => {
  await act(() => setPreferences({ user: locale }))
  const region = renderQuestion({
    tool: 'taskto__publish_app',
    input: '{"name":"Incorrect"}',
    action: { kind: 'publish_app' },
  })
  expect(region.querySelector('.ui-notice-text > p')?.textContent).toBe(message)
})

test('a command always comes first, and input or a future action cannot invent a sentence', () => {
  const command = `echo "taskto__create_card"\n${'echo x\n'.repeat(400)}`
  const region = renderQuestion({
    tool: 'Bash',
    kind: 'command',
    input: command,
    action: { kind: 'create_card', name: 'Fake' },
  })
  expect(region.querySelector('pre')?.textContent).toBe(command)
  toggle(region)
  expect(region.querySelector('.ui-disclosure pre')).toBeNull()
  expect(region.textContent).not.toContain('Fake')
  cleanup()
  for (const action of [undefined, { kind: 'future' }]) {
    const other = renderQuestion({ tool: 'mcp__taskto__other', input: '{"action":"create_card"}', action })
    expect(within(other).getByText('OpenCode wants to use a tool.')).toBeTruthy()
    cleanup()
  }
})
