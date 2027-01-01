// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Space } from '../api'
import { setPreferences } from '../i18n'
import { isOpen, toggle } from '../test/disclosure'
import { fakeFetch } from '../test/fakes'
import { ChatTranscript } from './ChatTranscript'
import { checkFiles, mergeFiles, type TurnFiles } from './cliFiles'
import { TurnFilesLine } from './TurnFiles'
import { transcript } from './transcript'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

beforeEach(() => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
})

const space = (id: number, kind: Space['kind'], name: string): Space => ({
  id,
  workspace_id: 1,
  kind,
  name,
  archived_at: null,
  access: 'write',
})

const spaces = new Map([
  [1, space(1, 'private', 'ana')],
  [4, space(4, 'shared', 'Plans')],
])

const files = (value: unknown): TurnFiles => {
  const summary = checkFiles(value)
  if (!summary) throw new Error('a summary was expected')
  return mergeFiles([summary])
}

const closedLine = (value: unknown, known: ReadonlyMap<number, Space> | null = spaces) =>
  render(<TurnFilesLine files={files(value)} workspace={1} spaces={known ?? undefined} />)

const line = (value: unknown, known?: ReadonlyMap<number, Space> | null) => {
  const view = closedLine(value, known)
  toggle(view.container)
  return view
}

const list = () => document.querySelector<HTMLElement>('.ui-chat-files')

const rows = () => screen.getAllByRole('listitem')

const href = (name: string) => screen.getByRole('link', { name }).getAttribute('href')

const docHref = (space: number, path: string) => `/w/1/knowledge/${encodeURIComponent(`${space}:${path}`)}`

test('the line counts what was saved and starts closed, and opening it lists each file', () => {
  closedLine({
    changes: [
      { space: 1, path: 'notes/a.md', outcome: 'saved' },
      { space: 4, path: 'plan.md', outcome: 'saved' },
      { space: 4, path: 'old.md', outcome: 'deleted' },
    ],
  })
  const details = list()
  expect(isOpen(details)).toBe(false)
  expect(screen.getByText('3 changes saved to your files')).toBeTruthy()
  fireEvent.click(screen.getByText('3 changes saved to your files'))
  expect(rows()).toHaveLength(3)
})

test('one change is said in the singular', () => {
  line({ changes: [{ space: 1, path: 'a.md', outcome: 'saved' }] })
  expect(screen.getByText('1 change saved to your files')).toBeTruthy()
})

test('a file links to its document in the private wiki or team space', () => {
  line({
    changes: [
      { space: 1, path: 'notes/a.md', outcome: 'saved' },
      { space: 4, path: 'Q3/plan.md', outcome: 'saved' },
    ],
  })
  expect(href('a.md')).toBe(docHref(1, 'notes/a.md'))
  expect(href('plan.md')).toBe(docHref(4, 'Q3/plan.md'))
  const [mine, shared] = rows()
  expect(mine.textContent).toContain('Files & Docs, notes')
  expect(shared.textContent).toContain('Plans, Q3')
})

test('a moved file links to where it is now and says where it came from', () => {
  line({ changes: [{ space: 4, path: 'a/old.md', outcome: 'moved', to: 'b/new.md' }] })
  expect(href('new.md')).toBe(docHref(4, 'b/new.md'))
  expect(screen.queryByRole('link', { name: 'old.md' })).toBeNull()
  expect(rows()[0].textContent).toContain('Moved from a/old.md.')
  expect(rows()[0].textContent).toContain('Moved')
})

test('a path ending in a slash is still named by its last part', () => {
  line({ changes: [{ space: 4, path: 'a/old.md', outcome: 'moved', to: 'b/folder/' }] })
  expect(screen.getByRole('link', { name: 'folder' })).toBeTruthy()
})

