// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { AppEffect } from '../api'
import { setPreferences } from '../i18n'
import en from '../i18n/locales/en.json'
import ptBR from '../i18n/locales/pt-BR.json'
import { fakeFetch } from '../test/fakes'
import { AppEffects, EffectPreview } from './AppEffects'

afterEach(async () => {
  cleanup()
  await setPreferences({ user: 'en', workspace: null })
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const base = '/api/workspaces/1/spaces/2/apps/9'

const effect = (id: number, over: Partial<AppEffect> = {}): AppEffect => ({
  id,
  operation: 'op-0000001',
  position: 0,
  kind: 'create_card',
  action: 'submit_inspection',
  record: 14,
  record_revision: 1,
  status: 'pending',
  attempts: 0,
  next_attempt_at: null,
  error: null,
  detail: { title: 'Fix East gate', column: 'todo' },
  done_at: null,
  can_retry: false,
  ...over,
})

test('an app that set nothing going shows nothing of effects', async () => {
  fakeFetch({ [`GET ${base}/effects?limit=50`]: { body: { effects: [], active: 0, failed: 0 } } })
  const { container } = render(<AppEffects workspace={1} base={base} writable />)
  await waitFor(() => expect(container.querySelector('.ui-effects')).toBeNull())
  expect(screen.queryByRole('button', { name: 'Follow-up steps' })).toBeNull()
})

test('shows what waits and what failed, and why', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(3, { kind: 'create_document', detail: { path: 'inspections/14.md' }, status: 'pending' }),
          effect(2, {
            status: 'failed',
            attempts: 5,
            error: { code: 'app_effect_target_access' },
            can_retry: true,
          }),
          effect(1, {
            status: 'done',
            result: { workspace_id: 1, space_id: 7, board_id: 12, card_id: 88 },
            done_at: '2026-11-02T10:00:00.000Z',
          }),
        ],
        active: 1,
        failed: 1,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  await screen.findByRole('button', { name: /Follow-up steps/ })
  expect(screen.getByRole('status').textContent).toContain('1 failed')
  fireEvent.click(screen.getByRole('button', { name: /Follow-up steps/ }))

  const items = within(await screen.findByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(items).toHaveLength(3)
  expect(items[0].textContent).toContain('Create a document')
  expect(items[0].textContent).toContain('Waiting')
  expect(items[0].textContent).toContain('inspections/14.md')
  expect(items[1].textContent).toContain('Failed')
  expect(items[1].textContent).toContain('can no longer write to the board or space')
  expect(items[1].textContent).toContain('5 tries')
  expect(items[2].textContent).toContain('Done')
  const link = within(items[2]).getByRole('link', { name: 'Card 88: open the boards' })
  expect(link.getAttribute('href')).toBe('/w/1/boards/7%3A12%3A88')
})

test('retries a failed effect on purpose, and tells the list to reload', async () => {
  let failed = true
  const calls = fakeFetch({
    [`GET ${base}/effects?limit=50`]: () => ({
      body: {
        effects: [
          effect(2, {
            status: failed ? 'failed' : 'pending',
            error: failed ? { code: 'app_effect_gave_up' } : null,
            can_retry: failed,
          }),
        ],
        active: failed ? 0 : 1,
        failed: failed ? 1 : 0,
      },
    }),
    [`POST ${base}/effects/2/retry`]: () => {
      failed = false
      return { body: effect(2, { status: 'pending' }) }
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  fireEvent.click(await screen.findByRole('button', { name: 'Retry: Fix East gate' }))
  await screen.findByText('It will be tried again shortly.')
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({})
  await waitFor(() => expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull())
  expect(screen.getByText('Waiting')).toBeTruthy()
})

test('offers a retry only to the person who acted, in a space they can write', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(2, { status: 'failed', error: { code: 'app_effect_gave_up' }, can_retry: false }),
          effect(3, { status: 'failed', error: { code: 'app_effect_gave_up' }, can_retry: true }),
        ],
        active: 0,
        failed: 2,
      },
    },
  })
  const { unmount } = render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  await screen.findByRole('list')
  expect(screen.getAllByRole('button', { name: /Retry/ })).toHaveLength(1)
  unmount()

  render(<AppEffects workspace={1} base={base} writable={false} />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  await screen.findByRole('list')
  expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull()
})

