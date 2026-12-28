// @vitest-environment jsdom

import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode } from '../api'
import { DeskTerminals, useDeskTerminal } from '../desk/DeskTerminal'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { claimDrafts } from '../uiState'
import { RunsOn, SERVER_PLACE } from './CliPlace'
import { ComputersTab } from './ComputersTab'
import { expectHere, hereComputer, settleHere } from './hereComputer'

const APP = 'Mozilla/5.0 (X11; Linux x86_64) taskto-desktop/1.4.0'
const BROWSER = 'Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0'
const browse = (agent: string) => vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(agent)
const page = document.documentElement
const say = (value: string) => page.setAttribute('data-taskto-computer', value)

const node = (id: number, name: string): ComputerNode => ({
  id,
  name,
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: '',
  install: 'user',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: false,
  last_seen_at: null,
  last_address: null,
  doctor: null,
})
const mine = [node(3, 'Tower'), node(5, 'Laptop')]

beforeEach(() => {
  localStorage.clear()
  beginSession(1)
  claimDrafts(1)
  browse(APP)
})
afterEach(() => {
  cleanup()
  page.removeAttribute('data-taskto-computer')
  endSession()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

async function names() {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: mine, workspaces_off: [] } },
    'GET /api/me/node-jobs': { body: {} },
  })
  render(<ComputersTab user={1} workspaces={[]} hasPassword />)
  await screen.findAllByText(/Laptop$/, { selector: '.computers-name' })
  return shown()
}
const shown = () => [...document.querySelectorAll('.computers-name')].map((n) => n.textContent)

test('in the app the computer it runs on is named and listed first', async () => {
  say('5')
  expect(await names()).toEqual(['This computer: Laptop', 'Tower'])
})

test.each([
  ['a browser', BROWSER, '5'],
  ['an app that says nothing', APP, null],
  ['an app that isn’t paired with this server', APP, 'none'],
  ['a computer that isn’t the person’s', APP, '6'],
  ['a value that is no number', APP, '5 '],
  ['a value that only starts like one', APP, '5e0'],
  ['an empty value', APP, ''],
])('nothing changes for %s', async (_, agent, value) => {
  browse(agent)
  if (value !== null) say(value)
  expect(await names()).toEqual(['Tower', 'Laptop'])
})

test('the page follows the app when it learns, or is no longer, the computer', async () => {
  await names()
  act(() => say('5'))
  await waitFor(() => expect(shown()).toEqual(['This computer: Laptop', 'Tower']))
  act(() => say('none'))
  await waitFor(() => expect(shown()).toEqual(['Tower', 'Laptop']))
})

test('what the app says wins over what the page remembered, which an older app still gets', () => {
  expectHere([{ id: 3 }], Date.now() + 60_000)
  settleHere(mine)
  expect(hereComputer(mine)).toBe(5)
  say('3')
  expect(hereComputer(mine)).toBe(3)
  say('none')
  expect(hereComputer(mine)).toBeNull()
  say('6')
  expect(hereComputer(mine)).toBeNull()
  page.removeAttribute('data-taskto-computer')
  expect(hereComputer([node(3, 'Tower')])).toBeNull()
})

const options = () => screen.getAllByRole('option').map((o) => o.textContent)

test('a coding login’s place lists this computer before the others and saves its own name', () => {
  say('5')
  const onChange = vi.fn()
  render(<RunsOn name="Codex" place={SERVER_PLACE} computers={mine} onChange={onChange} />)
  expect(options().slice(1)).toEqual(['This computer: Laptop', 'Tower'])
  const place = screen.getByRole<HTMLSelectElement>('combobox')
  place.value = '5'
  place.dispatchEvent(new Event('change', { bubbles: true }))
  expect(onChange).toHaveBeenCalledWith({ kind: 'computer', id: 5, name: 'Laptop', online: true })
})

function Controls() {
  const { button, panel } = useDeskTerminal()
  return (
    <>
      {button}
      {panel}
    </>
  )
}

test.each([
  ['this computer', '5', ['This computer: Laptop', 'Tower'], '5'],
  ['the first in the list when the app says nothing it knows', '6', ['Tower', 'Laptop'], '3'],
])('a terminal in a shared folder offers %s first', async (_, told, listed, chosen) => {
  say(told)
  const state = { enabled: true, on: true, computer: 'on', password_needed: false, terminals: [] }
  fakeFetch({
    'GET /api/workspaces/1/terminals': { body: { enabled: false, ids: [] } },
    'GET /api/me/local-terminals': { body: { enabled: false } },
    'GET /api/me/nodes': { body: { nodes: mine, workspaces_off: [] } },
    'GET /api/me/nodes/3/terminals': { body: state },
    'GET /api/me/nodes/5/terminals': { body: state },
    'GET /api/me/nodes/3/folders': { body: { online: true, folders: [] } },
    'GET /api/me/nodes/5/folders': { body: { online: true, folders: [] } },
  })
  render(
    <DeskTerminals workspace={1} user={1} computers>
      <Controls />
    </DeskTerminals>,
  )
  const open = await screen.findByRole('button', { name: /computer/i })
  act(() => open.click())
  const place = await screen.findByLabelText<HTMLSelectElement>('Computer')
  expect([...place.options].map((o) => o.textContent)).toEqual(listed)
  expect(place.value).toBe(chosen)
})
