// @vitest-environment jsdom

import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { usePath } from '../router'
import { fakeFetch } from '../test/fakes'
import { type Area, navTabsOf } from './areas'
import { SettingsPage } from './SettingsPage'

const ONE_LINE = 105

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

beforeEach(() => {
  fakeFetch({})
})
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const AREAS = ['settings', 'admin', 'server'] as const

const PAGES = AREAS.flatMap((area) => navTabsOf(area, operator).map((x) => [area, x.tab] as const))

for (const locale of ['en', 'pt-BR']) {
  test.each(PAGES)(`${locale}: the %s page %s opens with at most one short line`, async (area, tab) => {
    await act(() => setPreferences({ user: locale }))
    window.history.replaceState(null, '', `/w/1/${area}/${tab}`)
    render(<Screen />)
    await screen.findByRole('heading', { level: 1 })
    const helps = document.querySelectorAll('.ui-page-header-help')
    expect(helps.length).toBeLessThanOrEqual(1)
    for (const help of helps) expect(help.textContent?.length ?? 0).toBeLessThanOrEqual(ONE_LINE)
  })
}