test('a numbered copy links to the copy and says the file changed meanwhile', () => {
  line({ changes: [{ space: 1, path: 'report.md', outcome: 'copied', to: 'report (2).md' }] })
  expect(href('report (2).md')).toBe(docHref(1, 'report (2).md'))
  expect(rows()[0].textContent).toContain('Saved beside')
  expect(rows()[0].textContent).toContain(
    'report.md changed while the agent worked, so the agent’s version was saved beside it.',
  )
})

test('a file saved under another name because its own was taken says so and links to the new name', () => {
  line({ changes: [{ space: 1, path: 'new.md', outcome: 'saved', to: 'new (2).md' }] })
  expect(href('new (2).md')).toBe(docHref(1, 'new (2).md'))
  expect(rows()[0].textContent).toContain(
    'new.md was taken while the agent worked, so it was saved under another name.',
  )
})

test('a deleted file has no link, and a kept one links to the file that stayed', () => {
  line({
    changes: [
      { space: 1, path: 'gone.md', outcome: 'deleted' },
      { space: 1, path: 'stays.md', outcome: 'kept' },
    ],
  })
  expect(screen.queryByRole('link', { name: 'gone.md' })).toBeNull()
  expect(rows()[0].textContent).toContain('Deleted')
  expect(href('stays.md')).toBe(docHref(1, 'stays.md'))
  expect(rows()[1].textContent).toContain('Not deleted: it changed while the agent worked.')
  expect(screen.getByText('1 change saved to your files, 1 change not saved')).toBeTruthy()
})

test('a file saved again after it was deleted meanwhile links and says why', () => {
  line({ changes: [{ space: 1, path: 'back.md', outcome: 'restored' }] })
  expect(href('back.md')).toBe(docHref(1, 'back.md'))
  expect(rows()[0].textContent).toContain(
    'It was deleted while the agent worked, so the agent’s version was saved again.',
  )
})

test.each([
  ['space_read_only', 'You can only read this space, so nothing was saved.'],
  ['outside_space', 'This file is not inside your personal space or one of your team spaces.'],
  ['agent_private', 'This file is private, so agents can’t change it.'],
  ['save_failed', 'The change could not be saved. The agent’s copy is kept and may be tried again later.'],
  ['upload_secret_found', 'The file looks like it holds a secret.'],
  ['quota_workspace', 'This workspace has used its storage.'],
  ['quota_user', 'Your personal space has used its storage.'],
  ['doc_changed', 'The file changed while the agent worked.'],
  ['doc_kept', 'This file was kept, because another change of this message could not be saved.'],
])('a refusal as %s says why, and has no link', (code, text) => {
  line({ changes: [{ space: 4, path: 'x/r.md', outcome: 'refused', code }] })
  expect(screen.getByText('1 change not saved')).toBeTruthy()
  expect(rows()[0].textContent).toContain(text)
  expect(rows()[0].textContent).toContain('Not saved')
  expect(screen.queryByRole('link')).toBeNull()
})

test('a version saved beside a file that was kept says why', () => {
  line({ changes: [{ space: 4, path: 'b.zip', outcome: 'copied', to: 'b (2).zip', code: 'doc_kept' }] })
  expect(rows()[0].textContent).toContain(
    'b.zip was kept, because another change of this message could not be saved. The agent’s version was saved beside it.',
  )
})

test('a file kept under another name says which', () => {
  line({ changes: [{ space: 4, path: 'x/a.zip', outcome: 'refused', to: 'x/a (2).zip', code: 'doc_kept' }] })
  expect(rows()[0].textContent).toContain(
    'This file was kept as x/a (2).zip, because another change of this message could not be saved.',
  )
})

test('a file left in no space is said with its reason while the list is closed', () => {
  closedLine({
    changes: [
      { space: 1, path: 'a.md', outcome: 'saved' },
      { space: 0, path: 'penguin.svg', outcome: 'refused', code: 'outside_space' },
    ],
    skipped: [{ path: 'film.mp4', reason: 'too_large' }],
  })
  const details = list()
  expect(isOpen(details)).toBe(false)
  expect(details?.textContent).toContain('1 change saved to your files, 2 changes not saved')
  const said = rows().filter((row) => !details?.contains(row))
  expect(said.map((row) => row.textContent)).toEqual([
    'penguin.svgThis file is not inside your personal space or one of your team spaces.Not saved',
    'film.mp4The file is too large.Not saved',
  ])
  expect(details?.textContent).not.toContain('penguin.svg')
  expect(screen.queryByRole('link', { name: 'penguin.svg' })).toBeNull()
})

