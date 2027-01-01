// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { Profiler } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { DictationStatus } from '../api'
import { REDUCED_MOTION } from '../media'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationsPage } from './ConversationsPage'
import { clock, DICTATION_RATE, Downsampler, encodeWav, type Recording, toBase64 } from './recorder'

const recorded = vi.hoisted(() => ({
  samples: new Int16Array(16000).fill(1000),
  cancelled: 0,
  started: 0,
  deny: false,
  waitFor: null as Promise<void> | null,
  frame: null as ((frame: Float32Array) => void) | null,
}))
vi.mock('./recorder', async (original) => {
  const real = await original<typeof import('./recorder')>()
  return {
    ...real,
    startRecording: async (onFrame?: (frame: Float32Array) => void): Promise<Recording> => {
      recorded.started++
      recorded.frame = onFrame ?? null
      await recorded.waitFor
      if (recorded.deny) throw new DOMException('no', 'NotAllowedError')
      return {
        seconds: () => 1,
        stop: () => recorded.samples,
        cancel: () => {
          recorded.cancelled++
        },
      }
    },
  }
})

const panel = () => screen.queryByRole('group', { name: 'Dictation' })
const announced = () =>
  screen
    .getAllByRole('status')
    .filter((el) => el.classList.contains('ui-visually-hidden') && el.textContent)
    .map((el) => el.textContent)
const mic = () => screen.findByRole('button', { name: 'Dictate into the message box' })
const covered = () => document.querySelector('.ui-chat-box')?.hasAttribute('inert')
const heights = () =>
  [...document.querySelectorAll<HTMLElement>('.ui-voice-level > span')].map((bar) =>
    Number(bar.style.getPropertyValue('--level')),
  )

function hold() {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  return { held, release }
}

const status = (over: Partial<DictationStatus> = {}): DictationStatus => ({
  engine: 'local',
  settings: {
    engine: 'local',
    language: '',
    api: { base_url: 'https://api.openai.com/v1', model: 'whisper-1', api_key: 'not set' },
    accepted_notice: '',
  },
  local: { model: 'parakeet-v3', size_bytes: 600000000, state: 'ready' },
  addons: [],
  credits: [],
  max_seconds: 600,
  ...over,
})

const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'Hello',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

function Page() {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={fakeStreams().factory} />
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  recorded.cancelled = 0
  recorded.started = 0
  recorded.deny = false
  recorded.waitFor = null
  recorded.frame = null
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function routes(
  transcribe: (call: Call) => { status?: number; body?: unknown } | Promise<{ status?: number; body?: unknown }>,
  st = status(),
) {
  return fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation },
    'GET /api/workspaces/1/dictation': { body: st },
    'POST /api/workspaces/1/dictation/warm': { body: st },
    'POST /api/workspaces/1/dictation/transcriptions': transcribe,
  })
}

test('dictation puts the text where the cursor is, to edit before sending', async () => {
  const calls = routes(() => ({ body: { text: 'brave new', engine: 'local' } }))
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'Hello world' } })
  box.setSelectionRange(6, 6)

  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  const stop = await screen.findByRole('button', { name: 'Turn into text' })
  expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/dictation/warm'))).toBe(true)
  expect(screen.getByRole('timer').textContent).toContain('/ 10:00')
  fireEvent.click(stop)

  await waitFor(() => expect(box.value).toBe('Hello brave new world'))
  expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(false)
  const sent = calls.find((c) => c.path.endsWith('/transcriptions'))?.body as { audio_base64: string }
  const wav = Uint8Array.from(atob(sent.audio_base64), (ch) => ch.charCodeAt(0))
  expect(new TextDecoder().decode(wav.subarray(0, 4))).toBe('RIFF')
  expect(wav.length).toBe(44 + 2 * 16000)
})

test('no speech heard is a quiet status, not an alert', async () => {
  routes(() => ({ body: { text: '  ', engine: 'local' } }))
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  const notice = (await screen.findByText('No speech was heard.')).closest('.ui-notice')
  expect(notice?.getAttribute('role')).toBe('status')
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a failing engine is an alert, and the recording can be sent again', async () => {
  routes(() => ({ status: 500, body: { error: 'engine broke', code: 'dictation_failed' } }))
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Dictation failed')
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
})

test('a microphone that is not allowed is an alert', async () => {
  routes(() => ({ body: { text: 'x', engine: 'local' } }))
  recorded.deny = true
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  expect((await screen.findByRole('alert')).textContent).toContain('microphone')
})

