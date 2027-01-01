// @vitest-environment jsdom

import { act, cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { disclosureButton, toggle } from '../test/disclosure'
import { fakeFetch } from '../test/fakes'
import { ChatTranscript } from './ChatTranscript'
import { ToolRuns } from './ToolLine'
import { type ConversationView, type ToolUse, transcript } from './transcript'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const tool = (id: string, extra: Partial<ToolUse> = {}): ToolUse => ({ id, key: id, name: 'search_docs', ...extra })

const lines = () => [...document.querySelectorAll('.ui-chat-tool')] as HTMLElement[]

test('a tool that is running shows a spinner, and says it runs', () => {
  render(<ToolRuns tools={[tool('a', { running: true })]} workspace={1} apps={new Set()} />)
  const [line] = lines()
  expect(line.dataset.state).toBe('running')
  expect(line.querySelector('.ui-spinner')).not.toBeNull()
  expect(within(line).getByText('running')).toBeTruthy()
})

test('a tool that worked shows what kind of step it was and no state', () => {
  render(<ToolRuns tools={[tool('a')]} workspace={1} apps={new Set()} />)
  const [line] = lines()
  expect(line.dataset.state).toBe('done')
  expect(line.querySelector('.ui-disclosure-icon svg')).not.toBeNull()
  expect(line.querySelector('.ui-chat-tool-state')).toBeNull()
  expect(line.querySelector('.ui-spinner')).toBeNull()
})

test('a tool that failed shows the mark and the word and the reason in its details', () => {
  render(
    <ToolRuns
      tools={[tool('a', { failed: true, reason: 'Validation failed for tool' })]}
      workspace={1}
      apps={new Set()}
      showToolInput
    />,
  )
  const [line] = lines()
  expect(line.dataset.state).toBe('failed')
  expect(line.querySelector('.ui-chat-tool-mark svg')).not.toBeNull()
  expect(disclosureButton(line).textContent).toContain('Search Files & Docs')
  expect(disclosureButton(line).textContent).toContain('didn’t work')
  expect(line.textContent).not.toContain('Validation failed for tool')
  toggle(line)
  expect(line.textContent).toContain('Validation failed for tool')
})

test('a tool that failed while its result is not known to be an error stays unmarked', () => {
  render(<ToolRuns tools={[tool('a', { running: true, failed: true })]} workspace={1} apps={new Set()} />)
  expect(screen.queryByText('didn’t work')).toBeNull()
})

test('a fold says how many of its tools failed', () => {
  render(
    <ToolRuns
      tools={[tool('a'), tool('b', { failed: true }), tool('c', { failed: true })]}
      workspace={1}
      apps={new Set()}
    />,
  )
  expect(disclosureButton(document).textContent).toContain('2 didn’t work')
})

test('a fold with no failed tool says nothing about failures', () => {
  render(<ToolRuns tools={[tool('a'), tool('b')]} workspace={1} apps={new Set()} />)
  expect(disclosureButton(document).textContent).not.toContain('didn’t work')
})

const attempt = (id: number, errorMessage: string) => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage }],
})

const asked = { id: 1, kind: 'taskto.input', model: [{ role: 'user', content: 'hi' }] }

function show(view: ConversationView, running = false, owner = true) {
  fakeFetch({})
  const t = transcript(view)
  return render(
    <ChatTranscript
      workspace={1}
      messages={t.messages}
      people={[]}
      started
      running={running}
      truncated={false}
      apps={new Set()}
      onLoadEarlier={() => {}}
      loadingEarlier={false}
      earlierError={null}
      turns={t.turns}
      base="/api/workspaces/1/conversations/7"
      canRetry
      onSent={() => {}}
      showProviderText={owner}
    />,
  )
}

const four = {
  entries: [
    asked,
    attempt(2, '500: {"message":"upstream exploded"}'),
    attempt(3, '500: {"message":"upstream exploded"}'),
    attempt(4, '500: {"message":"upstream exploded"}'),
    attempt(5, '500: {"message":"upstream exploded"}'),
  ],
}

test('four failed attempts in a row are one notice with the count', () => {
  show(four)
  expect(screen.getAllByRole('alert')).toHaveLength(1)
  const notice = screen.getByRole('alert')
  expect(notice.textContent).toContain('The model’s service isn’t answering right now. Try again in a minute')
  expect(notice.textContent).toContain('Tried 4 times.')
  expect(screen.getAllByText(/The model said:/)).toHaveLength(4)
  expect(notice.querySelector('details')).not.toBeNull()
})

