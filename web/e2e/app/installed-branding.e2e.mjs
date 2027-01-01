import assert from 'node:assert/strict'
import { api, uninterceptedScenario as scenario, setUp } from '../support.mjs'

const BRANDING = '/api/workspaces/1/server-settings/branding'
const NAME = '"Oak" & </title><b>Pine</b> \u200fעץ'

function colouredIcon(page, colour) {
  return page.evaluate((fill) => {
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 512
    const draw = canvas.getContext('2d')
    draw.fillStyle = fill
    draw.fillRect(0, 0, 512, 512)
    return canvas.toDataURL('image/png').split(',')[1]
  }, colour)
}

async function controlled(page) {
  await page.waitForFunction(() => !!navigator.serviceWorker.controller)
}

async function eventually(what, read) {
  const end = Date.now() + 15_000
  for (;;) {
    const value = await read()
    if (value) return value
    assert.ok(Date.now() < end, `${what} in 15 seconds`)
    await new Promise((resolve) => setTimeout(resolve, 200))
  }
}

function offlineCopySays(page, name) {
  return eventually(`the offline copy says ${name}`, () =>
    page.evaluate(async (wanted) => {
      const kept = await (await caches.open('taskto-brand')).match('/__taskto-brand-kept')
      return (await kept?.json())?.name === wanted
    }, name),
  )
}

async function installedApp(cdp) {
  const { data, errors } = await cdp.send('Page.getAppManifest')
  assert.deepEqual(errors, [])
  const { installabilityErrors } = await cdp.send('Page.getInstallabilityErrors')
  assert.deepEqual(
    installabilityErrors.filter((e) => e.errorId !== 'in-incognito'),
    [],
  )
  const { appId } = await cdp.send('Page.getAppId')
  return { appId, manifest: JSON.parse(data) }
}

function head(page, html) {
  return page.evaluate((source) => {
    const { head } = new DOMParser().parseFromString(source, 'text/html')
    return [...head.querySelectorAll('title, meta, link')].map((e) => e.outerHTML)
  }, html)
}

async function openOffline(page, context, name, sameAsOnline = true) {
  const online = await Promise.all(
    ['/w/1/home', '/manifest.webmanifest'].map(async (path) => (await context.request.get(path)).text()),
  )
  await context.setOffline(true)
  const answer = await page.goto('/w/1/home')
  assert.ok(answer.fromServiceWorker(), 'the active worker answered')
  const manifest = await page.evaluate(async () => (await fetch('/manifest.webmanifest')).json())
  if (sameAsOnline) {
    assert.deepEqual(
      await head(page, await answer.text()),
      await head(page, online[0]),
      'the page the server would send',
    )
    assert.deepEqual(manifest, JSON.parse(online[1]), 'the manifest the server would send')
  }
  await page.getByText(`${name} can’t reach the server.`, { exact: false }).waitFor()
  await page.getByRole('heading', { name: 'Offline', exact: true }).waitFor()
  assert.ok((await page.title()).includes(name), `${await page.title()} has the name ${name}`)
  assert.equal(await page.locator('title').count(), await page.locator('head title').count())
}

async function pushOver(page, context, base, id) {
  const worker = context.serviceWorkers().at(-1)
  await worker.evaluate(() => {
    self.asked = null
    self.registration.showNotification = async (title, { icon }) => {
      self.asked = { title, icon }
    }
  })
  const cdp = await context.newCDPSession(page)
  const registered = Promise.withResolvers()
  cdp.on('ServiceWorker.workerRegistrationUpdated', ({ registrations }) => {
    if (registrations.length) registered.resolve(registrations[0].registrationId)
  })
  await cdp.send('ServiceWorker.enable')
  await cdp.send('ServiceWorker.deliverPushMessage', {
    origin: base,
    registrationId: await registered.promise,
    data: JSON.stringify({ id, kind: 'changed' }),
  })
  const shown = await eventually('the worker asks for the notification', () => worker.evaluate(() => self.asked))
  await cdp.detach()
  return shown
}

