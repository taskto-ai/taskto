// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { type BrowserStatus, liveSocket } from '../api'
import { ConversationsPage } from '../conversations/ConversationsPage'
import { pendingHelp, transcript } from '../conversations/transcript'
import { setPreferences } from '../i18n'
import en from '../i18n/locales/en/browser.json'
import pt from '../i18n/locales/pt-BR/browser.json'
import { parseRoute, usePath } from '../router'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { BrowserPanel } from './BrowserPanel'
import { ComputersContext } from './computers'
import { notNowMessage } from './HelpCard'
import { LiveView } from './LiveView'
import { LIVE_PROTOCOL, type RFB, type RFBConstructor } from './novnc'

const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'Bank statements',
  archived_at: null,
  created_at: '2026-11-19T10:00:00.000Z',
  updated_at: '2026-11-19T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const ON: BrowserStatus = {
  enabled: true,
  browsers: {
    personal: { available: true, running: true, live: false, tabs: [] },
    testing: { available: true, running: false, live: false },
  },
}

const helpEntries = (message: string) => [
  { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Download my bank statements' }] },
  {
    id: 2,
    kind: 'pi.assistant',
    model: [
      {
        role: 'assistant',
        content: [
          { type: 'toolCall', id: 'c1', name: 'browser_help', arguments: { tab: 'T1', reason: 'login', message } },
        ],
        stopReason: 'toolUse',
      },
    ],
  },
  {
    id: 3,
    kind: 'pi.toolResult',
    model: [
      {
        role: 'toolResult',
        toolCallId: 'c1',
        toolName: 'browser_help',
        content: [{ type: 'text', text: '{"status":"waiting_for_user"}' }],
      },
    ],
  },
  {
    id: 4,
    kind: 'pi.assistant',
    model: [{ role: 'assistant', content: [{ type: 'text', text: 'Please sign in to your bank.' }] }],
  },
]

function Page({ streams }: { streams: ReturnType<typeof fakeStreams>['factory'] }) {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={streams} />
}

type Routes = Parameters<typeof fakeFetch>[0]

async function open(entries: unknown[], browser: BrowserStatus = ON, computers = false, extra: Routes = {}) {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [], workspaces_off: [] } },
    'PUT /api/me/browser/location': { body: ON },
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation },
    'GET /api/me/browser': { body: browser },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: {} },
    ...extra,
  })
  const { sources, factory } = fakeStreams()
  render(
    <ComputersContext value={computers}>
      <Page streams={factory} />
    </ComputersContext>,
  )
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => {
    sources[0].open()
    sources[0].send({ type: 'value', value: { entries, docs: { 'pi.live': {} } } })
  })
  return calls
}

test('the agent’s request to take over waits for the user’s answer', () => {
  const t = transcript({ entries: helpEntries('Sign in, then press Done.'), docs: { 'pi.live': {} } })
  expect(t.messages[1].tools[0].help).toEqual({ reason: 'login', message: 'Sign in, then press Done.' })
  expect(pendingHelp(t.messages)).toEqual({ reason: 'login', message: 'Sign in, then press Done.' })
  const answered = transcript({
    entries: [...helpEntries('x'), { id: 5, kind: 'pi.user', model: [{ role: 'user', content: 'Done' }] }],
    docs: { 'pi.live': {} },
  })
  expect(pendingHelp(answered.messages)).toBeNull()
})

test('the help card shows the request as plain text, and Done answers the agent', async () => {
  const message = '<img src=x onerror=alert(1)> Sign in to **your bank**.'
  const calls = await open(helpEntries(message))
  const card = await screen.findByRole('region', { name: 'The agent needs you in the browser' })
  expect(card.textContent).toContain('The agent needs you to sign in')
  const said = within(card).getByText(message)
  expect(said.textContent).toBe(message)
  expect(said.querySelector('img, strong')).toBeNull()
  expect(card.querySelector('img')).toBeNull()
  expect(screen.getByText('Asked you to take over the browser')).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
  await screen.findByRole('region', { name: 'The agent’s browser' })
  expect(screen.getByRole('button', { name: 'Give the browser back' })).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/messages'))).toBe(false)
  fireEvent.change(screen.getByRole('textbox', { name: 'What did you do?' }), { target: { value: 'I signed in.' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send reply' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/messages'))).toBe(true))
  const sent = calls.find((c) => c.method === 'POST' && c.path.endsWith('/messages'))
  expect(sent?.body).toEqual({ content: 'I signed in.', request_id: expect.any(String) })
})

