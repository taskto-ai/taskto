// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { LegalHold, LegalHoldReleasePreview } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { LegalHoldsTab } from './LegalHoldsTab'
import { SpaceHoldNote } from './SpaceHoldNote'

afterEach(async () => {
  cleanup()
  endSession()
  resetToasts()
  window.localStorage.clear()
  await act(() => setPreferences({ user: null }))
  vi.unstubAllGlobals()
})

const BASE = '/api/workspaces/1/legal-holds'
const SPACES = '/api/workspaces/1/agent-policy/spaces'

const hold = (extra: Partial<LegalHold> = {}): LegalHold => ({
  id: 7,
  kind: 'space',
  space_id: 4,
  space_generation: 31,
  from: null,
  to: null,
  label: 'Case 12',
  placed_at: '2026-12-20T09:00:00.000Z',
  placed_by: { id: 1, name: 'Ann' },
  released_at: null,
  released_by: null,
  ...extra,
})

const range = (extra: Partial<LegalHold> = {}) =>
  hold({
    id: 8,
    kind: 'audit_range',
    space_id: null,
    space_generation: null,
    from: '2026-01-01T00:00:00.000Z',
    to: '2026-07-01T00:00:00.000Z',
    label: '',
    ...extra,
  })

const preview = (counts: Partial<LegalHoldReleasePreview['receipt']['counts']> = {}): LegalHoldReleasePreview => ({
  hold_id: 7,
  receipt: {
    counts: { audit_events: 0, deleted_records: 0, history_rows: 0, publication_copies: 0, ...counts },
    receipt: 'mac-1',
  },
})

function server(holds: LegalHold[], routes: Record<string, object> = {}) {
  return fakeFetch({
    [`GET ${BASE}`]: { body: { holds } },
    [`GET ${BASE}?state=in_force`]: { body: { holds: holds.filter((h) => h.released_at === null) } },
    [`GET ${SPACES}`]: { body: { spaces: [{ id: 4, name: 'Team', generation: 31 }] } },
    ...routes,
  })
}

const posts = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.method === 'POST')

test('holds in force and released are listed apart, and only a hold in force can be released', async () => {
  server([
    hold(),
    range({ id: 9, released_at: '2026-12-21T10:00:00.000Z', released_by: null }),
    hold({ id: 10, space_id: 99, space_generation: 5, label: '' }),
  ])
  render(<LegalHoldsTab workspace={1} />)

  const inForce = await screen.findByRole('table', { name: 'Legal holds in force' })
  expect(within(inForce).getByText('Team')).toBeTruthy()
  expect(within(inForce).getByText('Case 12')).toBeTruthy()
  expect(within(inForce).getByText('A shared space that no longer exists (number 99)')).toBeTruthy()
  expect(within(inForce).getByText('No label')).toBeTruthy()
  expect(within(inForce).getAllByRole('button', { name: /^Release the hold on/ })).toHaveLength(2)

  const released = screen.getByRole('table', { name: 'Released legal holds' })
  expect(within(released).getByText(/^Audit log from .* until .* \(not included\)$/)).toBeTruthy()
  expect(within(released).getByText(/Deleted user/)).toBeTruthy()
  expect(within(released).queryByRole('button')).toBeNull()
})

test('a range reads in local times with its end excluded', async () => {
  server([range({ from: '2026-01-01T08:30:00.000Z', to: '2026-07-01T17:45:00.000Z' })])
  render(<LegalHoldsTab workspace={1} />)
  const zone = new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short' })
  const from = zone.format(new Date('2026-01-01T08:30:00.000Z'))
  const to = zone.format(new Date('2026-07-01T17:45:00.000Z'))
  expect(await screen.findByText(`Audit log from ${from} until ${to} (not included)`)).toBeTruthy()
})

