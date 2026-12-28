// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge, overview } from '../test/desktopPanelBridge'
import type { Bridge, Overview, SudoRules } from './bridge'
import { PanelApp } from './PanelApp'

vi.mock('../i18n/source', () => import('./catalog'))

beforeEach(() => setPreferences({ user: 'en' }))
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const waiting: SudoRules = {
  state: 'new',
  list: 'mark-one',
  rules: ['(root) NOPASSWD: /usr/bin/example-dns', '(root) NOPASSWD: /usr/bin/example-clock'],
  defaults: ['env_reset'],
  docker: false,
  reasons: [],
}
const show = (found: SudoRules, view: Partial<Overview> = {}, change: Partial<Bridge> = {}) =>
  render(
    <PanelApp bridge={fakeBridge({ overview: async () => overview(view), sudoRules: async () => found, ...change })} />,
  )
const unpaired: Partial<Overview> = { paired: false, client: 'stopped', activity: null }
const accepting = () => screen.findByRole('button', { name: 'Accept this list' })

test.each([
  ['en', 'Read this list before agents work here', 'restricted mode', 'Accept this list', 'docker group'],
  [
    'pt-BR',
    'Leia esta lista antes de os agentes trabalharem aqui',
    'modo restrito',
    'Aceitar esta lista',
    'grupo docker',
  ],
])(
  'in %s the exact list, the choice and the docker group are shown together',
  async (user, title, choice, accept, docker) => {
    await act(() => setPreferences({ user }))
    show({ ...waiting, docker: true }, unpaired)
    expect((await screen.findByText(title)).closest('[role]')?.textContent).toContain(choice)
    for (const line of [...waiting.rules, ...waiting.defaults]) expect(screen.getByText(line)).toBeTruthy()
    expect(screen.getByText((text) => text.includes(docker) && !text.includes('.'))).toBeTruthy()
    expect(screen.getByRole('button', { name: accept })).toBeTruthy()
  },
)

test.each([
  ['en', 'Accept the docker group', /can use Docker too/],
  ['pt-BR', 'Aceitar o grupo docker', /também pode usar o Docker/],
])('in %s the docker group alone is shown and accepted, with no word of commands', async (user, accept, why) => {
  await act(() => setPreferences({ user }))
  const acceptSudoRules = vi.fn(async () => {})
  show({ ...waiting, rules: [], defaults: [], docker: true }, unpaired, { acceptSudoRules })
  const button = await screen.findByRole('button', { name: accept })
  expect(screen.getByText(why)).toBeTruthy()
  expect(screen.queryByText(/commands below|comandos abaixo|no longer|não tem mais/)).toBeNull()
  fireEvent.click(button)
  await waitFor(() => expect(acceptSudoRules).toHaveBeenCalledWith('mark-one', false))
})

test('accepting names the list on screen, and then the computer is shown as restricted', async () => {
  let found = waiting
  const acceptSudoRules = vi.fn(async () => {
    found = { ...waiting, state: 'accepted' }
  })
  show(waiting, unpaired, { sudoRules: async () => found, acceptSudoRules })
  fireEvent.click(await accepting())
  expect(await screen.findByText('Restricted mode')).toBeTruthy()
  expect(acceptSudoRules.mock.calls).toEqual([['mark-one', false]])
  expect(screen.queryByRole('button', { name: 'Accept this list' })).toBeNull()
})

test('a refused acceptance shows why and the list as it is now', async () => {
  let found = waiting
  const acceptSudoRules = vi.fn(async () => {
    found = { ...waiting, list: 'mark-two', rules: ['(root) NOPASSWD: /usr/bin/example-new'] }
    throw new Error('the list changed while you read it: read it again')
  })
  show(waiting, unpaired, { sudoRules: async () => found, acceptSudoRules })
  fireEvent.click(await accepting())
  expect(await screen.findByText('(root) NOPASSWD: /usr/bin/example-new')).toBeTruthy()
  expect(screen.queryByText(waiting.rules[0])).toBeNull()
  expect(screen.getByText('the list changed while you read it: read it again')).toBeTruthy()
})

test('accepting beside running work asks first', async () => {
  const acceptSudoRules = vi.fn(async () => {})
  const activity = { paused: false, running: [{ kind: 'terminal', name: 'shell', since: 5 }] }
  show({ ...waiting, state: 'changed' }, { refuses: 'rules', activity }, { acceptSudoRules })
  expect(await screen.findByText('The list changed, so work stopped here')).toBeTruthy()
  fireEvent.click(await accepting())
  const dialog = await screen.findByRole('alertdialog')
  expect(acceptSudoRules).not.toHaveBeenCalled()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Stop' }))
  await waitFor(() => expect(acceptSudoRules).toHaveBeenCalledWith('mark-one', true))
})

test('rules that are gone are confirmed too', async () => {
  show({ ...waiting, state: 'changed', rules: [], defaults: [] })
  expect(await screen.findByText(/no longer has a command/)).toBeTruthy()
  expect(await screen.findByRole('button', { name: 'Leave restricted mode' })).toBeTruthy()
})

test.each([
  ['refused', 'Agents can’t work with this account'],
  ['unchecked', 'This account couldn’t be checked'],
] as const)('an account that is %s says why and offers nothing to accept', async (state, title) => {
  show({ state, list: '', rules: [], defaults: [], docker: false, reasons: ['it runs a shell'] }, unpaired)
  expect(await screen.findByText(title)).toBeTruthy()
  expect(screen.getByText('it runs a shell')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Accept|Leave/ })).toBeNull()
})

test('pairing that waits for the list says so, and reads the list again', async () => {
  const none: SudoRules = { state: 'none', list: '', rules: [], defaults: [], docker: false, reasons: [] }
  const sudoRules = vi.fn<Bridge['sudoRules']>().mockResolvedValueOnce(none).mockResolvedValue(waiting)
  const acceptPairing = vi.fn<Bridge['acceptPairing']>().mockRejectedValue(new Error('sudo_rules'))
  show(none, { ...unpaired, pending: 'https://a.example', offer: 1, whose: 'valid' }, { sudoRules, acceptPairing })
  fireEvent.click(await screen.findByRole('button', { name: 'Connect' }))
  expect(await screen.findByText(/Read the list on this page and accept it, then connect again/)).toBeTruthy()
  expect(await accepting()).toBeTruthy()
})

test('an ordinary account and a protected install show nothing of it', async () => {
  const first = show({ ...waiting, state: 'none', rules: [] })
  await screen.findByText('Connected')
  expect(screen.queryByText('Administrator commands')).toBeNull()
  first.unmount()
  show(waiting, {}, { service: async () => ({ state: 'protected', active: true }) })
  await screen.findByRole('tab', { name: 'Access' }).catch(() => null)
  await waitFor(() => expect(screen.queryByText('Administrator commands')).toBeNull())
})