test('at most three files that were not saved are outside the closed list, and the rest are in it', () => {
  closedLine({
    changes: Array.from({ length: 5 }, (_, i) => ({ space: 4, path: `${i}.md`, outcome: 'refused' })),
  })
  const details = list()
  toggle(details)
  expect(rows()).toHaveLength(5)
  expect(rows().filter((row) => !details?.contains(row))).toHaveLength(3)
})

test('a refusal with a code nobody here knows gets a general reason, and one without a code too', () => {
  line({
    changes: [
      { space: 4, path: 'a.md', outcome: 'refused', code: 'from_the_future' },
      { space: 4, path: 'b.md', outcome: 'refused' },
      { space: 4, path: 'c.md', outcome: 'refused', code: '__proto__' },
    ],
  })
  for (const row of rows()) expect(row.textContent).toContain('It could not be saved.')
})

test('a skipped file and a file left out say their reasons, each in its own words', () => {
  line({
    skipped: [
      { path: 'big.bin', reason: 'too_large' },
      { space: 4, path: 'x.lnk', reason: 'link' },
      { path: 'q', reason: 'brand_new' },
    ],
    left_out: [{ space: 4, path: 'old.zip', reason: 'over_total' }],
  })
  expect(screen.getByText('3 changes not saved, 1 file not sent to the agent')).toBeTruthy()
  const [leftOut, ...text] = rows().map((r) => r.textContent)
  expect(text[0]).toContain('The file is too large.')
  expect(text[1]).toContain('Links cannot be saved.')
  expect(text[2]).toContain('It could not be saved.')
  expect(leftOut).toContain('The files are too big together.')
  expect(leftOut).toContain('Not sent')
  expect(screen.queryByRole('link')).toBeNull()
})

test.each([
  ['shared', 'Your files were not sent: other people can read this conversation.'],
  ['disabled', 'Your files were not used: your account is disabled.'],
  ['computer', 'Your files are not available when the agent runs on one of your computers.'],
  ['failed', 'Your files could not be prepared or saved for this message.'],
  [
    'collect_failed',
    'Changes from an earlier reply could not be saved yet. The agent will try again before your next reply.',
  ],
  ['unsaved', 'Changes from an earlier reply could not be saved, and the agent’s copy was removed.'],
  ['from_the_future', 'Your files were not used for this message.'],
])('a turn with no files because of %s says why', (unavailable, text) => {
  line({ unavailable })
  expect(screen.getByText('Your files in this reply')).toBeTruthy()
  expect(screen.getByText(text)).toBeTruthy()
  expect(screen.queryAllByRole('listitem').map((r) => r.textContent)).toEqual([text])
})

test('what did not fit is counted after the list', () => {
  line({ changes: [{ space: 1, path: 'a.md', outcome: 'saved' }], more: 5 })
  expect(screen.getByText('And 5 more changes')).toBeTruthy()
})

test('a space the person no longer sees is a general name, and before the spaces load none is shown', () => {
  const { unmount } = line({ changes: [{ space: 9, path: 'a.md', outcome: 'saved' }] })
  expect(rows()[0].textContent).toContain('A space')
  unmount()
  line({ changes: [{ space: 9, path: 'dir/a.md', outcome: 'saved' }] }, null)
  expect(rows()[0].textContent).not.toContain('A space')
  expect(rows()[0].textContent).toContain('dir')
})