test('a recording can be cancelled, and nothing is sent', async () => {
  const calls = routes(() => ({ body: { text: 'never', engine: 'local' } }))
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
  await screen.findByRole('button', { name: 'Dictate into the message box' })
  expect(recorded.cancelled).toBe(1)
  expect(calls.some((c) => c.path.endsWith('/transcriptions'))).toBe(false)
})

test('a model still downloading says so, and the recording can be sent again', async () => {
  let ready = false
  routes(() =>
    ready
      ? { body: { text: 'second try', engine: 'local' } }
      : {
          status: 503,
          body: {
            error: 'the local speech model is downloading (40%)',
            code: 'dictation_local_downloading',
            params: { percent: 40 },
          },
        },
  )
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  const notice = (await screen.findByText(/downloading \(40%\)/)).closest('.ui-notice')
  expect(notice?.getAttribute('role')).toBe('status')
  expect(screen.queryByRole('alert')).toBeNull()
  ready = true
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(box.value).toBe('second try'))
  expect(recorded.started).toBe(1)
})

const localStatus = (state: string, progress?: number, engine = 'local') =>
  status({
    engine,
    local: { model: 'parakeet-v3', size_bytes: 690000000, state, progress } as DictationStatus['local'],
  })

const warmed = (calls: Call[]) => calls.some((c) => c.method === 'POST' && c.path.endsWith('/dictation/warm'))

test('the first dictation says what it will download before it records or downloads anything', async () => {
  const calls = routes(() => ({ body: { text: 'hello there', engine: 'local' } }), localStatus('not_downloaded'))
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  const notice = (await screen.findByText(/downloads the speech model once/)).closest('.ui-notice')
  expect(notice?.textContent).toMatch(/\d+(\.\d)? MB/)
  expect(notice?.getAttribute('role')).toBe('status')
  expect(recorded.started).toBe(0)
  expect(warmed(calls)).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByText(/downloads the speech model once/)).toBeNull()
  expect(recorded.started).toBe(0)
  expect(warmed(calls)).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Download and record' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  expect(warmed(calls)).toBe(true)
  expect(recorded.started).toBe(1)
  await waitFor(() => expect(box.value).toBe('hello there'))
})

test('accepting the download shows its progress from the server while recording', async () => {
  let current = localStatus('not_downloaded')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation },
    'GET /api/workspaces/1/dictation': () => ({ body: current }),
    'POST /api/workspaces/1/dictation/warm': () => {
      current = localStatus('downloading', 0.1)
      return { body: current }
    },
  })
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Download and record' }))
  await screen.findByRole('button', { name: 'Turn into text' })
  expect((await screen.findByText(/Getting the speech model ready \(10%\)/)).closest('fieldset')).toBe(panel())
})

test('a failed download asks again before it starts another', async () => {
  const calls = routes(() => ({ body: { text: 'x', engine: 'local' } }), localStatus('failed'))
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  await screen.findByText(/downloads the speech model once/)
  expect(recorded.started).toBe(0)
  expect(warmed(calls)).toBe(false)
})

test('an idle box does not keep asking the server while another download runs', async () => {
  const calls = routes(() => ({ body: { text: 'x', engine: 'local' } }), localStatus('downloading', 0.3))
  render(<Page />)
  await screen.findByRole('button', { name: 'Dictate into the message box' })
  await new Promise((r) => setTimeout(r, 3500))
  expect(calls.filter((c) => c.method === 'GET' && c.path.endsWith('/dictation'))).toHaveLength(1)
  expect(screen.queryByText(/Getting the speech model ready/)).toBeNull()
})

test('a model that is downloading shows its progress while recording, and the recording becomes text', async () => {
  const calls = routes(
    () => ({ body: { text: 'spoken while waiting', engine: 'local' } }),
    localStatus('downloading', 0.4),
  )
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  const stop = await screen.findByRole('button', { name: 'Turn into text' })
  expect((await screen.findByText(/Getting the speech model ready \(40%\)/)).closest('fieldset')).toBe(panel())
  expect(announced()).toEqual([
    'Listening. Enter turns your speech into text.',
    'Getting the speech model ready. You can keep talking.',
  ])
  expect(screen.queryByText(/downloads the speech model once/)).toBeNull()
  expect(warmed(calls)).toBe(true)
  fireEvent.click(stop)
  await waitFor(() => expect(box.value).toBe('spoken while waiting'))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByText(/Getting the speech model ready/)).toBeNull()
})

