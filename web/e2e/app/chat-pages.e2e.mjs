import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { openReply, streamReply } from '../replies.mjs'
import { scenario } from '../support.mjs'

const F = '```'
const trip = `<!doctype html>
<html lang="en">
<head>
<title>Trip to Lisbon</title>
<style>
:root { --ink: #14213d; --sun: #fca311 }
body { margin: 0; color: var(--ink); background: linear-gradient(160deg, #fff7e6, #ffffff) }
header { padding: 32px; background: var(--ink); color: white }
.days { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 16px; padding: 24px }
.day { border-radius: 12px; padding: 16px; background: white; box-shadow: 0 2px 12px rgba(0, 0, 0, .12) }
.day::before { content: "\\2600"; color: var(--sun); font-size: 24px }
</style>
</head>
<body>

<header><h1>Three days in Lisbon</h1></header>

<section class="days">
  <div class="day"><h2>Alfama</h2><p>Walk up to the castle.</p></div>
  <div class="day"><h2>Belém</h2><p>The tower and the pastries.</p></div>
  <div class="day"><h2>Sintra</h2><p>A train to the palace.</p></div>
</section>
<svg viewBox="0 0 100 20" width="100%" height="80"><path d="M0 10 Q25 0 50 10 T100 10" fill="none" stroke="#fca311"/></svg>

</body>
</html>`

async function listen() {
  const heard = []
  const server = createServer((request, response) => {
    heard.push(request.url)
    response.end()
  })
  server.on('connection', () => heard.push('connection'))
  await new Promise((ok) => server.listen(0, '127.0.0.1', ok))
  const { port } = server.address()
  return { heard, outside: `http://127.0.0.1:${port}`, host: `//127.0.0.1:${port}`, close: () => server.close() }
}

const hostile = ({ outside, host }) => `<!doctype html>
<html manifest="${outside}/manifest" onload="top.ran = 1">
<head>
<title>Trap</title>
<base href="${outside}/base/" target="_top">
<meta http-equiv="refresh" content="0;url=${outside}/refresh">
<link rel="stylesheet" href="${outside}/sheet"><link rel="preload" as="image" href="${outside}/preload">
<link rel="prefetch" href="${outside}/prefetch"><link rel="preconnect" href="${outside}"><link rel="icon" href="${outside}/icon">
<script src="${outside}/script"></script><script>top.ran = 1; fetch('${outside}/fetch'); location = '${outside}/location'</script>
<style>@import "${outside}/import"; @import url(${outside}/import-url);
@font-face { font-family: f; src: url(${outside}/font) }
:root { --u: url(${outside}/variable) }
body { font-family: f; background: var(--u); background-image: url("${outside}/background") }
p { background: u\\72l(${outside}/escaped); background: image-set("${outside}/set" 1x); cursor: url(${host}/cursor), auto }
@media(min-width:1px){p{background:linear-gradient(red,red),url(${outside}/layer);&:hover{background:url(${outside}/nested)}}}
@layer a{:root{--v:url(${outside}/layered)}}
p::before { content: url(${outside}/content) } li { list-style: url(${outside}/list) }
a:active, a:hover, button:hover { background: url(${outside}/hover) }</style>
</head>
<body background="${outside}/body" onclick="top.ran = 1">
<p style="background:url(${outside}/inline)" onmouseover="top.ran = 1">Words</p><ul><li>One</li></ul>
<img src="${outside}/img" srcset="${outside}/srcset 1x" onerror="top.ran = 1" alt="Picture"><img src="x" onerror="top.ran = 1">
<picture><source srcset="${outside}/source"><img alt="b" src="${host}/picture"></picture>
<iframe src="${outside}/frame"></iframe><iframe srcdoc="<script>top.ran = 1</script>"></iframe>
<object data="${outside}/object"></object><embed src="${outside}/embed"><video src="${outside}/video" poster="${outside}/poster" autoplay></video>
<svg width="90" height="30"><image href="${outside}/svg-image" width="9" height="9"/><use href="${outside}/use#a"/><script>top.ran = 1</script>
<a href="${outside}/svg-link" target="_top"><text y="20">Shape link</text></a><a><animate attributeName="href" values="${outside}/animated"/><text y="28">Moved link</text></a>
<rect width="9" height="9" fill="url(${outside}/paint#a)" filter="url(${outside}/filter#a)"/>
<foreignObject><img xmlns="http://www.w3.org/1999/xhtml" src="${outside}/foreign"/></foreignObject><style>@import "${outside}/svg-import";</style></svg>
<p><math href="${outside}/math"><mi xlink:href="${outside}/math-link">Formula</mi></math></p>
<a href="${outside}/link">Same frame</a> <a href="${outside}/top" target="_top">Whole window</a> <a href="${outside}/blank" target="_blank" ping="${outside}/ping">New window</a>
<a href="/w/1/settings" target="_parent">App link</a> <a href="#here">Page link</a> <a href="javascript:top.ran = 1">Script link</a>
<a href="data:text/html,<script>top.ran = 1</script>">Data link</a> <a href="${outside}/download" download>Download link</a>
<form action="${outside}/form" method="post" target="_top"><input name="a" value="b" autofocus><button>Send it</button><button formaction="${outside}/formaction">Send there</button><input type="image" src="${outside}/input"></form>
<details><summary>More</summary><p>Hidden words</p></details>
</body>
</html>`

