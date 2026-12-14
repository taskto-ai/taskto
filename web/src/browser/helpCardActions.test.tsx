// @vitest-environment jsdom

import { act, cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import type { Where } from './computers'
import { HelpCard } from './HelpCard'

afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const help = { reason: 'login', message: 'Sign in to the bank, then press Done.' }

function card(where: Where, canTakeOver: boolean, takenOver = false) {
  render(
    <HelpCard
      help={help}
      conversation="/c"
      where={where}
      canTakeOver={canTakeOver}
      takenOver={takenOver}
      onTakeOver={vi.fn()}
      onAnswered={vi.fn()}
    />,
  )
  return screen.getByRole('region', { name: 'The agent needs you in the browser' })
}

const primaries = (region: HTMLElement) =>
  within(region)
    .getAllByRole('button')
    .filter((b) => b.classList.contains('ui-button-primary'))
    .map((b) => b.textContent)

const mac: Where = { kind: 'computer', name: 'Mac', online: true, gone: false }

test.each([
  ['the live view is available', { kind: 'server' } as Where, true, false, ['Take over']],
  ['the person has taken over', { kind: 'server' } as Where, true, true, ['Done']],
  ['the live view is unavailable', { kind: 'server' } as Where, false, false, ['Done']],
  ['the browser is on a computer', mac, false, false, ['Done']],
  ['the place is unknown', null, false, false, ['Done']],
])('exactly one button is primary when %s', (_state, where, canTakeOver, takenOver, expected) => {
  const region = card(where, canTakeOver, takenOver)
  expect(primaries(region)).toEqual(expected)
})

test('Not now is never the primary action and stays the quiet one', () => {
  const region = card({ kind: 'server' }, true)
  const notNow = within(region).getByRole('button', { name: 'Not now' })
  expect(notNow.classList.contains('ui-button-ghost')).toBe(true)
})

test('the card says it in one line and keeps the explanations on the buttons', () => {
  const region = card({ kind: 'server' }, true)
  expect(within(region).getByText('The agent is waiting for you.')).toBeTruthy()
  expect(region.querySelectorAll('.ui-browser-note')).toHaveLength(1)
  const done = within(region).getByRole('button', { name: 'Done' })
  const notNow = within(region).getByRole('button', { name: 'Not now' })
  expect(done.getAttribute('aria-describedby')).toBeTruthy()
  expect(document.getElementById(done.getAttribute('aria-describedby') ?? '')?.textContent).toBe(
    'Done lets you write a message to the conversation.',
  )
  expect(document.getElementById(notNow.getAttribute('aria-describedby') ?? '')?.textContent).toBe(
    'Not now sends a message saying you cannot do this now and asks the agent to continue without it or stop.',
  )
})

test('the computer variant keeps its one line and the keyboard order Done, Not now', () => {
  const region = card(mac, false)
  expect(within(region).getByText('Look at the browser window on Mac, then press Done.')).toBeTruthy()
  expect(region.querySelectorAll('.ui-browser-note')).toHaveLength(1)
  expect(
    within(region)
      .getAllByRole('button')
      .map((b) => b.textContent),
  ).toEqual(['Done', 'Not now'])
})

test('the server variant keeps the keyboard order Take over, Done, Not now', () => {
  const region = card({ kind: 'server' }, true)
  expect(
    within(region)
      .getAllByRole('button')
      .map((b) => b.textContent),
  ).toEqual(['Take over', 'Done', 'Not now'])
})

test('the card reads in Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(
    <HelpCard
      help={help}
      conversation="/c"
      where={{ kind: 'server' }}
      canTakeOver
      onTakeOver={vi.fn()}
      onAnswered={vi.fn()}
    />,
  )
  expect(screen.getByText('O agente está esperando por você.')).toBeTruthy()
})
