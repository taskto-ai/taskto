// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge, overview } from '../test/desktopPanelBridge'
import type { Bridge, Overview } from './bridge'
import { PanelApp } from './PanelApp'

vi.mock('../i18n/source', () => import('./catalog'))

beforeEach(() => setPreferences({ user: 'en' }))
afterEach(async () => {
  cleanup()
  vi.useRealTimers()
  await act(() => setPreferences({ user: null }))
})

const server = 'https://a.example'
const link = (change: Partial<Overview>): Overview =>
  overview({ paired: false, client: 'stopped', activity: null, pending: server, offer: 4, ...change })
const show = (view: () => Overview, bridge: Partial<Bridge> = {}) =>
  render(<PanelApp bridge={fakeBridge({ overview: async () => view(), ...bridge })} />)
const connect = () => screen.queryByRole('button', { name: /^(Connect|Conectar)$/ })

test.each([
  ['en', { whose: 'valid', account: 'ana@a.example' }, /from the account ana@a\.example\./, true],
  ['pt-BR', { whose: 'valid', account: 'ana@a.example' }, /da conta ana@a\.example\./, true],
  ['en', { whose: 'unsupported' }, /too old to say whose account/, true],
  ['pt-BR', { whose: 'unsupported' }, /antigo demais para dizer/, true],
  ['en', { whose: 'refused' }, /doesn’t accept this link any more/, false],
  ['pt-BR', { whose: 'refused' }, /não aceita mais este link/, false],
  ['en', { whose: 'asking' }, /Asking https:\/\/a\.example/, false],
  ['en', { whose: 'unasked' }, /nothing was sent to it/, false],
  ['en', { whose: 'pairing_off' }, /can turn it on/, false],
  ['en', { whose: 'failed', failure: 'asked too often' }, /couldn’t find out.*asked too often/, false],
] as [string, Partial<Overview>, RegExp, boolean][])(
  'in %s, a link that is %o is said plainly, and only a known answer can be accepted',
  async (language, change, says, accepts) => {
    await act(() => setPreferences({ user: language }))
    show(() => link(change))
    await waitFor(() => expect(document.body.textContent).toMatch(says))
    expect(document.body.textContent).toContain(server)
    expect(connect() !== null).toBe(accepts)
  },
)

test('a link to another server is asked about only after the person agrees, and dismissing asks nothing', async () => {
  const askWhose = vi.fn(async () => {})
  const acceptPairing = vi.fn(async () => 'amber river stone')
  const dismissPairing = vi.fn(async () => {})
  show(() => link({ whose: 'unasked' }), { askWhose, acceptPairing, dismissPairing })
  const agree = await screen.findByRole('button', { name: 'Continue' })
  fireEvent.click(screen.getByRole('button', { name: 'Not now' }))
  await waitFor(() => expect(dismissPairing).toHaveBeenCalledWith(4))
  expect(askWhose).not.toHaveBeenCalled()
  fireEvent.click(agree)
  await waitFor(() => expect(askWhose).toHaveBeenCalledExactlyOnceWith(4))
  expect(acceptPairing).not.toHaveBeenCalled()
})

test('a link that replaces the one being read is not asked about by the press that was coming', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view = link({ whose: 'unasked' })
  const askWhose = vi.fn(async () => {})
  show(() => view, { askWhose })
  await screen.findByRole('button', { name: 'Continue' })
  view = link({ whose: 'unasked', pending: 'https://b.example', offer: 5 })
  await act(() => vi.advanceTimersByTimeAsync(1600))
  fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  expect(askWhose).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  await waitFor(() => expect(askWhose).toHaveBeenCalledExactlyOnceWith(5))
})

test.each(['refused', 'pairing_off'] as const)(
  'a link that is %s and replaced another asks for no trust, since nothing can be accepted',
  async (whose) => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let view = link({ whose: 'valid', account: 'ana@a.example' })
    show(() => view)
    await screen.findByRole('button', { name: 'Connect' })
    view = link({ whose, pending: 'https://b.example', offer: 5 })
    await act(() => vi.advanceTimersByTimeAsync(1600))
    expect(document.body.textContent).toContain('https://b.example')
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(document.body.textContent).not.toMatch(/will be able to run agents/)
  },
)
