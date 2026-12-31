import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { beforeEach, expect, test, vi } from 'vitest'
import { renderServiceWorker } from './plugin'

const template = readFileSync(join(import.meta.dirname, 'sw.template.js'), 'utf8')
const PRECACHE = ['/assets/AppsPage-def456.js', '/assets/index-abc123.js', '/icons/icon-192.png', '/index.html']

type Listener = (event: unknown) => void

class FakeCache {
  entries = new Map<string, Response>()
  async put(key: string | Request, response: Response) {
    this.entries.set(typeof key === 'string' ? key : new URL(key.url).pathname, response)
  }
  async keys() {
    return [...this.entries.keys()].map((path) => ({ url: `https://tasks.example.com${path}` }))
  }
  async delete(key: string) {
    return this.entries.delete(key)
  }
  async match(key: string) {
    return this.entries.get(key)?.clone()
  }
}
class FakeCaches {
  all = new Map<string, FakeCache>()
  async open(name: string) {
    if (!this.all.has(name)) this.all.set(name, new FakeCache())
    return this.all.get(name) as FakeCache
  }
  async keys() {
    return [...this.all.keys()]
  }
  async delete(name: string) {
    return this.all.delete(name)
  }
  async match(key: string) {
    for (const c of this.all.values()) {
      const hit = await c.match(key)
      if (hit) return hit
    }
    return undefined
  }
}

function boot(
  version = 'v1',
  network: (url: string, init?: RequestInit) => Promise<Response> = async (url) => new Response(`body of ${url}`),
  caches = new FakeCaches(),
) {
  const listeners = new Map<string, Listener>()
  const self = {
    location: { origin: 'https://tasks.example.com' },
    addEventListener: (type: string, l: Listener) => listeners.set(type, l),
    skipWaiting: vi.fn(),
    clients: {
      claim: vi.fn(async () => {}),
      matchAll: vi.fn(async (): Promise<unknown[]> => []),
      openWindow: vi.fn(async (_path: string) => null),
    },
    registration: { showNotification: vi.fn(async (_title: string, _options: unknown) => {}) },
  }
  const networkRequests: Request[] = []
  const fetchCalls: { url: string; cache?: string }[] = []
  const fakeFetch = async (input: Request | string) => {
    const request = typeof input === 'string' ? new Request(input) : input
    networkRequests.push(request)
    fetchCalls.push({ url: new URL(request.url).pathname, cache: request.cache })
    return network(request.url.slice(new URL(request.url).origin.length), undefined)
  }
  class WorkerRequest extends Request {
    constructor(input: string | Request, init?: RequestInit) {
      super(typeof input === 'string' ? new URL(input, self.location.origin).href : input, init)
    }
  }
  const code = renderServiceWorker(template, PRECACHE, version)
  new Function('self', 'caches', 'fetch', 'Request', 'URL', code)(self, caches, fakeFetch, WorkerRequest, URL)

  const dispatchWait = async (type: string) => {
    let work: Promise<unknown> = Promise.resolve()
    listeners.get(type)?.({ waitUntil: (p: Promise<unknown>) => (work = p) })
    await work
  }
  const request = async (
    path: string,
    { method = 'GET', mode = 'cors', origin = 'https://tasks.example.com' } = {},
  ) => {
    const req = new Request(origin + path, { method })
    Object.defineProperty(req, 'mode', { value: mode })
    let answer: Promise<Response> | undefined
    listeners.get('fetch')?.({ request: req, respondWith: (p: Promise<Response>) => (answer = p) })
    return answer ? await answer : 'pass'
  }
  const emit = async (type: string, event: Record<string, unknown>) => {
    let work: Promise<unknown> = Promise.resolve()
    listeners.get(type)?.({ ...event, waitUntil: (p: Promise<unknown>) => (work = p) })
    await work
  }
  return { self, caches, networkRequests, fetchCalls, dispatchWait, request, listeners, emit }
}

const text = async (r: Response | 'pass') => (r === 'pass' ? r : r.text())

let sw: ReturnType<typeof boot>
beforeEach(() => {
  sw = boot()
})

