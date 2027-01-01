// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { App } from '../App'
import { setPreferences } from '../i18n'
import { RAIL, WIDE } from '../media'
import { fakeFetch } from '../test/fakes'
import { SIDEBAR_KEY } from './sidebarCollapsed'
import '../i18n/locales/pt-BR'

const me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
}

const COLLAPSE = 'Collapse the sidebar'
const EXPAND = 'Expand the sidebar'

const listeners = new Set<() => void>()
const screenIs = { now: WIDE }

async function resize(query: string) {
  await act(async () => {
    screenIs.now = query
    for (const f of listeners) f()
  })
}

beforeEach(() => {
  localStorage.clear()
  listeners.clear()
  screenIs.now = WIDE
  vi.stubGlobal('matchMedia', (q: string) => ({
    get matches() {
      return q === screenIs.now
    },
    media: q,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }))
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  })
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const shell = () => document.querySelector('.ui-shell') as HTMLElement
const toggle = (name: string) => screen.getByRole('button', { name })

async function open() {
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
}

test('the desktop sidebar collapses and comes back by one button, which keeps the focus; the page stays', async () => {
  await open()
  const main = screen.getByRole('main')
  const button = toggle(COLLAPSE)
  expect(shell().dataset.sidebar).toBe('full')
  expect(button.getAttribute('aria-expanded')).toBe('true')
  expect(document.getElementById(button.getAttribute('aria-controls') ?? '')).toBe(
    document.querySelector('.ui-shell-sidebar'),
  )

  button.focus()
  fireEvent.click(button)
  expect(shell().dataset.sidebar).toBe('compact')
  expect(toggle(EXPAND)).toBe(button)
  expect(button.getAttribute('aria-expanded')).toBe('false')
  expect(document.activeElement).toBe(button)
  expect(screen.getByRole('main')).toBe(main)
  expect(main.inert).toBeFalsy()

  const nav = screen.getByRole('navigation', { name: 'Sections' })
  expect(within(nav).getByRole('link', { name: 'Boards' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Workspace: Home' })).toBeTruthy()
  expect(document.querySelector('.ui-shell-sidebar .ui-shell-search')).not.toBeNull()

  fireEvent.click(button)
  expect(shell().dataset.sidebar).toBe('full')
  expect(document.activeElement).toBe(button)
})

test('the choice is kept on this device, and expanding forgets it', async () => {
  await open()
  fireEvent.click(toggle(COLLAPSE))
  cleanup()
  await open()
  expect(shell().dataset.sidebar).toBe('compact')
  fireEvent.click(toggle(EXPAND))
  expect(localStorage.getItem(SIDEBAR_KEY)).toBeNull()
  cleanup()
  await open()
  expect(shell().dataset.sidebar).toBe('full')
})

test('with storage refused the button still works', async () => {
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new Error('refused')
  })
  await open()
  fireEvent.click(toggle(COLLAPSE))
  expect(shell().dataset.sidebar).toBe('compact')
})

test('a collapsed desktop changes nothing on a tablet or a phone, and is back when the window is wide again', async () => {
  localStorage.setItem(SIDEBAR_KEY, 'collapsed')
  await open()
  await resize(RAIL)
  expect(screen.queryByRole('button', { name: EXPAND })).toBeNull()
  expect(shell().dataset.sidebar).toBe('compact')
  const rail = within(document.querySelector('.ui-shell-sidebar') as HTMLElement)
  fireEvent.click(rail.getByRole('button', { name: 'Open the menu' }))
  expect(shell().dataset.sidebar).toBe('full')
  expect(shell().dataset.drawer).toBe('open')
  await resize('phone')
  expect(screen.queryByRole('button', { name: EXPAND })).toBeNull()
  expect(shell().dataset.sidebar).toBe('full')
  await resize(WIDE)
  expect(shell().dataset.sidebar).toBe('compact')
  expect(toggle(EXPAND)).toBeTruthy()
})

test('the button is named in Brazilian Portuguese', async () => {
  await open()
  await act(() => setPreferences({ user: 'pt-BR' }))
  fireEvent.click(toggle('Recolher a barra lateral'))
  expect(toggle('Expandir a barra lateral')).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})