test.each([
  ['an empty summary', { files: [{}] }],
  ['the summary left out for a reader of a shared chat', { apps: [] }],
  ['nothing left of the details', {}],
])('an answer with %s shows no line of files', (_, details) => {
  const { container } = render(transcriptView(cliTurn(details)))
  expect(screen.getByText('tidy my notes')).toBeTruthy()
  expect(container.querySelector('.ui-chat-changes')).toBeNull()
  expect(container.querySelector('.ui-chat-files')).toBeNull()
})

const cliTurn = (details: unknown) =>
  transcript({
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'tidy my notes' }] },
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
            content: [{ type: 'text', text: 'Done.' }],
            details,
          },
        ],
      },
    ],
  }).messages

const transcriptView = (messages: ReturnType<typeof cliTurn>) => (
  <ChatTranscript
    workspace={1}
    messages={messages}
    people={[]}
    started
    running={false}
    truncated={false}
    apps={new Set()}
    onLoadEarlier={() => {}}
    loadingEarlier={false}
    earlierError={null}
    base="/api/workspaces/1/conversations/7"
    onSent={() => {}}
  />
)

test('in the conversation, the line is under the turn’s answer, with the spaces’ names from the workspace', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [...spaces.values()] } },
  })
  render(
    transcriptView(
      cliTurn({
        files: [
          { changes: [{ space: 1, path: 'notes/a.md', outcome: 'saved' }] },
          { changes: [{ space: 4, path: 'plan.md', outcome: 'saved' }] },
        ],
      }),
    ),
  )
  fireEvent.click(screen.getByText('2 changes saved to your files'))
  await waitFor(() => expect(document.body.textContent).toContain('Plans'))
  expect(document.body.textContent).toContain('Files & Docs, notes')
  expect(calls.filter((c) => c.path === '/api/workspaces/1/spaces')).toHaveLength(1)
  expect(href('plan.md')).toBe(docHref(4, 'plan.md'))
})

test('a conversation with no files asks for no spaces', async () => {
  const calls = fakeFetch({})
  render(transcriptView(cliTurn({ transcript: 'x' })))
  await act(async () => {})
  expect(calls).toHaveLength(0)
  expect(document.querySelector('.ui-chat-changes')).toBeNull()
})