test('install takes the whole app, the lazy chunks too, and only hashed assets from the HTTP cache', async () => {
  await sw.dispatchWait('install')
  const cache = await sw.caches.open('taskto-shell-v1')
  expect([...cache.entries.keys()].sort()).toEqual(PRECACHE)
  expect(sw.fetchCalls.map((c) => c.url).sort()).toEqual(['/api/branding', ...PRECACHE])
  expect(Object.fromEntries(sw.fetchCalls.map((c) => [c.url, c.cache]))).toEqual({
    '/api/branding': 'reload',
    '/assets/AppsPage-def456.js': 'default',
    '/assets/index-abc123.js': 'default',
    '/icons/icon-192.png': 'reload',
    '/index.html': 'reload',
  })
})

test('install fails, leaving no half cache, when one file cannot be downloaded', async () => {
  const broken = boot('v1', async (url) =>
    url.includes('AppsPage') ? new Response('', { status: 404 }) : new Response('x'),
  )
  await expect(broken.dispatchWait('install')).rejects.toThrow(/AppsPage/)
  expect(await broken.caches.keys()).toEqual([])
})

test('an update waits: it does not take over by itself, and does when asked', async () => {
  await sw.dispatchWait('install')
  expect(sw.self.skipWaiting).not.toHaveBeenCalled()
  sw.listeners.get('message')?.({ data: { type: 'SKIP_WAITING' } })
  expect(sw.self.skipWaiting).toHaveBeenCalledOnce()
  sw.listeners.get('message')?.({ data: { type: 'something else' } })
  expect(sw.self.skipWaiting).toHaveBeenCalledOnce()
})

test('activate keeps this version and the previous active one, drops older ones, and claims', async () => {
  const caches = new FakeCaches()
  for (const old of ['taskto-shell-v0', 'taskto-shell-v1']) {
    await (await caches.open(old)).put('/__taskto-activated', new Response(''))
  }
  await caches.open('other-app-cache')
  const v2 = boot('v2', undefined, caches)
  await caches.open('taskto-shell-v2')
  await v2.dispatchWait('activate')
  expect(await caches.keys()).toEqual(['taskto-shell-v1', 'other-app-cache', 'taskto-shell-v2'])
  expect(v2.self.clients.claim).toHaveBeenCalled()
})

test('two deploys before an update: the version tabs still run keeps its cache', async () => {
  const caches = new FakeCaches()
  await (await caches.open('taskto-shell-v1')).put('/__taskto-activated', new Response(''))
  await (await caches.open('taskto-shell-v1')).put('/assets/Apps-v1.js', new Response('v1 chunk'))
  await caches.open('taskto-shell-v2')
  const v3 = boot('v3', async () => new Response('missing', { status: 404 }), caches)
  await caches.open('taskto-shell-v3')
  await v3.dispatchWait('activate')
  expect(await caches.keys()).toEqual(['taskto-shell-v1', 'taskto-shell-v3'])
  expect(await text(await v3.request('/assets/Apps-v1.js'))).toBe('v1 chunk')
})

test('precached files are answered from the cache, and an old tab still gets its old chunks', async () => {
  const caches = new FakeCaches()
  await (await caches.open('taskto-shell-v0')).put('/assets/Old-111.js', new Response('old chunk'))
  const v1 = boot('v1', async () => new Response('from the network'), caches)
  await v1.dispatchWait('install')
  await (await caches.open('taskto-shell-v1')).put('/assets/index-abc123.js', new Response('cached'))
  expect(await text(await v1.request('/assets/index-abc123.js'))).toBe('cached')
  expect(await text(await v1.request('/assets/Old-111.js'))).toBe('old chunk')
})

test("the worker file and other routes are the browser's; an unknown asset goes to the network, uncached", async () => {
  await sw.dispatchWait('install')
  expect(await sw.request('/sw.js')).toBe('pass')
  expect(await sw.request('/some/other/file.json')).toBe('pass')
  expect(await text(await sw.request('/assets/unknown-zzz.js'))).toBe('body of /assets/unknown-zzz.js')
  expect([...(await sw.caches.open('taskto-shell-v1')).entries.keys()].sort()).toEqual(PRECACHE)
})