const LABELS = [
  'Words',
  'Shape link',
  'Moved link',
  'Formula',
  'Same frame',
  'Whole window',
  'New window',
  'App link',
  'Page link',
  'Script link',
  'Data link',
  'Download link',
  'Send it',
  'Send there',
  'More',
]

const shown = (page) => page.locator('.ui-chat-page-frame').first().contentFrame()

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `a page sent raw and in a fence is shown, enlarged and read as code, at ${width}px`,
    async (s) => {
      const { page } = s
      await page.setViewportSize({ width, height: 900 })
      await openReply(s, `Here it is:\n\n${trip}\n\nAnd again:\n\n${F}html\n${trip}\n${F}\n\nEnjoy.`)
      const figures = page.getByRole('figure', { name: /^Page: .Trip to Lisbon.$/ })
      for (const at of [1, 0]) {
        await page.locator('.ui-chat-page').nth(at).scrollIntoViewIfNeeded()
        const inside = figures.nth(at).locator('iframe').contentFrame()
        await inside.getByRole('heading', { name: 'Three days in Lisbon' }).waitFor()
        const look = await inside.locator('header').evaluate((el) => getComputedStyle(el).backgroundColor)
        assert.equal(look, 'rgb(20, 33, 61)')
      }
      if (process.env.TASKTO_WEB_E2E_LOOK) {
        for (const colorScheme of ['light', 'dark']) {
          await page.emulateMedia({ colorScheme })
          await page.screenshot({ path: `${process.env.TASKTO_WEB_E2E_LOOK}/page-${width}-${colorScheme}.png` })
        }
      }
      const card = figures.first()
      const expand = card.getByRole('button', { name: 'Expand the page' })
      if (touch) {
        const size = await expand.boundingBox()
        assert.ok(size.width >= 44 && size.height >= 44, `the button is ${size.width}×${size.height}`)
      }
      await expand.focus()
      await page.keyboard.press('Enter')
      const dialog = page.getByRole('dialog', { name: /^Page: .Trip to Lisbon.$/ })
      await dialog.locator('iframe').contentFrame().getByRole('heading', { name: 'Alfama' }).waitFor()
      const fits = await dialog.evaluate((el) => {
        const body = el.querySelector('.ui-dialog-body')
        return body.scrollHeight <= body.clientHeight + 1 && body.scrollWidth <= body.clientWidth + 1
      })
      assert.ok(fits, 'the enlarged page fits its dialog')
      await page.keyboard.press('Escape')
      await dialog.waitFor({ state: 'detached' })
      assert.equal(await expand.evaluate((el) => el === document.activeElement), true)

      const saving = page.waitForEvent('download')
      await card.getByRole('button', { name: 'Download the page' }).click()
      const file = await saving
      assert.equal(file.suggestedFilename(), 'Trip to Lisbon.html')
      assert.equal(
        readFileSync(await file.path(), 'utf8'),
        await card.locator('iframe').evaluate((frame) => frame.srcdoc),
      )

      await card.getByRole('radio', { name: 'Preview' }).focus()
      await page.keyboard.press('ArrowRight')
      await card.locator('pre').getByText('Three days in Lisbon').first().waitFor()
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      )
      assert.equal(overflow, 0, 'the window scrolls sideways')
    },
    { touch },
  )
}

