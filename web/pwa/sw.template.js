const VERSION = '__VERSION__'
const PRECACHE = ['__PRECACHE__']

const PREFIX = 'taskto-shell-'
const CACHE = PREFIX + VERSION
const SHELL = '/index.html'
const SERVER_PATHS = ['/api', '/mcp', '/cli-mcp', '/healthz', '/oauth/callback']

function isServerPath(pathname) {
  return SERVER_PATHS.some((p) => pathname === p || pathname.startsWith(`${p}/`))
}

self.addEventListener('install', (event) => {
  event.waitUntil(install())
})

function cacheMode(url) {
  return url.startsWith('/assets/') ? 'default' : 'reload'
}

async function install() {
  const brand = await fetchBrand()
  await precache()
  if (brand) await quietly(() => keepBrand(brand, async () => true))
}

async function precache() {
  const cache = await caches.open(CACHE)
  try {
    await Promise.all(
      PRECACHE.map(async (url) => {
        const response = await fetch(new Request(url, { cache: cacheMode(url), credentials: 'same-origin' }))
        if (!response.ok) throw new Error(`${url}: ${response.status}`)
        await cache.put(url, response)
      }),
    )
  } catch (e) {
    await caches.delete(CACHE)
    throw e
  }
}

self.addEventListener('activate', (event) => {
  event.waitUntil(cleanUp())
})

const ACTIVATED = '/__taskto-activated'

async function cleanUp() {
  await (await caches.open(CACHE)).put(ACTIVATED, new Response(''))
  const ours = (await caches.keys()).filter((k) => k.startsWith(PREFIX))
  let previous = null
  for (const k of ours) {
    if (k !== CACHE && (await (await caches.open(k)).match(ACTIVATED))) previous = k
  }
  await Promise.all(ours.filter((k) => k !== CACHE && k !== previous).map((k) => caches.delete(k)))
  await self.clients.claim()
}

self.addEventListener('message', (event) => {
  const data = event.data
  if (!data) return
  if (data.type === 'TAKE_SHARE') takeShare(event)
  if (data.type === 'SKIP_WAITING') self.skipWaiting()
  if (data.type === 'BRAND') event.waitUntil(syncBrand())
  if (data.type === 'PUSH_STRINGS') event.waitUntil(keepStrings(data.strings))
})

const BRAND = 'taskto.ai'
const BRAND_CACHE = 'taskto-brand'
const BRAND_KEY = '/__taskto-brand'
const BRAND_ICONS = '/api/branding/icon/'
const MANIFEST = '/manifest.webmanifest'
const BRAND_WAIT = 3000
let brandWork = Promise.resolve()

function checkedBrand(value) {
  const { name, icon_url: icon } = value ?? {}
  if (typeof name !== 'string' || !name || name.length > 128 || typeof icon !== 'string') return null
  if (icon && !/^\/api\/branding\/icon\/\w+$/.test(icon)) return null
  return { name, icon_url: icon }
}

function fetchFresh(url, credentials) {
  return fetch(new Request(url, { cache: 'reload', credentials, signal: AbortSignal.timeout(BRAND_WAIT) }))
}

async function fetchBrand() {
  try {
    const response = await fetchFresh('/api/branding', 'omit')
    return response.ok ? checkedBrand(await response.json()) : null
  } catch {
    return null
  }
}

async function readBrand() {
  try {
    const hit = await (await caches.open(BRAND_CACHE)).match(BRAND_KEY)
    return hit ? checkedBrand(await hit.json()) : null
  } catch {
    return null
  }
}

async function quietly(work) {
  try {
    await work()
  } catch {}
}

function syncBrand() {
  brandWork = brandWork.then(() =>
    quietly(async () => {
      const brand = await fetchBrand()
      if (brand) await keepBrand(brand, refreshShell)
    }),
  )
  return brandWork
}

async function keepBrand(brand, prepareShell) {
  const text = JSON.stringify(brand)
  const holds = async (cache) => (await (await cache.match(BRAND_KEY))?.text()) === text
  const shared = await caches.open(BRAND_CACHE)
  if (!(await holds(shared))) {
    await keepIcons(shared, brand.icon_url)
    await shared.put(BRAND_KEY, new Response(text))
  }
  const shell = await caches.open(CACHE)
  if (!(await holds(shell)) && (await prepareShell(shell))) await shell.put(BRAND_KEY, new Response(text))
}