test("never answers, or caches, the server's routes", async () => {
  await sw.dispatchWait('install')
  const before = [...(await sw.caches.open('taskto-shell-v1')).entries.keys()]
  for (const path of [
    '/api/me',
    '/api/workspaces/1/conversations',
    '/api/workspaces/1/spaces/2/apps/3/offline',
    '/api/workspaces/1/spaces/2/apps/3/uploads/abc',
    '/mcp',
    '/cli-mcp',
    '/healthz',
    '/healthz/backup',
    '/oauth/callback',
  ]) {
    expect(await sw.request(path), path).toBe('pass')
    expect(await sw.request(path, { mode: 'navigate' }), `navigate ${path}`).toBe('pass')
  }
  expect([...(await sw.caches.open('taskto-shell-v1')).entries.keys()]).toEqual(before)
})

test('answers only GET requests of its own origin', async () => {
  await sw.dispatchWait('install')
  expect(await sw.request('/assets/index-abc123.js', { method: 'POST' })).toBe('pass')
  expect(await sw.request('/assets/index-abc123.js', { origin: 'https://cdn.example.com' })).toBe('pass')
})

test("a page navigation goes to the network, so a link to an app route is the server's page", async () => {
  await sw.dispatchWait('install')
  const answer = await sw.request('/w/4/boards', { mode: 'navigate' })
  expect(await text(answer)).toBe('body of /w/4/boards')
})

test('a server error on a navigation is shown as it is, not replaced by the cached page', async () => {
  const down = boot('v1', async (url) =>
    PRECACHE.includes(url) ? new Response('shell') : new Response('boom', { status: 502 }),
  )
  await down.dispatchWait('install')
  const answer = (await down.request('/w/1/apps/3', { mode: 'navigate' })) as Response
  expect(answer.status).toBe(502)
})

test('offline, an app route opens the cached page; a server route is not answered', async () => {
  let online = true
  const flaky = boot('v1', async (url) => {
    if (!online) throw new TypeError('Failed to fetch')
    return new Response(`body of ${url}`)
  })
  await flaky.dispatchWait('install')
  online = false
  expect(await text(await flaky.request('/w/4/boards', { mode: 'navigate' }))).toBe('body of /index.html')
  expect(await text(await flaky.request('/invite', { mode: 'navigate' }))).toBe('body of /index.html')
  expect(await flaky.request('/api/me', { mode: 'navigate' })).toBe('pass')
})

const WORDS = {
  card_assigned: 'A card was assigned to you',
  card_due: 'A card of yours is due',
  card_overdue: 'A card of yours is overdue',
  app_effect_failed: 'An app action needs your attention',
  app_reminder: 'A reminder from one of your apps',
  changed: 'Something changed',
}
const pushOf = (data: unknown) => ({ data: { json: () => (typeof data === 'function' ? data() : data) } })
const shown = (w: ReturnType<typeof boot>) => w.self.registration.showNotification.mock.calls

test('a push shows the brand and the words for its kind, tagged and carrying only its ID', async () => {
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings: WORDS } })
  await sw.emit('push', pushOf({ id: 42, kind: 'card_assigned' }))
  expect(shown(sw)).toHaveLength(1)
  const [title, options] = shown(sw)[0] as [string, Record<string, unknown>]
  expect(title).toBe('taskto.ai')
  expect(options).toEqual({
    body: 'A card was assigned to you',
    tag: 'taskto-notification-42',
    data: { id: 42 },
    icon: '/icons/icon-192.png',
  })
})

test('a reminder from an app is a push of generic words that never carry the record', async () => {
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings: WORDS } })
  await sw.emit('push', pushOf({ id: 9, kind: 'app_reminder', title: 'Pay the rent', record: 4 }))
  const [title, options] = shown(sw)[0] as [string, Record<string, unknown>]
  expect(title).toBe('taskto.ai')
  expect(options).toEqual({
    body: 'A reminder from one of your apps',
    tag: 'taskto-notification-9',
    data: { id: 9 },
    icon: '/icons/icon-192.png',
  })
  expect(JSON.stringify(shown(sw))).not.toContain('Pay the rent')
})