test('the progress line follows the download and goes away when the model is ready', async () => {
  let current = localStatus('downloading', 0.2)
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation },
    'GET /api/workspaces/1/dictation': () => ({ body: current }),
    'POST /api/workspaces/1/dictation/warm': { body: current },
  })
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  await screen.findByText(/ready \(20%\)/)
  current = localStatus('downloading', 0.7)
  await screen.findByText(/ready \(70%\)/)
  current = localStatus('ready')
  await waitFor(() => expect(screen.getByText(/ready \(70%\)/).hasAttribute('data-over')).toBe(true))
  expect(screen.getByRole('button', { name: 'Turn into text' })).toBeTruthy()
})

test('a model that is ready, or a hosted engine, records at once with no extra step', async () => {
  const ready = routes(() => ({ body: { text: 'x', engine: 'local' } }), localStatus('ready'))
  const first = render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  await screen.findByRole('button', { name: 'Turn into text' })
  expect(screen.queryByText(/downloads the speech model once/)).toBeNull()
  expect(warmed(ready)).toBe(true)
  first.unmount()
  cleanup()

  routes(() => ({ body: { text: 'x', engine: 'api' } }), localStatus('not_downloaded', undefined, 'api'))
  render(<Page />)
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  await screen.findByRole('button', { name: 'Turn into text' })
  expect(screen.queryByText(/downloads the speech model once/)).toBeNull()
  expect(recorded.started).toBe(2)
})

test('without an engine the microphone is off and says why', async () => {
  routes(() => ({ status: 503 }), status({ engine: '', reason: 'dictation isn’t set up', local: null }))
  render(<Page />)
  const mic = (await screen.findByRole('button', { name: 'Dictate into the message box' })) as HTMLButtonElement
  expect(mic.disabled).toBe(true)
  expect(mic.title).toBe('dictation isn’t set up')
})

test('a server without dictation shows no microphone', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation },
  })
  render(<Page />)
  await screen.findByLabelText('Message')
  await act(async () => {})
  expect(screen.queryByRole('button', { name: 'Dictate into the message box' })).toBeNull()
})

test('the downsampler averages 48 kHz down to 16 kHz', () => {
  const d = new Downsampler(48000)
  const input = new Float32Array(4800)
  for (let i = 0; i < input.length; i++) input[i] = i % 3 === 0 ? 0.3 : 0
  d.push(input.subarray(0, 1000))
  d.push(input.subarray(1000))
  const out = d.result()
  expect(out.length).toBe(1600)
  expect(d.length).toBe(1600)
  for (const v of out) expect(Math.abs(v - Math.round(0.1 * 0x7fff))).toBeLessThanOrEqual(1)
  const e = new Downsampler(44100)
  e.push(new Float32Array(44100).fill(-2))
  expect(Math.abs(e.length - DICTATION_RATE)).toBeLessThanOrEqual(1)
  expect(e.result()[0]).toBe(-32768)
})

test('the WAV is 16-bit PCM, mono, 16 kHz', async () => {
  const wav = encodeWav(new Int16Array([1, -1, 32767]))
  const v = new DataView(wav.buffer)
  expect(new TextDecoder().decode(wav.subarray(0, 4))).toBe('RIFF')
  expect(new TextDecoder().decode(wav.subarray(8, 16))).toBe('WAVEfmt ')
  expect([v.getUint16(20, true), v.getUint16(22, true), v.getUint32(24, true), v.getUint16(34, true)]).toEqual([
    1, 1, 16000, 16,
  ])
  expect(v.getUint32(40, true)).toBe(6)
  expect(v.getInt16(46, true)).toBe(-1)
  expect(atob(await toBase64(wav)).length).toBe(wav.length)
  expect(clock(75)).toBe('1:15')
  expect(clock(600)).toBe('10:00')
})

test('a recording whose session ended while it was made ready to send is not sent', async () => {
  const calls = routes(() => ({ body: { text: 'private words', engine: 'local' } }))
  beginSession(1)
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  const stop = await screen.findByRole('button', { name: 'Turn into text' })
  fireEvent.click(stop)
  endSession()
  await new Promise((r) => setTimeout(r, 50))
  expect(calls.some((c) => c.path.endsWith('/transcriptions'))).toBe(false)
  expect(box.value).toBe('')
})

