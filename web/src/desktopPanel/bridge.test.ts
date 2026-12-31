import { expect, test, vi } from 'vitest'
import { bridgeOver, UnexpectedReply } from './bridge'

const answering = (reply: unknown) => {
  const call = vi.fn(async () => reply)
  return { call, bridge: bridgeOver(call) }
}

const view = {
  server: 'https://taskto.example.com',
  paired: true,
  client: 'running',
  tunnel: 'connected',
  problem: '',
  log: ['a'],
  pending: '',
  offer: 2,
  folders: 2,
  whose: 'valid',
  account: 'ana@taskto.example.com',
  failure: '',
  activity: { paused: true, running: [{ kind: 'turn', name: 'claude', since: 5 }, { kind: 'terminal' }] },
  refuses: 'uac',
  update: {
    version: 'v1.2.0',
    available: '',
    state: 'current',
    reason: '',
    auto: true,
    restarted: false,
    unread: false,
    command: '',
  },
}

test('the overview is read whole, with a name or a start time left out', async () => {
  await expect(answering(view).bridge.overview()).resolves.toEqual({
    ...view,
    activity: {
      paused: true,
      running: [
        { kind: 'turn', name: 'claude', since: 5 },
        { kind: 'terminal', name: '', since: 0 },
      ],
    },
  })
  await expect(answering({ ...view, activity: null }).bridge.overview()).resolves.toMatchObject({ activity: null })
})

test('each method calls the one the app binds, with its arguments in order', async () => {
  const { call, bridge } = answering({ phrase: 'amber river' })
  await expect(bridge.pair('https://a.example', 'CODE')).resolves.toBe('amber river')
  await expect(bridge.acceptPairing(3)).resolves.toBe('amber river')
  await bridge.askWhose(3)
  await bridge.setServer('https://a.example')
  call.mockResolvedValueOnce('/a')
  await expect(bridge.chooseFolder()).resolves.toBe('/a')
  await bridge.addFolder('/a', true)
  await bridge.setSetting('updates', '')
  await bridge.setPaused(true)
  await bridge.setTerminal(false)
  await bridge.moveFromService()
  await bridge.quit()
  expect(call.mock.calls).toEqual([
    ['Pair', 'https://a.example', 'CODE'],
    ['AcceptPairing', 3],
    ['AskWhose', 3],
    ['SetServer', 'https://a.example'],
    ['ChooseFolder'],
    ['AddFolder', '/a', true],
    ['SetSetting', 'updates', ''],
    ['SetPaused', true],
    ['SetTerminal', false],
    ['MoveFromService'],
    ['Quit'],
  ])
})

test('replies are read in the shapes the app gives', async () => {
  await expect(answering({ on: true }).bridge.terminal()).resolves.toBe(true)
  await expect(answering(false).bridge.hasTray()).resolves.toBe(false)
  const asked = answering(true)
  await expect(asked.bridge.pairingOff('https://a.example')).resolves.toBe(true)
  expect(asked.call.mock.calls).toEqual([['PairingOff', 'https://a.example']])
  await expect(answering({ state: 'user', active: true }).bridge.service()).resolves.toEqual({
    state: 'user',
    active: true,
  })
  await expect(answering({ state: 'user', active: false }).bridge.service()).resolves.toEqual({
    state: 'user',
    active: false,
  })
  await expect(answering(null).bridge.folders()).resolves.toEqual([])
  await expect(
    answering([
      { id: '1', mode: 'read-only', label: 'a', path: '/a' },
      { id: '2', mode: 'read-write', label: 'b', path: '/b' },
    ]).bridge.folders(),
  ).resolves.toEqual([
    { id: '1', write: false, label: 'a', path: '/a' },
    { id: '2', write: true, label: 'b', path: '/b' },
  ])
  await expect(
    answering({ ok: false, checks: [{ id: 'clis', status: 'failed', what: 'w' }] }).bridge.checks(),
  ).resolves.toEqual({ ok: false, checks: [{ id: 'clis', status: 'failed', what: 'w', note: '', fix: '' }] })
  const signIn = { cli: 'codex', installed: true, state: 'signed_out' }
  await expect(answering([signIn]).bridge.signIns()).resolves.toEqual([signIn])
})

test('a reply of another shape is refused, never shown as if it were good', async () => {
  await expect(answering('on').bridge.terminal()).rejects.toThrow(UnexpectedReply)
  await expect(answering({ on: 'yes' }).bridge.terminal()).rejects.toThrow(UnexpectedReply)
  await expect(answering(['ok clis']).bridge.checks()).rejects.toThrow(UnexpectedReply)
  await expect(answering({ state: 'user' }).bridge.service()).rejects.toThrow(UnexpectedReply)
  await expect(answering({ state: 'other', active: false }).bridge.service()).rejects.toThrow(UnexpectedReply)
  await expect(answering(undefined).bridge.folders()).rejects.toThrow(UnexpectedReply)
  await expect(answering({ ...view, client: 'lost' }).bridge.overview()).rejects.toThrow(UnexpectedReply)
  await expect(answering([{ key: 'updates', value: 1 }]).bridge.settings()).rejects.toThrow(UnexpectedReply)
  await expect(answering({ phrase: '' }).bridge.pair('a', 'b')).rejects.toThrow('phrase_missing')
})

const rules = {
  state: 'new',
  list: 'a1',
  rules: ['(root) NOPASSWD: /usr/bin/example'],
  defaults: ['env_reset'],
  docker: true,
  reasons: [],
}

test('the sudo rules are read whole, and accepting names the list that was shown', async () => {
  const { call, bridge } = answering(rules)
  await expect(bridge.sudoRules()).resolves.toEqual(rules)
  await bridge.acceptSudoRules('a1', true)
  expect(call.mock.calls).toEqual([['SudoRules'], ['AcceptSudoRules', 'a1', true]])
  await expect(answering({ ...rules, state: 'fine' }).bridge.sudoRules()).rejects.toThrow(UnexpectedReply)
  await expect(answering({ ...rules, docker: undefined }).bridge.sudoRules()).rejects.toThrow(UnexpectedReply)
})
