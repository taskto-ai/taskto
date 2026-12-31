// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge, overview } from '../test/desktopPanelBridge'
import { type Bridge, bridgeOver, UPDATE_REASONS, UPDATE_STATES, type Update } from './bridge'
import { Updates } from './Updates'

vi.mock('../i18n/source', () => import('./catalog'))

beforeEach(() => setPreferences({ user: 'en' }))
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const at = (change: Partial<Update>): Update => ({ ...overview().update, ...change })
const show = (change: Partial<Update>, bridge: Partial<Bridge> = {}) =>
  render(<Updates bridge={fakeBridge(bridge)} update={at(change)} refresh={async () => {}} />)
const said = () =>
  screen
    .getAllByRole('status')
    .map((part) => part.textContent)
    .join('')
const click = (name: string) => act(async () => fireEvent.click(screen.getByRole('button', { name })))

test('a check and a restart are offered only when they can do something', async () => {
  const checkForUpdates = vi.fn(async () => {})
  const restartToUpdate = vi.fn(async () => {})
  show({ state: 'current' }, { checkForUpdates })
  expect(screen.getByText('Version v1.2.0')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Restart to update' })).toBeNull()
  await click('Check now')
  expect(checkForUpdates).toHaveBeenCalledOnce()
  cleanup()
  show({ state: 'waiting', reason: 'work', available: 'v1.3.0' }, { restartToUpdate })
  expect(screen.getByText('v1.3.0 is out')).toBeTruthy()
  expect(said()).toContain('waits until nothing runs')
  await click('Restart to update')
  expect(restartToUpdate).toHaveBeenCalledOnce()
})

test('an app that can’t update itself offers nothing', () => {
  show({ version: 'dev', state: 'unsupported' })
  expect(screen.queryByRole('button')).toBeNull()
  expect(screen.queryByRole('switch')).toBeNull()
})

test('a system package shows its commands and the release', async () => {
  const openRelease = vi.fn(async () => {})
  show({ state: 'manual', reason: 'deb', available: 'v1.3.0', command: 'sudo apt install ./a.deb' }, { openRelease })
  expect(screen.getByText('sudo apt install ./a.deb')).toBeTruthy()
  await click('Open the release')
  expect(openRelease).toHaveBeenCalledOnce()
})

test('the switch turns automatic updates off', async () => {
  const setAutoUpdates = vi.fn(async () => {})
  show({}, { setAutoUpdates })
  const box = screen.getByLabelText<HTMLInputElement>('Update by itself when nothing runs')
  expect(box.checked).toBe(true)
  await act(async () => fireEvent.click(box))
  expect(setAutoUpdates).toHaveBeenCalledWith(false)
})

test('settings that can’t be read are said, with updates off', () => {
  show({ auto: false, unread: true })
  expect(screen.getByText(/settings couldn’t be read, so automatic updates are off/)).toBeTruthy()
  expect(screen.getByLabelText<HTMLInputElement>('Update by itself when nothing runs').checked).toBe(false)
  cleanup()
  show({ auto: false })
  expect(screen.queryByText(/couldn’t be read/)).toBeNull()
})

test.each(['en', 'pt-BR'])('every state and reason has words in %s', async (language) => {
  await act(() => setPreferences({ user: language }))
  for (const state of UPDATE_STATES) {
    show({ state, available: 'v1.3.0' })
    expect(said()).not.toMatch(/panel\.|^$/)
    cleanup()
  }
  const all = UPDATE_REASONS.map((reason) => {
    show({ state: 'failed', reason, available: 'v1.3.0' })
    const text = said()
    cleanup()
    return text
  })
  expect(new Set(all).size).toBe(UPDATE_REASONS.length)
  expect(all.join(' ')).not.toContain('panel.')
})

test('a state or a reason the page doesn’t know is refused', async () => {
  const read = (change: object) =>
    bridgeOver(async () => ({ ...overview(), update: { ...overview().update, ...change } })).overview()
  expect((await read({ state: 'failed', reason: 'expired' })).update.reason).toBe('expired')
  await expect(read({ state: 'exploded' })).rejects.toThrow('unexpected_reply')
  await expect(read({ reason: 'because' })).rejects.toThrow('unexpected_reply')
})

test('the update flies while installing and lands only on a ready release or a confirmed restart', () => {
  const bridge = fakeBridge()
  const section = (change: Partial<Update>) => <Updates bridge={bridge} update={at(change)} refresh={async () => {}} />
  const { container, rerender } = render(section({ state: 'downloading' }))
  expect(container.querySelectorAll('.ui-spinner')).toHaveLength(1)
  rerender(section({ state: 'ready', available: 'v1.3.0' }))
  expect(container.querySelector('.ui-plane-landing')).toBeTruthy()
  rerender(section({ state: 'installing', available: 'v1.3.0' }))
  expect(container.querySelector('.ui-plane:not(.ui-plane-landing)')).toBeTruthy()
  expect(container.querySelector('.ui-spinner')).toBeNull()
  for (const state of ['failed', 'waiting', 'current', 'unchecked'] as const) {
    rerender(section({ state }))
    expect(container.querySelector('.ui-plane')).toBeNull()
  }
  const success = { restarted: true, state: 'unchecked' } as const
  rerender(section(success))
  const landed = container.querySelector('.ui-plane-landing')
  expect(landed).toBeTruthy()
  expect(screen.getByText('Updated to v1.2.0.')).toBeTruthy()
  rerender(section(success))
  expect(container.querySelector('.ui-plane-landing')).toBe(landed)
})