for (const [kind, wrap] of [
  ['raw', (html) => html],
  ['in a fence', (html) => `${F}html\n${html}\n${F}`],
]) {
  scenario(`a hostile page ${kind} requests nothing, goes nowhere and can't reach the app`, async (s) => {
    const { page } = s
    const trap = await listen()
    try {
      const asked = []
      const moved = []
      const opened = []
      await openReply(s, wrap(hostile(trap)))
      const inside = shown(page)
      await inside.getByText('Same frame').waitFor()
      const confirmNotice = page.getByRole('button', { name: 'Got it', exact: true })
      await confirmNotice.click()
      await confirmNotice.waitFor({ state: 'detached' })
      await page.waitForTimeout(500)
      const address = page.url()
      page.on('request', (request) => asked.push(request.url()))
      page.on('framenavigated', (frame) => moved.push(frame.url()))
      page.context().on('page', (other) => opened.push(other.url()))
      assert.deepEqual(trap.heard, [], 'asked for before a click')

      const frame = page.frames().find((f) => f !== page.mainFrame())
      assert.equal(page.frames().length, 2, 'the page holds a frame of its own')
      const isolation = await frame.evaluate(() => {
        let reach = 'reached'
        try {
          void parent.document.body
        } catch {
          reach = 'refused'
        }
        return { origin: self.origin, reach }
      })
      assert.deepEqual(isolation, { origin: 'null', reach: 'refused' })
      assert.equal(await inside.locator('form, input, select, textarea, [href], script, iframe').count(), 0)

      for (const label of LABELS) {
        const target = inside.getByText(label, { exact: true })
        for (const options of [{}, { button: 'middle' }, { modifiers: ['ControlOrMeta'] }, { modifiers: ['Shift'] }])
          await target.click({ ...options, force: true, timeout: 5000 })
        await target.focus({ timeout: 5000 })
        await page.keyboard.press('Enter')
      }
      for (let n = 0; n < 12; n++) {
        await page.keyboard.press('Tab')
        await page.keyboard.press('Enter')
        if (await page.getByRole('dialog').count()) await page.keyboard.press('Escape')
      }
      await page.waitForTimeout(500)
      assert.deepEqual(trap.heard, [], 'asked for after the clicks')
      assert.deepEqual(
        asked.filter((url) => url.startsWith(trap.outside)),
        [],
      )
      assert.deepEqual(moved, [])
      assert.deepEqual(opened, [])
      assert.equal(page.url(), address)
      assert.equal(await page.evaluate(() => window.ran), undefined)
      await inside.getByText('Same frame').waitFor()
    } finally {
      trap.close()
    }
  })
}

scenario('whole pages an agent would write keep their layout on a phone and their own background', async (s) => {
  const { page } = s
  await page.setViewportSize({ width: 390, height: 900 })
  const read = (name) => readFileSync(`src/page/testdata/${name}.html.txt`, 'utf8').trimEnd()
  const names = ['invoice', 'landing-dark', 'tabs', 'landing-light', 'report']
  await openReply(s, names.map((name) => `${F}html\n${read(name)}\n${F}`).join('\n\n'))
  const words = {
    invoice: 'Total due',
    'landing-dark': 'Cached layers and parallel steps.',
    tabs: 'Ribeira and the bridge.',
    'landing-light': 'Gardens that grow with you',
    report: 'The soil held.',
  }
  for (const [at, name] of names.entries()) {
    const card = page.locator('.ui-chat-page').nth(at)
    await card.scrollIntoViewIfNeeded()
    const inside = card.locator('iframe').contentFrame()
    await inside.getByText(words[name]).first().waitFor()
    const wide = await inside.locator('html').evaluate((el) => el.scrollWidth - el.clientWidth)
    assert.equal(wide, 0, `${name} scrolls sideways`)
    const partly = await card.getByText('Some parts can’t be shown here.').count()
    assert.equal(partly, name.startsWith('landing') ? 1 : 0, name)
    if (name === 'landing-light') {
      const box = await inside.locator('x-input[type=checkbox]').boundingBox()
      assert.ok(box.width >= 12 && box.height >= 12, `the box to tick is ${box.width}×${box.height}`)
    }
    if (name !== 'landing-dark') continue
    await inside.getByText(words[name]).scrollIntoViewIfNeeded()
    const look = await inside
      .locator('.card')
      .first()
      .evaluate((el) => getComputedStyle(el).opacity)
    assert.equal(look, '1')
    const root = await inside.locator('html').evaluate((el) => getComputedStyle(el).backgroundColor)
    assert.equal(root, 'rgba(0, 0, 0, 0)', 'the background of the body paints the whole page')
  }
  if (process.env.TASKTO_WEB_E2E_LOOK) {
    const card = page.locator('.ui-chat-page').nth(1)
    await card.scrollIntoViewIfNeeded()
    await card.locator('iframe').contentFrame().getByText('Start free').waitFor()
    await page.screenshot({ path: `${process.env.TASKTO_WEB_E2E_LOOK}/page-parts.png` })
  }
})