test('while the spaces load or when they fail, a held space is not called deleted', async () => {
  let open!: () => void
  const gate = new Promise<void>((resolve) => {
    open = resolve
  })
  server([hold()], {
    [`GET ${SPACES}`]: async () => {
      await gate
      return { body: { spaces: [{ id: 4, name: 'Team', generation: 31 }] } }
    },
  })
  render(<LegalHoldsTab workspace={1} />)
  const table = await screen.findByRole('table', { name: 'Legal holds in force' })
  expect(within(table).getByText('Shared space (number 4)')).toBeTruthy()
  expect(within(table).getByRole('button', { name: 'Release the hold on Shared space (number 4)' })).toBeTruthy()
  expect(screen.queryByText(/no longer exists/)).toBeNull()
  fireEvent.click(within(table).getByRole('button', { name: 'Release the hold on Shared space (number 4)' }))
  expect(await screen.findByRole('dialog', { name: 'Release the hold on Shared space (number 4)' })).toBeTruthy()
  expect(screen.queryByText(/no longer exists/)).toBeNull()
  await act(async () => open())
  cleanup()

  server([hold()], { [`GET ${SPACES}`]: { status: 500, body: { error: 'down' } } })
  render(<LegalHoldsTab workspace={1} />)
  const failed = await screen.findByRole('table', { name: 'Legal holds in force' })
  await waitFor(() => expect(within(failed).getByText('Shared space (number 4)')).toBeTruthy())
  expect(screen.queryByText(/no longer exists/)).toBeNull()
})

test('with no holds it says nothing is held', async () => {
  server([])
  render(<LegalHoldsTab workspace={1} />)
  expect(await screen.findByText('No legal hold in force')).toBeTruthy()
  expect(screen.queryByRole('table')).toBeNull()
})

