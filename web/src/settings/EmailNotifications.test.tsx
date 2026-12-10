// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { EMAIL_KINDS } from '../notifications/api'
import { fakeFetch } from '../test/fakes'
import { clearToasts } from '../ui/Toast'
import { EmailNotifications } from './EmailNotifications'

const choices = {
  available: true,
  address: { email: 'person@example.com', state: 'verified' },
  kinds: Object.fromEntries(EMAIL_KINDS.map((kind) => [kind, 'off'])),
  digest: { hour: 9, timezone: 'UTC', chosen: true },
}
const path = '/api/workspaces/1/notification-email'

afterEach(() => {
  cleanup()
  clearToasts()
  vi.unstubAllGlobals()
})

test('a saved email choice shows confirmation and the returned value', async () => {
  const calls = fakeFetch({
    [`GET ${path}`]: { body: choices },
    [`PUT ${path}`]: { body: { ...choices, kinds: { ...choices.kinds, card_assigned: 'instant' } } },
  })
  render(<EmailNotifications workspace={1} />)
  const select = await screen.findByLabelText<HTMLSelectElement>('A card was assigned to you')
  fireEvent.change(select, { target: { value: 'instant' } })
  await waitFor(() => expect(select.value).toBe('instant'))
  await screen.findAllByText('Saved')
  expect(calls.find((call) => call.method === 'PUT')?.body).toEqual({ kinds: { card_assigned: 'instant' } })
})

test('a failed choice keeps its previous value and shows the error on that row', async () => {
  fakeFetch({ [`GET ${path}`]: { body: choices }, [`PUT ${path}`]: { status: 500 } })
  render(<EmailNotifications workspace={1} />)
  const select = await screen.findByLabelText<HTMLSelectElement>('A card was assigned to you')
  fireEvent.change(select, { target: { value: 'instant' } })
  await waitFor(() => expect(select.getAttribute('aria-invalid')).toBe('true'))
  expect(select.value).toBe('off')
  const row = select.closest('.ui-field') as HTMLElement
  expect(within(row).getByText(/Something unexpected happened \(error 500\)/i)).toBeTruthy()
  expect(screen.queryByText('Saved')).toBeNull()
})
