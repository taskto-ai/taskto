// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge } from '../test/desktopPanelBridge'
import {
  type Bridge,
  bridgeOver,
  type LocalModel,
  type LocalModelCheck,
  type LocalModelChoice,
  UnexpectedReply,
} from './bridge'
import { LocalModels } from './LocalModels'

vi.mock('../i18n/source', () => import('./catalog'))

beforeEach(() => setPreferences({ user: 'en' }))
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const unsaid = { context: 0, tools: false, images: false }
const off: LocalModel = { on: false, program: '', address: '', key: false, ...unsaid }
const studio: LocalModel = { on: true, program: 'lmstudio', address: '127.0.0.1:1234', key: true, ...unsaid }
const KEY = 'the-key-of-the-test-0001'

function seeing(first: LocalModel, change: Partial<Bridge> = {}, readOnly = false, paired = true) {
  let now = first
  const bridge = fakeBridge({
    localModel: async () => now,
    setLocalModel: vi.fn(async (choice: LocalModelChoice) => {
      now = { ...choice, on: true, key: choice.key !== '' }
    }),
    turnOffLocalModel: vi.fn(async () => {
      now = off
    }),
    checkLocalModel: vi.fn(async (): Promise<LocalModelCheck> => ({ state: 'answers', models: 3 })),
    ...change,
  })
  render(<LocalModels bridge={bridge} readOnly={readOnly} paired={paired} />)
  return bridge
}
const press = async (name: string) => fireEvent.click(await screen.findByRole('button', { name }))

test('a shortcut fills the address in, and nothing is asked or set before it is accepted', async () => {
  const bridge = seeing(off)
  await press('Set up Ollama')
  const dialog = within(await screen.findByRole('dialog', { name: 'Use the models of Ollama' }))
  expect(dialog.getByLabelText<HTMLInputElement>('Address').value).toBe('127.0.0.1:11434')
  expect(dialog.queryByLabelText(/Key/)).toBeNull()
  expect(dialog.getByText(/kept on the taskto.ai server.*gets all of it/)).toBeTruthy()
  expect(bridge.checkLocalModel).not.toHaveBeenCalled()
  expect(bridge.setLocalModel).not.toHaveBeenCalled()
  fireEvent.click(dialog.getByRole('button', { name: 'Use these models' }))
  expect(await screen.findByText('Ollama answers, with 3 models')).toBeTruthy()
  expect(screen.getByText(/turn them on in Settings → Your computers/)).toBeTruthy()
  expect(bridge.setLocalModel).toHaveBeenCalledExactlyOnceWith({
    program: 'ollama',
    address: '127.0.0.1:11434',
    key: '',
    ...unsaid,
  })
  expect(bridge.checkLocalModel).toHaveBeenCalledOnce()
})

test('LM Studio takes a key, which is hidden, forgotten once sent, and never shown', async () => {
  const bridge = seeing(off, { setLocalModel: vi.fn(async () => Promise.reject(new Error('model_key'))) })
  await press('Set up LM Studio')
  const key = await screen.findByLabelText<HTMLInputElement>('Key (optional)')
  expect(key.type).toBe('password')
  expect(screen.getByText(/another device you linked/)).toBeTruthy()
  fireEvent.change(key, { target: { value: KEY } })
  await press('Use these models')
  expect((await screen.findByRole('alert')).textContent).toContain('The key is 16 to 512')
  expect(bridge.setLocalModel).toHaveBeenCalledExactlyOnceWith({
    program: 'lmstudio',
    address: '127.0.0.1:1234',
    key: KEY,
    ...unsaid,
  })
  expect(key.value).toBe('')
  expect(document.body.innerHTML).not.toContain(KEY)
})

test('what is set is shown, is asked only on Check, and can be turned off', async () => {
  const bridge = seeing(studio)
  expect(await screen.findByText('At 127.0.0.1:1234, with a key')).toBeTruthy()
  expect(bridge.checkLocalModel).not.toHaveBeenCalled()
  await press('Check LM Studio')
  expect(await screen.findByText('LM Studio answers, with 3 models')).toBeTruthy()
  await press('Turn off LM Studio')
  await waitFor(() => expect(screen.queryByText('In use')).toBeNull())
  expect(bridge.turnOffLocalModel).toHaveBeenCalledOnce()
  expect(screen.queryByText(/LM Studio answers/)).toBeNull()
})

