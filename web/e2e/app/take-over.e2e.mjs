import assert from 'node:assert/strict'
import { scenario, setUp } from '../support.mjs'

const STATUS = {
  enabled: true,
  browsers: { personal: { available: true, running: true, tabs: [] }, testing: { available: false, running: false } },
}

const NAME = 'Browser'
const HELLO = Buffer.concat([
  Buffer.from([0, 200, 0, 150, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0, 0, 0, 0, NAME.length]),
  Buffer.from(NAME),
])
const REPLIES = [Buffer.from([1, 1]), Buffer.from([0, 0, 0, 0]), HELLO]

function showInheritedSocketMembers() {
  document.addEventListener(
    'readystatechange',
    () => {
      const own = window.WebSocket.prototype
      const inherited = Object.getOwnPropertyDescriptors(Object.getPrototypeOf(own))
      for (const [name, member] of Object.entries(inherited)) {
        if (!Object.hasOwn(own, name)) Object.defineProperty(own, name, member)
      }
    },
    { once: true },
  )
}

async function fakeBrowser(page) {
  const seen = { control: [], keys: 0, socket: null }
  await page.addInitScript(showInheritedSocketMembers)
  await page.route('**/api/me/browser', (route) => route.fulfill({ json: STATUS }))
  await page.routeWebSocket('**/api/me/browser/live', (ws) => {
    seen.socket = ws
    let step = 0
    ws.onMessage((data) => {
      if (typeof data === 'string') return seen.control.push(JSON.parse(data))
      if (step < REPLIES.length) return ws.send(REPLIES[step++])
      if (data[0] === 4) seen.keys += 1
    })
    setTimeout(() => ws.send(Buffer.from('RFB 003.008\n')), 200)
  })
  return seen
}

async function openView(s, path) {
  const { page } = s
  const seen = await fakeBrowser(page)
  await setUp(s)
  await page.goto(path)
  await page.locator('.ui-browser-screen canvas').waitFor()
  await page.getByRole('button', { name: 'Take over' }).waitFor()
  return seen
}

const asked = (seen) => seen.control.filter((m) => m.type === 'take').length

async function until(what, check) {
  for (const end = Date.now() + 10_000; Date.now() < end; ) {
    if (await check()) return
    await new Promise((resolve) => setTimeout(resolve, 50))
  }
  assert.fail(`never: ${what}`)
}

const scrolled = (page) =>
  page.evaluate(() =>
    [document.scrollingElement, ...document.querySelectorAll('*')].reduce((sum, el) => sum + el.scrollTop, 0),
  )

scenario(
  'taking over moves nothing on the page, and Space while waiting does not cancel it',
  async (s) => {
    const { page } = s
    const seen = await openView(s, '/w/1/conversations/browser')
    const button = page.getByRole('button', { name: 'Take over' })
    await button.focus()
    const before = await scrolled(page)
    await page.keyboard.press('Space')
    const waiting = page.getByText('Waiting for the agent to finish its current step')
    await waiting.waitFor()
    await until('control asked for', () => asked(seen) === 1)
    const canvas = await page.locator('.ui-browser-screen canvas').boundingBox()
    assert.ok(canvas.y + canvas.height > page.viewportSize().height, 'the view must not fit, or nothing could jump')
    assert.equal(await scrolled(page), before, 'the page jumped when the wait began')
    await page.keyboard.press('Space')
    await page.keyboard.press('Enter')
    assert.equal(await waiting.isVisible(), true, 'Space or Enter cancelled the request')
    assert.equal(await scrolled(page), before, 'Space scrolled the page')

    seen.socket.send(JSON.stringify({ type: 'taken', id: 1 }))
    await page.getByRole('img', { name: 'The browser, under your control' }).waitFor()
    assert.equal(await page.evaluate(() => document.activeElement?.tagName), 'CANVAS')
    assert.equal(await scrolled(page), before, 'the page jumped when control came')
    await page.keyboard.press('a')
    await until('the key sent to the browser', () => seen.keys > 0)
  },
  { viewport: { width: 1000, height: 260 } },
)

scenario('someone at the keyboard can still cancel while waiting', async (s) => {
  const { page } = s
  const seen = await openView(s, '/w/1/conversations/browser')
  await page.getByRole('button', { name: 'Take over' }).focus()
  await page.keyboard.press('Enter')
  const back = page.getByRole('button', { name: 'Give the browser back' })
  await back.waitFor()
  await until('the button reached with Shift+Tab', async () => {
    await page.keyboard.press('Shift+Tab')
    return back.evaluate((el) => el === document.activeElement)
  })
  await page.keyboard.press('Enter')
  await page.getByRole('button', { name: 'Take over' }).waitFor()
  await until('control given back', () => seen.control.at(-1)?.type === 'release')
  assert.equal(seen.keys, 0)
})