test('a push shows something whatever it carries: unknown kinds and unreadable data say only the brand and a generic line', async () => {
  await sw.emit('push', pushOf({ id: 7, kind: 'card_assigned' }))
  expect((shown(sw)[0] as [string, { body: string }])[1].body).toBe('')
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings: WORDS } })
  await sw.emit('push', pushOf({ id: 8, kind: 'something_new', title: 'Secret plan' }))
  await sw.emit(
    'push',
    pushOf(() => {
      throw new SyntaxError('not JSON')
    }),
  )
  await sw.emit('push', { data: null })
  await sw.emit('push', pushOf({ id: -3, kind: 'changed' }))
  await sw.emit('push', pushOf({ id: '5; drop', kind: 'changed' }))
  const calls = shown(sw) as [string, { body: string; tag: string; data: { id: number } }][]
  expect(calls).toHaveLength(6)
  for (const call of calls.slice(1)) {
    expect(call[0]).toBe('taskto.ai')
    expect(call[1].body).toBe('Something changed')
  }
  expect(calls.slice(1).map((c) => c[1].data.id)).toEqual([8, 0, 0, 0, 0])
  expect(JSON.stringify(calls)).not.toContain('Secret plan')
})

test('the words a page gives are kept only for the kinds the server sends, and short', async () => {
  await sw.emit('message', {
    data: { type: 'PUSH_STRINGS', strings: { ...WORDS, changed: 'x'.repeat(201), extra: 'ignored', card_assigned: 5 } },
  })
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings: 'nope' } })
  await sw.emit('push', pushOf({ id: 1, kind: 'card_assigned' }))
  await sw.emit('push', pushOf({ id: 2, kind: 'changed' }))
  await sw.emit('push', pushOf({ id: 3, kind: 'app_effect_failed' }))
  const bodies = (shown(sw) as [string, { body: string }][]).map((c) => c[1].body)
  expect(bodies).toEqual(['', '', 'An app action needs your attention'])
  const kept = await sw.caches.open('taskto-push-strings')
  expect(await (await kept.match('/__taskto-push-strings'))?.json()).toEqual({
    ...WORDS,
    changed: undefined,
    card_assigned: undefined,
  })
})

test('a push of a kind that a cache made before it existed has no words for says the generic line', async () => {
  const { card_due: _due, card_overdue: _overdue, ...old } = WORDS
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings: old } })
  await sw.emit('push', pushOf({ id: 1, kind: 'card_due' }))
  await sw.emit('push', pushOf({ id: 2, kind: 'card_overdue' }))
  await sw.emit('push', pushOf({ id: 3, kind: 'card_assigned' }))
  const bodies = (shown(sw) as [string, { body: string }][]).map((c) => c[1].body)
  expect(bodies).toEqual(['Something changed', 'Something changed', 'A card was assigned to you'])
})

test('a kind the saved words lack (kept from before an update) says the generic line', async () => {
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings: WORDS } })
  await sw.emit('push', pushOf({ id: 1, kind: 'card_comment' }))
  await sw.emit('push', pushOf({ id: 2, kind: 'card_mention' }))
  const bodies = (shown(sw) as [string, { body: string }][]).map((c) => c[1].body)
  expect(bodies).toEqual(['Something changed', 'Something changed'])
})

test('a push tells the open pages, which ask the inbox again', async () => {
  const page = { url: 'https://tasks.example.com/w/1/home', postMessage: vi.fn() }
  sw.self.clients.matchAll.mockResolvedValue([page])
  await sw.emit('push', pushOf({ id: 1, kind: 'changed' }))
  expect(page.postMessage).toHaveBeenCalledWith({ type: 'PUSH_RECEIVED' })
})

const PAGE = (name: string, asset = '/assets/index-abc123.js') =>
  `<title>${name}</title><script type="module" crossorigin src="${asset}"></script>`