test('the provider text of the attempts is only for those who may see it', () => {
  show(four, false, false)
  expect(screen.getAllByRole('alert')).toHaveLength(1)
  expect(screen.queryByText(/The model said:/)).toBeNull()
  expect(screen.getByRole('alert').textContent).toContain('Tried 4 times.')
})

test('a single failed attempt is the notice it always was, with no count', () => {
  show({ entries: [asked, attempt(2, '429 too many requests')] })
  const notice = screen.getByRole('alert')
  expect(notice.textContent).toContain('This model’s usage limit was reached.')
  expect(notice.textContent).not.toContain('Tried')
})

test('while the agent is still trying, the notice says so instead of telling the person to wait', () => {
  show(four, true)
  expect(screen.queryByRole('alert')).toBeNull()
  const notice = screen.getByText('Trying again…').closest('.ui-notice') as HTMLElement
  expect(notice.getAttribute('role')).toBe('status')
  expect(notice.textContent).toContain('The model’s service isn’t answering right now.')
  expect(notice.textContent).not.toContain('Try again in a minute')
  expect(notice.textContent).toContain('Tried 4 times.')
  expect(screen.queryByText('The agent is working…')).toBeNull()
})

test('an attempt that succeeds after two failures shows no failure at all', () => {
  show({
    entries: [
      asked,
      attempt(2, '500: boom'),
      attempt(3, '500: boom'),
      { id: 4, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'Here you go' }] }] },
    ],
  })
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByText(/Tried/)).toBeNull()
  expect(screen.getByText('Here you go')).toBeTruthy()
})

test.each([
  ['too long', 'maximum context length', 'The conversation is too long for this model.'],
  ['a limit', '429', 'This model’s usage limit was reached.'],
  ['a sign-in', '401', 'The model refused the sign-in or key it was given.'],
  ['unavailable', '503', 'The model’s service isn’t answering right now.'],
  ['anything else', 'weird', 'The model didn’t answer.'],
])('every failure class keeps its words: %s', (_name, said, words) => {
  show({ entries: [asked, attempt(2, said), attempt(3, said)] })
  expect(screen.getByRole('alert').textContent).toContain(words)
})

const stopped = { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'aborted' }] }

test('a stopped reply is a quiet line: no alert, no danger notice', () => {
  show({ entries: [asked, stopped] })
  expect(screen.queryByRole('alert')).toBeNull()
  expect(document.querySelector('.ui-notice')).toBeNull()
  const line = screen.getByText('You stopped this reply.')
  expect(line.className).toBe('ui-chat-stopped')
})

test('a stopped reply still has Try again, and no tokens when nothing was counted', () => {
  show({
    entries: [asked, stopped],
    turns: [
      { first_entry: 1, last_entry: 2, input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
    ],
  })
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
  expect(document.querySelector('.ui-chat-footer-tokens')).toBeNull()
})

const good = { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'ok' }] }] }

test.each([
  ['en', 'Answer again', 'Try again'],
  ['pt-BR', 'Responder de novo', 'Tentar de novo'],
])('in %s a good reply offers %s and a stopped one %s, never both', async (locale, answerAgain, tryAgain) => {
  await act(() => setPreferences({ user: locale }))
  try {
    const goodView = show({ entries: [asked, good] })
    expect(screen.getByRole('button', { name: answerAgain })).toBeTruthy()
    expect(screen.queryByRole('button', { name: tryAgain })).toBeNull()
    goodView.unmount()
    show({ entries: [asked, stopped] })
    expect(screen.getByRole('button', { name: tryAgain })).toBeTruthy()
    expect(screen.queryByRole('button', { name: answerAgain })).toBeNull()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

test('the footer keeps the token counts when something was counted', () => {
  show({
    entries: [
      asked,
      { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'ok' }] }] },
    ],
    turns: [
      {
        first_entry: 1,
        last_entry: 2,
        input_tokens: 12,
        output_tokens: 3,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
    ],
  })
  expect(document.querySelectorAll('.ui-chat-footer-tokens')).toHaveLength(2)
})

test('the notice stays "Trying again" when the next attempt has started but has said nothing yet', () => {
  show(
    {
      ...four,
      docs: {
        'pi.live': {
          run: { taskId: 5 },
          generation: { message: { role: 'assistant', content: [], stopReason: 'pending' } },
        },
      },
    },
    true,
  )
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.getByText('Trying again…')).toBeTruthy()
  expect(screen.getByText('Tried 4 times.')).toBeTruthy()
})
