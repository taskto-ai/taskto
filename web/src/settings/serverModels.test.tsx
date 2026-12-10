// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, renderHook, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { LocalmodelInfo, ServerSetting } from '../api'
import { setPreferences } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { useModelRefresh } from './ServerModels'
import { ServerTab } from './ServerTab'
import { SETTING_GROUPS } from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'

let visibility: DocumentVisibilityState = 'visible'

beforeEach(async () => {
  visibility = 'visible'
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => visibility })
  vi.useFakeTimers({ shouldAdvanceTime: true })
  await setPreferences({ user: null, workspace: null })
  beginSession(1)
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
  resetSession()
})

const MB = 1_000_000

const model = (name: string, state: string, over: Partial<LocalmodelInfo> = {}): LocalmodelInfo => ({
  model: name,
  size_bytes: 600 * MB,
  state,
  ...over,
})

const dictation = (models: LocalmodelInfo[], over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'dictation_local',
  group: 'retention',
  value: 'parakeet-v3',
  source: 'screen',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
  models,
  ...over,
})

const voice = (models: LocalmodelInfo[], over: Partial<ServerSetting> = {}): ServerSetting =>
  dictation(models, { name: 'speech_local', value: 'off', ...over })

const rowOf = (name: string) => {
  const row = screen.getByText(name, { selector: 'code.server-setting-key' }).closest('li')
  if (!row) throw new Error(`no row for ${name}`)
  return row as HTMLElement
}
const edit = (name: string) => {
  const row = rowOf(name)
  fireEvent.click(within(row).getByRole('button', { name: /^Edit / }))
  return row
}
const choose = (row: HTMLElement, label: string, value: string) =>
  fireEvent.change(within(row).getByLabelText(label), { target: { value } })
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const reads = (calls: { method: string }[]) => calls.filter((c) => c.method === 'GET').length

const two = [model('parakeet-v3', 'ready'), model('whistle', 'not_downloaded', { size_bytes: 200 * MB })]