function brandedServer(first = { name: 'Oak & Pine', icon_url: '/api/branding/icon/ONE' }) {
  const server = { brand: first, asset: '/assets/index-abc123.js', up: true, seen: [] as string[] }
  const network = async (url: string) => {
    server.seen.push(url)
    if (!server.up) throw new TypeError('offline')
    if (url === '/api/branding') return Response.json(server.brand)
    if (url === '/index.html') return new Response(PAGE(server.brand.name, server.asset))
    if (url === '/manifest.webmanifest') return Response.json({ name: server.brand.name })
    if (url.startsWith('/api/branding/icon/') && !url.startsWith(`${server.brand.icon_url}`))
      return new Response('', { status: 404 })
    return new Response(`body of ${url}`)
  }
  return { server, network }
}
const offlinePage = async (w: ReturnType<typeof boot>) => text(await w.request('/w/1/home', { mode: 'navigate' }))
const lastPush = (w: ReturnType<typeof boot>) => shown(w).at(-1) as [string, { icon: string }]

test('the offline copy, its icons and the push follow a new name and icon, and a reset', async () => {
  const { server, network } = brandedServer()
  const w = boot('v1', network)
  await w.dispatchWait('install')
  server.brand = { name: 'Elm', icon_url: '/api/branding/icon/TWO' }
  await w.emit('message', { data: { type: 'BRAND' } })
  await w.emit('push', pushOf({ id: 1, kind: 'changed' }))
  expect(lastPush(w)).toMatchObject(['Elm', { icon: '/api/branding/icon/TWO?size=192' }])
  server.up = false
  expect(await offlinePage(w)).toBe(PAGE('Elm'))
  expect(await text(await w.request('/manifest.webmanifest'))).toBe('{"name":"Elm"}')
  for (const size of ['', '?size=32', '?size=192'])
    expect(await text(await w.request(`/api/branding/icon/TWO${size}`))).toBe(`body of /api/branding/icon/TWO${size}`)
  await expect(w.request('/api/branding/icon/ONE')).rejects.toThrow('offline')

  await w.emit('push', pushOf({ id: 2, kind: 'changed' }))
  expect(lastPush(w)[0]).toBe('Elm')

  server.up = true
  server.brand = { name: 'taskto.ai', icon_url: '' }
  await w.emit('push', pushOf({ id: 3, kind: 'changed' }))
  expect(lastPush(w)).toMatchObject(['taskto.ai', { icon: '/icons/icon-192.png' }])
  server.up = false
  expect(await offlinePage(w)).toBe(PAGE('taskto.ai'))
  await expect(w.request('/api/branding/icon/TWO')).rejects.toThrow('offline')
})

test('a page of another build, or one that is not the app, never replaces the offline copy', async () => {
  const { server, network } = brandedServer()
  const w = boot('v1', network)
  await w.dispatchWait('install')
  for (const asset of ['/assets/index-NEXT.js', '/login.js']) {
    server.up = true
    server.brand = { name: `Elm ${asset}`, icon_url: '' }
    server.asset = asset
    await w.emit('message', { data: { type: 'BRAND' } })
    server.up = false
    expect(await offlinePage(w)).toBe(PAGE('Oak & Pine'))
  }
  server.up = true
  server.asset = '/assets/index-abc123.js'
  await w.emit('message', { data: { type: 'BRAND' } })
  server.up = false
  expect(await offlinePage(w)).toContain('Elm')
})

test('an unchanged name and icon downloads nothing again', async () => {
  const { server, network } = brandedServer()
  const w = boot('v1', network)
  await w.dispatchWait('install')
  server.seen.length = 0
  await w.emit('message', { data: { type: 'BRAND' } })
  expect(server.seen).toEqual(['/api/branding'])
})

test('a push shows a hostile name as plain text and refuses an answer that is not a name and an icon', async () => {
  const { server, network } = brandedServer({ name: '"</title><b>\u200fA', icon_url: '' })
  const w = boot('v1', network)
  await w.emit('push', pushOf({ id: 1, kind: 'changed' }))
  expect(lastPush(w)[0]).toBe('"</title><b>\u200fA')
  for (const brand of [
    { name: 'Evil', icon_url: 'https://evil.example/x.png' },
    { name: 'Evil', icon_url: '/api/me' },
    { name: '', icon_url: '' },
    { name: 'x'.repeat(129), icon_url: '' },
    { name: 5, icon_url: '' },
    null,
  ]) {
    server.brand = brand as typeof server.brand
    await w.emit('push', pushOf({ id: 2, kind: 'changed' }))
    expect(lastPush(w)).toMatchObject(['"</title><b>\u200fA', { icon: '/icons/icon-192.png' }])
  }
})