test('a retry the server refuses is told, translated', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [effect(2, { status: 'failed', error: { code: 'app_effect_no_card' }, can_retry: true })],
        active: 0,
        failed: 1,
      },
    },
    [`POST ${base}/effects/2/retry`]: {
      status: 409,
      body: { error: 'only a failed effect can be retried', code: 'app_effect_not_failed' },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  fireEvent.click(await screen.findByRole('button', { name: /Retry/ }))
  await waitFor(() =>
    expect(screen.getAllByRole('alert').some((a) => a.textContent === 'Only a failed effect can be retried.')).toBe(
      true,
    ),
  )
})

test('a refused retry of a reply never sends the person to the Sent folder as proof', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(2, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_outcome_unknown' },
            can_retry: true,
          }),
        ],
        active: 0,
        failed: 1,
      },
    },
    [`POST ${base}/effects/2/retry`]: {
      status: 409,
      body: { error: 'not retryable', code: 'app_effect_not_retryable' },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  fireEvent.click(await screen.findByRole('button', { name: /Retry/ }))
  const refused = await waitFor(() => {
    const alert = screen.getAllByRole('alert').find((a) => /can’t be continued from here/.test(a.textContent ?? ''))
    if (!alert) throw new Error('no alert')
    return alert
  })
  expect(refused.textContent).toContain('may not show a reply that was delivered')
  expect(refused.textContent).toContain('Check with the customer before replying again')
})

test('keeps asking while an effect waits, and stops when none does', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let polls = 0
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: () => {
      polls++
      return polls < 2
        ? { body: { effects: [effect(1)], active: 1, failed: 0 } }
        : {
            body: {
              effects: [effect(1, { status: 'done', result: { space_id: 7, card_id: 1 } })],
              active: 0,
              failed: 0,
            },
          }
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  await screen.findByText('Waiting')
  await vi.advanceTimersByTimeAsync(3100)
  await screen.findByText('Done')
  const seen = polls
  await vi.advanceTimersByTimeAsync(7000)
  expect(polls).toBe(seen)
})

test('a preview says that nothing was saved, and what would be set going', () => {
  const { unmount } = render(
    <EffectPreview
      effects={[
        effect(0, { status: 'simulated', detail: { title: 'Fix East gate (inspection new)' } }),
        effect(0, {
          status: 'simulated',
          kind: 'create_document',
          detail: { path: 'inspections/new.md' },
          error: { code: 'app_effect_target_access' },
        }),
      ]}
    />,
  )
  expect(screen.getByText('Preview only: kept in this preview, not saved')).toBeTruthy()
  const items = screen.getAllByRole('listitem')
  expect(items[0].textContent).toContain('Simulated')
  expect(items[0].textContent).toContain('Fix East gate (inspection new)')
  expect(items[1].textContent).toContain('It would fail for you')
  expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull()
  unmount()
  render(<EffectPreview effects={[]} />)
  expect(screen.getByText('Nothing else would happen.')).toBeTruthy()
})

test('a result links to its target, in the target’s own workspace', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(4, {
            kind: 'open_route',
            status: 'done',
            result: { route: { kind: 'card', workspace_id: 5, space_id: 9, board_id: 3, card_id: 21 } },
          }),
          effect(3, {
            kind: 'create_document',
            status: 'done',
            result: { workspace_id: 5, space_id: 9, path: 'inspections/14.md' },
          }),
          effect(2, {
            kind: 'update_card',
            status: 'done',
            result: { workspace_id: 5, space_id: 9, board_id: 3, card_id: 21, column: 'done' },
          }),
        ],
        active: 0,
        failed: 0,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  const items = within(await screen.findByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(within(items[0]).getByRole('link').getAttribute('href')).toBe('/w/5/boards/9%3A3%3A21')
  expect(within(items[1]).getByRole('link').getAttribute('href')).toBe('/w/5/knowledge/9%3Ainspections%2F14.md')
  expect(within(items[2]).getByRole('link').getAttribute('href')).toBe('/w/5/boards/9%3A3%3A21')
})