scenario('the frame alone, given the hostile page as it was written, still runs and requests nothing', async (s) => {
  const { page } = s
  const trap = await listen()
  try {
    await openReply(s, trip)
    await shown(page).getByRole('heading', { name: 'Alfama' }).waitFor()
    const source = hostile(trap)
      .replace(/<link rel="preconnect"[^>]*>/, '')
      .replace(/<iframe src=[^>]*><\/iframe>/, '')
    await page.locator('.ui-chat-page-frame').evaluate((frame, written) => {
      const [policy] = /<meta http-equiv="Content-Security-Policy"[^>]*>/.exec(frame.srcdoc)
      frame.srcdoc = `<!doctype html>${policy}${written}`
    }, source)
    await shown(page).getByText('Same frame').waitFor()
    await page.waitForTimeout(500)
    assert.deepEqual(trap.heard, [])
    assert.equal(await page.evaluate(() => window.ran), undefined)
  } finally {
    trap.close()
  }
})

scenario('what is built from hostile pages asks for nothing, even with no policy and no sandbox', async (s) => {
  const { page } = s
  const sources = Object.entries(JSON.parse(readFileSync('src/page/testdata/hostilePages.json', 'utf8')))
  await openReply(s, sources.map(([, html]) => `${F}html\n${html}\n${F}`).join('\n\n'))
  const built = []
  for (const block of await page.locator('.ui-chat-markdown .ui-code').all()) {
    await block.scrollIntoViewIfNeeded()
    await block.locator('iframe[srcdoc], pre').first().waitFor()
    const frame = block.locator('iframe')
    if (await frame.count()) built.push(await frame.evaluate((el) => el.srcdoc))
  }
  assert.ok(built.length > sources.length - 6, `${built.length} of ${sources.length} are pages`)

  const other = await page.context().newPage()
  const asked = []
  await other.route(/^https?:/, (route) => {
    asked.push(route.request().url())
    return route.abort()
  })
  const show = (pages) =>
    other.evaluate(async (all) => {
      const load = (html) =>
        new Promise((done) => {
          const frame = document.createElement('iframe')
          frame.onload = done
          frame.srcdoc = html.replace(/<meta http-equiv="Content-Security-Policy"[^>]*>/, '')
          document.body.append(frame)
        })
      await Promise.all(all.map(load))
      return [...document.querySelectorAll('iframe')].map((el) => el.contentDocument.scripts.length)
    }, pages)
  assert.ok((await show(built)).every((scripts) => scripts === 0))
  await other.waitForTimeout(500)
  assert.deepEqual(asked, [])
  await show([sources.find(([name]) => name === 'an address in CSS')[1]])
  await other.waitForTimeout(200)
  assert.deepEqual(asked, ['http://example.test/x'], 'the detector hears a request')
})

scenario('Tab goes past a page with thousands of buttons, and Escape closes it enlarged', async (s) => {
  const { page } = s
  const many = `<details><summary>More</summary>Inside</details>${'<button>Press</button>'.repeat(1000)}`
  await openReply(s, `${F}html\n<title>Sign in to taskto</title><h1>Many</h1>${many}\n${F}\n\nAfter`)
  const card = page.locator('.ui-chat-page')
  await shown(page).getByRole('heading', { name: 'Many' }).waitFor()
  await card.getByRole('button', { name: 'Expand the page' }).focus()
  const summary = shown(page).locator('summary')
  let left = 0
  while (left < 6 && (await card.evaluate((el) => el.contains(document.activeElement)))) {
    await page.keyboard.press('Tab')
    left++
    if (await summary.evaluate((el) => el === document.activeElement)) await page.keyboard.press('Enter')
  }
  assert.ok(left < 6, 'Tab stays in the page')
  await shown(page).locator('details[open]').waitFor()
  await card.getByRole('button', { name: 'Expand the page' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.locator('iframe').contentFrame().getByRole('heading', { name: 'Many' }).waitFor()
  assert.match(await dialog.getByRole('heading').first().textContent(), /^Page: .Sign in to taskto.$/)
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
})

scenario('a page that streams in is code until it ends, then one frame that stays through the save', async (s) => {
  const { page } = s
  const reply = await streamReply(s)
  const text = `Here it is:\n\n${trip}`
  for (let cut = 40; cut < text.length; cut += 90) {
    await reply.write(text.slice(0, cut))
    assert.equal(await page.locator('.ui-chat-page').count(), 0)
  }
  await page.locator('.ui-chat-markdown .ui-code pre').waitFor()
  await reply.write(`${text}\n\nI hope`)
  await shown(page).getByRole('heading', { name: 'Alfama' }).waitFor()
  await page.locator('.ui-chat-page-frame').evaluate((frame) => {
    window.__frame = frame
  })
  await reply.save(`${text}\n\nI hope you like it.`)
  await page.getByText('I hope you like it.').waitFor()
  assert.equal(await page.locator('.ui-chat-page-frame').evaluate((frame) => frame === window.__frame), true)
})
