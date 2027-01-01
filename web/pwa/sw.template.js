const VERSION = '__VERSION__'
const PRECACHE = ['__PRECACHE__']

const PREFIX = 'taskto-shell-'
const CACHE = PREFIX + VERSION
const SHELL = '/index.html'
const SERVER_PATHS = ['/api', '/mcp', '/cli-mcp', '/healthz', '/oauth/callback', '/p']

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
  await precache()
  await syncBrand()
}

async function namesOnlyKeptAssets(page) {
  const assets = [...(await page.text()).matchAll(/ (?:src|href)="(\/assets\/[^"]+)"/g)].map((m) => m[1])
  return assets.length > 0 && assets.every((url) => PRECACHE.includes(url))
}

async function isAppManifest(manifest) {
  return (await manifest.json()).id === '/'
}

const BUILT = { '/index.html': namesOnlyKeptAssets, '/manifest.webmanifest': isAppManifest }

async function precache() {
  const cache = await caches.open(CACHE)
  try {
    await Promise.all(
      PRECACHE.map(async (url) => {
        const address = BUILT[url] ? `${url}?built` : url
        const response = await fetch(new Request(address, { cache: cacheMode(url), credentials: 'same-origin' }))
        if (!response.ok) throw new Error(`${url}: ${response.status}`)
        if (BUILT[url] && !(await BUILT[url](response.clone()))) throw new Error(`${url}: not this build's`)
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

function isThisBuild(assets) {
  return Array.isArray(assets) && assets.length > 0 && assets.every((url) => PRECACHE.includes(url))
}

function awaitsShare(client) {
  const { pathname, searchParams } = new URL(client.url)
  return pathname === '/share' && searchParams.get('unreceived') !== '1'
}

async function takeOver() {
  const windows = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
  if (!windows.some(awaitsShare)) await self.skipWaiting()
}

self.addEventListener('message', (event) => {
  const data = event.data
  if (!data) return
  if (data.type === 'TAKE_SHARE') takeShare(event)
  if (data.type === 'IS_BUILD') event.ports[0]?.postMessage(isThisBuild(data.assets))
  if (data.type === 'TAKE_OVER') event.waitUntil(takeOver())
  if (data.type === 'SKIP_WAITING') self.skipWaiting()
  if (data.type === 'BRAND') event.waitUntil(syncBrand())
  if (data.type === 'PUSH_STRINGS') event.waitUntil(keepStrings(data.strings))
})

const BRAND = 'taskto.ai'
const BRAND_CACHE = 'taskto-brand'
const BRAND_SEEN = '/__taskto-brand-seen'
const BRAND_KEPT = '/__taskto-brand-kept'
const BRAND_ICONS = '/api/branding/icon/'
const ICON_SIZES = ['', '?size=32', '?size=180', '?size=192', '?size=512']
const MANIFEST = '/manifest.webmanifest'
const BRAND_WAIT = 3000

function checkedBrand(value) {
  const { name, icon_url: icon } = value ?? {}
  if (typeof name !== 'string' || !name || name.length > 128 || typeof icon !== 'string') return null
  if (icon && !/^\/api\/branding\/icon\/\w+$/.test(icon)) return null
  return { name, icon_url: icon }
}

function fetchPublic(url) {
  return fetch(new Request(url, { cache: 'reload', credentials: 'omit', signal: AbortSignal.timeout(BRAND_WAIT) }))
}

async function fetchBrand() {
  try {
    const response = await fetchPublic('/api/branding')
    return response.ok ? checkedBrand(await response.json()) : null
  } catch {
    return null
  }
}

async function readRecord(key) {
  try {
    const hit = await (await caches.open(BRAND_CACHE)).match(key)
    return hit ? await hit.json() : null
  } catch {
    return null
  }
}

async function readBrand(key) {
  return checkedBrand(await readRecord(key))
}

function exclusively(name, work) {
  const locks = self.navigator?.locks
  return locks ? locks.request(name, work) : work()
}

async function latestBrand() {
  const asked = Date.now()
  const brand = await fetchBrand()
  if (!brand) return readBrand(BRAND_SEEN)
  try {
    return await exclusively(BRAND_SEEN, async () => {
      const last = await readRecord(BRAND_SEEN)
      if (last?.asked > asked && last.asked <= Date.now()) return checkedBrand(last) ?? brand
      const cache = await caches.open(BRAND_CACHE)
      await cache.put(BRAND_SEEN, new Response(JSON.stringify({ ...brand, asked })))
      return brand
    })
  } catch {
    return brand
  }
}

async function syncBrand() {
  await latestBrand()
  await keepBrand()
}

async function keepBrand() {
  try {
    await exclusively(BRAND_KEPT, async () => {
      const brand = await readBrand(BRAND_SEEN)
      if (!brand) return
      const cache = await caches.open(BRAND_CACHE)
      let kept = await readBrand(BRAND_KEPT)
      try {
        if (kept?.name === brand.name && kept.icon_url === brand.icon_url) return
        if (brand.icon_url !== (kept?.icon_url ?? '')) await downloadIcons(cache, brand.icon_url)
        await cache.put(BRAND_KEPT, new Response(JSON.stringify(brand)))
        kept = brand
      } finally {
        await dropOtherIcons(cache, kept?.icon_url)
      }
    })
  } catch {}
}

async function downloadIcons(cache, icon) {
  if (!icon) return
  const results = await Promise.allSettled(
    ICON_SIZES.map(async (size) => {
      const response = await fetchPublic(icon + size)
      if (!response.ok || response.headers.get('Content-Type') !== 'image/png') throw new Error(`${icon}${size}`)
      await cache.put(icon + size, response)
    }),
  )
  if (results.some((r) => r.status === 'rejected')) throw new Error(icon)
}

async function dropOtherIcons(cache, icon) {
  for (const { url } of await cache.keys()) {
    const { pathname, search } = new URL(url)
    if (pathname.startsWith(BRAND_ICONS) && pathname !== icon) await cache.delete(pathname + search)
  }
}

const ESCAPES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }

function brandedPage(html, { name, icon_url: icon }) {
  const between = (page, pattern, value) =>
    page.replace(pattern, (_, before, after) => before + value.replace(/[&<>"']/g, (c) => ESCAPES[c]) + after)
  let page = html
  if (name !== BRAND) {
    page = between(page, /(<title>)[^<]*(<\/title>)/, name)
    page = between(page, /(<meta name="(?:application-name|apple-mobile-web-app-title)" content=")[^"]*(")/g, name)
  }
  if (icon) {
    page = page.replace(/<link rel="icon"[^>]*>/, `<link rel="icon" href="${icon}?size=32" type="image/png" />`)
    page = between(page, /(<link rel="apple-touch-icon" href=")[^"]*(")/, `${icon}?size=180`)
  }
  return page
}

function brandedManifest(json, { name, icon_url: icon }) {
  const manifest = JSON.parse(json)
  if (name !== BRAND) manifest.name = manifest.short_name = name
  if (icon) {
    manifest.icons = [192, 512].map((size) => ({
      src: `${icon}?size=${size}`,
      sizes: `${size}x${size}`,
      type: 'image/png',
      purpose: 'any',
    }))
  }
  return JSON.stringify(manifest)
}

async function keptCopy(path, write) {
  const built = await lookup(path)
  const brand = built && (await readBrand(BRAND_KEPT))
  if (!brand) return built
  const headers = new Headers(built.headers)
  for (const name of ['Content-Length', 'Content-Encoding', 'ETag']) headers.delete(name)
  return new Response(write(await built.text(), brand), { headers })
}

const KINDS = [
  'conversation_permission',
  'conversation_question',
  'conversation_finished',
  'conversation_failed',
  'conversation_stopped',
  'conversation_browser',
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
  const brand = await latestBrand()
  await self.registration.showNotification(brand?.name ?? BRAND, {
    body: strings[kind] || strings.changed || '',
    tag: id ? `taskto-notification-${id}` : 'taskto-notification',
    data: { id },
    icon: brand?.icon_url ? `${brand.icon_url}?size=192` : '/icons/icon-192.png',
  })
  for (const client of await self.clients.matchAll({ type: 'window', includeUncontrolled: true })) {
    client.postMessage({ type: 'PUSH_RECEIVED' })
  }
  await keepBrand()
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
    event.respondWith(networkFirst(request, SHELL, brandedPage))
    return
  }
  if (url.pathname === MANIFEST) {
    event.respondWith(networkFirst(request, MANIFEST, brandedManifest))
    return
  }
  if (PRECACHE.includes(url.pathname) || url.pathname.startsWith('/assets/')) {
    event.respondWith(fromCache(request, url.pathname))
  }
})

async function networkFirst(request, path, write) {
  try {
    return await fetch(request)
  } catch (e) {
    const kept = await keptCopy(path, write)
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
