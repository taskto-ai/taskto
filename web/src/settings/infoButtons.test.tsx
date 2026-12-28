// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { translatorFor } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { readLocale } from '../test/locales'
import { type Area, areasFor, tabsOf } from './areas'
import { loadReport } from './capacityLoadFixtures'
import { SettingsPage } from './SettingsPage'
import { filterTabs } from './tabSearch'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const page = (area: Area, tab: string) => render(<SettingsPage me={me} workspace={admin} area={area} tab={tab} />)

async function opens(name: string, text: RegExp) {
  const button = await screen.findByRole('button', { name })
  const panel = document.getElementById(button.getAttribute('aria-controls') ?? '') as HTMLElement
  expect(within(panel).getByText(text)).toBeTruthy()
  expect(screen.getAllByText(text)).toHaveLength(1)
  expect(button.getAttribute('aria-expanded')).toBe('false')
  expect(panel.hasAttribute('data-open')).toBe(false)
  fireEvent.click(button)
  expect(button.getAttribute('aria-expanded')).toBe('true')
  expect(panel.hasAttribute('data-open')).toBe(true)
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(button.getAttribute('aria-expanded')).toBe('false')
  return button
}

test.each([
  ['settings', 'dictation', 'About Dictation', /turns speech into text/],
  ['settings', 'connections', 'About Cloud files', /send a file reference to a conversation/],
  ['settings', 'skills', 'About Skills', /set of instructions you teach the agent once/],
  ['admin', 'skills', 'About Skills', /set of instructions you teach the agent once/],
  ['admin', 'audit', 'About Audit log', /Security and admin actions in this workspace/],
] as const)('%s %s explains itself from an info button beside its title', async (area, tab, name, text) => {
  fakeFetch({})
  page(area, tab)
  const button = await opens(name, text)
  const row = button.closest('.ui-page-header-title-row') as HTMLElement
  expect(within(row).getByRole('heading', { level: 1 })).toBeTruthy()
})

test('the audit log keeps its filters in view, outside the info button', async () => {
  fakeFetch({})
  page('admin', 'audit')
  const filters = await screen.findByRole('form', { name: 'Filters' })
  expect(filters.closest('.ui-info-tip')).toBeNull()
  expect(filters.closest('details')).not.toBeNull()
})

test('the load figures explain themselves from info buttons, and why a figure is missing stays in view', async () => {
  fakeFetch({
    'GET /api/workspaces/1/capacity/load': { body: loadReport() },
    'GET /api/workspaces/1/capacity': { status: 500, body: { error: 'x', code: 'internal' } },
  })
  page('server', 'capacity')
  await opens('About Load', /after the server’s five-second wait/)
  await opens('About Chats', /Live streams are whiteboards/)
  expect(screen.getByText(/aren’t available when the CLI workers run/).closest('.ui-info-tip')).toBeNull()
  expect(screen.getByText(/a restore could lose up to this much work/).closest('.ui-info-tip')).toBeNull()
})

test.each(['en', 'pt-BR'])('the settings search finds a page by its moved text in %s', (locale) => {
  const t = translatorFor(locale, readLocale(locale))
  const infos = areasFor(me, admin).flatMap((area) => tabsOf(area, me))
  for (const [tab, key] of [
    ['audit', 'settings.audit.help'],
    ['connections', 'settings.connections.aboutText'],
    ['skills', 'settings.skills.intro'],
  ] as const) {
    const hits = filterTabs(infos, t(key), { t, settingHelp: () => undefined, workspaceName: 'Home' })
    expect(hits.map((h) => h.info.tab)).toContain(tab)
  }
})