test('the name and icon are asked for without the login, and no other API path is ever answered', async () => {
  const { network } = brandedServer()
  const w = boot('v1', network)
  await w.dispatchWait('install')
  await w.emit('push', pushOf({ id: 1, kind: 'changed' }))
  const asked = w.networkRequests.filter((r) => new URL(r.url).pathname.startsWith('/api/'))
  expect(asked.length).toBeGreaterThan(0)
  expect(asked.every((r) => r.credentials === 'omit')).toBe(true)
  for (const path of ['/api/branding', '/api/branding/iconic', '/api/me']) expect(await w.request(path)).toBe('pass')
  expect(await w.request('/api/branding/icon/ONE', { method: 'POST' })).toBe('pass')
})

test('clicking a push opens the app at the notification, in a new window when none is open', async () => {
  const close = vi.fn()
  await sw.emit('notificationclick', { notification: { close, data: { id: 42 } } })
  expect(close).toHaveBeenCalled()
  expect(sw.self.clients.openWindow).toHaveBeenCalledWith('/notification/42')
})

test('clicking a push focuses the open app and tells it where to go, without reloading it', async () => {
  const page = { url: 'https://tasks.example.com/w/1/boards', focus: vi.fn(async () => {}), postMessage: vi.fn() }
  const other = { url: 'https://other.example.org/', focus: vi.fn(async () => {}), postMessage: vi.fn() }
  sw.self.clients.matchAll.mockResolvedValue([other, page])
  await sw.emit('notificationclick', { notification: { close: vi.fn(), data: { id: 9 } } })
  expect(page.focus).toHaveBeenCalled()
  expect(page.postMessage).toHaveBeenCalledWith({ type: 'OPEN', path: '/notification/9' })
  expect(other.postMessage).not.toHaveBeenCalled()
  expect(sw.self.clients.openWindow).not.toHaveBeenCalled()
})

test('a click on a notification with no usable ID opens the app, never a path made from the data', async () => {
  for (const data of [undefined, {}, { id: 0 }, { id: '../../api/me' }, { id: 1.5 }]) {
    await sw.emit('notificationclick', { notification: { close: vi.fn(), data } })
  }
  expect(sw.self.clients.openWindow.mock.calls.map((c) => c[0])).toEqual(['/', '/', '/', '/', '/'])
})

test('a push never makes the worker answer or store anything private from the server', async () => {
  await sw.dispatchWait('install')
  const before = [...(await sw.caches.open('taskto-shell-v1')).entries.keys()]
  await sw.emit('push', pushOf({ id: 1, kind: 'changed' }))
  expect([...(await sw.caches.open('taskto-shell-v1')).entries.keys()]).toEqual(before)
  expect(await sw.request('/notification/1', { mode: 'navigate' })).toBeInstanceOf(Response)
  expect(await sw.request('/api/me/notifications/1')).toBe('pass')
})

const shareManifest = JSON.parse(readFileSync(join(import.meta.dirname, '../public/manifest.webmanifest'), 'utf8'))
const origin = 'https://tasks.example.com'
const account = { user: 7, session: 'first' }

function signedIn() {
  return boot('v1', async () => Response.json({ user: { id: account.user }, session: account.session }))
}

async function share(
  worker: ReturnType<typeof boot>,
  body: FormData,
  resultingClientId = 'receiver',
  headers?: HeadersInit,
) {
  const { method, action } = shareManifest.share_target
  const request = new Request(origin + action, { method, body, headers })
  Object.defineProperty(request, 'mode', { value: 'navigate' })
  let result: Promise<Response> | undefined
  worker.listeners.get('fetch')?.({ request, resultingClientId, respondWith: (p: Promise<Response>) => (result = p) })
  const redirect = await result
  expect(redirect?.status).toBe(303)
  expect(redirect?.headers.get('Location')).toBe(`${origin}/share`)
}