test('each option shows the model size and its state, off included', async () => {
  fakeFetch({ [get]: { body: { settings: [dictation(two)] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  const select = within(row).getByLabelText('Local dictation model') as HTMLSelectElement
  expect([...select.options].map((o) => o.value)).toEqual(['parakeet-v3', 'whistle', 'off'])
  expect([...select.options].map((o) => o.textContent)).toEqual([
    'Parakeet v3 · 25 European languages, including Portuguese (600 MB, Downloaded)',
    'Whistle · 7 languages, without Portuguese (200 MB, Not downloaded)',
    'Off',
  ])
})

test('the list says what each model is: downloaded, downloading with progress, failed', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          dictation([
            model('parakeet-v3', 'downloading', { progress: 0.42 }),
            model('whistle', 'failed', { error_code: 'dictation_local_failed' }),
          ]),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = rowOf('dictation_local')
  expect(within(row).getByText('600 MB · Downloading, 42%')).toBeTruthy()
  const bar = within(row).getByRole('progressbar', { name: 'Download progress of Parakeet v3' }) as HTMLProgressElement
  expect(bar.value).toBeCloseTo(0.42)
  edit('dictation_local')
  expect(within(row).getByText(/Downloading the local speech model failed/)).toBeTruthy()
  expect(within(row).getByText('600 MB · Download failed')).toBeTruthy()
})

test('an unsupported build says so with the platform and cannot be picked', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          voice([
            model('supertonic', 'unavailable', {
              size_bytes: 0,
              error_code: 'speech_local_no_build',
              error_params: { platform: 'plan9/arm' },
            }),
          ]),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local voice for spoken replies')
  const row = edit('speech_local')
  expect(within(row).getByText("The server's voice can't run on plan9/arm.")).toBeTruthy()
  const option = within(row).getByRole('option', {
    name: 'Supertonic · 31 languages (Unavailable on this server)',
  }) as HTMLOptionElement
  expect(option.disabled).toBe(true)
  expect(within(row).getByRole('option', { name: 'Off' })).toBeTruthy()
})

test('a code the screen has no words for still gives a reason for an unavailable model', async () => {
  fakeFetch({
    [get]: {
      body: { settings: [voice([model('supertonic', 'unavailable', { size_bytes: 0, error_code: 'x_new_code' })])] },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local voice for spoken replies')
  expect(within(edit('speech_local')).getByText("This server can't run Supertonic.")).toBeTruthy()
})

test('picking a model that is not downloaded sends nothing; saving says it downloads, and is the one request', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [dictation(two)] } },
    [patch]: {
      body: {
        settings: [
          dictation([model('parakeet-v3', 'ready'), model('whistle', 'ready', { size_bytes: 200 * MB })], {
            value: 'whistle',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  expect(within(row).queryByText(/Saving starts the download/)).toBeNull()
  choose(row, 'Local dictation model', 'whistle')
  expect(within(row).getByText(/Saving starts the download of Whistle \(200 MB\)/)).toBeTruthy()
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(calls.filter((c) => c.method !== 'GET').map((c) => [c.method, c.body])).toEqual([
    ['PATCH', { changes: [{ name: 'dictation_local', value: 'whistle', expected: 'parakeet-v3' }] }],
  ])
})

test('picking a model that is already downloaded makes no promise of a download', async () => {
  fakeFetch({
    [get]: {
      body: { settings: [dictation([model('parakeet-v3', 'ready'), model('whistle', 'ready')], { value: 'whistle' })] },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  choose(row, 'Local dictation model', 'parakeet-v3')
  expect(within(row).queryByText(/Saving starts the download/)).toBeNull()
})

test('off says it removes nothing', async () => {
  fakeFetch({ [get]: { body: { settings: [dictation(two)] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  choose(row, 'Local dictation model', 'off')
  expect(within(row).getByText(/removes no files/)).toBeTruthy()
})

test('a default model that is not downloaded can be saved as it is, which is what starts its download', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [dictation([model('parakeet-v3', 'not_downloaded')], { source: 'default' })] } },
    [patch]: { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0 })])] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  const save = within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(false)
  fireEvent.click(save)
  await screen.findByText('Saved. It is in use now.')
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([
    { changes: [{ name: 'dictation_local', value: 'parakeet-v3', expected: 'parakeet-v3' }] },
  ])
})

test('a saved model that is ready leaves Save off until something changes', async () => {
  fakeFetch({ [get]: { body: { settings: [dictation(two)] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  expect((within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a value the host pins is read-only and says where the host sets it', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [dictation(two, { source: 'host', host_source: 'flag', flag: 'dictation-local', editable: false })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = rowOf('dictation_local')
  expect(within(row).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(within(row).queryByText("Can't be changed here")).toBeNull()
  expect(within(row).getByText('Set on the host with -dictation-local')).toBeTruthy()
})

test('while a model downloads the screen asks again every few seconds and shows the progress', async () => {
  let progress = 0.1
  const calls = fakeFetch({
    [get]: () => {
      progress += 0.2
      return { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress })])] } }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  expect(reads(calls)).toBe(1)
  await pass(2_900)
  expect(reads(calls)).toBe(1)
  await pass(200)
  expect(reads(calls)).toBe(2)
  const bar = screen.getByRole('progressbar') as HTMLProgressElement
  expect(bar.value).toBeCloseTo(0.5)
  await pass(3_000)
  expect(reads(calls)).toBe(3)
  expect((screen.getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.7)
})

test('it stops asking when every download has finished', async () => {
  let state = 'downloading'
  const calls = fakeFetch({
    [get]: () => ({ body: { settings: [dictation([model('parakeet-v3', state, { progress: 0.5 })])] } }),
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  state = 'ready'
  await pass(3_100)
  expect(reads(calls)).toBe(2)
  expect(screen.queryByRole('progressbar')).toBeNull()
  expect(within(rowOf('dictation_local')).getByText('600 MB · Downloaded')).toBeTruthy()
  await pass(60_000)
  expect(reads(calls)).toBe(2)
})

test('nothing downloading means nothing is asked again', async () => {
  const calls = fakeFetch({ [get]: { body: { settings: [dictation(two)] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(120_000)
  expect(reads(calls)).toBe(1)
})

test('a hidden page asks for nothing, and asks at once when it is shown again', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.3 })])] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  visibility = 'hidden'
  document.dispatchEvent(new Event('visibilitychange'))
  await pass(60_000)
  expect(reads(calls)).toBe(1)
  visibility = 'visible'
  document.dispatchEvent(new Event('visibilitychange'))
  await pass(0)
  expect(reads(calls)).toBe(2)
})

test('leaving the screen stops the asking', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.3 })])] } },
  })
  const view = render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  view.unmount()
  await pass(60_000)
  expect(reads(calls)).toBe(1)
})

test('an answer that arrives after another person signed in is dropped', async () => {
  let release: (value: unknown) => void = () => {}
  let n = 0
  fakeFetch({
    [get]: () => {
      n += 1
      if (n === 1) return { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.3 })])] } }
      return new Promise((resolve) => {
        release = resolve
      }) as never
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(3_100)
  beginSession(2)
  release({ body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.9 })])] } })
  await pass(0)
  expect((screen.getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.3)
})

