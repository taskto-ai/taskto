// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { type ReactNode, useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ConversationListItem } from '../api'
import { focusedTab, type Layout, setSide, single } from '../desk/layout'
import { PlaceSideContext } from '../router'
import { beginSession, endSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { ConversationsPage } from './ConversationsPage'

const item = (id: number, title: string): ConversationListItem => ({
  id,
  workspace_id: 1,
  title,
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  running: false,
  pending_questions: 0,
  state_unknown: false,
  model: null,
})

let saved: Layout[] = []

function Desk({ start, children }: { start: Layout; children: ReactNode }) {
  const [layout, setLayout] = useState(start)
  const tab = focusedTab(layout) as NonNullable<ReturnType<typeof focusedTab>>
  const value = {
    side: tab.side,
    setSide: (next: { collapsed: boolean; width: number }) =>
      setLayout((l) => {
        const changed = setSide(l, tab.id, next).layout
        if (changed !== l) saved.push(changed)
        return changed
      }),
  }
  return <PlaceSideContext.Provider value={value}>{children}</PlaceSideContext.Provider>
}

const page = (open?: string) => <ConversationsPage workspace={1} open={open} streams={fakeStreams().factory} />

const startLayout = (side?: { collapsed: boolean; width: number }): Layout => {
  const l = single('/w/1/conversations')
  const tab = focusedTab(l) as NonNullable<ReturnType<typeof focusedTab>>
  return side ? setSide(l, tab.id, side).layout : l
}

const stubPhone = (phone: boolean) =>
  vi.stubGlobal('matchMedia', (q: string) => ({
    matches: phone && q === '(max-width: 48rem)',
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))

const hide = () =>
  within(screen.getByRole('region', { name: 'Conversations' })).getByRole('button', { name: 'Hide list' })
const show = () => screen.getByRole('button', { name: 'Show list' })
const separator = () => screen.getByRole('separator', { name: 'Resize the conversations list' })

beforeEach(() => {
  saved = []
  window.history.replaceState(null, '', '/w/1/conversations')
  beginSession(1)
  claimDrafts(1)
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'One'), item(2, 'Two')] } } })
  stubPhone(false)
})
afterEach(() => {
  cleanup()
  endSession()
  forgetDrafts()
  vi.unstubAllGlobals()
})

test('the list collapses to a rail and expands again, and focus follows to the control that replaces the one used', async () => {
  render(<Desk start={startLayout()}>{page()}</Desk>)
  await screen.findByText('One')
  fireEvent.click(hide())
  expect(screen.queryByRole('link', { name: /One/ })).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(show()))
  expect(screen.queryByRole('separator')).toBeNull()
  fireEvent.click(show())
  expect(await screen.findByRole('link', { name: /One/ })).toBeTruthy()
  await waitFor(() => expect(document.activeElement).toBe(hide()))
})

test('collapsing keeps the open conversation mounted, the same elements and no new reads of it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/1')
  const { container } = render(<Desk start={startLayout()}>{page('1')}</Desk>)
  await screen.findByText('One')
  const chat = container.querySelector('.ui-chat') as HTMLElement
  expect(chat).not.toBeNull()
  fireEvent.click(hide())
  await screen.findByRole('button', { name: 'Show list' })
  expect(container.querySelector('.ui-chat')).toBe(chat)
  fireEvent.click(show())
  await screen.findByRole('link', { name: /One/ })
  expect(container.querySelector('.ui-chat')).toBe(chat)
})

test('the choice is saved in the desk’s layout with the tab, and a saved choice is what the page starts with', async () => {
  render(<Desk start={startLayout({ collapsed: true, width: 420 })}>{page()}</Desk>)
  await screen.findByRole('button', { name: 'Show list' })
  expect(screen.queryByRole('link', { name: /One/ })).toBeNull()
  fireEvent.click(show())
  await screen.findByText('One')
  const last = saved.at(-1) as Layout
  expect(focusedTab(last)?.side).toEqual({ collapsed: false, width: 420 })
  expect(separator().getAttribute('aria-valuenow')).toBe('420')
})