async function take(worker: ReturnType<typeof boot>, id = 'receiver', who = account) {
  const postMessage = vi.fn()
  await worker.emit('message', { data: { type: 'TAKE_SHARE', ...who }, source: { id }, ports: [{ postMessage }] })
  return postMessage.mock.calls[0][0]
}

const magic = {
  'image/jpeg': [0xff, 0xd8, 0xff, 0xe0],
  'image/png': [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a],
  'image/gif': [...'GIF89a'].map((c) => c.charCodeAt(0)),
  'image/webp': [...'RIFF\0\0\0\0WEBP'].map((c) => c.charCodeAt(0)),
  'image/avif': [0, 0, 0, 0x14, ...'ftypavif\0\0\0\0avifmif1'].map((c) =>
    typeof c === 'string' ? c.charCodeAt(0) : c,
  ),
  'application/pdf': [...'%PDF-1.7'].map((c) => c.charCodeAt(0)),
} as const

const sample = (type: keyof typeof magic, size = 0, name = 'shared') =>
  new File([new Uint8Array([...magic[type], ...new Uint8Array(Math.max(0, size - magic[type].length))])], name, {
    type,
  })

const linkForm = (text = 'https://example.com/private?q=hello', field = 'text') => {
  const form = new FormData()
  form.set(field, text)
  return form
}

test('a cross-site navigation cannot seed a draft', async () => {
  const worker = signedIn()
  await share(worker, linkForm(), 'receiver', { Origin: 'https://other.example.com' })
  expect(await take(worker)).toBeNull()
  await share(worker, linkForm(), 'receiver', { 'Sec-Fetch-Site': 'cross-site' })
  expect(await take(worker)).toBeNull()
})

test('the manifest sends multipart shares to the worker and opens the two workspace shortcuts', async () => {
  expect(shareManifest.shortcuts.map((s: { url: string }) => s.url)).toEqual(['/new', '/library'])
  expect(shareManifest.share_target).toMatchObject({
    method: 'POST',
    enctype: 'multipart/form-data',
    params: {
      url: 'url',
      text: 'text',
      files: [{ name: 'files', accept: expect.arrayContaining(['image/png', 'application/pdf']) }],
    },
  })
  expect(await sw.request('/share-target', { method: 'POST' })).toBe('pass')
  expect(
    await sw.request('/share-target', { method: 'POST', mode: 'navigate', origin: 'https://other.example.com' }),
  ).toBe('pass')
})

test('only the receiving window takes the files, once, with no upload, URL data or cache entry', async () => {
  const worker = signedIn()
  const form = new FormData()
  form.append('files', sample('image/jpeg', 0, 'one.jpg'))
  form.append('files', sample('application/pdf', 0, 'two.pdf'))
  await share(worker, form)
  await share(worker, linkForm(), 'other')
  expect(await take(worker, 'stranger')).toBeNull()
  const files = await take(worker)
  expect(files.map((item: { extension: string }) => item.extension)).toEqual(['jpg', 'pdf'])
  expect(await files[1].file.text()).toBe('%PDF-1.7')
  expect(await take(worker)).toBeNull()
  const [link] = await take(worker, 'other')
  expect(await link.file.text()).toBe('https://example.com/private?q=hello')
  expect(worker.fetchCalls).toEqual(Array(2).fill({ url: '/api/me', cache: 'no-store' }))
  for (const request of worker.networkRequests) {
    expect(request.method).toBe('GET')
    expect(request.url).toBe(`${origin}/api/me`)
    expect(request.body).toBeNull()
  }
  expect(await worker.caches.keys()).toEqual([])
})

test.each([
  { user: 8, session: 'first' },
  { user: 7, session: 'second' },
])('a different account or login loses the share permanently (%o)', async (who) => {
  const worker = signedIn()
  await share(worker, linkForm())
  expect(await take(worker, 'receiver', who)).toBeNull()
  expect(await take(worker)).toBeNull()
})