test('a refresh asked before a save never replaces what the save returned', async () => {
  let release: (value: unknown) => void = () => {}
  let reading = 0
  fakeFetch({
    [get]: () => {
      reading += 1
      if (reading === 1)
        return {
          body: {
            settings: [
              dictation([model('parakeet-v3', 'downloading', { progress: 0.3 }), model('whistle', 'not_downloaded')]),
            ],
          },
        }
      return new Promise((resolve) => {
        release = resolve
      }) as never
    },
    [patch]: {
      body: {
        settings: [
          dictation([model('parakeet-v3', 'ready'), model('whistle', 'downloading', { progress: 0.1 })], {
            value: 'whistle',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(3_100)
  const row = edit('dictation_local')
  choose(row, 'Local dictation model', 'whistle')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  release({
    body: {
      settings: [
        dictation([model('parakeet-v3', 'downloading', { progress: 0.9 }), model('whistle', 'not_downloaded')], {
          value: 'whistle',
        }),
      ],
    },
  })
  await pass(0)
  const bar = within(rowOf('dictation_local')).getByRole('progressbar') as HTMLProgressElement
  expect(bar.value).toBeCloseTo(0.1)
  expect(within(rowOf('dictation_local')).queryByText(/Not downloaded/)).toBeNull()
})

test('a save that chose a model which is not ready is followed until it is, then left alone', async () => {
  let state = 'not_downloaded'
  const calls = fakeFetch({
    [get]: () => ({
      body: { settings: [dictation([model('parakeet-v3', 'ready'), model('whistle', state)], { value: 'whistle' })] },
    }),
    [patch]: {
      body: {
        settings: [
          dictation([model('parakeet-v3', 'ready'), model('whistle', 'not_downloaded')], { value: 'whistle' }),
        ],
      },
    },
  })
  state = 'ready'
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  expect(reads(calls)).toBe(1)
  const row = edit('dictation_local')
  choose(row, 'Local dictation model', 'parakeet-v3')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(reads(calls)).toBe(1)
  state = 'downloading'
  await pass(3_100)
  expect(reads(calls)).toBe(2)
  await pass(3_100)
  expect(reads(calls)).toBe(3)
  state = 'ready'
  await pass(3_100)
  expect(reads(calls)).toBe(4)
  await pass(60_000)
  expect(reads(calls)).toBe(4)
})

test('what a save returned replaces what an earlier refresh showed', async () => {
  let reading = 0
  fakeFetch({
    [get]: () => {
      reading += 1
      const progress = reading === 1 ? 0.3 : 0.6
      return {
        body: {
          settings: [
            dictation([model('parakeet-v3', 'downloading', { progress }), model('whistle', 'not_downloaded')]),
          ],
        },
      }
    },
    [patch]: {
      body: {
        settings: [dictation([model('parakeet-v3', 'ready'), model('whistle', 'ready')], { value: 'whistle' })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(3_100)
  expect((screen.getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.6)
  const row = edit('dictation_local')
  choose(row, 'Local dictation model', 'whistle')
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(screen.queryByRole('progressbar')).toBeNull()
  expect(within(rowOf('dictation_local')).getByText('600 MB · Downloaded')).toBeTruthy()
})

test('another workspace shows its own models, never the refresh of the one before', async () => {
  let reading = 0
  fakeFetch({
    [get]: () => {
      reading += 1
      const progress = reading === 1 ? 0.3 : 0.6
      return { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress })])] } }
    },
    'GET /api/workspaces/2/server-settings': {
      body: {
        settings: [dictation(two, { source: 'host', host_source: 'flag', flag: 'dictation-local', editable: false })],
      },
    },
  })
  const view = render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(3_100)
  expect((screen.getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.6)
  let mixed = false
  const watch = new MutationObserver(() => {
    const text = document.body.textContent ?? ''
    if (text.includes('Set on the host with -dictation-local') && text.includes('Downloading')) mixed = true
  })
  watch.observe(document.body, { childList: true, subtree: true, characterData: true })
  view.rerender(<ServerTab workspace={2} groups={SETTING_GROUPS} />)
  await screen.findByText('Set on the host with -dictation-local')
  await pass(0)
  watch.disconnect()
  expect(mixed).toBe(false)
  expect(screen.queryByRole('progressbar')).toBeNull()
})

test('an answer asked before a save that lands before the screen draws again is dropped', async () => {
  let release: (value: unknown) => void = () => {}
  const generation = { current: 0 }
  const refreshed = vi.fn()
  fakeFetch({
    [get]: () =>
      new Promise((resolve) => {
        release = resolve
      }) as never,
  })
  renderHook(() => useModelRefresh({ workspace: 1, on: true, generation, onRefreshed: refreshed }))
  await pass(3_100)
  generation.current += 1
  release({ body: { settings: [dictation([model('parakeet-v3', 'ready')])] } })
  await pass(0)
  expect(refreshed).not.toHaveBeenCalled()
})

test('an answer asked after the last save is applied', async () => {
  const refreshed = vi.fn()
  fakeFetch({ [get]: { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.2 })])] } } })
  renderHook(() => useModelRefresh({ workspace: 1, on: true, generation: { current: 4 }, onRefreshed: refreshed }))
  await pass(3_100)
  expect(refreshed).toHaveBeenCalledTimes(1)
})

test('an answer that arrives after the same account signed in again elsewhere is dropped', async () => {
  window.localStorage.clear()
  rememberLogin(1, 'first')
  let release: (value: unknown) => void = () => {}
  let n = 0
  fakeFetch({
    [get]: () => {
      n += 1
      if (n === 1) return { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.3 })])] } }
      return new Promise((resolve) => {
        release = resolve
      }) as never
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(3_100)
  rememberLogin(1, 'second', Date.now() + 1)
  release({ body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.9 })])] } })
  await pass(0)
  expect((screen.getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.3)
  window.localStorage.clear()
})