async function keepIcons(cache, icon) {
  const urls = icon ? ['', '?size=32', '?size=192'].map((size) => icon + size) : []
  for (const url of urls) {
    const response = await fetchFresh(url, 'omit')
    if (!response.ok) throw new Error(`${url}: ${response.status}`)
    await cache.put(url, response)
  }
  for (const { url } of await cache.keys()) {
    const { pathname, search } = new URL(url)
    if (pathname !== BRAND_KEY && !urls.includes(pathname + search)) await cache.delete(pathname + search)
  }
}

async function refreshShell(cache) {
  if (!(await cache.match(SHELL))) return false
  const [page, manifest] = await Promise.all([SHELL, MANIFEST].map((url) => fetchFresh(url, 'same-origin')))
  if (!page.ok || !manifest.ok) return false
  const assets = [...(await page.clone().text()).matchAll(/ (?:src|href)="(\/assets\/[^"]+)"/g)].map((m) => m[1])
  if (!assets.length || !assets.every((url) => PRECACHE.includes(url))) return false
  await cache.put(SHELL, page)
  await cache.put(MANIFEST, manifest)
  return true
}
const KINDS = [
  'conversation_permission',
  'conversation_reminder',
  'card_assigned',
  'card_comment',
  'card_mention',
  'card_due',
  'card_overdue',
  'app_effect_failed',
  'app_reminder',
  'changed',
]
const STRINGS_CACHE = 'taskto-push-strings'
const STRINGS_KEY = '/__taskto-push-strings'
const MAX_STRING = 200

async function keepStrings(strings) {
  if (!strings || typeof strings !== 'object') return
  const clean = {}
  for (const kind of KINDS) {
    if (typeof strings[kind] === 'string' && strings[kind].length <= MAX_STRING) clean[kind] = strings[kind]
  }
  const cache = await caches.open(STRINGS_CACHE)
  await cache.put(STRINGS_KEY, new Response(JSON.stringify(clean)))
}

async function readStrings() {
  try {
    const hit = await (await caches.open(STRINGS_CACHE)).match(STRINGS_KEY)
    return hit ? await hit.json() : {}
  } catch {
    return {}
  }
}

function notificationId(value) {
  return Number.isSafeInteger(value) && value > 0 ? value : 0
}

self.addEventListener('push', (event) => {
  event.waitUntil(showPush(event))
})

async function showPush(event) {
  let data = {}
  try {
    data = event.data ? event.data.json() : {}
  } catch {
    data = {}
  }
  const id = notificationId(data?.id)
  const kind = KINDS.includes(data?.kind) ? data.kind : 'changed'
  const strings = await readStrings()
  const brand = (await fetchBrand()) ?? (await readBrand())
  await self.registration.showNotification(brand?.name ?? BRAND, {
    body: strings[kind] || strings.changed || '',
    tag: id ? `taskto-notification-${id}` : 'taskto-notification',
    data: { id },
    icon: brand?.icon_url ? `${brand.icon_url}?size=192` : '/icons/icon-192.png',
  })
  for (const client of await self.clients.matchAll({ type: 'window', includeUncontrolled: true })) {
    client.postMessage({ type: 'PUSH_RECEIVED' })
  }
  await syncBrand()
}

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  const id = notificationId(event.notification.data?.id)
  event.waitUntil(openApp(id ? `/notification/${id}` : '/'))
})

async function openApp(path) {
  const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
  const open = windows.find((c) => new URL(c.url).origin === self.location.origin)
  if (open) {
    await open.focus()
    open.postMessage({ type: 'OPEN', path })
    return
  }
  await self.clients.openWindow(path)
}

const shares = new Map()
const MAX_SHARE = 15 * 1024 * 1024
const SHARE_LIFETIME = 60_000
const FILE_TYPES = new Map([
  ['image/jpeg', 'jpg'],
  ['image/png', 'png'],
  ['image/webp', 'webp'],
  ['image/gif', 'gif'],
  ['image/avif', 'avif'],
  ['application/pdf', 'pdf'],
])

function startsWith(bytes, text, offset = 0) {
  return [...text].every((character, index) => bytes[offset + index] === character.charCodeAt(0))
}

