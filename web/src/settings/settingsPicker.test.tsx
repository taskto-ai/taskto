// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { LOCALES, setPreferences, t } from '../i18n'
import { type BeforeLeave, useBeforeLeave, usePath } from '../router'
import { fakeFetch } from '../test/fakes'
import { type Area, destinationLabel, navTabsOf } from './areas'
import { SettingsPage } from './SettingsPage'

const admin: Workspace = { id: 1, name: 'Example', role: 'admin' }
const operator: Me = {
  user: { id: 1, email: 'person@example.com', name: 'Person' },
  workspaces: [admin],
  can_create_workspace: false,
  is_operator: true,
  has_password: true,
  password_login: true,
  computers: true,
}

const AREAS: Area[] = ['settings', 'admin', 'server']

function Screen({ guard }: { guard?: BeforeLeave }) {
  useBeforeLeave(guard ?? null)
  const [, , , area, tab] = usePath().split('/')
  return <SettingsPage me={operator} workspace={admin} area={area as Area} tab={tab} />
}

beforeEach(() => {
  fakeFetch({})
})
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const picker = () => document.querySelector<HTMLSelectElement>('.settings-picker select')

test.each(LOCALES.flatMap((locale) => AREAS.map((area) => [locale, area] as const)))(
  'in %s the picker of %s names each page by its label alone, and the groups stay the list headings',
  async (locale, area) => {
    await act(() => setPreferences({ user: locale }))
    const tabs = navTabsOf(area, operator)
    window.history.replaceState(null, '', `/w/1/${area}/${tabs[0].tab}`)
    render(<Screen />)
    await screen.findByRole('heading', { level: 1 })
    const select = picker()
    expect(select).not.toBeNull()
    const options = [...(select?.querySelectorAll('option') ?? [])].map((o) => o.textContent)
    expect(options).toEqual(tabs.map((x) => t(destinationLabel(x))))
    const groups = [...(select?.querySelectorAll('optgroup') ?? [])].map((g) => g.label)
    expect(groups).toEqual([...new Set(tabs.map((x) => t(x.group)))])
    expect(select?.getAttribute('aria-label')).toBeTruthy()
  },
)

test('the folded header does not repeat the area sentence, and the server scope line stays', async () => {
  window.history.replaceState(null, '', '/w/1/server/email')
  render(<Screen />)
  await screen.findByRole('heading', { level: 1 })
  const folded = document.querySelector('.settings-picker')
  expect(folded?.querySelector('.settings-nav-description')).toBeNull()
  expect(folded?.querySelector('.settings-server-scope')?.textContent).toBeTruthy()
})

test('choosing a page in the picker goes to it', async () => {
  window.history.replaceState(null, '', '/w/1/admin/general')
  render(<Screen />)
  await screen.findByRole('heading', { level: 1 })
  fireEvent.change(picker() as HTMLSelectElement, { target: { value: 'members' } })
  expect(window.location.pathname).toBe('/w/1/admin/members')
})

test('the picker keeps the current page selected until its leave guard approves', async () => {
  let approve: (() => void) | undefined
  window.history.replaceState(null, '', '/w/1/admin/general')
  render(
    <Screen
      guard={(go) => {
        approve = go
      }}
    />,
  )
  await screen.findByRole('heading', { level: 1 })
  fireEvent.change(picker() as HTMLSelectElement, { target: { value: 'members' } })
  expect(window.location.pathname).toBe('/w/1/admin/general')
  expect(picker()?.value).toBe('general')
  act(() => approve?.())
  expect(window.location.pathname).toBe('/w/1/admin/members')
  expect(picker()?.value).toBe('members')
})