test('failed effects older than the newest page are reachable and can be retried', async () => {
  const newest = Array.from({ length: 50 }, (_, i) =>
    effect(200 - i, { status: 'done', done_at: '2026-11-02T10:00:00.000Z' }),
  )
  const calls = fakeFetch({
    [`GET ${base}/effects?limit=50`]: { body: { effects: newest, more: true, active: 0, failed: 2 } },
    [`GET ${base}/effects?status=failed&limit=50`]: {
      body: {
        effects: [
          effect(40, {
            status: 'failed',
            error: { code: 'app_effect_gave_up' },
            can_retry: true,
            detail: { title: 'Old one' },
          }),
        ],
        more: false,
        active: 0,
        failed: 2,
      },
    },
    [`GET ${base}/effects?limit=50&before=151`]: {
      body: {
        effects: [effect(40, { status: 'failed', error: { code: 'app_effect_gave_up' }, can_retry: true })],
        more: false,
        active: 0,
        failed: 2,
      },
    },
    [`POST ${base}/effects/40/retry`]: { body: effect(40, { status: 'pending' }) },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  await screen.findByRole('list')
  expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Show older effects' }))
  await screen.findByRole('button', { name: /Retry/ })
  expect(screen.queryByRole('button', { name: 'Show older effects' })).toBeNull()
  expect(calls.some((c) => c.path.endsWith('before=151'))).toBe(true)

  fireEvent.click(screen.getByRole('checkbox', { name: 'Only the failed (2)' }))
  await screen.findByText('Old one')
  expect(screen.getAllByRole('listitem')).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: /Retry/ }))
  await screen.findByText('It will be tried again shortly.')
  expect(calls.find((c) => c.method === 'POST')?.path).toBe(`${base}/effects/40/retry`)
})

