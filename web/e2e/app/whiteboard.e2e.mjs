import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const BOARD = JSON.stringify({ version: 1, shapes: [] })

const openBoard = async (page) => {
  await page.goto('/w/1/knowledge')
  await page.locator('select[aria-label="Space"]').selectOption({ label: 'Team' })
  await page
    .getByRole('list', { name: 'Whiteboards in this space' })
    .getByRole('button', { name: /^plan(?![\w.])/ })
    .click()
  await page.locator('.wb-stage').waitFor()
}

scenario('two people draw on one whiteboard and each sees the other', async (s) => {
  const { page, context, browser } = s
  await setUp(s)

  const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
  const invite = await api(context, 'POST', '/api/workspaces/1/invites', { email: 'bob@example.com', role: 'member' })
  const bob = await browser.newContext({ baseURL: s.base, viewport: { width: 1280, height: 900 } })
  await api(bob, 'POST', '/api/invites/accept', {
    token: invite.token,
    name: 'Bob',
    password: 'correct horse battery staple',
  })
  const me = await api(bob, 'GET', '/api/me')
  await api(context, 'POST', `/api/workspaces/1/spaces/${team.id}/members`, { user_id: me.user.id, role: 'editor' })
  await api(context, 'PUT', `/api/workspaces/1/spaces/${team.id}/docs/plan.whiteboard.json`, {
    content_base64: Buffer.from(BOARD).toString('base64'),
  })

  await openBoard(page)
  const stage = page.locator('.wb-stage')
  const box = await stage.boundingBox()
  assert.ok(box, 'the canvas is drawn')

  await page.getByRole('button', { name: 'Rectangle' }).click()
  const at = { x: box.x + box.width / 2, y: box.y + box.height / 2 }
  await page.mouse.move(at.x, at.y)
  await page.mouse.down()
  await page.mouse.move(at.x + 120, at.y + 80, { steps: 4 })
  await page.mouse.up()
  await page.locator('.wb-svg [data-shape]').waitFor()

  const seen = await bob.newPage()
  await seen.goto('/')
  await seen.getByRole('navigation', { name: 'Sections' }).waitFor()
  await openBoard(seen)
  await seen.locator('.wb-svg [data-shape]').waitFor()
  assert.equal(await seen.locator('.wb-svg [data-shape]').count(), 1, 'the second person sees the rectangle live')

  await seen.getByRole('button', { name: 'Ellipse' }).click()
  const bobBox = await seen.locator('.wb-stage').boundingBox()
  const bobAt = { x: bobBox.x + bobBox.width / 3, y: bobBox.y + bobBox.height / 3 }
  await seen.mouse.move(bobAt.x, bobAt.y)
  await seen.mouse.down()
  await seen.mouse.move(bobAt.x + 60, bobAt.y + 60, { steps: 4 })
  await seen.mouse.up()

  await page.locator('.wb-svg [data-shape]').nth(1).waitFor()
  assert.equal(await page.locator('.wb-svg [data-shape]').count(), 2, 'the first person sees the ellipse live')
  assert.equal(await seen.locator('.wb-svg [data-shape]').count(), 2)

  await page.getByTitle('Bob is here').waitFor()
  await seen.getByTitle('Owner is here').waitFor()

  await bob.close()
  await page.waitForTimeout(1_000)
  assert.equal(await page.locator('.wb-svg [data-shape]').count(), 2, 'the shapes stay when a person leaves')
})

scenario('a whiteboard made from the library opens as an empty board', async (s) => {
  const { page, context } = s
  await setUp(s)

  const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
  await page.goto('/w/1/knowledge')
  await page.locator('select[aria-label="Space"]').selectOption({ label: 'Team' })
  await page.getByRole('button', { name: /^Create or upload in Team/ }).click()
  await page.getByRole('menuitem', { name: 'New whiteboard' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('plans/launch')
  await page.getByRole('dialog').getByRole('button', { name: 'Create' }).click()
  await page.locator('.wb-stage').waitFor()

  const stored = await api(context, 'GET', `/api/workspaces/1/spaces/${team.id}/docs/plans/launch.whiteboard.json`)
  assert.equal(Buffer.from(stored.content_base64, 'base64').toString(), BOARD)
})

scenario('a whiteboard fills the width of its page', async (s) => {
  const { page, context } = s
  await setUp(s)

  const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
  await api(context, 'PUT', `/api/workspaces/1/spaces/${team.id}/docs/plan.whiteboard.json`, {
    content_base64: Buffer.from(BOARD).toString('base64'),
  })

  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto(`/w/1/knowledge/${encodeURIComponent(`${team.id}:plan.whiteboard.json`)}`)
    await page.locator('.wb-stage').waitFor()
    const canvas = await page.locator('.wb-canvas').boundingBox()
    const stage = await page.locator('.wb-stage').boundingBox()
    assert.ok(canvas && stage, 'the canvas and its stage are drawn')
    assert.ok(
      stage.width >= canvas.width * 0.9,
      `at ${width}px the stage is ${stage.width}px inside a canvas of ${canvas.width}px`,
    )
    assert.ok(stage.height >= 200, `at ${width}px the stage is ${stage.height}px high`)
  }
})
