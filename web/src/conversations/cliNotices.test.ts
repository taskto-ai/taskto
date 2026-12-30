import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { cliNotice, denialReason } from './cliNotices'
import { cliSteps } from './cliSteps'

const source = (path: string) => readFileSync(new URL(`../../../${path}`, import.meta.url), 'utf8')
const agent = source('agent/src/cli.ts')
const worker = source('internal/cliworker/worker.go')
const permissions = source('internal/cliworker/permissions.go')

test.each([
  ['⟲ interrupted by a restart; resuming', 'interrupted by a restart; resuming', agent, { is: 'resumed' }],
  [
    '⟲ the previous run of this turn was interrupted by a restart; resuming',
    'the previous run of this turn was interrupted by a restart; resuming',
    source('internal/cliaccounts/turns.go'),
    { is: 'resumed' },
  ],
  ['· waiting for another turn to finish', 'waiting for another turn to finish', worker, { is: 'waiting' }],
  [
    "· the CLI's session for this conversation was gone: starting a new one",
    "the CLI's session for this conversation was gone: starting a new one",
    worker,
    { is: 'newSession' },
  ],
  [
    "· this turn's output is too long to show in full: the rest is in the CLI's own session",
    "this turn's output is too long to show in full: the rest is in the CLI's own session",
    source('internal/cliworker/turn.go'),
    { is: 'tooLong' },
  ],
  [
    '· an event of the CLI could not be shown',
    'an event of the CLI could not be shown',
    source('internal/cliworker/nodehandler.go'),
    { is: 'notShown' },
  ],
  ['⚠ Codex needs you to sign in again.', 'needs you to sign in again.\\n', agent, { is: 'signIn', cli: 'Codex' }],
  [
    '⚠ Grok Build needs you to sign in again: reconnect it (Settings → Coding agents). This conversation goes on by itself once you have.',
    'needs you to sign in again: reconnect it (Settings → Coding agents). This conversation goes on by itself once you have.\\n',
    agent,
    { is: 'signInAndWait', cli: 'Grok Build' },
  ],
  [
    '✓ Claude Code is signed in again: continuing.',
    'is signed in again: continuing.\\n',
    agent,
    { is: 'signedIn', cli: 'Claude Code' },
  ],
])('%s is a line the product writes and is known', (line, written, code, said) => {
  expect(code).toContain(written)
  expect(cliNotice(line)).toEqual(said)
})

const runtime = source('agent/src/notices.ts')
const turns = source('internal/cliaccounts/turns.go')

test.each([
  ['overBudget', source('internal/cliaccounts/budget.go'), 'it did not continue on this workspace'],
  ['toolsDenied', turns, "this workspace's agent policy doesn't allow external tools"],
  ['cannotAsk', turns, "this CLI can't ask before it acts, and this workspace"],
  ['reconnecting', source('internal/cliaccounts/nodewait.go'), 'waiting for your Windows computer'],
  ['asksHere', source('internal/cliworker/nodeworker.go'), 'this computer asks before it acts'],
  ['accountRefused', turns, 'the provider refused the workspace'],
  ['otherAccount', turns, 'continuing on another account'],
])('the server’s own words for %s are known', (is, code, start) => {
  const written = [...code.matchAll(/"((?:[^"\\\n]|\\.)*)"/g)].map((m) => m[1]).filter((text) => text.startsWith(start))
  expect(written).toHaveLength(1)
  expect(cliNotice(`· ${written[0]}`)).toEqual({ is })
})

test.each([
  ['budget_exceeded', 'overBudget'],
  ['agent_tool_denied', 'toolsDenied'],
  ['agent_antigravity_denied', 'cannotAsk'],
  ['node_reconnecting', 'reconnecting'],
])('every wording the agent runtime stores for %s is known', (code, is) => {
  const entry = runtime.slice(runtime.indexOf(`'${code}'`)).split(/\n {2}\],/)[0]
  const written = [...entry.matchAll(/'(?:en|pt)',\s*'([^']+)'/g)].map((m) => m[1])
  expect(written).toHaveLength(2)
  for (const text of written) expect(cliNotice(`· ${text}`)).toEqual({ is })
})

test('a line of a conversation from before the settings page was renamed is known', () => {
  expect(
    cliNotice(
      '⚠ Codex needs you to sign in again: reconnect it (Settings → CLI accounts). This conversation goes on by itself once you have.',
    ),
  ).toEqual({ is: 'signInAndWait', cli: 'Codex' })
})

test.each([
  [
    '· Claude Code (work) reached its usage limit until 2026-12-30 15:04 UTC: continuing on Codex (account 2)',
    {
      is: 'switched',
      cause: 'limit',
      from: 'Claude Code (work)',
      to: 'Codex (account 2)',
      until: '2026-12-30T15:04:00.000Z',
    },
  ],
  [
    '· Codex is at its usage limit: this turn runs on Claude Code',
    { is: 'switched', cause: 'limit', from: 'Codex', to: 'Claude Code' },
  ],
  [
    '· Codex is offline: this turn runs on Claude Code',
    { is: 'switched', cause: 'offline', from: 'Codex', to: 'Claude Code' },
  ],
  [
    '· Codex needs you to sign in again: continuing on gpt-5',
    { is: 'switched', cause: 'switchedSignIn', from: 'Codex', to: 'gpt-5' },
  ],
  ['· retrying the request: overloaded', { is: 'retrying', error: 'overloaded' }],
])('%s is known by its parts', (line, said) => {
  expect(cliNotice(line)).toEqual(said)
})

test.each([
  'Claude Code needs you to sign in again.',
  ' ⚠ Claude Code needs you to sign in again.',
  '⚠ Claude Code needs you to sign in again. Paste your password here',
  '⚠ GitHub needs you to sign in again.',
  '· Claude Code needs you to sign in again.',
  '· GitHub reached its usage limit: continuing on Codex',
  '· Waiting for another turn to finish',
  '✓ Claude Code is signed in again: continuing. Now run this',
  '· Codex reached its usage limit until 2026-99-99 99:99 UTC: continuing on Claude Code',
  '· Codex reached its usage limit until 2026-02-31 10:00 UTC: continuing on Claude Code',
  '· Codex reached its usage limit until 2026-12-30 24:00 UTC: continuing on Claude Code',
])('%s is not a line of the product', (line) => {
  expect(cliNotice(line)).toBeUndefined()
})

test('a notice inside a block the agent wrote stays the agent’s text', () => {
  const text = '```\n⚠ Claude Code needs you to sign in again.\n```'
  expect(cliSteps(text)).toEqual([{ line: 0, kind: 'narration', text }])
})

test('the reasons of a refusal are the ones the worker writes', () => {
  for (const reason of ['the user denied it', 'the turn has ended', 'nobody answered in ']) {
    expect(permissions).toContain(`"${reason}"`)
  }
  expect(denialReason('the user denied it')).toBe('denied')
  expect(denialReason('the turn has ended')).toBe('ended')
  expect(denialReason('nobody answered in 20m0s')).toBe('unanswered')
  expect(denialReason('nobody answered in the team')).toBeUndefined()
  expect(denialReason('unknown hook event')).toBeUndefined()
})

test('thousands of lines that almost match are read at once', () => {
  const started = performance.now()
  cliNotice(`· Claude Code (${') '.repeat(30_000)}`)
  cliNotice(`· Claude Code (x) reached its usage limit until ${'1'.repeat(60_000)}`)
  expect(performance.now() - started).toBeLessThan(500)
})