function sniff(bytes) {
  if (bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return 'image/jpeg'
  if (startsWith(bytes, '\x89PNG\r\n\x1a\n')) return 'image/png'
  if (startsWith(bytes, 'GIF87a') || startsWith(bytes, 'GIF89a')) return 'image/gif'
  if (startsWith(bytes, 'RIFF') && startsWith(bytes, 'WEBP', 8)) return 'image/webp'
  if (startsWith(bytes, '%PDF-')) return 'application/pdf'
  if (startsWith(bytes, 'ftyp', 4)) {
    const end = Math.min(((bytes[0] << 24) | (bytes[1] << 16) | (bytes[2] << 8) | bytes[3]) >>> 0, bytes.length)
    for (let at = 8; at + 4 <= end; at += at === 8 ? 8 : 4) {
      if (startsWith(bytes, 'avif', at) || startsWith(bytes, 'avis', at)) return 'image/avif'
    }
  }
}

async function recognised(file) {
  const bytes = new Uint8Array(await file.slice(0, 64).arrayBuffer())
  return sniff(bytes) === file.type
}

async function readShare(request) {
  const type = request.headers.get('Content-Type')
  if (!/^multipart\/form-data;/i.test(type) || !request.body) return
  const reader = request.body.getReader()
  const chunks = []
  let size = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    size += value.byteLength
    if (size > MAX_SHARE + 64 * 1024) {
      await reader.cancel()
      return
    }
    chunks.push(value)
  }
  const form = await new Response(new Blob(chunks), { headers: { 'Content-Type': type } }).formData()
  const files = []
  let total = 0
  for (const file of form.getAll('files')) {
    const extension = FILE_TYPES.get(file.type)
    if (!extension || !file.size || files.length >= 10 || !(await recognised(file))) return
    total += file.size
    files.push({ file, extension })
  }
  const text = form.get('url') || form.get('text')
  if (text && !files.length) {
    if (typeof text !== 'string' || text.length > 8192) return
    const link = text.trim().split(/\s+/).at(-1)
    if (!/^https?:\/\//i.test(link)) return
    const url = new URL(link)
    if (!url.hostname || url.username || url.password) return
    files.push({ file: new File([link], 'link.txt', { type: 'text/plain' }), extension: 'txt', link })
  }
  if (files.length && total <= MAX_SHARE) return files
}

async function receiveShare(request, client) {
  const redirect = Response.redirect(new URL('/share', self.location.origin), 303)
  const origin = request.headers.get('Origin')
  if (origin && origin !== self.location.origin) return redirect
  if (request.headers.get('Sec-Fetch-Site') === 'cross-site') return redirect
  if (!client || shares.size >= 3) return redirect
  try {
    const response = await fetch(new Request('/api/me', { cache: 'no-store', redirect: 'error' }))
    if (!response.ok) return redirect
    const { user, session } = await response.json()
    if (!Number.isSafeInteger(user?.id) || user.id <= 0 || typeof session !== 'string' || !session) return redirect
    const files = await readShare(request)
    if (!files || shares.size >= 3) return redirect
    const timer = setTimeout(() => shares.delete(client), SHARE_LIFETIME)
    shares.set(client, { user: user.id, session, files, timer, expires: Date.now() + SHARE_LIFETIME })
  } catch {
    return redirect
  }
  return redirect
}

function takeShare(event) {
  const client = event.source?.id
  const held = shares.get(client)
  if (held) {
    shares.delete(client)
    clearTimeout(held.timer)
  }
  const matches =
    held && held.expires > Date.now() && held.user === event.data.user && held.session === event.data.session
  event.ports[0]?.postMessage(matches ? held.files : null)
}

self.addEventListener('fetch', (event) => {
  const request = event.request
  const url = new URL(request.url)
  if (url.origin !== self.location.origin) return
  if (request.method === 'POST' && request.mode === 'navigate' && url.pathname === '/share-target') {
    event.respondWith(receiveShare(request, event.resultingClientId))
    return
  }
  if (request.method === 'GET' && request.mode !== 'navigate' && url.pathname.startsWith(BRAND_ICONS)) {
    event.respondWith(brandIcon(request, url.pathname + url.search))
    return
  }
  if (request.method !== 'GET' || isServerPath(url.pathname)) return

  if (request.mode === 'navigate') {
    event.respondWith(networkFirst(request, SHELL))
    return
  }
  if (url.pathname === MANIFEST) {
    event.respondWith(networkFirst(request, MANIFEST))
    return
  }
  if (PRECACHE.includes(url.pathname) || url.pathname.startsWith('/assets/')) {
    event.respondWith(fromCache(request, url.pathname))
  }
})

async function networkFirst(request, path) {
  try {
    return await fetch(request)
  } catch (e) {
    const kept = await lookup(path)
    if (kept) return kept
    throw e
  }
}

async function brandIcon(request, path) {
  return (await (await caches.open(BRAND_CACHE)).match(path)) || fetch(request)
}

async function fromCache(request, pathname) {
  return (await lookup(pathname)) || fetch(request)
}

async function lookup(pathname) {
  const own = await (await caches.open(CACHE)).match(pathname)
  return own || caches.match(pathname)
}