test('the separator moves by sixteen with the arrows, to the limits with Home and End, and never past them', async () => {
  render(<Desk start={startLayout({ collapsed: false, width: 300 })}>{page()}</Desk>)
  await screen.findByText('One')
  const bar = separator()
  fireEvent.keyDown(bar, { key: 'ArrowRight' })
  expect(separator().getAttribute('aria-valuenow')).toBe('316')
  fireEvent.keyDown(bar, { key: 'ArrowLeft' })
  fireEvent.keyDown(bar, { key: 'ArrowLeft' })
  expect(separator().getAttribute('aria-valuenow')).toBe('284')
  fireEvent.keyDown(bar, { key: 'End' })
  expect(separator().getAttribute('aria-valuenow')).toBe('600')
  fireEvent.keyDown(bar, { key: 'ArrowRight' })
  expect(separator().getAttribute('aria-valuenow')).toBe('600')
  fireEvent.keyDown(bar, { key: 'Home' })
  fireEvent.keyDown(bar, { key: 'ArrowLeft' })
  expect(separator().getAttribute('aria-valuenow')).toBe('200')
  expect(focusedTab(saved.at(-1) as Layout)?.side).toEqual({ collapsed: false, width: 200 })
})

test('in a right-to-left page the arrows are mirrored', async () => {
  render(
    <div dir="rtl" style={{ direction: 'rtl' }}>
      <Desk start={startLayout({ collapsed: false, width: 300 })}>{page()}</Desk>
    </div>,
  )
  await screen.findByText('One')
  fireEvent.keyDown(separator(), { key: 'ArrowLeft' })
  expect(separator().getAttribute('aria-valuenow')).toBe('316')
  fireEvent.keyDown(separator(), { key: 'ArrowRight' })
  fireEvent.keyDown(separator(), { key: 'ArrowRight' })
  expect(separator().getAttribute('aria-valuenow')).toBe('284')
})

test('dragging the separator sets the width from where the pointer moved', async () => {
  render(<Desk start={startLayout({ collapsed: false, width: 300 })}>{page()}</Desk>)
  await screen.findByText('One')
  const bar = separator()
  fireEvent.pointerDown(bar, { button: 0, pointerId: 1, clientX: 300 })
  fireEvent.pointerMove(bar, { pointerId: 1, clientX: 380 })
  expect(separator().getAttribute('aria-valuenow')).toBe('380')
  fireEvent.pointerMove(bar, { pointerId: 1, clientX: 5000 })
  expect(separator().getAttribute('aria-valuenow')).toBe('600')
  fireEvent.pointerUp(bar, { pointerId: 1 })
  fireEvent.pointerMove(bar, { pointerId: 1, clientX: 100 })
  expect(separator().getAttribute('aria-valuenow')).toBe('600')
})

test('outside a desk the page still collapses and resizes, in memory', async () => {
  render(page())
  await screen.findByText('One')
  fireEvent.keyDown(separator(), { key: 'ArrowRight' })
  expect(separator().getAttribute('aria-valuenow')).toBe('336')
  fireEvent.click(hide())
  await screen.findByRole('button', { name: 'Show list' })
  fireEvent.click(show())
  await screen.findByText('One')
  expect(separator().getAttribute('aria-valuenow')).toBe('336')
})

test('on a phone the list stays whole: no collapse button, no separator, and a saved collapse does not show a rail', async () => {
  stubPhone(true)
  render(<Desk start={startLayout({ collapsed: true, width: 300 })}>{page()}</Desk>)
  await screen.findByText('One')
  expect(screen.queryByRole('button', { name: 'Hide list' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Show list' })).toBeNull()
  expect(screen.queryByRole('separator')).toBeNull()
})

test('an empty list lands a paper plane on a phone, where the list is the whole screen', async () => {
  stubPhone(true)
  fakeFetch({ 'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [] } } })
  const { container } = render(<Desk start={startLayout()}>{page()}</Desk>)
  fireEvent.click(await screen.findByRole('radio', { name: 'Archived' }))
  await waitFor(() => expect(container.querySelectorAll('.ui-plane-landing')).toHaveLength(1))
})