test('retrying an effect on an older page shows it retried there, not still failed', async () => {
  const newest = Array.from({ length: 50 }, (_, i) =>
    effect(200 - i, { status: 'done', done_at: '2026-11-02T10:00:00.000Z' }),
  )
  let retried = false
  const calls = fakeFetch({
    [`GET ${base}/effects?limit=50`]: () => ({
      body: { effects: newest, more: true, active: retried ? 1 : 0, failed: retried ? 0 : 1 },
    }),
    [`GET ${base}/effects?limit=50&before=151`]: {
      body: {
        effects: [effect(40, { status: 'failed', error: { code: 'app_effect_gave_up' }, can_retry: true })],
        more: false,
        active: 0,
        failed: 1,
      },
    },
    [`GET ${base}/effects?limit=50&before=41`]: () => ({
      body: {
        effects: [
          retried
            ? effect(40, { status: 'pending', attempts: 0, can_retry: false })
            : effect(40, { status: 'failed', error: { code: 'app_effect_gave_up' }, can_retry: true }),
        ],
        more: false,
        active: 1,
        failed: 0,
      },
    }),
    [`POST ${base}/effects/40/retry`]: () => {
      retried = true
      return { body: effect(40, { status: 'pending' }) }
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  await screen.findByRole('list')
  fireEvent.click(screen.getByRole('button', { name: 'Show older effects' }))
  fireEvent.click(await screen.findByRole('button', { name: /Retry/ }))
  await screen.findByText('It will be tried again shortly.')
  await waitFor(() => expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull())
  expect(calls.some((c) => c.path.endsWith('before=41'))).toBe(true)
  const old = screen
    .getAllByRole('listitem')
    .find((li) => li.textContent?.includes('Fix East gate') && !li.textContent?.includes('Done'))
  expect(old?.textContent).toContain('Waiting')
  expect(old?.textContent).not.toContain('Failed')
})

test('a payment link says its amount in the person’s format, and what failed about it', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(2, {
            kind: 'create_payment_link',
            status: 'failed',
            error: { code: 'integration_amount_above_max', params: { max: '5000.00', currency: 'EUR' } },
            detail: { title: 'Invoice A-1', amount: '12010.50', currency: 'EUR' },
            can_retry: false,
          }),
          effect(1, {
            kind: 'create_payment_link',
            status: 'done',
            detail: { title: 'Invoice A-2', amount: '120.10', currency: 'EUR' },
            result: { workspace_id: 1, space_id: 2, amount: '120.10', currency: 'EUR' },
            done_at: '2026-11-02T10:00:00.000Z',
          }),
        ],
        active: 0,
        failed: 1,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  const items = within(await screen.findByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(items[0].textContent).toContain('Create a payment link')
  expect(items[0].textContent).toContain('€12,010.50')
  expect(items[0].textContent).toContain('above the 5000.00 EUR that an admin allows')
  expect(items[1].textContent).toContain('€120.10')
})

test('an amount the server refused is shown exactly, never rounded to the locale’s decimals', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(2, {
            kind: 'create_payment_link',
            status: 'failed',
            error: { code: 'integration_amount_refused' },
            detail: { title: 'Invoice A-3', amount: '120.123', currency: 'EUR' },
          }),
          effect(1, {
            kind: 'create_payment_link',
            status: 'failed',
            error: { code: 'integration_amount_refused' },
            detail: { title: 'Invoice A-4', amount: 'abc', currency: 'EUR' },
          }),
        ],
        active: 0,
        failed: 2,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  const items = within(await screen.findByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(items[0].textContent).toContain('120.123 EUR')
  expect(items[0].textContent).not.toContain('€120.12')
  expect(items[1].textContent).toContain('abc EUR')
  expect(items[1].textContent).not.toContain('NaN')
})

test('shows a working agent turn and only its available conversation link', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [effect(2, { kind: 'run_agent', conversation: 101 }), effect(1, { kind: 'run_agent' })],
        active: 2,
        failed: 0,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  const items = within(screen.getByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(items[0].textContent).toContain('Working…')
  expect(within(items[0]).getByRole('link', { name: 'Open conversation' }).getAttribute('href')).toBe(
    '/w/1/conversations/101',
  )
  expect(items[1].textContent).toContain('Working…')
  expect(within(items[1]).queryByRole('link')).toBeNull()
})

test('shows the prompt and destination of a simulated agent effect', () => {
  render(
    <EffectPreview
      workspace={1}
      effects={[
        effect(0, {
          kind: 'run_agent',
          status: 'simulated',
          detail: { prompt: 'Summarize: Tea', result_field: 'summary' },
        }),
      ]}
    />,
  )
  expect(screen.getByText(/summary · Summarize: Tea/)).toBeTruthy()
})

test.each(['app_agent_no_consent', 'app_agent_no_reply'])(
  'an agent failure checks consent before retrying (%s)',
  async (code) => {
    const name = code === 'app_agent_no_consent' ? 'Allow and retry' : 'Retry: Start an agent turn'
    const calls = fakeFetch({
      [`GET ${base}/effects?limit=50`]: {
        body: {
          effects: [effect(2, { kind: 'run_agent', status: 'failed', error: { code }, can_retry: true })],
          active: 0,
          failed: 1,
        },
      },
      [`POST ${base}/effects/2/retry`]: { body: effect(2, { status: 'pending' }) },
    })
    const allow = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true)
    render(<AppEffects workspace={1} base={base} writable allowAgentRetry={allow} />)
    fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
    fireEvent.click(await screen.findByRole('button', { name }))
    await waitFor(() => expect(allow).toHaveBeenCalledTimes(1))
    expect(allow).toHaveBeenCalledWith(code === 'app_agent_no_consent')
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
    await waitFor(() => expect(screen.getByRole('button', { name }).hasAttribute('disabled')).toBe(false))
    fireEvent.click(screen.getByRole('button', { name }))
    await waitFor(() =>
      expect(calls.some((c) => c.path === `${base}/effects/2/retry` && c.method === 'POST')).toBe(true),
    )
  },
)