test('placing a hold on a space waits for the space and the password, then sends the generation and the label', async () => {
  const calls = server([], { [`POST ${BASE}`]: { status: 201, body: hold() } })
  render(<LegalHoldsTab workspace={1} />)
  await screen.findByText('No legal hold in force')
  fireEvent.click(screen.getByRole('button', { name: 'Place a hold' }))
  const dialog = await screen.findByRole('dialog', { name: 'Place a legal hold' })
  const confirm = within(dialog).getByRole('button', { name: 'Place hold' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)

  await within(dialog).findByRole('option', { name: 'Team' })
  fireEvent.change(within(dialog).getByLabelText(/^Shared space/, { selector: 'select' }), { target: { value: '4' } })
  expect(confirm.disabled).toBe(true)
  fireEvent.change(within(dialog).getByLabelText(/^Label/), { target: { value: '  Case 12  ' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.change(within(dialog).getByLabelText(/Second-step code/), { target: { value: ' 123456 ' } })
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() =>
    expect(posts(calls)[0]?.body).toEqual({
      kind: 'space',
      space_id: 4,
      space_generation: 31,
      label: 'Case 12',
      password: 'secret',
      code: '123456',
    }),
  )
  expect(await screen.findByText('Legal hold placed')).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('placing a hold on an audit range sends UTC times, and an end before the start keeps it disabled', async () => {
  const calls = server([], { [`POST ${BASE}`]: { status: 201, body: range() } })
  render(<LegalHoldsTab workspace={1} />)
  await screen.findByText('No legal hold in force')
  fireEvent.click(screen.getByRole('button', { name: 'Place a hold' }))
  const dialog = await screen.findByRole('dialog', { name: 'Place a legal hold' })
  fireEvent.change(within(dialog).getByLabelText(/^What to hold/), { target: { value: 'audit_range' } })
  fireEvent.change(within(dialog).getByLabelText(/^From/), { target: { value: '2026-03-01T08:00' } })
  fireEvent.change(within(dialog).getByLabelText(/^Until/), { target: { value: '2026-02-01T08:00' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Place hold' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  expect(within(dialog).getByText(/with the end after the start/)).toBeTruthy()

  fireEvent.change(within(dialog).getByLabelText(/^Until/), { target: { value: '2026-04-01T08:00' } })
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  await waitFor(() =>
    expect(posts(calls)[0]?.body).toEqual({
      kind: 'audit_range',
      from: new Date('2026-03-01T08:00').toISOString(),
      to: new Date('2026-04-01T08:00').toISOString(),
      label: '',
      password: 'secret',
      code: '',
    }),
  )
})

test('an audit range with no end sends no end', async () => {
  const calls = server([], { [`POST ${BASE}`]: { status: 201, body: range({ to: null }) } })
  render(<LegalHoldsTab workspace={1} />)
  await screen.findByText('No legal hold in force')
  fireEvent.click(screen.getByRole('button', { name: 'Place a hold' }))
  const dialog = await screen.findByRole('dialog', { name: 'Place a legal hold' })
  fireEvent.change(within(dialog).getByLabelText(/^What to hold/), { target: { value: 'audit_range' } })
  fireEvent.change(within(dialog).getByLabelText(/^From/), { target: { value: '2026-03-01T08:00' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Place hold' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  expect(posts(calls)[0]?.body).toEqual({
    kind: 'audit_range',
    from: new Date('2026-03-01T08:00').toISOString(),
    label: '',
    password: 'secret',
    code: '',
  })
})

test('a half-typed end refuses the placement instead of sending an open end', async () => {
  const calls = server([], { [`POST ${BASE}`]: { status: 201, body: range() } })
  render(<LegalHoldsTab workspace={1} />)
  await screen.findByText('No legal hold in force')
  fireEvent.click(screen.getByRole('button', { name: 'Place a hold' }))
  const dialog = await screen.findByRole('dialog', { name: 'Place a legal hold' })
  fireEvent.change(within(dialog).getByLabelText(/^What to hold/), { target: { value: 'audit_range' } })
  fireEvent.change(within(dialog).getByLabelText(/^From/), { target: { value: '2026-03-01T08:00' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Place hold' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))

  const until = within(dialog).getByLabelText(/^Until/) as HTMLInputElement
  Object.defineProperty(until, 'validity', { configurable: true, value: { badInput: true } })
  fireEvent.input(until)
  expect(await within(dialog).findByText(/The end isn’t complete/)).toBeTruthy()
  expect(confirm.disabled).toBe(true)
  fireEvent.submit(dialog.querySelector('form') as HTMLFormElement)
  expect(posts(calls)).toEqual([])

  Object.defineProperty(until, 'validity', { configurable: true, value: { badInput: false } })
  fireEvent.input(until)
  await waitFor(() => expect(confirm.disabled).toBe(false))
  expect(within(dialog).queryByText(/The end isn’t complete/)).toBeNull()
})

test('a refused placement is shown translated and the dialog stays open with the password cleared', async () => {
  server([], { [`POST ${BASE}`]: { status: 409, body: { error: 'changed', code: 'legal_hold_space_changed' } } })
  render(<LegalHoldsTab workspace={1} />)
  await screen.findByText('No legal hold in force')
  fireEvent.click(screen.getByRole('button', { name: 'Place a hold' }))
  const dialog = await screen.findByRole('dialog', { name: 'Place a legal hold' })
  await within(dialog).findByRole('option', { name: 'Team' })
  fireEvent.change(within(dialog).getByLabelText(/^Shared space/, { selector: 'select' }), { target: { value: '4' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Place hold' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  expect(await within(dialog).findByText(/it was removed and its number was used again/)).toBeTruthy()
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
})

async function openRelease() {
  render(<LegalHoldsTab workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Release the hold on Team' }))
  return screen.findByRole('dialog', { name: 'Release the hold on Team' })
}

test('releasing shows what the cleanups may remove and sends the receipt with the password', async () => {
  const calls = server([hold()], {
    [`POST ${BASE}/7/release-preview`]: {
      body: preview({ deleted_records: 3, history_rows: 1, publication_copies: 2, audit_events: 1 }),
    },
    [`POST ${BASE}/7/release`]: { body: hold({ released_at: '2026-12-21T10:00:00.000Z' }) },
  })
  const dialog = await openRelease()
  expect(await within(dialog).findByText('3 deleted records, with their history')).toBeTruthy()
  expect(within(dialog).getByText('1 record history row beyond the cap')).toBeTruthy()
  expect(within(dialog).getByText('2 copies of withdrawn publications, removed with the release')).toBeTruthy()
  expect(within(dialog).getByText('1 audit log event older than the audit retention')).toBeTruthy()
  const confirm = within(dialog).getByRole('button', { name: 'Release hold' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)

  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() =>
    expect(posts(calls).find((c) => c.path.endsWith('/release'))?.body).toEqual({
      receipt: {
        counts: { audit_events: 1, deleted_records: 3, history_rows: 1, publication_copies: 2 },
        receipt: 'mac-1',
      },
      shown: { audit_events: 1, deleted_records: 3, history_rows: 1, publication_copies: 2 },
      password: 'secret',
      code: '',
    }),
  )
  expect(await screen.findByText('Legal hold released')).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a range release counts audit events, and a release that lets nothing go says so', async () => {
  server([range({ released_at: null })], {
    [`POST ${BASE}/8/release-preview`]: { body: preview({ audit_events: 120 }) },
  })
  render(<LegalHoldsTab workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^Release the hold on Audit log from/ }))
  expect(await screen.findByText('120 audit log events older than the audit retention')).toBeTruthy()
  cleanup()

  server([hold()], { [`POST ${BASE}/7/release-preview`]: { body: preview() } })
  const dialog = await openRelease()
  expect(await within(dialog).findByText('Releasing this hold lets no cleanup remove anything right now.')).toBeTruthy()
  expect(within(dialog).queryByText(/audit log event/)).toBeNull()
})

test('when what would be removed has grown, the refusal is shown and the preview is counted again', async () => {
  let previews = 0
  const calls = server([hold()], {
    [`POST ${BASE}/7/release-preview`]: () => {
      previews += 1
      return { body: preview({ deleted_records: previews === 1 ? 3 : 5 }) }
    },
    [`POST ${BASE}/7/release`]: {
      status: 409,
      body: { error: 'grown', code: 'legal_hold_release_confirmation_required' },
    },
  })
  const dialog = await openRelease()
  await within(dialog).findByText('3 deleted records, with their history')
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Release hold' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  expect(
    await within(dialog).findByText(/The counts have changed. Check the new counts and confirm again/),
  ).toBeTruthy()
  expect(await within(dialog).findByText('5 deleted records, with their history')).toBeTruthy()
  expect(posts(calls).filter((c) => c.path.endsWith('/release-preview'))).toHaveLength(2)
  expect(screen.getByRole('dialog', { name: 'Release the hold on Team' })).toBeTruthy()
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
})

test('when another admin released the hold meanwhile, the dialog closes and the holds are loaded again', async () => {
  let loads = 0
  server([hold()], {
    [`GET ${BASE}`]: () => {
      loads += 1
      return { body: { holds: loads === 1 ? [hold()] : [hold({ released_at: '2026-12-21T09:00:00.000Z' })] } }
    },
    [`POST ${BASE}/7/release-preview`]: { body: preview() },
    [`POST ${BASE}/7/release`]: { status: 409, body: { error: 'done', code: 'legal_hold_released' } },
  })
  const dialog = await openRelease()
  await within(dialog).findByText(/lets no cleanup remove anything/)
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Release hold' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(await screen.findByText('This legal hold was released already.')).toBeTruthy()
  await waitFor(() => expect(loads).toBe(2))
  expect(await screen.findByText('No legal hold in force')).toBeTruthy()
})

test('a server with no key says the preview is unavailable and releases nothing', async () => {
  const calls = server([hold()], {
    [`POST ${BASE}/7/release-preview`]: {
      status: 503,
      body: { error: 'no key', code: 'legal_hold_release_unavailable' },
    },
  })
  const dialog = await openRelease()
  expect(await within(dialog).findByText(/has no server key/)).toBeTruthy()
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  expect((within(dialog).getByRole('button', { name: 'Release hold' }) as HTMLButtonElement).disabled).toBe(true)
  expect(posts(calls).filter((c) => c.path.endsWith('/release'))).toEqual([])
})

test('the screen reads in Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  server([hold()])
  render(<LegalHoldsTab workspace={1} />)
  expect(await screen.findByRole('table', { name: 'Retenções legais em vigor' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Liberar a retenção de Team' })).toBeTruthy()
})

test('in Portuguese a release with nothing to count says so in the plural', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  server([hold()], {
    [`POST ${BASE}/7/release-preview`]: { body: preview({ deleted_records: 1, publication_copies: 0 }) },
  })
  render(<LegalHoldsTab workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Liberar a retenção de Team' }))
  const dialog = await screen.findByRole('dialog', { name: 'Liberar a retenção de Team' })
  expect(await within(dialog).findByText('1 registro apagado, com o histórico')).toBeTruthy()
  expect(within(dialog).getByText('0 linhas de histórico de registros acima do limite')).toBeTruthy()
  expect(within(dialog).getByText('0 cópias de publicações retiradas, removidas com a liberação')).toBeTruthy()
})

test('a held space shows the note, and a space under no hold, or an older generation of its number, shows nothing', async () => {
  server([hold(), hold({ id: 11, space_id: 5, space_generation: 2 })])
  render(<SpaceHoldNote workspace={1} space={4} />)
  expect(await screen.findByText('Under legal hold')).toBeTruthy()
  expect(screen.getByText(/A legal hold is in force on this space/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open legal holds' }).getAttribute('href')).toContain('legal-holds')
  cleanup()

  server([hold({ space_generation: 30 }), range()])
  const { container } = render(<SpaceHoldNote workspace={1} space={4} />)
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  await act(async () => {})
  expect(container.textContent).toBe('')
})
