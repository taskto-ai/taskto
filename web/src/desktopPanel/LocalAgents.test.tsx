// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge } from '../test/desktopPanelBridge'
import { type Bridge, bridgeOver, type LocalAgents as Found, type LocalAgent, UnexpectedReply } from './bridge'
import { LocalAgents } from './LocalAgents'

vi.mock('../i18n/source', () => import('./catalog'))

beforeEach(() => setPreferences({ user: 'en' }))
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const server = 'https://taskto.example.com'
const agent = (change: Partial<LocalAgent> = {}): LocalAgent => ({
  agent: 'claude',
  state: 'absent',
  found: '',
  mark: '',
  file: '~/.claude.json',
  connect: [`/bin/claude mcp add taskto ${server}/mcp`, '/bin/claude mcp login taskto'],
  remove: [],
  ...change,
})
const seeing = (agents: LocalAgent[], change: Partial<Bridge> = {}, offer: Found['offer'] = 'ready') =>
  render(<LocalAgents bridge={fakeBridge({ agents: async () => ({ server, offer, agents }), ...change })} />)
const button = (name: string | RegExp) => screen.findByRole('button', { name })

test('connecting shows the commands, the file and where the data goes, and only then runs', async () => {
  const connectAgent = vi.fn(async () => {})
  seeing([agent()], { connectAgent })
  fireEvent.click(await button(/Connect.*Claude Code/))
  const dialog = within(await screen.findByRole('alertdialog'))
  for (const line of agent().connect) expect(dialog.getByText(line)).toBeTruthy()
  expect(dialog.getByText(/~\/\.claude\.json/)).toBeTruthy()
  expect(dialog.getByText(/goes to the model that Claude Code uses/)).toBeTruthy()
  expect(connectAgent).not.toHaveBeenCalled()
  fireEvent.click(dialog.getByRole('button', { name: 'Connect' }))
  await waitFor(() => expect(connectAgent).toHaveBeenCalledExactlyOnceWith('claude', server, ''))
})

test('an entry that points elsewhere is named, and replaced only after a yes', async () => {
  const connectAgent = vi.fn(async () => {})
  const found = 'https://other.example/mcp'
  seeing([agent({ agent: 'codex', state: 'elsewhere', found, mark: 'm1' })], { connectAgent })
  expect(await screen.findByText(new RegExp(`points to ${found}`))).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Remove/ })).toBeNull()
  fireEvent.click(await button(/Replace.*Codex/))
  let dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByText(found)).toBeTruthy()
  fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(connectAgent).not.toHaveBeenCalled()
  fireEvent.click(await button(/Replace.*Codex/))
  dialog = within(await screen.findByRole('alertdialog'))
  fireEvent.click(dialog.getByRole('button', { name: 'Replace' }))
  await waitFor(() => expect(connectAgent).toHaveBeenCalledExactlyOnceWith('codex', server, 'm1'))
})

test('removing shows its commands and says that the approval stays on the server', async () => {
  const removeAgent = vi.fn(async () => {})
  seeing([agent({ state: 'signed_in', mark: 'm2', remove: ['/bin/claude mcp remove taskto'] })], { removeAgent })
  fireEvent.click(await button(/Remove.*Claude Code/))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByText('/bin/claude mcp remove taskto')).toBeTruthy()
  expect(dialog.getByText(/revoke it in Settings → Access tokens/)).toBeTruthy()
  fireEvent.click(dialog.getByRole('button', { name: 'Remove' }))
  await waitFor(() => expect(removeAgent).toHaveBeenCalledExactlyOnceWith('claude', server, 'm2'))
})

test('while the browser waits it says so and can be cancelled, and the end is explained', async () => {
  let fail: (error: Error) => void = () => {}
  const connectAgent = () => new Promise<void>((_, reject) => (fail = reject))
  const cancelAgent = vi.fn(async () => fail(new Error('agent_sign_in')))
  seeing([agent()], { connectAgent, cancelAgent })
  fireEvent.click(await button(/Connect.*Claude Code/))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Connect' }))
  expect(await screen.findByText('Approve it in your browser')).toBeTruthy()
  fireEvent.click(await button('Cancel'))
  expect((await screen.findByRole('alert')).textContent).toContain('the sign-in wasn’t finished')
  expect(cancelAgent).toHaveBeenCalledOnce()
  expect(screen.queryByText('Approve it in your browser')).toBeNull()
})

test.each([
  ['en', 'none', /public https address/],
  ['pt-BR', 'none', /endereço https público/],
  ['en', 'unreachable', /network/],
  ['en', 'no_server', /No pairing is needed/],
] as const)('in %s, a server that is %s is explained and nothing can be connected', async (language, offer, text) => {
  await act(() => setPreferences({ user: language }))
  seeing([agent()], {}, offer)
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Claude Code/ })).toBeNull()
})

test.each(['missing', 'script', 'unread'] as const)('an agent that is %s has no button', async (state) => {
  seeing([agent({ state, connect: [] })])
  expect(await screen.findByText('Claude Code')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Claude Code/ })).toBeNull()
})

test('the app’s reply is read whole or refused', async () => {
  const reply = { server, offer: 'ready', agents: [agent()] }
  const calls: unknown[][] = []
  const over = (value: unknown) =>
    bridgeOver(async (...args) => {
      calls.push(args)
      return value
    })
  await expect(over(reply).agents()).resolves.toEqual(reply)
  await over(null).connectAgent('codex', server, 'm')
  await over(null).removeAgent('codex', server, 'm')
  await over(null).cancelAgent()
  expect(calls).toEqual([
    ['Agents'],
    ['ConnectAgent', 'codex', server, 'm'],
    ['RemoveAgent', 'codex', server, 'm'],
    ['CancelAgent'],
  ])
  for (const bad of [
    { ...reply, offer: 'maybe' },
    { ...reply, agents: [agent({ state: 'new' as 'added' })] },
    { ...reply, agents: [{ ...agent(), agent: 'sh' }] },
  ])
    await expect(over(bad).agents()).rejects.toThrow(UnexpectedReply)
})