test('a download that goes on after the model is switched off stays visible in the closed row', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          dictation([model('parakeet-v3', 'downloading', { progress: 0.4 }), model('whistle', 'ready')], {
            value: 'off',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = rowOf('dictation_local')
  expect(within(row).getByText('Off')).toBeTruthy()
  expect((within(row).getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.4)
  expect(within(row).queryByText(/whistle/)).toBeNull()
})

test('a download of a model that is not the chosen one stays visible beside the chosen one', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          dictation([model('parakeet-v3', 'ready'), model('whistle', 'downloading', { progress: 0.6 })], {
            value: 'parakeet-v3',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = rowOf('dictation_local')
  expect(within(row).getByText('600 MB · Downloaded')).toBeTruthy()
  expect((within(row).getByRole('progressbar') as HTMLProgressElement).value).toBeCloseTo(0.6)
})

test('a saved model whose download failed says how to try again, since saving it again changes nothing', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          dictation([model('parakeet-v3', 'failed', { error_code: 'dictation_local_failed' })], {
            value: 'parakeet-v3',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  expect(within(row).queryByText(/Saving starts the download/)).toBeNull()
  expect(within(row).getByText(/The download of Parakeet v3 failed/)).toBeTruthy()
  expect((within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  choose(row, 'Local dictation model', 'off')
  choose(row, 'Local dictation model', 'parakeet-v3')
  expect(within(row).getByText(/The download of Parakeet v3 failed/)).toBeTruthy()
})

test('retry sends only the selected failed model and shows its progress', async () => {
  const failed = dictation([model('parakeet-v3', 'failed')])
  const downloading = dictation([model('parakeet-v3', 'downloading', { progress: 0.2 })])
  const calls = fakeFetch({
    [get]: { body: { settings: [failed] } },
    'POST /api/workspaces/1/server-settings/model-retry': { body: { settings: [downloading] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  fireEvent.click(within(row).getByRole('button', { name: 'Retry download' }))
  await screen.findByText('600 MB · Downloading, 20%')
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ setting: 'dictation_local', model: 'parakeet-v3' })
})

test('a host-pinned failed model can be retried without editing its setting', async () => {
  const failed = dictation([model('parakeet-v3', 'failed')], { editable: false, source: 'host' })
  const downloading = dictation([model('parakeet-v3', 'downloading')], { editable: false, source: 'host' })
  const calls = fakeFetch({
    [get]: { body: { settings: [failed] } },
    'POST /api/workspaces/1/server-settings/model-retry': { body: { settings: [downloading] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = rowOf('dictation_local')
  fireEvent.click(within(row).getByRole('button', { name: 'Retry download' }))
  await screen.findByText('600 MB · Downloading, 0%')
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ setting: 'dictation_local', model: 'parakeet-v3' })
})

test('every refresh names the account it was asked for, so another login can not answer it', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [dictation([model('parakeet-v3', 'downloading', { progress: 0.3 })])] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  await pass(3_100)
  const gets = calls.filter((c) => c.method === 'GET')
  expect(gets.length).toBeGreaterThanOrEqual(2)
  expect(gets[gets.length - 1]?.headers['x-taskto-expected-user']).toBe('1')
})

test('a model just saved and not yet downloaded does not say its download failed when Edit is opened again', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [dictation([model('parakeet-v3', 'not_downloaded')], { value: 'parakeet-v3', source: 'screen' })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Local dictation model')
  const row = edit('dictation_local')
  expect(within(row).queryByText(/failed/)).toBeNull()
  expect(within(row).queryByText(/Saving starts the download/)).toBeNull()
})
