// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting, ServerSettings } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { readLocale } from '../test/locales'
import { ServerRestart } from './ServerRestart'
import { ServerTab } from './ServerTab'
import { RESTART_REASONS, valueKind } from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'
const post = 'POST /api/workspaces/1/server-settings/restart'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  endSession()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'record_page_size',
  group: 'retention',
  value: '100',
  source: 'default',
  secret: false,
  editable: true,
  restart_required: true,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
  ...over,
})
const status = (over: Partial<NonNullable<ServerSettings['restart']>> = {}) => ({
  instance: 'one',
  pending: ['record_page_size'],
  providers_pending: false,
  running_turns: 0,
  ...over,
})
const waiting: ServerSettings = {
  settings: [setting({ value: '50', source: 'screen', pending_restart: true })],
  restart: status(),
}
const tick = (ms = 1100) => act(() => vi.advanceTimersByTimeAsync(ms))
const show = (reload: () => void, over = {}) =>
  render(
    <ServerRestart
      workspace={1}
      status={status(over)}
      asking
      locked={false}
      onAsk={() => {}}
      onClose={() => {}}
      reload={reload}
    />,
  )
const restartButton = () => within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Restart now' })

test('saving a setting that needs a restart offers one, and Later leaves it waiting in plain sight', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()], restart: status({ pending: [] }) } },
    [patch]: { body: waiting },
  })
  render(<ServerTab workspace={1} groups={['retention']} />)
  fireEvent.click(await screen.findByRole('button', { name: /^Edit / }))
  expect(screen.queryByText('Restart the server to finish')).toBeNull()
  fireEvent.change(screen.getByLabelText('Saved records per page'), { target: { value: '50' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  const dialog = await screen.findByRole('alertdialog', { name: 'Restart the server now?' })
  expect(dialog.textContent).toContain('Saved records per page')
  expect(dialog.textContent).toContain('unavailable to everyone')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Later' }))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  screen.getByText('Restart the server to finish')
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
})

test('the server is back only when another process answers, whatever fails in between', async () => {
  vi.useFakeTimers()
  const answers = [
    { body: waiting },
    { status: 502, body: null },
    { status: 503, body: null },
    { body: { settings: [], restart: status({ instance: 'two', pending: [] }) } },
  ]
  const calls = fakeFetch({
    [post]: { status: 202, body: { instance: 'one' } },
    [get]: () => answers.shift() ?? { status: 500 },
  })
  const reload = vi.fn()
  show(reload, { running_turns: 2 })
  screen.getByText(
    '2 agent replies are being written. They pause and normally continue after the restart. A coding agent may ask for the message again.',
  )
  fireEvent.click(restartButton())
  await tick(0)
  screen.getByText('Finishing what is running…')
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ instance: 'one' })
  await tick()
  screen.getByText('Finishing what is running…')
  await tick()
  screen.getByText('Starting again…')
  await tick()
  screen.getByText('Starting again…')
  await tick()
  screen.getByText('It is using the settings saved on these pages.')
  expect(reload).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Continue' }))
  expect(reload).toHaveBeenCalledOnce()
})

test('a change that still waits after the restart is named, not called done', async () => {
  vi.useFakeTimers()
  fakeFetch({
    [post]: { status: 202, body: { instance: 'one' } },
    [get]: { body: { ...waiting, restart: status({ instance: 'two' }) } },
  })
  show(() => {})
  fireEvent.click(restartButton())
  await tick(0)
  await tick()
  screen.getByText(/these changes are still waiting: Saved records per page/)
  expect(screen.queryByText('It is using the settings saved on these pages.')).toBeNull()
})

test('a restart that takes long says so and goes on checking', async () => {
  vi.useFakeTimers()
  let back = false
  fakeFetch({
    [post]: { status: 202, body: { instance: 'one' } },
    [get]: () =>
      back
        ? { body: { settings: [], restart: status({ instance: 'two', pending: [] }) } }
        : { status: 502, body: null },
  })
  show(() => {})
  fireEvent.click(restartButton())
  await tick(0)
  await tick(125_000)
  screen.getByText(/taking longer than usual/)
  back = true
  await tick()
  screen.getByText('It is using the settings saved on these pages.')
})

test('a refused restart says why and shows no progress', async () => {
  fakeFetch({
    [post]: { status: 409, body: { error: 'x', code: 'server_restart_refused', params: { reason: 'host_config' } } },
  })
  show(() => {})
  fireEvent.click(restartButton())
  await screen.findByText(/a mistake that would keep the server from starting/)
  expect(screen.queryByText('Restarting the server')).toBeNull()
})

test('every reason has words in both languages', () => {
  for (const tag of ['en', 'pt-BR']) {
    const reasons = readLocale(tag).errors.server_restart_refused_reason
    for (const reason of RESTART_REASONS) expect(typeof reasons[reason], `${tag} ${reason}`).toBe('string')
  }
})

test('the new switches and numbers get their own control', () => {
  for (const name of ['paired_computers', 'computer_terminals', 'browser']) expect(valueKind(name)).toBe('switch')
  for (const name of ['record_max_kib', 'space_deletion_days', 'cli_files_seconds'])
    expect(valueKind(name)).toBe('number')
})

test('a login that ended during the restart loads the page again and claims nothing', async () => {
  vi.useFakeTimers()
  fakeFetch({
    [post]: { status: 202, body: { instance: 'one' } },
    [get]: { status: 401, body: { error: 'not logged in', code: 'not_logged_in' } },
  })
  const reload = vi.fn()
  show(reload)
  fireEvent.click(restartButton())
  await tick(0)
  await tick()
  expect(reload).toHaveBeenCalledOnce()
  expect(screen.queryByText('It is using the settings saved on these pages.')).toBeNull()
})

test('a restart whose answer was lost is still followed until the server is back', async () => {
  vi.useFakeTimers()
  const answers = [
    { status: 502, body: null },
    { body: { settings: [], restart: status({ instance: 'two', pending: [] }) } },
  ]
  fakeFetch({ [post]: { status: 502, body: null }, [get]: () => answers.shift() ?? { status: 500 } })
  show(() => {})
  fireEvent.click(restartButton())
  await tick(0)
  screen.getByText('Restarting the server')
  await tick()
  await tick()
  screen.getByText('It is using the settings saved on these pages.')
})

test('a restart that never reached the server gives the question back with the error', async () => {
  vi.useFakeTimers()
  fakeFetch({ [post]: { status: 502, body: null }, [get]: { body: waiting } })
  show(() => {})
  fireEvent.click(restartButton())
  await tick(0)
  expect(screen.queryByRole('alertdialog')).toBeNull()
  await tick(6000)
  expect(screen.queryByText('Restarting the server')).toBeNull()
  expect(within(screen.getByRole('alertdialog')).getByRole('alert').textContent).not.toBe('')
})

test('a confirmed change the restarted server does not use is named', async () => {
  vi.useFakeTimers()
  fakeFetch({
    [post]: { status: 202, body: { instance: 'one' } },
    [get]: {
      body: { settings: [setting({ saved_ignored: true })], restart: status({ instance: 'two', pending: [] }) },
    },
  })
  show(() => {})
  fireEvent.click(restartButton())
  await tick(0)
  await tick()
  screen.getByText(/these changes are still waiting: Saved records per page/)
})
