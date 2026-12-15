import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const longTitle = 'ReconcileInventoryAcrossWarehouses'.repeat(5)
const description = 'Check the inventory against the shipment log.'
const boardTrack = '.ui-board-columns.ui-scroll-cue'

async function cardsPath(context) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((s) => s.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/boards`
  const { boards } = await api(context, 'GET', base)
  return `${base}/${boards[0].id}/cards`
}

async function trackSize(track) {
  return track.evaluate((el) => {
    const lanes = [...el.children].map((lane) => lane.getBoundingClientRect().width)
    const page = el.closest('.ui-page')
    return {
      width: el.clientWidth,
      overflow: el.scrollWidth - el.clientWidth,
      pageOverflow: page.scrollWidth - page.clientWidth,
      snap: getComputedStyle(el).scrollSnapType,
      lanes,
    }
  })
}

async function withinViewport(locator, width, height, touch = false) {
  const box = await locator.boundingBox()
  assert.ok(
    box && box.x >= -1 && box.x + box.width <= width + 1 && box.y >= -1 && box.y + box.height <= height + 1,
    `${locator} has bounds ${JSON.stringify(box)} at ${width}×${height}`,
  )
  if (touch) assert.ok(box.width >= 44 && box.height >= 44)
  return box
}

scenario('the board fills its pane at desktop widths and keeps dense cards in a local scroll area', async (s) => {
  const { page, context } = s
  await setUp(s)
  const url = await cardsPath(context)
  const track = page.locator(boardTrack)
  await page.setViewportSize({ width: 3440, height: 1440 })
  await page.goto('/w/1/boards')
  await track.waitFor()
  const empty = await trackSize(track)
  assert.equal(empty.lanes.length, 5)
  assert.ok(empty.overflow <= 1 && empty.lanes[0] > 550)

  await api(context, 'POST', url, { title: longTitle, column: 'backlog', labels: ['Inventory'] })
  for (let i = 1; i <= 28; i++) await api(context, 'POST', url, { title: `Shipment ${i}`, column: 'backlog' })
  await api(context, 'POST', url, { title: 'Check supplier dates', column: 'done' })
  await page.reload()
  const title = track.getByRole('button', { name: longTitle, exact: true })
  await title.waitFor()
  assert.deepEqual((await trackSize(track)).lanes, empty.lanes)
  const scroll = await track.evaluate((el) => {
    const page = el.closest('.ui-page')
    return { track: el.scrollHeight - el.clientHeight, page: page.scrollHeight - page.clientHeight }
  })
  assert.ok(scroll.page > 0 && scroll.track <= 1)
  const measure = await title.locator('.ui-board-card-title').evaluate((el) => ({
    width: el.offsetWidth,
    height: el.offsetHeight,
  }))
  assert.ok(measure.width < 450 && measure.height > 20)

  for (const [width, height] of [
    [2560, 1080],
    [1920, 1080],
    [1440, 900],
    [1280, 720],
    [820, 1100],
  ]) {
    await page.setViewportSize({ width, height })
    // The tablet switches to a new desk. Focus and scroll the replacement board.
    if (width === 820) await page.locator('.desk-narrow').locator(title).waitFor()
    else await title.waitFor()
    const board = await trackSize(track)
    assert.ok(board.lanes.every((lane) => lane >= 208))
    assert.ok(board.pageOverflow <= 1)
    assert.equal(board.snap, 'none')
    assert.equal(board.overflow > 1, width < 1440)
  }
  await track.focus()
  await page.keyboard.press('ArrowRight')
  await page.waitForFunction((sel) => document.querySelector(sel).scrollLeft > 0, boardTrack)
  const last = track.getByRole('button', { name: 'Check supplier dates', exact: true })
  await last.focus()
  const [area, tile] = await Promise.all([track.boundingBox(), last.boundingBox()])
  assert.ok(tile.x >= area.x && tile.x + tile.width <= area.x + area.width + 1)
})

scenario(
  'touch boards and long card details fit a compact phone, a phone and short landscape',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    await api(context, 'POST', await cardsPath(context), { title: longTitle, body: description, column: 'backlog' })
    for (const [width, height] of [
      [320, 568],
      [390, 844],
      [844, 390],
    ]) {
      await page.setViewportSize({ width, height })
      await page.goto('/w/1/boards')
      const track = page.locator(boardTrack)
      const tile = track.getByRole('button', { name: longTitle, exact: true })
      await tile.waitFor()
      await page.locator('html[lang="pt-BR"]').waitFor()
      await page.evaluate(() => {
        document.documentElement.style.fontSize = '20px'
        document.documentElement.dir = 'rtl'
      })
      const board = await trackSize(track)
      assert.equal(board.snap !== 'none', width <= 640)
      assert.ok(board.overflow > 1 && board.pageOverflow <= 1)
      await tile.scrollIntoViewIfNeeded()
      await withinViewport(tile, width, height, true)
      await tile.tap()
      const drawer = page.getByRole('region', { name: longTitle, exact: true })
      const close = drawer.getByRole('button', { name: 'Fechar', exact: true })
      await close.waitFor()
      await withinViewport(close, width, height, true)
      const body = drawer.locator('.ui-drawer-body')
      assert.ok((await body.boundingBox()).height >= 44)
      await drawer.getByText(description).scrollIntoViewIfNeeded()
      await drawer.getByRole('textbox', { name: 'Comentário', exact: true }).fill('Conferido.')
      const send = drawer.getByRole('button', { name: 'Comentar', exact: true })
      await withinViewport(send, width, height, true)
      await send.tap()
      await drawer.getByText('Conferido.').last().waitFor()
      await close.tap()
      assert.equal(await tile.evaluate((el) => el === document.activeElement), true)
    }
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

scenario(
  'a narrow split shows column navigation and holds the open detail inside the board pane',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await api(context, 'POST', await cardsPath(context), { title: 'Pack the shipment', column: 'done' })
    const desk = '/api/workspaces/1/desks/main'
    const { version } = await api(context, 'GET', desk)
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'a',
        root: {
          split: 'row',
          sizes: [0.1, 0.9],
          children: [
            { group: 'a', active: 'board', tabs: [{ id: 'board', path: '/w/1/boards' }] },
            { group: 'b', active: 'home', tabs: [{ id: 'home', path: '/w/1/home' }] },
          ],
        },
      },
    })
    await page.goto('/w/1/boards')
    const pane = page.locator('[data-pane="a"] .desk-panel')
    const track = pane.locator(boardTrack)
    const nav = pane.locator('.ui-board-column-nav')
    await nav.getByRole('button', { name: 'Done 1' }).click()
    const [hostBounds, trackBounds] = await Promise.all([pane.boundingBox(), track.boundingBox()])
    assert.ok(hostBounds.y + hostBounds.height - trackBounds.y - trackBounds.height <= 48)
    const size = await trackSize(track)
    assert.ok(size.snap !== 'none' && size.overflow > 1 && size.pageOverflow <= 1)
    assert.ok(size.lanes[0] > size.width * 0.8 && size.lanes[0] < size.width * 0.9)
    const tile = track.getByRole('button', { name: 'Pack the shipment', exact: true })
    await tile.click()
    const drawer = page.getByRole('region', { name: 'Pack the shipment', exact: true })
    await drawer.waitFor()
    for (const dir of ['ltr', 'rtl']) {
      await page.evaluate((dir) => {
        document.documentElement.dir = dir
      }, dir)
      const [host, detail] = await Promise.all([pane.boundingBox(), drawer.boundingBox()])
      assert.ok(Math.abs(host.x - detail.x) <= 1 && Math.abs(host.y - detail.y) <= 1)
      assert.ok(Math.abs(host.width - detail.width) <= 1 && Math.abs(host.height - detail.height) <= 1)
    }
    const divider = page.locator('.desk-resizer')
    await divider.press('End')
    await nav.waitFor({ state: 'hidden' })
    await page.waitForFunction(() => {
      const el = document.querySelector('.ui-board-drawer')
      return el.offsetWidth === Number.parseFloat(getComputedStyle(el).getPropertyValue('--width-drawer'))
    })
    const [host, detail] = await Promise.all([pane.boundingBox(), drawer.boundingBox()])
    assert.ok(host.width > 1000 && Math.abs(host.x - detail.x) <= 1)
    await drawer.focus()
    await page.keyboard.press('Escape')
    await drawer.waitFor({ state: 'detached' })
    assert.equal(await tile.evaluate((el) => el === document.activeElement), true)

    // Inspect the opening frame before the drawer can finish sliding over a neighboring pane.
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await page.addStyleTag({ content: '.ui-board-drawer { animation-play-state: paused; }' })
    for (const dir of ['rtl', 'ltr']) {
      await page.evaluate((dir) => {
        document.documentElement.dir = dir
      }, dir)
      await tile.click()
      await drawer.waitFor()
      const [panel, opening] = await Promise.all([pane.boundingBox(), drawer.boundingBox()])
      assert.ok(
        opening.x >= panel.x - 1 && opening.x + opening.width <= panel.x + panel.width + 1,
        `drawer opens at ${opening.x} in a ${dir} pane from ${panel.x} to ${panel.x + panel.width}`,
      )
      await drawer.press('Escape')
      await drawer.waitFor({ state: 'detached' })
    }

    await divider.press('Home')
    await page.setViewportSize({ width: 1440, height: 900 })
    await nav.waitFor()
    const compact = await trackSize(track)
    assert.ok(compact.width < 200 && compact.pageOverflow <= 1)
    const add = pane.getByRole('button', { name: 'Add a card', exact: true })
    await add.click()
    await pane.getByRole('textbox', { name: 'Title' }).waitFor()
  },
  { viewport: { width: 3440, height: 900 } },
)
