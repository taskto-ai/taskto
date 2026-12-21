// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AdoptionReport, AdoptionSettings, Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }

const report: AdoptionReport = {
  from: '2026-11-22',
  to: '2026-12-21',
  min_group: 5,
  suppressed: true,
  workspace: null,
  groups: [],
}

const SETTINGS = '/api/workspaces/1/adoption/settings'
const REPORT = '/api/workspaces/1/adoption/report'
const initial: AdoptionSettings = { min_group_size: 5, minutes_per_turn: 5, version: 3 }

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  resetToasts()
})
afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

const open = () =>
  render(
    <>
      <SettingsPage me={me} workspace={admin} tab="adoption" />
      <Toaster />
    </>,
  )

const puts = (calls: Call[]) => calls.filter((c) => c.method === 'PUT')
const reports = (calls: Call[]) => calls.filter((c) => c.path === REPORT)
const groupField = () => screen.findByRole('spinbutton', { name: 'Smallest group shown' }) as Promise<HTMLInputElement>
const minutesField = () => screen.getByRole('spinbutton', { name: 'Minutes saved per reply' }) as HTMLInputElement
const save = () => screen.getByRole('button', { name: 'Save settings' }) as HTMLButtonElement
const type = (field: HTMLInputElement, value: string) => fireEvent.change(field, { target: { value } })

test('the form shows the saved values, says what a lower number would reveal and that the minutes are an estimate', async () => {
  fakeFetch({ [`GET ${SETTINGS}`]: { body: initial }, [`POST ${REPORT}`]: { body: report } })
  open()
  const group = await groupField()
  expect(group.value).toBe('5')
  expect(minutesField().value).toBe('5')
  expect(screen.getByText(/a lower one would reveal what a team of two did/)).toBeTruthy()
  expect(
    screen.getByText(/your own estimate of the minutes one agent reply saves, not something measured/),
  ).toBeTruthy()
  expect(save().disabled).toBe(true)
  expect(screen.getByText('No changes to save')).toBeTruthy()
})