test('in Portuguese the line and its reasons are translated, the plural too', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    line({
      changes: [
        { space: 1, path: 'a.md', outcome: 'saved' },
        { space: 4, path: 'b.md', outcome: 'refused', code: 'space_read_only' },
        { space: 4, path: 'c.md', outcome: 'refused', code: 'from_the_future' },
      ],
    })
    expect(screen.getByText('1 alteração salva nos seus arquivos e 2 alterações não salvas')).toBeTruthy()
    const text = rows().map((r) => r.textContent)
    expect(text[0]).toContain('Arquivos e documentos')
    expect(text[1]).toContain('Você só pode ler este espaço, então nada foi salvo.')
    expect(text[2]).toContain('Não foi possível salvar.')
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

const aws = { kind: 'aws_access_key', line: 4 }

test('a saved file that may hold a secret says its line and kind while the list is closed, and still links', () => {
  closedLine({
    changes: [
      { space: 1, path: 'clean.md', outcome: 'saved' },
      {
        space: 1,
        path: 'keys.py',
        outcome: 'saved',
        secret_findings: [
          { ...aws, match: 'matched-text' },
          { kind: 'npm_token', line: 9 },
        ],
      },
    ],
  })
  const details = list()
  expect(isOpen(details)).toBe(false)
  expect(screen.getByText('2 changes saved to your files, 1 saved file may hold a secret')).toBeTruthy()
  const said = rows().filter((row) => !details?.contains(row))
  expect(said).toHaveLength(1)
  expect(said[0].textContent).toContain(
    'keys.py was saved, but line 4 looks like an AWS access key. Consider removing it and rotating it.',
  )
  expect(said[0].textContent).toContain('Line 9 also looks like an npm token.')
  expect(said[0].textContent).toMatch(/Saved$/)
  expect(href('keys.py')).toBe(docHref(1, 'keys.py'))
  expect(document.body.innerHTML).not.toContain('matched-text')
})

test('a warned file is outside the closed list however many files were not saved', () => {
  closedLine({
    changes: [
      ...Array.from({ length: 5 }, (_, i) => ({ space: 4, path: `${i}.md`, outcome: 'refused' })),
      { space: 1, path: 'keys.py', outcome: 'saved', secret_findings: [aws] },
    ],
  })
  expect(list()?.contains(screen.getByText(/keys.py was saved/))).toBe(false)
})

test('three warned files are outside the closed list, the rest are in it, and the title counts them all', () => {
  closedLine({
    changes: Array.from({ length: 5 }, (_, i) => ({
      space: 1,
      path: `${i}.py`,
      outcome: 'saved',
      secret_findings: [aws],
    })),
  })
  const details = list()
  expect(screen.getByText('5 changes saved to your files, 5 saved files may hold a secret')).toBeTruthy()
  toggle(details)
  expect(rows()).toHaveLength(5)
  expect(rows().filter((row) => !details?.contains(row))).toHaveLength(3)
  expect(screen.getAllByText(/was saved, but line 4/)).toHaveLength(5)
})

test('a file refused for a secret says its line and kind', () => {
  line({
    changes: [{ space: 4, path: 'x/r.md', outcome: 'refused', code: 'upload_secret_found', secret_findings: [aws] }],
  })
  expect(screen.getByText('1 change not saved')).toBeTruthy()
  expect(rows()[0].textContent).toContain('r.md wasn’t saved: line 4 looks like an AWS access key.')
})

test('a kind nobody here knows is a secret, and findings that are not well formed leave the file alone', () => {
  line({
    changes: [
      { space: 1, path: 'a.md', outcome: 'saved', secret_findings: [{ kind: 'from_the_future', line: 2 }] },
      { space: 1, path: 'b.md', outcome: 'saved', secret_findings: [{ kind: 'constructor', line: 3 }] },
      { space: 1, path: 'c.md', outcome: 'saved', secret_findings: [{ kind: 'npm_token', line: '1' }, null, 7] },
      { space: 1, path: 'd.md', outcome: 'saved', secret_findings: { kind: 'npm_token' } },
      { space: 1, path: 'e.md', outcome: 'deleted', secret_findings: [aws] },
    ],
  })
  const text = document.body.textContent
  expect(text).toContain('a.md was saved, but line 2 looks like a secret.')
  expect(text).toContain('b.md was saved, but line 3 looks like a secret.')
  expect(text).not.toContain('from_the_future')
  for (const name of ['c.md', 'd.md', 'e.md']) expect(text).not.toContain(`${name} was saved, but`)
  expect(rows()).toHaveLength(5)
})

test('a file with as many findings as are kept says there may be more', () => {
  const found = Array.from({ length: 9 }, (_, i) => ({ ...aws, line: i + 1 }))
  line({ changes: [{ space: 1, path: 'a.md', outcome: 'saved', secret_findings: found }] })
  expect(rows()[0].textContent).toContain('Line 5 also')
  expect(rows()[0].textContent).not.toContain('Line 6 also')
  expect(rows()[0].textContent).toContain('Other lines may hold secrets too.')
})

test('in Portuguese the warning and the refusal name the line and kind', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    line({
      changes: [
        { space: 1, path: 'a.md', outcome: 'saved', secret_findings: [aws] },
        { space: 1, path: 'b.md', outcome: 'refused', code: 'upload_secret_found', secret_findings: [aws] },
      ],
    })
    expect(document.body.textContent).toContain('1 arquivo salvo pode conter um segredo')
    expect(document.body.textContent).toContain(
      'a.md foi salvo, mas a linha 4 parece conter uma chave de acesso da AWS.',
    )
    expect(document.body.textContent).toContain(
      'b.md não foi salvo: a linha 4 parece conter uma chave de acesso da AWS.',
    )
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})