test('dictation that arrives after a link was added lands after the link, never inside it', async () => {
  const card = '[Fix login](/w/1/boards/3%3A4%3A9) '
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  routes(async () => {
    await held
    return { body: { text: 'hello', engine: 'local' } }
  })
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.click(await screen.findByRole('button', { name: 'Dictate into the message box' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  fireEvent.change(box, { target: { value: card } })
  box.setSelectionRange(box.value.length, box.value.length)
  release()
  await waitFor(() => expect(box.value).toBe(` Fix login hello`))
  expect(document.querySelectorAll('.ui-chat-link-chip')).toHaveLength(1)
})

const keyLine = () => document.querySelector('.ui-chat-composer-hint > [aria-hidden="true"]')?.textContent

function watchText(element: Element) {
  let changes = 0
  const observer = new MutationObserver((records) => {
    changes += records.length
  })
  observer.observe(element, { childList: true, characterData: true, subtree: true })
  return () => changes + observer.takeRecords().length
}

test('each phase shows over the message box and is announced once, and the text comes back with the focus', async () => {
  const opening = hold()
  const reply = hold()
  recorded.waitFor = opening.held
  routes(async () => {
    await reply.held
    return { body: { text: 'spoken', engine: 'local' } }
  })
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'Typed first' } })
  expect(panel()).toBeNull()
  expect(covered()).toBe(false)

  fireEvent.click(await mic())
  const description = document.getElementById(panel()?.getAttribute('aria-describedby') ?? '')
  const described = watchText(description as Element)
  expect(description?.textContent).toBe('Esc cancels.')
  expect(keyLine()).toBe('Esc cancels.')
  expect(announced()).toEqual(['Starting the microphone…'])
  expect(screen.queryByText('Listening')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Turn into text' })).toBeNull()
  expect(covered()).toBe(true)
  expect(document.activeElement).toBe(panel())

  opening.release()
  await screen.findByRole('button', { name: 'Turn into text' })
  expect(announced()).toEqual(['Listening. Enter turns your speech into text.'])
  expect(keyLine()).toBe('Enter turns your speech into text. Esc cancels.')
  expect(screen.getByRole('timer').closest('[role="status"]')).toBeNull()
  expect(document.querySelector('.ui-voice-level')?.getAttribute('aria-hidden')).toBe('true')
  expect(document.activeElement).toBe(panel())

  const finish = screen.getByRole('button', { name: 'Turn into text' })
  finish.focus()
  fireEvent.click(finish)
  expect(announced()).toEqual(['Turning speech into text…'])
  expect(keyLine()).toBe('Esc cancels.')
  expect(document.getElementById(panel()?.getAttribute('aria-describedby') ?? '')).toBe(description)
  expect(described()).toBe(0)
  expect(document.querySelector('.ui-voice-level')).toBeNull()
  expect(panel()?.querySelector('.ui-plane')).toBeTruthy()
  expect(document.activeElement).toBe(panel())
  expect(box.value).toBe('Typed first')

  reply.release()
  await waitFor(() => expect(box.value).toBe('Typed first spoken'))
  await waitFor(() => expect(panel()).toBeNull())
  expect(covered()).toBe(false)
  expect(announced()).toEqual([])
  expect(document.activeElement).toBe(box)
})

test('a microphone that opens after Cancel is released at once and never records', async () => {
  const opening = hold()
  recorded.waitFor = opening.held
  const calls = routes(() => ({ body: { text: 'never', engine: 'local' } }))
  render(<Page />)
  const box = await screen.findByLabelText('Message')
  fireEvent.click(await mic())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(panel()).toBeNull()
  expect(document.activeElement).toBe(box)
  expect(recorded.cancelled).toBe(0)
  await act(async () => opening.release())
  expect(recorded.cancelled).toBe(1)
  expect(panel()).toBeNull()
  expect(calls.some((c) => c.path.endsWith('/transcriptions'))).toBe(false)
})

test('a microphone refused after Cancel shows no error', async () => {
  const opening = hold()
  recorded.waitFor = opening.held.then(() => {
    throw new DOMException('no', 'NotAllowedError')
  })
  routes(() => ({ body: { text: 'never', engine: 'local' } }))
  render(<Page />)
  fireEvent.click(await mic())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await act(async () => opening.release())
  expect(screen.queryByRole('alert')).toBeNull()
})

test('Cancel while the speech becomes text aborts the request, and a late reply adds nothing', async () => {
  const reply = hold()
  const calls = routes(async () => {
    await reply.held
    return { body: { text: 'too late', engine: 'local' } }
  })
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'Typed first' } })
  fireEvent.click(await mic())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  const sent = () => calls.find((c) => c.path.endsWith('/transcriptions'))
  await waitFor(() => expect(sent()).toBeTruthy())
  expect(sent()?.signal?.aborted).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(sent()?.signal?.aborted).toBe(true)
  expect(panel()).toBeNull()
  await act(async () => reply.release())
  expect(box.value).toBe('Typed first')
  expect(screen.queryByRole('alert')).toBeNull()
  expect(document.activeElement).toBe(box)
})