test('a saved change sends the version it read, shows the saved values and reloads the report once', async () => {
  const calls = fakeFetch({
    [`GET ${SETTINGS}`]: { body: initial },
    [`PUT ${SETTINGS}`]: { body: { min_group_size: 8, minutes_per_turn: 12, version: 4 } },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  const group = await groupField()
  await waitFor(() => expect(reports(calls).length).toBe(1))
  type(group, '8')
  type(minutesField(), '12')
  fireEvent.click(save())
  await waitFor(() => expect(puts(calls).length).toBe(1))
  expect(puts(calls)[0].body).toEqual({ min_group_size: 8, minutes_per_turn: 12, version: 3 })
  expect(await screen.findByText('Adoption settings saved')).toBeTruthy()
  await waitFor(() => expect(reports(calls).length).toBe(2))
  expect(reports(calls).every((c) => c.method === 'POST')).toBe(true)
  expect(((await groupField()) as HTMLInputElement).value).toBe('8')
  expect(minutesField().value).toBe('12')
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
  expect(reports(calls).length).toBe(2)
  expect(calls.filter((c) => c.path === SETTINGS && c.method === 'GET').length).toBe(1)
})

test('clearing the minutes sends null, not zero', async () => {
  const calls = fakeFetch({
    [`GET ${SETTINGS}`]: { body: initial },
    [`PUT ${SETTINGS}`]: { body: { min_group_size: 5, minutes_per_turn: null, version: 4 } },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  await groupField()
  type(minutesField(), '')
  fireEvent.click(save())
  await waitFor(() => expect(puts(calls).length).toBe(1))
  expect(puts(calls)[0].body).toEqual({ min_group_size: 5, minutes_per_turn: null, version: 3 })
  await waitFor(() => expect(minutesField().value).toBe(''))
})

test('a group size below the floor is refused in the form and sends nothing', async () => {
  const calls = fakeFetch({ [`GET ${SETTINGS}`]: { body: initial }, [`POST ${REPORT}`]: { body: report } })
  open()
  const group = await groupField()
  type(group, '2')
  expect(await screen.findByText('Enter a whole number from 3 to 1,000.')).toBeTruthy()
  expect(save().disabled).toBe(true)
  fireEvent.submit(group.closest('form') as HTMLFormElement)
  type(group, '1001')
  fireEvent.submit(group.closest('form') as HTMLFormElement)
  type(group, '4.5')
  fireEvent.submit(group.closest('form') as HTMLFormElement)
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
  expect(puts(calls)).toEqual([])
})

test('minutes outside 1 to 240 are refused in the form and sends nothing', async () => {
  const calls = fakeFetch({ [`GET ${SETTINGS}`]: { body: initial }, [`POST ${REPORT}`]: { body: report } })
  open()
  const group = await groupField()
  for (const value of ['0', '241', '-3', '1.5']) {
    type(minutesField(), value)
    expect(await screen.findByText('Leave this empty or enter a whole number from 1 to 240.')).toBeTruthy()
    fireEvent.submit(group.closest('form') as HTMLFormElement)
  }
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
  expect(puts(calls)).toEqual([])
})

test('a value the server refuses shows its translated message and keeps what was typed', async () => {
  fakeFetch({
    [`GET ${SETTINGS}`]: { body: initial },
    [`PUT ${SETTINGS}`]: { status: 400, body: { error: 'x', code: 'adoption_settings_invalid' } },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  const group = await groupField()
  type(group, '9')
  fireEvent.click(save())
  expect(await screen.findByText(/The smallest group shown is from 3 to 1,000 people/)).toBeTruthy()
  expect(group.value).toBe('9')
})

test.each([
  ['admin_only', 'Only a workspace admin can do this.', 403],
  ['token_refused', 'Access tokens can’t be used here: this needs a browser sign-in.', 403],
])('the refusal %s is shown in words', async (code, text, status) => {
  fakeFetch({
    [`GET ${SETTINGS}`]: { body: initial },
    [`PUT ${SETTINGS}`]: { status, body: { error: 'x', code } },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  type(await groupField(), '9')
  fireEvent.click(save())
  expect(await screen.findByText(text)).toBeTruthy()
})

test('a stale version reloads the settings, says so and sends nothing more', async () => {
  const current: AdoptionSettings = { min_group_size: 7, minutes_per_turn: null, version: 4 }
  const calls = fakeFetch({
    [`GET ${SETTINGS}`]: { body: initial },
    [`PUT ${SETTINGS}`]: {
      status: 409,
      body: { error: 'x', code: 'adoption_settings_changed', current },
    },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  const group = await groupField()
  type(group, '9')
  fireEvent.click(save())
  expect(await screen.findByText(/Someone changed the adoption settings since you opened them/)).toBeTruthy()
  await waitFor(() =>
    expect((screen.getByRole('spinbutton', { name: 'Smallest group shown' }) as HTMLInputElement).value).toBe('7'),
  )
  expect(minutesField().value).toBe('')
  expect(puts(calls).length).toBe(1)
  expect(reports(calls).length).toBe(1)
  expect(save().disabled).toBe(true)
})

test('a save that changes nothing sends nothing', async () => {
  const calls = fakeFetch({ [`GET ${SETTINGS}`]: { body: initial }, [`POST ${REPORT}`]: { body: report } })
  open()
  const group = await groupField()
  fireEvent.submit(group.closest('form') as HTMLFormElement)
  type(group, '6')
  type(group, '5')
  expect(save().disabled).toBe(true)
  fireEvent.submit(group.closest('form') as HTMLFormElement)
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
  expect(puts(calls)).toEqual([])
})

test('a double click on Save sends one request', async () => {
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    [`GET ${SETTINGS}`]: { body: initial },
    [`PUT ${SETTINGS}`]: async () => {
      await gate
      return { body: { min_group_size: 6, minutes_per_turn: 5, version: 4 } }
    },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  type(await groupField(), '6')
  const button = save()
  fireEvent.click(button)
  fireEvent.click(button)
  release()
  await waitFor(() => expect(puts(calls).length).toBe(1))
  await screen.findByText('Adoption settings saved')
  expect(puts(calls).length).toBe(1)
})

test('the form is in Portuguese for a Portuguese reader', async () => {
  fakeFetch({ [`GET ${SETTINGS}`]: { body: initial }, [`POST ${REPORT}`]: { body: report } })
  await act(() => setPreferences({ user: 'pt-BR' }))
  open()
  expect(await screen.findByRole('spinbutton', { name: 'Menor grupo exibido' })).toBeTruthy()
  expect(screen.getByRole('spinbutton', { name: 'Minutos poupados por resposta' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Salvar configurações' })).toBeTruthy()
})

test('a failed read of the settings is shown as a message and no form appears', async () => {
  fakeFetch({
    [`GET ${SETTINGS}`]: { status: 500, body: { error: 'x', code: 'internal' } },
    [`POST ${REPORT}`]: { body: report },
  })
  open()
  await waitFor(() => expect(document.querySelectorAll('.ui-notice').length).toBeGreaterThan(0))
  expect(screen.queryByRole('spinbutton', { name: 'Smallest group shown' })).toBeNull()
})