scenario('an installed app follows a new name and icon and a reset, offline and in a push too', async (s) => {
  const { page, context, base } = s
  await setUp(s)
  await controlled(page)
  const cdp = await context.newCDPSession(page)
  const before = await installedApp(cdp)
  assert.equal(before.manifest.name, 'taskto.ai')

  const { icon_url: icon } = await api(context, 'PATCH', BRANDING, {
    name: NAME,
    icon: await colouredIcon(page, '#c00000'),
  })
  await page.reload()
  await offlineCopySays(page, NAME)
  const branded = await installedApp(cdp)
  assert.equal(branded.appId, before.appId)
  for (const field of ['id', 'start_url', 'scope'])
    assert.equal(branded.manifest[field], before.manifest[field], `${field} never changes`)
  assert.equal(branded.manifest.name, NAME)
  assert.deepEqual(
    branded.manifest.icons.map(({ src }) => src),
    [`${icon}?size=192`, `${icon}?size=512`],
  )
  assert.equal(
    await page.locator('meta[name="apple-mobile-web-app-title"]').getAttribute('content'),
    NAME,
    'the name Apple devices read',
  )
  assert.equal(await page.locator('link[rel="apple-touch-icon"]').getAttribute('href'), `${icon}?size=180`)

  await openOffline(page, context, NAME)
  assert.equal(await page.locator('meta[name="application-name"]').getAttribute('content'), NAME)
  const colour = await page.evaluate(async (src) => {
    const image = new Image()
    image.src = src
    await image.decode()
    const canvas = document.createElement('canvas')
    const draw = canvas.getContext('2d')
    draw.drawImage(image, 0, 0)
    return [...draw.getImageData(5, 5, 1, 1).data]
  }, icon)
  assert.deepEqual(colour, [192, 0, 0, 255], 'the icon is drawn with no connection')
  await context.setOffline(false)

  assert.deepEqual(await pushOver(page, context, base, 1), { title: NAME, icon: `${icon}?size=192` })

  await api(context, 'DELETE', BRANDING)
  assert.deepEqual(await pushOver(page, context, base, 2), {
    title: 'taskto.ai',
    icon: '/icons/icon-192.png',
  })
  await offlineCopySays(page, 'taskto.ai')
  await openOffline(page, context, 'taskto.ai')
  await context.setOffline(false)
  await page.reload()
  assert.deepEqual(await installedApp(cdp), before)
})

function previousWorker(files) {
  return `
const FILES = ${JSON.stringify(files)}
self.addEventListener('install', (e) => e.waitUntil(caches.open('taskto-shell-previous').then((c) => c.addAll(FILES))))
self.addEventListener('activate', (e) => e.waitUntil(caches.open('taskto-shell-previous')
  .then((c) => c.put('/__taskto-activated', new Response(''))).then(() => self.clients.claim())))
self.addEventListener('message', (e) => { if (e.data?.type === 'SKIP_WAITING') self.skipWaiting() })
self.addEventListener('fetch', (e) => {
  const { pathname } = new URL(e.request.url)
  if (e.request.method !== 'GET' || pathname.startsWith('/api/')) return
  if (e.request.mode === 'navigate') e.respondWith(fetch(e.request).catch(() => caches.match('/index.html')))
  else if (FILES.includes(pathname)) e.respondWith(caches.match(pathname).then((hit) => hit || fetch(e.request)))
})`
}

scenario('a browser with the previous service worker shows the new name, and offline once it updates', async (s) => {
  const { page, context, base } = s
  const current = await (await context.request.get(`${base}/sw.js`)).text()
  const files = JSON.parse(/const PRECACHE = (\[[^\]]*\])/.exec(current)[1])
  let previous = true
  await context.route('**/sw.js', (route) =>
    route.fulfill({
      contentType: 'text/javascript',
      headers: { 'Cache-Control': 'no-cache' },
      body: previous ? previousWorker(files) : current,
    }),
  )
  await setUp(s)
  await controlled(page)
  await api(context, 'PATCH', BRANDING, { name: 'Oak & Pine', icon: await colouredIcon(page, '#c00000') })
  await page.reload()
  const cdp = await context.newCDPSession(page)
  const before = await installedApp(cdp)
  assert.equal(before.manifest.name, 'taskto.ai', 'the previous worker answers with the manifest it kept')
  assert.match(await page.title(), /Oak & Pine/)
  await openOffline(page, context, 'taskto.ai', false)
  await context.setOffline(false)

  previous = false
  await page.goto('/w/1/home')
  await page.evaluate(async () => (await navigator.serviceWorker.getRegistration()).update())
  let reloads = 0
  page.on('load', () => reloads++)
  await eventually('the new worker takes over', () =>
    page.evaluate(async () => {
      const { active, installing, waiting } = await navigator.serviceWorker.getRegistration()
      const kept = (await caches.keys()).filter((name) => name.startsWith('taskto-shell-'))
      return active?.state === 'activated' && !installing && !waiting && kept.length === 2
    }),
  )
  assert.equal(await page.locator('.ui-pinned-toast').count(), 0, 'the page is already this build')
  assert.equal(reloads, 0, 'and is not reloaded')
  await offlineCopySays(page, 'Oak & Pine')
  const after = await installedApp(cdp)
  assert.equal(after.manifest.name, 'Oak & Pine')
  assert.equal(after.appId, before.appId)
  await openOffline(page, context, 'Oak & Pine')
  await context.setOffline(false)
})