test('a failed reply is told in words about messages, not payments', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(5, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_outcome_unknown' },
            detail: {},
          }),
          effect(4, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_instagram_reply_unsupported' },
            detail: {},
          }),
          effect(6, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_credentials_refused' },
            detail: {},
          }),
          effect(7, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_message_send_unavailable' },
            detail: {},
          }),
          effect(8, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_unreachable' },
            detail: {},
          }),
          effect(9, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'integration_unavailable' },
            detail: {},
          }),
          effect(10, {
            kind: 'send_message',
            status: 'failed',
            error: { code: 'app_effect_space_changed' },
            detail: {},
          }),
          effect(3, {
            kind: 'create_payment_link',
            status: 'failed',
            error: { code: 'integration_outcome_unknown' },
            detail: {},
          }),
        ],
        active: 0,
        failed: 8,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps/ }))
  const unknown = await screen.findByText(
    /taskto couldn’t confirm whether this reply was sent \(to WhatsApp, to Instagram or to the mail server\)/,
  )
  expect(unknown.textContent).toContain('may not show it even when the customer got it')
  const unavailable = screen.getByText(/This reply couldn’t be finished/)
  expect(unavailable.textContent).toContain('the customer may have it')
  const moved = screen.getByText(/moved to another space while this reply was waiting/)
  expect(moved.textContent).not.toMatch(/payment/)
  const sendUnavailable = screen.getByText(/the mailbox it goes through has no outgoing mail settings/)
  expect(sendUnavailable.textContent).toContain('Check with the customer before replying again')
  expect(screen.getByText(/the mail server could not be reached/).textContent).toContain(
    'Check with the customer before replying again',
  )
  expect(screen.getByText(/This Instagram message can’t be answered/)).toBeTruthy()
  expect(screen.getByText(/payment provider never said whether it made this payment link/)).toBeTruthy()
  expect(screen.getAllByText(/payment provider never said/)).toHaveLength(1)
  const token = screen.getByText(/The integration’s sign-in wasn’t accepted/)
  expect(token.textContent).toContain('Check with the customer before replying again')
})

