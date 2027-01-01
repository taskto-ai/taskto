// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { disclosureOf, isOpen } from '../test/disclosure'
import { fakeFetch } from '../test/fakes'
import { CliQuestions, type useCliQuestions } from './CliPermissions'
import type { ToolUse } from './transcript'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

const ID = `ta_${'0'.repeat(32)}`

function approval(overrides: Record<string, unknown> = {}) {
  return {
    id: ID,
    turn: '',
    cli: '',
    tool: 'write_doc',
    class: 'write',
    input: '{"title":"plan"}',
    asked_at: new Date().toISOString(),
    expires_at: new Date(Date.now() + 10 * 60_000 + 500).toISOString(),
    ...overrides,
  }
}

function show(request: Record<string, unknown>, calls: ToolUse[] = []) {
  const reload = vi.fn()
  const questions = { data: { requests: [request] }, reload } as unknown as ReturnType<typeof useCliQuestions>
  render(<CliQuestions url="/chat" questions={questions} calls={calls} />)
  return { reload }
}

test('a pending approval of the built-in agent says who set it, shows the summary and the time left', () => {
  show(approval())
  const card = screen.getByRole('region', { name: 'Your approval is needed for write_doc' })
  expect(within(card).getByText('The agent wants to use write_doc.')).toBeTruthy()
  expect(
    within(card).getByText(
      'Needs your approval: your admin asks for it for write tools, or the agent has looked at mail or a calendar in this chat.',
    ),
  ).toBeTruthy()
  expect(within(card).getByText('{"title":"plan"}').tagName).toBe('PRE')
  expect(within(card).getByText(/^Time left to answer: .*\d/)).toBeTruthy()
  expect(within(card).getByRole('button', { name: 'Allow this call' }).classList.contains('ui-button-primary')).toBe(
    true,
  )
  expect(within(card).getByRole('button', { name: 'Deny' })).toBeTruthy()
})

test('the summary is shown as the server escaped it, as plain text', () => {
  const escaped = '{"title":"a\\u202eb\\u0007<b>x</b>"}'
  show(approval({ input: escaped }))
  const shown = screen.getByText(escaped)
  expect(shown.tagName).toBe('PRE')
  expect(shown.getAttribute('dir')).toBe('ltr')
  expect(shown.querySelector('b')).toBeNull()
  const text = screen.getByRole('region').textContent ?? ''
  expect(text.includes(String.fromCharCode(0x202e)) || text.includes(String.fromCharCode(7))).toBe(false)
})

test('Allow and Deny each post once, to the answer route of the conversation', async () => {
  for (const [name, allow] of [
    ['Allow this call', true],
    ['Deny', false],
  ] as const) {
    const calls = fakeFetch({ [`POST /chat/cli-permissions/${ID}`]: { status: 204 } })
    const { reload } = show(approval())
    fireEvent.click(screen.getByRole('button', { name }))
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(1))
    expect(calls.filter((c) => c.method === 'POST').map((c) => [c.path, c.body])).toEqual([
      [`/chat/cli-permissions/${ID}`, { allow }],
    ])
    cleanup()
  }
})

test('a double click posts once', async () => {
  let release: () => void = () => {}
  const calls = fakeFetch({
    [`POST /chat/cli-permissions/${ID}`]: () =>
      new Promise((resolve) => {
        release = () => resolve({ status: 204 })
      }),
  })
  const { reload } = show(approval())
  const allow = screen.getByRole('button', { name: 'Allow this call' })
  const deny = screen.getByRole('button', { name: 'Deny' })
  act(() => {
    allow.click()
    allow.click()
    deny.click()
  })
  await act(async () => release())
  await waitFor(() => expect(reload).toHaveBeenCalledTimes(1))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('a question that is not waiting any more shows its translated error and is read again', async () => {
  fakeFetch({
    [`POST /chat/cli-permissions/${ID}`]: {
      status: 404,
      body: { error: 'no such question', code: 'cli_permission_not_found' },
    },
  })
  const { reload } = show(approval())
  fireEvent.click(screen.getByRole('button', { name: 'Allow this call' }))
  expect(await screen.findByText(/isn’t waiting any more/)).toBeTruthy()
  expect(reload).toHaveBeenCalledTimes(1)
})

test('an approval whose time ran out turns into a plain message with no buttons', () => {
  show(approval({ expires_at: new Date(Date.now() - 1000).toISOString() }))
  expect(screen.getByText(/ran out of time, so nothing was done/)).toBeTruthy()
  expect(screen.queryByRole('button')).toBeNull()
})

test('the approval card is translated into Brazilian Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  show(approval({ class: 'destructive' }))
  expect(screen.getByText('O agente quer usar write_doc.')).toBeTruthy()
  expect(
    screen.getByText(
      'Precisa da sua aprovação: seu administrador a exige para as ferramentas de exclusão, ou o agente já consultou e-mail ou agenda nesta conversa.',
    ),
  ).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Permitir esta chamada' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Negar' })).toBeTruthy()
})

test('a coding agent question that carries a class is never shown as an admin approval', () => {
  show(approval({ id: 'q1', class: 'write', expires_at: new Date(Date.now() - 60_000).toISOString() }))
  expect(screen.queryByText(/your admin asks for it/)).toBeNull()
  expect(screen.queryByRole('region', { name: 'Your approval is needed for write_doc' })).toBeNull()
})

const LONG = `${'a'.repeat(2000)} and then <b>delete</b> \u202e\u2028 it`
const CUT_ARGS = { path: 'a.md', content: LONG, base: { z: 1, a: [true, null] } }
const CUT_HASH = '91255e94'

function call(input: unknown, overrides: Partial<ToolUse> = {}): ToolUse {
  return { id: 'c1', key: 'c1', name: 'write_doc', running: true, input, ...overrides }
}

const cutRequest = (hash = CUT_HASH) =>
  approval({ input: `path: "a.md"\ncontent: "aaa"…(+2020 bytes)\nargs sha256: ${hash}`, input_cut: true })

test('a cut request says so and shows all of the very call that waits, with hidden characters escaped', async () => {
  const other = call({ path: 'a.md', content: 'something harmless' }, { id: 'c0', key: 'c0' })
  show(cutRequest(), [other, call(CUT_ARGS)])
  expect(screen.getByText('Part of this request isn’t shown above.')).toBeTruthy()
  const summary = await screen.findByText('The whole request')
  expect(isOpen(disclosureOf(summary))).toBe(true)
  const whole = disclosureOf(summary)?.querySelector('pre')
  expect(whole?.textContent).toContain('and then <b>delete</b> \\u202e\\u2028 it')
  expect(whole?.querySelector('b')).toBeNull()
  expect(screen.queryByText(/something harmless/)).toBeNull()
  expect(screen.getByText(/Read all of it before you answer/)).toBeTruthy()
})

test('a cut request whose call is not the one in the chat never shows another call as its own', async () => {
  show(cutRequest('00000000'), [call(CUT_ARGS)])
  expect(screen.getByText(/open Details under the step that is waiting/)).toBeTruthy()
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
  expect(screen.queryByText('The whole request')).toBeNull()
})

test('a request shown whole says nothing of missing text', () => {
  show(approval())
  expect(screen.queryByText(/isn’t shown/)).toBeNull()
})

test('a cut request is explained in Brazilian Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  show(cutRequest('00000000'))
  expect(await screen.findByText('Parte deste pedido não aparece acima.')).toBeTruthy()
})
