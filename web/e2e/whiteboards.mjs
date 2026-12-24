import assert from 'node:assert/strict'
import { api } from './support.mjs'

export const NAME = 'plan.whiteboard.json'
export const EMPTY = { type: 'excalidraw', version: 2, source: 'taskto', elements: [], appState: {}, files: {} }
export const OLD = {
  version: 1,
  shapes: [
    { id: 'note', type: 'sticky', x: 0, y: 0, w: 180, h: 120, rotation: 0, color: 'amber', text: 'Launch plan' },
    { id: 'box', type: 'rect', x: 260, y: 0, w: 180, h: 120, rotation: 0, color: 'blue', text: 'Server' },
    {
      id: 'line',
      type: 'draw',
      x: 0,
      y: 200,
      w: 60,
      h: 20,
      rotation: 0,
      color: 'pink',
      points: [
        [0, 200],
        [60, 220],
      ],
    },
    { id: 'words', type: 'text', x: 260, y: 200, w: 0, h: 0, rotation: 0, color: 'teal', text: 'Friday' },
  ],
}

export async function team({ context, browser, base }, board) {
  const { id } = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
  const board64 = Buffer.from(JSON.stringify(board)).toString('base64')
  await api(context, 'PUT', `/api/workspaces/1/spaces/${id}/docs/${NAME}`, { content_base64: board64 })
  const join = async (name, role) => {
    const email = `${name.toLowerCase()}@example.com`
    const { token } = await api(context, 'POST', '/api/workspaces/1/invites', { email, role: 'member' })
    const theirs = await browser.newContext({ baseURL: base, viewport: { width: 1280, height: 900 } })
    await api(theirs, 'POST', '/api/invites/accept', { token, name, password: 'correct horse battery staple' })
    const { user } = await api(theirs, 'GET', '/api/me')
    await api(context, 'POST', `/api/workspaces/1/spaces/${id}/members`, { user_id: user.id, role })
    return theirs
  }
  const route = `/api/workspaces/1/spaces/${id}/whiteboards/${NAME}`
  const stored = async () => (await api(context, 'GET', `${route}?format=2`)).elements
  const open = async (page) => {
    await page.goto(`/w/1/knowledge/${encodeURIComponent(`${id}:${NAME}`)}`)
    await page.locator('.excalidraw canvas.interactive').waitFor()
    await page.waitForTimeout(700)
    const box = await page.locator('.wb-stage').boundingBox()
    return (x, y) => [box.x + 260 + x, box.y + 110 + y]
  }
  return { id, join, stored, open, url: route }
}

export async function eventually(read, wanted, message) {
  const end = Date.now() + 8_000
  let seen = await read()
  while (!wanted(seen)) {
    if (Date.now() > end) assert.fail(`${message}: ${JSON.stringify(seen).slice(0, 600)}`)
    await new Promise((done) => setTimeout(done, 60))
    seen = await read()
  }
  return seen
}

export async function drag(page, from, to) {
  await page.mouse.move(...from)
  await page.mouse.down()
  await page.mouse.move((from[0] + to[0]) / 2, (from[1] + to[1]) / 2, { steps: 4 })
  await page.mouse.move(...to, { steps: 4 })
  await page.mouse.up()
}

export async function draw(page, key, from, to) {
  await page.keyboard.press('Escape')
  await page.keyboard.press(key)
  await drag(page, from, to)
}

export const of = (elements, type) => elements.filter((e) => e.type === type)