const REPLY_LOCALES = {
  en: {
    catalog: en,
    check: /Check with the customer before replying again/,
    sentFolder: /Sent folder may not show/,
    mayHaveGone: /may already have been sent|the customer may have it|the customer could get it twice/,
    nothingSent: /nothing was sent/,
    resend: [
      /retr(y|ied|ies|ying)/i,
      /re-?send/i,
      /send reply/i,
      /\b(send|sending)\b[^.]*\bagain\b/i,
      /try again/i,
      /\b(run|start|use)\b[^.]*\bagain\b/i,
      /\breply\b[^.]*\bagain\b/i,
      /(?:^|[.!?:]\s+)(send|reply|respond)\b[^.]*\b(another|once more|one more|a second|a new)\b/i,
      /\b(another|a second|a new|one more)\s+(reply|response|message|copy)\b/i,
    ],
    notSent: [
      /\b(wasn[’']t|was not|isn[’']t|is not|hasn[’']t been|has not been|didn[’']t|did not)\b[^.]*\b(sent|delivered|go out|gone out|arrive|arrived|reach|reached|receive|received|get|got)\b/i,
      /\bnever\s+(sent|delivered|arrived|reached|received|got)\b/i,
      /\bnothing\s+(was|has been|got)\s+(sent|delivered)\b/i,
      /\bno\s+(reply|response|message|email)\b[^.]*\b(was|were|has been|have been)\s+(sent|delivered)\b/i,
    ],
    unconfirmed: /couldn’t confirm/,
    neverSaid: /never said/i,
    hedgedLead: /^\s*Most often the reply did not go out,\s*/,
    appendedNotSent: [
      'If the reply isn’t there, the customer didn’t get it.',
      'The reply wasn’t sent.',
      'Nothing was sent.',
      'Most often the mailbox is accessible, but the reply was not sent.',
    ],
    appendedResend: ['Reply again now.', 'Send another reply now.'],
  },
  'pt-BR': {
    catalog: ptBR,
    check: /Confirme com o cliente antes de responder de novo/,
    sentFolder: /pasta Enviados[^.]*pode não mostrar/,
    mayHaveGone: /pode já ter sido enviada|o cliente pode tê-la recebido|o cliente poderia recebê-la duas vezes/,
    nothingSent: /nada foi enviado/,
    resend: [
      /\btent(ar|e|ada|ado|ando)\b/i,
      /reenvi/i,
      /enviar resposta/i,
      /\benvi(ar|e|ando|á-la|á-lo)\b[^.]*(de novo|novamente)/i,
      /\b(execute|inicie|comece|use|repita)\b[^.]*(de novo|novamente)/i,
      /\bresponda\b[^.]*(de novo|novamente)/i,
      /(?:^|[.!?:]\s+)(envi(ar|e)|respond(er|a))\b[^.]*\b(outra|mais uma|nova|segunda)\b/i,
      /\b(outra|mais uma|nova|segunda)\s+(resposta|mensagem|cópia)\b/i,
    ],
    notSent: [
      /\bnão\s+(foi\s+(enviad[ao]|entregue|recebid[ao])|foram\s+(enviad|entregu|recebid)\w*|chegou|chegaram|saiu|saíram|recebeu|receberam|a\s+recebeu|a\s+receberam|o\s+recebeu)\b/i,
      /\bnunca\s+(foi|chegou|recebeu)\b/i,
      /\bnada\s+foi\s+(enviad|entregu)\w*/i,
      /\bnenhuma?\s+(resposta|mensagem|e-?mail)\b[^.]*\b(foi|foram)\s+(enviad|entregu)\w*/i,
    ],
    unconfirmed: /não conseguiu confirmar/,
    neverSaid: /nunca disse/i,
    hedgedLead: /^\s*Na maioria dos casos a resposta não saiu,\s*/,
    appendedNotSent: [
      'Se a resposta não estiver lá, o cliente não a recebeu.',
      'A resposta não foi enviada.',
      'Nenhuma resposta foi enviada.',
      'Na maioria dos casos a caixa de e-mail está acessível, mas a resposta não foi enviada.',
    ],
    appendedResend: ['Responda de novo agora.', 'Envie outra resposta agora.'],
  },
} as const

const MAY_HAVE_GONE_KEYS = [
  'apps.effects.reply.integration_unavailable',
  'apps.effects.reply.integration_outcome_unknown',
  'apps.effects.reply.app_effect_space_changed',
  'errors.app_effect_not_retryable',
]

function instructsResend(text: string, resend: readonly RegExp[]): boolean {
  return resend.some((pattern) => pattern.test(text))
}

function claimsNotSent(text: string, words: { notSent: readonly RegExp[]; hedgedLead: RegExp }): boolean {
  return text
    .split(/(?<=[.!?])\s+/)
    .map((sentence) => sentence.replace(words.hedgedLead, ''))
    .some((sentence) => words.notSent.some((pattern) => pattern.test(sentence)))
}

const REPLY_FAILURE_KEYS = [
  'apps.effects.reply.integration_unavailable',
  'apps.effects.reply.integration_message_refused',
  'apps.effects.reply.integration_outcome_unknown',
  'apps.effects.reply.app_effect_space_changed',
  'apps.effects.reply.integration_condition_changed',
  'apps.effects.reply.integration_message_send_unavailable',
  'apps.effects.reply.integration_unreachable',
  'apps.effects.reply.integration_credentials_refused',
  'errors.app_effect_not_retryable',
]

function catalogText(catalog: unknown, key: string): string {
  const found = key
    .split('.')
    .reduce<unknown>((at, part) => (at as Record<string, unknown> | undefined)?.[part], catalog)
  if (typeof found !== 'string') throw new Error(`no text for ${key}`)
  return found
}

async function replyFailure(locale: string, code: string, can_retry: boolean): Promise<string> {
  await act(() => setPreferences({ user: locale }))
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [effect(5, { kind: 'send_message', status: 'failed', error: { code }, can_retry, detail: {} })],
        active: 0,
        failed: 1,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps|Etapas seguintes/ }))
  const alert = await screen.findByRole('alert')
  const text = alert.textContent ?? ''
  cleanup()
  return text
}

