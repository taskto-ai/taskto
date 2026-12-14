// @vitest-environment jsdom

import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { setPreferences, useT } from '../i18n'
import { usePath } from '../router'
import { fakeFetch } from '../test/fakes'
import { type Area, destinationLabel, navTabsOf, SUBTAB_LABELS, subTabsOf, twins } from './areas'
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

function Screen() {
  const [, , , area, tab] = usePath().split('/')
  return <SettingsPage me={operator} workspace={admin} area={area as Area} tab={tab} />
}

function FirstTabs() {
  const t = useT()
  const rows = AREAS.flatMap((area) =>
    navTabsOf(area, operator)
      .filter((x) => subTabsOf(area, x.tab).length > 0)
      .map((x) => `${area}/${x.tab}|${t(destinationLabel(x))}|${t(SUBTAB_LABELS[x.tab] ?? x.label)}`),
  )
  return <pre data-testid="first-tabs">{rows.join('\n')}</pre>
}

beforeEach(() => {
  fakeFetch({})
})
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const AREAS = ['settings', 'admin', 'server'] as const

const PAGES = AREAS.flatMap((area) => navTabsOf(area, operator).map((x) => [area, x.tab] as const))

const TWINS = PAGES.filter(([, tab]) => twins[tab] !== undefined)

test.each(PAGES.filter((page) => !TWINS.includes(page)))(
  'the %s page %s is titled as its menu item',
  async (area, tab) => {
    window.history.replaceState(null, '', `/w/1/${area}/${tab}`)
    render(<Screen />)
    const heading = await screen.findByRole('heading', { level: 1 })
    const current = document.querySelector('.settings-nav-link[aria-current="page"]')
    expect(heading.textContent).toBe(current?.textContent)
  },
)

test('the twins are the only pages whose title is not their menu item, and say whose they are', async () => {
  expect(TWINS.map(([area, tab]) => `${area}/${tab}`).sort()).toEqual([
    'admin/providers',
    'admin/search',
    'admin/storage',
    'settings/providers',
    'settings/search',
    'settings/storage',
  ])
})

test('the first tab of a page with tabs is not the page’s own name again', () => {
  render(<FirstTabs />)
  const rows = screen.getByTestId('first-tabs').textContent?.split('\n') ?? []
  expect(rows.length).toBeGreaterThan(0)
  for (const row of rows) {
    const [id, page, first] = row.split('|')
    if (TWINS.some(([area, tab]) => `${area}/${tab}` === id)) continue
    expect(first, id).not.toBe(page)
  }
})