test('signed out or too late, no later login can take a share', async () => {
  const out = boot('v1', async () => new Response(null, { status: 401 }))
  await share(out, linkForm())
  expect(await take(out)).toBeNull()
  const worker = signedIn()
  await share(worker, linkForm())
  const now = vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 60_001)
  try {
    expect(await take(worker)).toBeNull()
  } finally {
    now.mockRestore()
  }
})

test('unsupported types, oversized bodies and excess counts are refused as a whole', async () => {
  const worker = signedIn()
  for (const [type, count, bytes] of [
    ['text/html', 1, 1],
    ['image/png', 11, 1],
    ['image/png', 1, 16 * 1024 * 1024],
  ] as const) {
    const form = new FormData()
    for (let i = 0; i < count; i++) {
      form.append('files', type === 'image/png' ? sample(type, bytes, 'test.png') : new File(['<'], 'a.png', { type }))
    }
    await share(worker, form)
    expect(await take(worker)).toBeNull()
  }
})

test.each(Object.keys(magic) as (keyof typeof magic)[])(
  'a %s file is taken only when its bytes match',
  async (type) => {
    const worker = signedIn()
    const good = new FormData()
    good.append('files', sample(type))
    await share(worker, good)
    expect(await take(worker)).toHaveLength(1)
    for (const content of ['image', '<svg xmlns="http://www.w3.org/2000/svg"/>', '\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0']) {
      const bad = new FormData()
      bad.append('files', new File([content], 'x', { type }))
      await share(worker, bad)
      expect(await take(worker)).toBeNull()
    }
  },
)

test('a file whose bytes belong to another allowed type is refused, even among valid files', async () => {
  const worker = signedIn()
  const form = new FormData()
  form.append('files', sample('image/png'))
  form.append('files', new File([new Uint8Array(magic['application/pdf'])], 'x.jpg', { type: 'image/jpeg' }))
  await share(worker, form)
  expect(await take(worker)).toBeNull()
})

test('links can come from Android text or URL fields and are never fetched', async () => {
  const worker = signedIn()
  for (const text of [
    'file:///tmp/test',
    'javascript:alert(1)',
    'https://a:b@example.org',
    `https://example.org/${'x'.repeat(8192)}`,
  ]) {
    await share(worker, linkForm(text))
    expect(await take(worker)).toBeNull()
  }
  await share(worker, linkForm('Page title\nhttps://example.org/'))
  expect((await take(worker))[0].link).toBe('https://example.org/')
  await share(worker, linkForm('https://example.org/', 'url'))
  expect((await take(worker))[0].link).toBe('https://example.org/')
  expect(worker.fetchCalls.every((c) => c.url === '/api/me')).toBe(true)
})

test('an offline share cannot be picked up when connectivity returns', async () => {
  const worker = boot('v1', async () => {
    throw new TypeError('offline')
  })
  await share(worker, linkForm())
  expect(await take(worker)).toBeNull()
  expect(await worker.caches.keys()).toEqual([])
})

test('a permission push shows only the saved translation', async () => {
  await sw.emit('message', {
    data: {
      type: 'PUSH_STRINGS',
      strings: { conversation_permission: 'Your agent needs permission', changed: 'Something changed' },
    },
  })
  await sw.emit('push', pushOf({ id: 5, kind: 'conversation_permission', input: 'private command' }))
  expect(shown(sw)).toEqual([
    ['taskto.ai', expect.objectContaining({ body: 'Your agent needs permission', data: { id: 5 } })],
  ])
})

test.each([
  ['Your chat reminder is due', { ...WORDS, conversation_reminder: 'Your chat reminder is due' }],
  [WORDS.changed, WORDS],
] as const)('a chat reminder push shows only the cached text “%s”', async (body, strings) => {
  await sw.emit('message', { data: { type: 'PUSH_STRINGS', strings } })
  await sw.emit(
    'push',
    pushOf({ id: 17, kind: 'conversation_reminder', title: 'Private chat', content: 'Private note' }),
  )
  expect(shown(sw)).toEqual([
    ['taskto.ai', { body, tag: 'taskto-notification-17', data: { id: 17 }, icon: '/icons/icon-192.png' }],
  ])
})
