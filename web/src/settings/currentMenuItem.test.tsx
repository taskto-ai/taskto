// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { usePath } from '../router'
import { fakeFetch } from '../test/fakes'
import { rules } from '../ui/cssValues'
import { type Area, destinationOf, tabsOf } from './areas'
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

beforeEach(() => {
  fakeFetch({})
})
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const css = readFileSync(resolve(__dirname, 'Settings.css'), 'utf8')
const markRule = rules(css).find((r) => r.selector.startsWith('.settings-nav-link[aria-current'))

const PAGES = (['settings', 'admin', 'server'] as const).flatMap((area) =>
  tabsOf(area, operator).map((x) => [area, x.tab, destinationOf(x)] as const),
)

test('the menu item style is the soft mint, for the page and for the destination that holds a tab', () => {
  expect(markRule?.selector).toBe('.settings-nav-link[aria-current]')
  const body = css.slice(css.indexOf(`${markRule?.selector} {`))
  expect(body.slice(0, body.indexOf('}'))).toMatch(/background:\s*var\(--color-accent-soft\)/)
})

test.each(PAGES)(
  'on %s/%s exactly one menu item is marked, and it is the one the style draws',
  async (area, tab, head) => {
    window.history.replaceState(null, '', `/w/1/${area}/${tab}`)
    render(<Screen />)
    await screen.findByRole('heading', { level: 1 })
    const links = [...document.querySelectorAll('.settings-nav-link')]
    const drawn = links.filter((a) => a.matches(markRule?.selector ?? ''))
    expect(drawn.map((a) => a.getAttribute('href'))).toEqual([`/w/1/${area}/${head}`])
    expect(drawn[0]?.getAttribute('aria-current')).toBe(tab === head ? 'page' : 'true')
    const picker = document.querySelector<HTMLSelectElement>('.settings-picker select')
    expect(picker?.value).toBe(head)
  },
)