test('a cancelled recording never ends the one started after it', async () => {
  const first = hold()
  recorded.waitFor = first.held
  routes(() => ({ body: { text: 'second', engine: 'local' } }))
  render(<Page />)
  fireEvent.click(await mic())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  recorded.waitFor = null
  fireEvent.click(await mic())
  await screen.findByRole('button', { name: 'Turn into text' })
  await act(async () => first.release())
  expect(recorded.cancelled).toBe(1)
  expect(screen.getByRole('button', { name: 'Turn into text' })).toBeTruthy()
})

test('Escape cancels every phase and goes no further', async () => {
  const opening = hold()
  const reply = hold()
  const heard = vi.fn()
  document.addEventListener('keydown', heard)
  routes(async () => {
    await reply.held
    return { body: { text: 'never', engine: 'local' } }
  })
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const pressEscape = () => {
    fireEvent.keyDown(document.activeElement as Element, { key: 'Escape' })
    expect(panel()).toBeNull()
    expect(document.activeElement).toBe(box)
  }
  recorded.waitFor = opening.held
  fireEvent.click(await mic())
  pressEscape()
  recorded.waitFor = null
  fireEvent.click(await mic())
  await screen.findByRole('button', { name: 'Turn into text' })
  pressEscape()
  expect(recorded.cancelled).toBe(1)
  fireEvent.click(await mic())
  fireEvent.click(await screen.findByRole('button', { name: 'Turn into text' }))
  pressEscape()
  expect(heard).not.toHaveBeenCalled()
  document.removeEventListener('keydown', heard)
  expect(box.value).toBe('')
})

test('Enter finishes the recording, and neither a held Enter nor the form sends the message', async () => {
  const opening = hold()
  recorded.waitFor = opening.held
  const calls = routes(() => ({ body: { text: 'spoken', engine: 'local' } }))
  render(<Page />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'Typed first' } })
  fireEvent.click(await mic())
  fireEvent.keyDown(panel() as Element, { key: 'Enter' })
  expect(announced()).toEqual(['Starting the microphone…'])
  await act(async () => opening.release())
  fireEvent.keyDown(panel() as Element, { key: 'Enter', repeat: true })
  expect(announced()).toEqual(['Listening. Enter turns your speech into text.'])
  fireEvent.submit(box.form as HTMLFormElement)
  fireEvent.keyDown(panel() as Element, { key: 'Enter' })
  await waitFor(() => expect(box.value).toBe('Typed first spoken'))
  await waitFor(() => expect(panel()).toBeNull())
  fireEvent.keyDown(box, { key: 'Enter', repeat: true })
  await act(async () => {})
  expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(false)
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(true))
})

test('the level follows the microphone without drawing the message box again', async () => {
  routes(() => ({ body: { text: 'x', engine: 'local' } }))
  const commits = vi.fn()
  render(
    <Profiler id="page" onRender={commits}>
      <Page />
    </Profiler>,
  )
  fireEvent.click(await mic())
  await screen.findByRole('button', { name: 'Turn into text' })
  expect(Math.max(...heights())).toBe(0)
  commits.mockClear()
  recorded.frame?.(new Float32Array(4096))
  expect(Math.max(...heights())).toBe(0)
  recorded.frame?.(new Float32Array(4096).fill(0.2))
  expect(heights().at(-1)).toBeGreaterThan(0.8)
  expect(heights()[0]).toBe(0)
  recorded.frame?.(new Float32Array(4096))
  expect(heights().at(-1)).toBe(0)
  expect(heights().at(-3)).toBeGreaterThan(0.8)
  expect(commits).not.toHaveBeenCalled()
})

test('with reduced motion the level fills in place and nothing moves along', async () => {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query === REDUCED_MOTION,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
  routes(() => ({ body: { text: 'x', engine: 'local' } }))
  render(<Page />)
  fireEvent.click(await mic())
  await screen.findByRole('button', { name: 'Turn into text' })
  recorded.frame?.(new Float32Array(4096).fill(0.05))
  const filled = heights()
  expect(filled[0]).toBe(1)
  expect(filled.at(-1)).toBe(0)
  recorded.frame?.(new Float32Array(4096).fill(0.05))
  expect(heights()).toEqual(filled)
  recorded.frame?.(new Float32Array(4096))
  expect(Math.max(...heights())).toBe(0)
})