test('a shared viewer sees the help request in the transcript and none of the owner-only controls', async () => {
  const calls = await open(helpEntries('Sign in, then press Done.'), ON, false, {
    'GET /api/workspaces/1/conversations/7': { body: { ...conversation, role: 'viewer' } },
    'GET /api/workspaces/1/conversations': {
      body: { conversations: [{ ...conversation, role: 'viewer' }] },
    },
  })
  expect(await screen.findByText('Please sign in to your bank.')).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'The agent needs you in the browser' })).toBeNull()
  for (const name of ['Take over', 'Done', 'Not now', 'Stop', 'Send reply']) {
    expect(screen.queryByRole('button', { name })).toBeNull()
  }
  expect(screen.queryByRole('region', { name: 'The agent’s browser' })).toBeNull()
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('Not now answers the agent too', async () => {
  const calls = await open(helpEntries('Solve the captcha'))
  fireEvent.click(await screen.findByRole('button', { name: 'Not now' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/messages'))).toBe(true))
  const sent = calls.find((c) => c.method === 'POST' && c.path.endsWith('/messages'))
  expect(sent?.body).toEqual({ content: notNowMessage(), request_id: expect.any(String) })
})

test('with the browser off, there is no browser button, and the card can’t take over', async () => {
  await open(helpEntries('Sign in'), {
    enabled: false,
    reason: 'the agent browser is off on this server (-browser)',
    browsers: {},
  })
  const takeOver = await screen.findByRole('button', { name: 'Take over' })
  expect((takeOver as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(within(screen.getByLabelText('Conversation')).getByRole('button', { name: 'More actions' }))
  expect(await screen.findByRole('menuitem', { name: 'Build an app in this conversation' })).toBeTruthy()
  expect(screen.queryByRole('menuitem', { name: 'Show the agent’s browser' })).toBeNull()
})

test('no card when nothing is asked', async () => {
  await open(helpEntries('Sign in').slice(0, 1))
  fireEvent.click(
    await within(await screen.findByLabelText('Conversation')).findByRole('button', { name: 'More actions' }),
  )
  await screen.findByRole('menuitem', { name: 'Show the agent’s browser' })
  expect(screen.queryByRole('region', { name: 'The agent needs you in the browser' })).toBeNull()
})

const loaded = (data: BrowserStatus) => ({ data, error: null, reload: vi.fn() })

test('the panel says why the browser is off, and starts it on request', async () => {
  const off = loaded({ enabled: false, reason: 'no OS boundary between users', browsers: {} })
  const { unmount } = render(
    <BrowserPanel status={off} interactive={false} onInteractive={vi.fn()} onClose={vi.fn()} />,
  )
  expect(screen.getByText('no OS boundary between users')).toBeTruthy()
  unmount()

  await act(() => setPreferences({ user: 'pt-BR' }))
  const coded = loaded({ enabled: false, reason: 'the agent browser is off', reason_code: 'browser_off', browsers: {} })
  const second = render(<BrowserPanel status={coded} interactive={false} onInteractive={vi.fn()} onClose={vi.fn()} />)
  expect(screen.getByText('O navegador do agente está desativado neste servidor.')).toBeTruthy()
  second.unmount()
  await act(() => setPreferences({ user: null }))

  const calls = fakeFetch({ 'POST /api/me/browser/start': { body: ON } })
  const stopped = loaded({ ...ON, browsers: { personal: { available: true, running: false, live: false } } })
  render(<BrowserPanel status={stopped} interactive={false} onInteractive={vi.fn()} onClose={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'Start the browser' }))
  await waitFor(() => expect(stopped.reload).toHaveBeenCalled())
  expect(calls[0]).toMatchObject({ method: 'POST', path: '/api/me/browser/start', body: { browser: 'personal' } })
})

class FakeSocket extends EventTarget {
  readyState = 1
  sent: unknown[] = []
  constructor(
    readonly url: string | URL,
    readonly protocols: string[],
  ) {
    super()
  }
  send(data: string) {
    this.sent.push(JSON.parse(data))
  }
  says(message: object | string | ArrayBuffer) {
    const data = typeof message === 'string' || message instanceof ArrayBuffer ? message : JSON.stringify(message)
    act(() => {
      this.dispatchEvent(new MessageEvent('message', { data }))
    })
  }
}

function fakeRFB() {
  vi.stubGlobal('WebSocket', FakeSocket)
  const made: { socket: FakeSocket; got: unknown[]; client: RFB & { disconnected: boolean } }[] = []
  class Fake extends EventTarget {
    viewOnly = false
    scaleViewport = false
    resizeSession = true
    focusOnClick = true
    background = ''
    disconnected = false
    focused: (FocusOptions | undefined)[] = []
    constructor(_target: HTMLElement, channel: WebSocket) {
      super()
      const got: unknown[] = []
      channel.addEventListener('message', (event) => got.push(event.data))
      made.push({
        socket: channel as unknown as FakeSocket,
        got,
        client: this as unknown as RFB & { disconnected: boolean },
      })
    }
    disconnect() {
      this.disconnected = true
    }
    focus(options?: FocusOptions) {
      this.focused.push(options)
    }
  }
  return { made, load: () => Promise.resolve(Fake as unknown as RFBConstructor) }
}

async function connected(made: ReturnType<typeof fakeRFB>['made'], at = 0) {
  await waitFor(() => expect(made).toHaveLength(at + 1))
  act(() => {
    made[at].client.dispatchEvent(new Event('connect'))
  })
  return made[at]
}

test('the live view watches on this server’s WebSocket, and takes input only once the server says so', async () => {
  const { made, load } = fakeRFB()
  const { rerender, unmount } = render(<LiveView interactive={false} load={load} />)
  await waitFor(() => expect(made).toHaveLength(1))
  expect(screen.getByRole('status').querySelector('.ui-spinner')).toBeTruthy()
  expect(made[0].client.viewOnly).toBe(true)
  const { client, socket } = await connected(made)
  expect(document.querySelector('.ui-spinner')).toBeNull()
  expect(String(socket.url)).toBe(`ws://${window.location.host}/api/me/browser/live`)
  expect(socket.protocols).toEqual([LIVE_PROTOCOL])
  expect(client.viewOnly).toBe(true)
  expect(client.scaleViewport).toBe(true)
  expect(socket.sent).toEqual([])

  rerender(<LiveView interactive load={load} />)
  expect(socket.sent).toEqual([{ type: 'take', id: 1 }])
  expect(client.viewOnly).toBe(true)
  expect(screen.getByRole('img', { name: 'The browser, as the agent works' })).toBeTruthy()
  socket.says({ type: 'taken', id: 1 })
  expect(client.viewOnly).toBe(false)
  expect(screen.getByRole('img', { name: 'The browser, under your control' })).toBeTruthy()

  rerender(<LiveView interactive={false} load={load} />)
  expect(client.viewOnly).toBe(true)
  expect(socket.sent.at(-1)).toEqual({ type: 'release' })
  unmount()
  expect(client.disconnected).toBe(true)
})

test('input stops before control is given back, and an answer to an earlier request is ignored', async () => {
  const { made, load } = fakeRFB()
  const view = render(<LiveView interactive load={load} />)
  const { client, socket } = await connected(made)
  socket.says({ type: 'taken', id: 1 })
  let atRelease: boolean | undefined
  const send = socket.send.bind(socket)
  socket.send = (data) => {
    if (data.includes('release')) atRelease = client.viewOnly
    send(data)
  }
  view.rerender(<LiveView interactive={false} load={load} />)
  expect(atRelease).toBe(true)
  view.rerender(<LiveView interactive load={load} />)
  expect(socket.sent.at(-1)).toEqual({ type: 'take', id: 2 })
  socket.says({ type: 'taken', id: 1 })
  expect(client.viewOnly).toBe(true)
  socket.says({ type: 'taken', id: 2 })
  expect(client.viewOnly).toBe(false)
})

test('the page answers pings, reports input at most every few seconds, and keeps control words from the picture', async () => {
  const now = vi.spyOn(Date, 'now').mockReturnValue(1_000_000)
  const { made, load } = fakeRFB()
  render(<LiveView interactive load={load} />)
  const { socket, got } = await connected(made)
  socket.says({ type: 'taken', id: 1 })
  const live = screen.getByRole('img')
  fireEvent.keyDown(live, { key: 'a' })
  expect(socket.sent).toHaveLength(1)
  now.mockReturnValue(1_006_000)
  fireEvent.keyDown(live, { key: 'a' })
  fireEvent.pointerDown(live)
  expect(socket.sent.slice(1)).toEqual([{ type: 'input' }])
  socket.says({ type: 'ping' })
  expect(socket.sent.at(-1)).toEqual({ type: 'pong' })
  socket.says('not json')
  expect(got).toEqual([])
  const picture = new ArrayBuffer(1)
  socket.says(picture)
  expect(got).toEqual([picture])
  now.mockRestore()
})

test('the panel says when control is coming, when it is yours and when it went back', async () => {
  const { made, load } = fakeRFB()
  const changed = vi.fn()
  const status = loaded(ON)
  const panel = (interactive: boolean) => (
    <BrowserPanel status={status} interactive={interactive} onInteractive={changed} onClose={vi.fn()} load={load} />
  )
  const view = render(panel(true))
  const { client, socket } = await connected(made)
  expect(screen.getByText(/Waiting for the agent to finish its current step/)).toBeTruthy()
  expect(screen.queryByText(/the agent can’t click, type or open pages/)).toBeNull()
  socket.says({ type: 'taken', id: 1 })
  expect(screen.getByText(/the agent can’t click, type or open pages/)).toBeTruthy()
  expect(screen.getByText(/can’t open or stay signed in to this server/)).toBeTruthy()
  socket.says({ type: 'idle', id: 1 })
  expect(client.viewOnly).toBe(true)
  expect(socket.sent.at(-1)).toEqual({ type: 'release' })
  expect(changed).toHaveBeenCalledWith(false)
  view.rerender(panel(false))
  expect(screen.getByText(/the agent has it back/)).toBeTruthy()
  view.rerender(panel(true))
  expect(screen.queryByText(/the agent has it back/)).toBeNull()
})

test('a view that closed while in control asks again after Reconnect', async () => {
  const { made, load } = fakeRFB()
  render(<LiveView interactive load={load} />)
  const first = await connected(made)
  first.socket.says({ type: 'taken', id: 1 })
  act(() => {
    first.client.dispatchEvent(new Event('disconnect'))
  })
  expect(screen.queryByRole('img', { name: 'The browser, under your control' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }))
  const second = await connected(made, 1)
  expect(second.client.viewOnly).toBe(true)
  expect(second.socket.sent).toEqual([{ type: 'take', id: 1 }])
})

test('a view the server closed can reconnect; our own teardown reports no close', async () => {
  const { made, load } = fakeRFB()
  const onClosed = vi.fn()
  const { unmount } = render(<LiveView interactive={false} load={load} onClosed={onClosed} />)
  await waitFor(() => expect(made).toHaveLength(1))
  act(() => {
    made[0].client.dispatchEvent(new Event('disconnect'))
  })
  expect(onClosed).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button', { name: 'Reconnect' }))
  await waitFor(() => expect(made).toHaveLength(2))
  expect(made[0].client.disconnected).toBe(true)
  unmount()
  act(() => {
    made[1].client.dispatchEvent(new Event('disconnect'))
  })
  expect(onClosed).toHaveBeenCalledTimes(1)
})

test('while control is on its way the focus waits on the view, and the view takes it without scrolling', async () => {
  const { made, load } = fakeRFB()
  const view = (interactive: boolean) => (
    <>
      <textarea aria-label="Message" />
      <button type="button">Take over</button>
      <LiveView interactive={interactive} load={load} />
    </>
  )
  const { rerender } = render(view(false))
  const { client, socket } = await connected(made)
  const { focused } = client as unknown as { focused: (FocusOptions | undefined)[] }
  const button = screen.getByRole('button', { name: 'Take over' })
  const box = screen.getByRole('textbox', { name: 'Message' })
  const live = screen.getByRole('img')
  const moved = vi.spyOn(live, 'focus')
  let id = 0
  const takeFrom = (from: HTMLElement, then: () => void) => {
    from.focus()
    rerender(view(true))
    const waiting = document.activeElement
    then()
    id += 1
    const before = focused.length
    socket.says({ type: 'taken', id })
    expect(client.viewOnly).toBe(false)
    const took = focused.length > before
    rerender(view(false))
    return { waiting, took }
  }
  expect(takeFrom(button, () => {})).toEqual({ waiting: live, took: true })
  expect(moved).toHaveBeenLastCalledWith({ preventScroll: true })
  expect(focused).toEqual([{ preventScroll: true }])
  expect(takeFrom(button, () => live.blur())).toEqual({ waiting: live, took: true })
  expect(takeFrom(button, () => box.focus())).toEqual({ waiting: live, took: false })
  expect(takeFrom(button, () => button.focus())).toEqual({ waiting: live, took: false })
  expect(takeFrom(box, () => {})).toEqual({ waiting: box, took: false })
})

test('Space on the waiting view neither scrolls the page nor cancels, and the button still cancels', async () => {
  const { made, load } = fakeRFB()
  const changed = vi.fn()
  const panel = (interactive: boolean) => (
    <BrowserPanel status={loaded(ON)} interactive={interactive} onInteractive={changed} onClose={vi.fn()} load={load} />
  )
  const { rerender } = render(panel(false))
  await connected(made)
  screen.getByRole('button', { name: 'Take over' }).focus()
  rerender(panel(true))
  const live = screen.getByRole('img')
  expect(document.activeElement).toBe(live)
  expect(fireEvent.keyDown(live, { key: ' ' })).toBe(false)
  expect(fireEvent.keyDown(live, { key: 'Tab' })).toBe(true)
  expect(changed).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Give the browser back' }))
  expect(changed).toHaveBeenCalledWith(false)
})

test.each([en, pt])('the waiting text promises no few seconds and says that nothing typed arrives yet', (words) => {
  const text = words.browser.takingOver
  expect(text).not.toMatch(/few seconds|alguns segundos/)
  expect(text).toMatch(/until this message changes|até este aviso mudar/)
})

test('a screen reader hears that control is coming and that it is there', async () => {
  const { made, load } = fakeRFB()
  const panel = (interactive: boolean) => (
    <BrowserPanel status={loaded(ON)} interactive={interactive} onInteractive={vi.fn()} onClose={vi.fn()} load={load} />
  )
  const { rerender } = render(panel(false))
  const { socket } = await connected(made)
  const region = screen.getByRole('status')
  expect(region.textContent).toBe('')
  rerender(panel(true))
  expect(region.textContent).toMatch(/Waiting for the agent to finish its current step/)
  socket.says({ type: 'taken', id: 1 })
  expect(region.textContent).toMatch(/the agent can’t click, type or open pages/)
  expect(screen.getByRole('status')).toBe(region)
})

test('a message sent in the chat gives the browser back, a note doesn’t', async () => {
  await open(helpEntries('Sign in'), ON, false, {
    'POST /api/workspaces/1/conversations/7/notes': { status: 202, body: {} },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Take over' }))
  expect(await screen.findByRole('button', { name: 'Give the browser back' })).toBeTruthy()
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  fireEvent.change(box, { target: { value: 'for the record' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add note' }))
  await waitFor(() => expect(box.value).toBe(''))
  expect(screen.getByRole('button', { name: 'Give the browser back' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Add a note (the agent won’t see it)' }))
  fireEvent.change(box, { target: { value: 'I signed in' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Give the browser back' })).toBeNull())
  expect(screen.getByRole('region', { name: 'The agent’s browser' })).toBeTruthy()
})

test('a live connection uses wss on https', () => {
  vi.stubGlobal('WebSocket', FakeSocket)
  const socket = liveSocket('https://tasks.example.com/api/me/browser/live') as unknown as FakeSocket
  expect(String(socket.url)).toBe('wss://tasks.example.com/api/me/browser/live')
})

test('with computers on, the browser can be reached and moved back to the server while it is unavailable', async () => {
  const gone: BrowserStatus = {
    enabled: false,
    reason: 'x',
    reason_code: 'browser_node_gone',
    browsers: {},
    location: { kind: 'computer', node_id: 2, online: false, gone: true },
  }
  const calls = await open(helpEntries('Sign in').slice(0, 1), gone, true)
  fireEvent.click(
    await within(await screen.findByLabelText('Conversation')).findByRole('button', { name: 'More actions' }),
  )
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Show the agent’s browser' }))
  const panel = await screen.findByRole('region', { name: 'The agent’s browser' })
  expect(
    within(panel).getByText('The computer your agent browser ran on was removed. Choose where it runs again.'),
  ).toBeTruthy()
  fireEvent.change(within(panel).getByLabelText('Where the browser runs'), { target: { value: 'server' } })
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ node_id: null })
})

test('with computers off, an unavailable browser still has no browser button and the nodes are never asked', async () => {
  const calls = await open(helpEntries('Sign in').slice(0, 1), { enabled: false, reason: 'x', browsers: {} }, false)
  fireEvent.click(
    await within(await screen.findByLabelText('Conversation')).findByRole('button', { name: 'More actions' }),
  )
  await screen.findByRole('menuitem', { name: 'Build an app in this conversation' })
  expect(screen.queryByRole('menuitem', { name: 'Show the agent’s browser' })).toBeNull()
  expect(calls.some((c) => c.path === '/api/me/nodes')).toBe(false)
})

test('with computers on, the help card for a computer says to look at it', async () => {
  const onComputer: BrowserStatus = {
    ...ON,
    location: { kind: 'computer', node_id: 2, name: 'Studio Mac', online: true },
  }
  await open(helpEntries('Sign in'), onComputer, true)
  expect(await screen.findByText('Look at the browser window on Studio Mac, then press Done.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
})

test('the conversation keeps Stop and the chooser waiting through a move, even when the panel is closed and opened again', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const onComputer: BrowserStatus = {
    ...ON,
    location: { kind: 'computer', node_id: 2, name: 'Studio Mac', online: true },
  }
  const calls = await open(helpEntries('Sign in').slice(0, 1), onComputer, true, {
    'PUT /api/me/browser/location': async () => {
      await held
      return { body: onComputer }
    },
  })
  const show = async () => {
    fireEvent.click(
      await within(await screen.findByLabelText('Conversation')).findByRole('button', { name: 'More actions' }),
    )
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Show the agent’s browser' }))
    return screen.findByRole('region', { name: 'The agent’s browser' })
  }
  const panel = await show()
  fireEvent.change(within(panel).getByLabelText('Where the browser runs'), { target: { value: 'server' } })
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  fireEvent.click(within(panel).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'The agent’s browser' })).toBeNull())
  const again = await show()
  expect((within(again).getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(true)
  expect((within(again).getByLabelText('Where the browser runs') as HTMLSelectElement).disabled).toBe(true)
  release()
  await waitFor(() =>
    expect((within(again).getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(false),
  )
})

test('taking control and giving it back sends no request of its own', async () => {
  const calls = fakeFetch({})
  const changed = vi.fn()
  const view = render(
    <BrowserPanel status={loaded(ON)} interactive={false} onInteractive={changed} onClose={vi.fn()} />,
  )
  fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
  expect(changed).toHaveBeenCalledWith(true)
  view.rerender(<BrowserPanel status={loaded(ON)} interactive onInteractive={changed} onClose={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'Give the browser back' }))
  expect(changed).toHaveBeenCalledWith(false)
  expect(calls).toHaveLength(0)
})

test('stopping the browser requires confirmation', async () => {
  const calls = fakeFetch({ 'POST /api/me/browser/stop': { body: {} } })
  render(<BrowserPanel status={loaded(ON)} interactive={false} onInteractive={vi.fn()} onClose={vi.fn()} />)
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  const dialog = screen.getByRole('alertdialog', { name: 'Stop the browser?' })
  const consequence = within(dialog).getByText(/current page will close/)
  expect(dialog.getAttribute('aria-describedby')).toBe(consequence.id)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(calls).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Stop' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/browser/stop')).toBe(true))
  expect(calls.find((c) => c.path === '/api/me/browser/stop')?.body).toEqual({
    browser: 'personal',
    where: { kind: 'server' },
  })
})