test.each(Object.entries(REPLY_LOCALES))(
  'no reply failure text tells the person to send again or to use Retry (%s)',
  (_locale, words) => {
    const retryLabel = catalogText(words.catalog, 'apps.effects.retry')
    const keys = [
      ...REPLY_FAILURE_KEYS,
      ...Object.keys((words.catalog as { apps: { effects: { reply: object } } }).apps.effects.reply).map(
        (k) => `apps.effects.reply.${k}`,
      ),
    ]
    expect(new Set(keys).size).toBeGreaterThanOrEqual(REPLY_FAILURE_KEYS.length)
    for (const key of new Set(keys)) {
      const text = catalogText(words.catalog, key)
      expect(text, key).not.toContain(retryLabel)
      for (const instruction of words.resend) expect(text, `${key} matches ${instruction}`).not.toMatch(instruction)
    }
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'a reply failure says what happened and to check with the customer, whoever looks at it (%s)',
  async (locale, words) => {
    for (const code of [
      'integration_unavailable',
      'integration_outcome_unknown',
      'app_effect_space_changed',
      'integration_message_send_unavailable',
      'integration_unreachable',
      'integration_credentials_refused',
    ]) {
      const texts = []
      for (const can_retry of [true, false]) texts.push(await replyFailure(locale, code, can_retry))
      expect(texts[0], code).toBe(texts[1])
      expect(texts[0], code).toMatch(words.check)
    }
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'a reply that may have gone out says so and never claims nothing was sent (%s)',
  async (locale, words) => {
    for (const code of ['integration_unavailable', 'integration_outcome_unknown', 'app_effect_space_changed']) {
      const text = await replyFailure(locale, code, true)
      expect(text, code).toMatch(words.mayHaveGone)
      expect(text, code).not.toMatch(words.nothingSent)
      expect(text, code).not.toMatch(/payment|pagamento/)
    }
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'an unknown reply outcome and a refused retry never treat the Sent folder as proof (%s)',
  async (locale, words) => {
    const unknown = await replyFailure(locale, 'integration_outcome_unknown', false)
    expect(unknown).toMatch(words.sentFolder)
    expect(unknown).toMatch(words.check)
    await act(() => setPreferences({ user: locale }))
    fakeFetch({
      [`GET ${base}/effects?limit=50`]: {
        body: {
          effects: [
            effect(2, {
              kind: 'send_message',
              status: 'failed',
              error: { code: 'integration_outcome_unknown' },
              can_retry: true,
            }),
          ],
          active: 0,
          failed: 1,
        },
      },
      [`POST ${base}/effects/2/retry`]: {
        status: 409,
        body: { error: 'not retryable', code: 'app_effect_not_retryable' },
      },
    })
    render(<AppEffects workspace={1} base={base} writable />)
    fireEvent.click(await screen.findByRole('button', { name: /Follow-up steps|Etapas seguintes/ }))
    fireEvent.click(await screen.findByRole('button', { name: /Retry|Tentar de novo/ }))
    const refused = await waitFor(() => {
      const found = screen
        .getAllByRole('alert')
        .find((a) => /can’t be continued from here|não pode ser continuada daqui/.test(a.textContent ?? ''))
      if (!found) throw new Error('no alert')
      return found
    })
    expect(refused.textContent).toMatch(words.check)
    expect(refused.textContent).toMatch(words.sentFolder)
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'a reply outside the 24-hour window and one WhatsApp did not accept by its ID say so in their own words (%s)',
  async (locale, words) => {
    const refused = await replyFailure(locale, 'integration_message_refused', false)
    for (const code of ['integration_message_window_closed', 'integration_business_scoped_reply_unsupported']) {
      const text = await replyFailure(locale, code, false)
      expect(text, code).not.toBe(refused)
      expect(text.toLowerCase(), code).toMatch(words.nothingSent)
      expect(text, code).toMatch(code.includes('window') ? /24/ : /WhatsApp/)
      for (const instruction of words.resend) expect(text, `${code} matches ${instruction}`).not.toMatch(instruction)
      expect(text, code).not.toContain(catalogText(words.catalog, 'apps.effects.retry'))
    }
    expect(refused).not.toMatch(/24/)
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'a reply that may have gone out never says it was not sent or that the customer did not get it (%s)',
  (_locale, words) => {
    for (const key of MAY_HAVE_GONE_KEYS) {
      const text = catalogText(words.catalog, key)
      expect(claimsNotSent(text, words), `${key}: ${text}`).toBe(false)
    }
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'the checks catch an instruction to reply again and a claim of non-delivery added to any such text (%s)',
  (_locale, words) => {
    for (const key of MAY_HAVE_GONE_KEYS) {
      const text = catalogText(words.catalog, key)
      for (const added of words.appendedNotSent) {
        expect(claimsNotSent(`${text} ${added}`, words), `${key} + ${added}`).toBe(true)
      }
      for (const added of words.appendedResend) {
        expect(instructsResend(`${text} ${added}`, words.resend), `${key} + ${added}`).toBe(true)
      }
    }
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'the unknown outcome says taskto could not confirm whether the reply was sent (%s)',
  async (locale, words) => {
    const text = await replyFailure(locale, 'integration_outcome_unknown', false)
    expect(text).toMatch(words.unconfirmed)
    expect(text).not.toMatch(words.neverSaid)
  },
)

test.each(Object.entries(REPLY_LOCALES))(
  'only the two texts that report nothing was sent leave out the line to check with the customer (%s)',
  (_locale, words) => {
    const without = ['integration_message_refused', 'integration_condition_changed']
    for (const key of Object.keys((words.catalog as { apps: { effects: { reply: object } } }).apps.effects.reply)) {
      const text = catalogText(words.catalog, `apps.effects.reply.${key}`)
      expect(words.check.test(text), key).toBe(!without.includes(key))
    }
  },
)

test('names the saved record and the stored action and explains a document collision and another failure', async () => {
  const calls = fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(1, {
            kind: 'create_document',
            status: 'failed',
            attempts: 1,
            action: 'move',
            record_label: { type: 'string', value: 'East gate' },
            detail: { path: 'visits/log.md' },
            error: { code: 'app_effect_doc_exists' },
          }),
          effect(2, {
            status: 'failed',
            attempts: 2,
            action: 'move',
            error: { code: 'app_effect_target_access' },
          }),
        ],
        active: 0,
        failed: 2,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  expect(await screen.findByText('2 failed')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Follow-up steps' }))
  expect(screen.getByText(/stays here for 90 days after its last try/i)).toBeTruthy()
  const rows = within(screen.getByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(rows[0].textContent).toContain('East gate · move')
  expect(rows[0].textContent).toContain('A file already exists where this app wanted to write')
  expect(rows[1].textContent).toContain('Record 14 · move')
  expect(rows[1].textContent).toContain('can no longer write to the board or space')
  expect(calls.some((c) => c.path.includes('/history'))).toBe(false)
})

test('a typed record label is shown in the reader’s format', async () => {
  fakeFetch({
    [`GET ${base}/effects?limit=50`]: {
      body: {
        effects: [
          effect(1, { status: 'failed', record_label: { type: 'date', value: '2026-03-04' } }),
          effect(2, { status: 'failed', record_label: { type: 'number', value: '1234567.5' } }),
        ],
        active: 0,
        failed: 2,
      },
    },
  })
  render(<AppEffects workspace={1} base={base} writable />)
  fireEvent.click(await screen.findByRole('button', { name: 'Follow-up steps' }))
  const rows = within(await screen.findByRole('list', { name: 'The app’s effects' })).getAllByRole('listitem')
  expect(rows[0].textContent).toContain('Mar 4, 2026')
  expect(rows[0].textContent).not.toContain('2026-03-04')
  expect(rows[1].textContent).toContain('1,234,567.5')
})