test.each([
  ['unreachable', 'LM Studio doesn’t answer'],
  ['key', 'LM Studio refused the key'],
  ['slow', 'LM Studio took too long'],
  ['failed', 'The answer isn’t one taskto.ai knows'],
  ['answers', 'LM Studio answers, but has no model to use'],
] as const)('a check that finds %s says so', async (state, text) => {
  seeing(studio, { checkLocalModel: async () => ({ state, models: 0 }) })
  await press('Check LM Studio')
  expect(await screen.findByText(text)).toBeTruthy()
})

test('a protected install is only shown, and no program is offered to install or open', async () => {
  seeing(studio, {}, true)
  await screen.findByText('At 127.0.0.1:1234, with a key')
  expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(['Check'])
  expect(screen.queryByRole('link')).toBeNull()
})

test('a computer that isn’t paired is told to pair first, since pairing forgets a program set before', async () => {
  seeing(off, {}, false, false)
  expect(await screen.findByText(/Pair this computer first/)).toBeTruthy()
  expect(screen.queryAllByRole('button')).toEqual([])
})

test('the app’s replies are read whole or refused, and the key is an argument of one call only', async () => {
  const calls: unknown[][] = []
  const over = (value: unknown) =>
    bridgeOver(async (...args) => {
      calls.push(args)
      return value
    })
  await expect(over(studio).localModel()).resolves.toEqual(studio)
  await expect(over({ state: 'answers', models: 2 }).checkLocalModel()).resolves.toEqual({
    state: 'answers',
    models: 2,
  })
  await over(null).setLocalModel({
    program: 'other',
    address: '127.0.0.1:8080',
    key: KEY,
    context: 65536,
    tools: true,
    images: false,
  })
  await over(null).turnOffLocalModel()
  expect(calls).toEqual([
    ['LocalModel'],
    ['CheckLocalModel'],
    ['SetLocalModel', 'other', '127.0.0.1:8080', KEY, 65536, true, false],
    ['TurnOffLocalModel'],
  ])
  await expect(
    over({ on: true, program: 'other', address: 'a', key: false, context: 9 }).localModel(),
  ).resolves.toEqual({
    on: true,
    program: 'other',
    address: 'a',
    key: false,
    context: 9,
    tools: false,
    images: false,
  })
  await expect(over({ ...studio, key: KEY }).localModel()).rejects.toThrow(UnexpectedReply)
  await expect(over({ state: 'new', models: 0 }).checkLocalModel()).rejects.toThrow(UnexpectedReply)
})

test('another program has no usual address, and what it can do is said by the person or left out', async () => {
  const bridge = seeing(off)
  await press('Set up Another program')
  const dialog = within(await screen.findByRole('dialog', { name: 'Use the models of another program' }))
  const address = dialog.getByLabelText<HTMLInputElement>('Address')
  expect(address.value).toBe('')
  expect(dialog.getByRole<HTMLButtonElement>('button', { name: 'Use these models' }).disabled).toBe(true)
  expect(dialog.getByText(/sends the text on to a cloud/)).toBeTruthy()
  expect(dialog.getByText(/Leave it empty if you don’t know/)).toBeTruthy()
  fireEvent.change(address, { target: { value: 'http://localhost:8080/v1' } })
  await press('Use these models')
  expect(await screen.findByText('Your program answers, with 3 models')).toBeTruthy()
  expect(screen.getByText(/the agent only talks. Choose Change/)).toBeTruthy()
  expect(bridge.setLocalModel).toHaveBeenCalledExactlyOnceWith({
    program: 'other',
    address: '127.0.0.1:8080',
    key: '',
    ...unsaid,
  })
})

test('changing another program sends all of it again, and says the key has to be typed again', async () => {
  const saved = { on: true, program: 'other', address: '127.0.0.1:8080', key: true, context: 65536, tools: true }
  const bridge = seeing({ ...saved, images: false })
  await press('Change Another program')
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(/Type it again to keep it/)).toBeTruthy()
  expect(dialog.getByLabelText<HTMLInputElement>(/^Context size/).value).toBe('65536')
  fireEvent.click(dialog.getByRole('checkbox', { name: /read images/ }))
  fireEvent.change(dialog.getByLabelText('Key (optional)'), { target: { value: KEY } })
  await press('Use these models')
  await screen.findByText('Your program answers, with 3 models')
  expect(bridge.setLocalModel).toHaveBeenCalledExactlyOnceWith({
    program: 'other',
    address: '127.0.0.1:8080',
    key: KEY,
    context: 65536,
    tools: true,
    images: true,
  })
  expect(screen.queryByText(/the agent only talks/)).toBeNull()
})
