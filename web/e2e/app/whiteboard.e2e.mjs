import assert from 'node:assert/strict'
import { api, scenario, setUp, TOUCH_TARGET } from '../support.mjs'

const NAME = 'plan.whiteboard.json'
const EMPTY = { type: 'excalidraw', version: 2, source: 'taskto', elements: [], appState: {}, files: {} }
const OLD = {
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

async function team({ context, browser, base }, board) {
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

async function eventually(read, wanted, message) {
  const end = Date.now() + 8_000
  let seen = await read()
  while (!wanted(seen)) {
    if (Date.now() > end) assert.fail(`${message}: ${JSON.stringify(seen).slice(0, 600)}`)
    await new Promise((done) => setTimeout(done, 60))
    seen = await read()
  }
  return seen
}

async function drag(page, from, to) {
  await page.mouse.move(...from)
  await page.mouse.down()
  await page.mouse.move((from[0] + to[0]) / 2, (from[1] + to[1]) / 2, { steps: 4 })
  await page.mouse.move(...to, { steps: 4 })
  await page.mouse.up()
}

async function draw(page, key, from, to) {
  await page.keyboard.press('Escape')
  await page.keyboard.press(key)
  await drag(page, from, to)
}

const of = (elements, type) => elements.filter((e) => e.type === type)

scenario(
  'a person draws, attaches an arrow, writes, undoes and pastes, and it is all there after a reload',
  async (s) => {
    const { page, context } = s
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    await setUp(s)
    const { stored, open } = await team(s, EMPTY)
    const at = await open(page)
    await page.mouse.click(...at(200, 420))
    await draw(page, 'r', at(0, 0), at(120, 80))
    await draw(page, 'o', at(300, 0), at(420, 80))
    await draw(page, 'a', at(126, 40), at(294, 40))
    const bound = (els) => of(els, 'arrow').some((a) => a.startBinding && a.endBinding)
    const before = of(await eventually(stored, bound, 'the arrow is attached to both shapes'), 'arrow')[0]

    await page.keyboard.press('Escape')
    await drag(page, at(0, 20), at(0, 170))
    await eventually(
      stored,
      (els) => JSON.stringify(of(els, 'arrow')[0].points) !== JSON.stringify(before.points),
      'the arrow follows its shape',
    )

    const moved = of(await stored(), 'rectangle')[0].x
    const leftmost = (els) => of(els, 'rectangle')[0].x
    for (const steps of [1, 2]) {
      await page.keyboard.press('ArrowRight')
      await eventually(stored, (els) => leftmost(els) === moved + steps, 'an arrow key moves the selected shape')
    }
    await page.keyboard.press('Control+z')
    await eventually(stored, (els) => leftmost(els) === moved + 1, 'one arrow key is one step of undo')
    await page.keyboard.press('Control+z')
    await eventually(stored, (els) => leftmost(els) === moved, 'and so is the one before it')

    await page.keyboard.press('Escape')
    await page.keyboard.press('t')
    await page.mouse.click(...at(250, 250))
    await page.keyboard.type('first line')
    await page.keyboard.press('Enter')
    await page.keyboard.type('second line')
    await page.keyboard.press('Escape')
    await eventually(stored, (els) => of(els, 'text')[0]?.text === 'first line\nsecond line', 'two lines of text')

    await page.keyboard.press('Control+a')
    await page.keyboard.press('Control+c')
    const copied = () => page.evaluate(() => navigator.clipboard.readText())
    await eventually(copied, (text) => text.includes('second line'), 'the selection is on the clipboard')
    await page.keyboard.press('Control+v')
    await eventually(stored, (els) => els.length === 8, 'everything selected is copied and pasted')
    await page.keyboard.press('Control+z')
    const kept = await eventually(stored, (els) => els.length === 4, 'the paste is undone')

    const sent = []
    page.on('request', (r) => r.url().endsWith('/ops') && sent.push(r.postData()))
    await open(page)
    await page.waitForTimeout(700)
    assert.deepEqual(sent, [], 'opening a board changes nothing')
    assert.deepEqual(await stored(), kept)
  },
)

scenario(
  'two people change one whiteboard at once, one of them offline for a while, and nothing is lost',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { join, stored, open } = await team(s, OLD)
    const bob = await join('Bob', 'editor')
    const theirs = await bob.newPage()
    const [at] = [await open(page), await open(theirs)]
    await page.getByTitle('Bob is here').waitFor()

    await page.keyboard.press('Escape')
    for (const p of [page, theirs]) await p.mouse.click(...at(10, 420))
    const row = async (p, key, y) => {
      for (let i = 0; i < 5; i++) await draw(p, key, at(20 + i * 70, y), at(60 + i * 70, y + 30))
    }
    await Promise.all([row(page, 'r', 460), row(theirs, 'o', 510)])
    await eventually(
      stored,
      (els) => of(els, 'ellipse').length === 5 && of(els, 'diamond').length === 0 && els.length === 16,
      'ten shapes drawn at once',
    )

    await bob.setOffline(true)
    await draw(theirs, 'd', at(20, 560), at(60, 590))
    await draw(page, 'd', at(120, 560), at(160, 590))
    await eventually(stored, (els) => of(els, 'diamond').length === 1, 'the person online is saved')
    await bob.setOffline(false)
    await eventually(stored, (els) => of(els, 'diamond').length === 2, 'the other’s change is saved on return')

    await theirs.mouse.move(...at(300, 300))
    await theirs.mouse.move(...at(310, 310), { steps: 3 })
    const pointer = page.locator('.wb-cursor', { hasText: 'Bob' })
    await pointer.waitFor()
    const onTop = await pointer.evaluate((el) => {
      el.style.pointerEvents = 'auto'
      const { x, y, width, height } = el.getBoundingClientRect()
      return el.contains(document.elementFromPoint(x + width / 2, y + height / 2))
    })
    assert.ok(onTop, 'the other’s pointer is drawn over the board, not under it')
    await bob.close()
  },
)

scenario('undo and redo hold while the save they follow is still being answered', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await context.addInitScript(() => {
    const held = []
    let holding = false
    window.holdEchoes = () => {
      holding = true
    }
    window.heldEchoes = () => held.length
    window.releaseEchoes = () => {
      holding = false
      for (const deliver of held.splice(0)) deliver()
    }
    const { set } = Object.getOwnPropertyDescriptor(EventSource.prototype, 'onmessage')
    Object.defineProperty(EventSource.prototype, 'onmessage', {
      set(heard) {
        set.call(this, (event) => {
          if (holding && this.url.includes('/whiteboards/')) held.push(() => heard(event))
          else heard(event)
        })
      },
    })
  })
  await setUp(s)
  const { stored, open } = await team(s, EMPTY)
  const at = await open(page)
  const { keyboard } = page
  const hold = () => page.evaluate(() => window.holdEchoes())
  const release = async () => {
    await page.waitForFunction(() => window.heldEchoes() > 0)
    await page.evaluate(() => window.releaseEchoes())
  }
  await page.mouse.click(...at(200, 420))
  await draw(page, 'r', at(0, 0), at(120, 80))
  await draw(page, 'o', at(300, 0), at(420, 80))
  await eventually(stored, (els) => els.length === 2, 'two shapes are saved')
  await page.waitForTimeout(500)
  await keyboard.press('Control+a')
  await keyboard.press('Control+c')
  const copied = () => page.evaluate(() => navigator.clipboard.readText())
  await eventually(copied, (text) => text.includes('ellipse'), 'the selection is on the clipboard')

  await hold()
  await keyboard.press('Control+v')
  await eventually(stored, (els) => els.length === 4, 'the paste is saved')
  await keyboard.press('Control+z')
  await release()
  await eventually(stored, (els) => els.length === 2, 'the paste is undone')

  await page.waitForTimeout(500)
  await keyboard.press('Control+Shift+z')
  await eventually(stored, (els) => els.length === 4, 'and redone')
  await page.waitForTimeout(500)
  await hold()
  await keyboard.press('Control+z')
  await eventually(stored, (els) => els.length === 2, 'undone again')
  await keyboard.press('Control+Shift+z')
  await release()
  await eventually(stored, (els) => els.length === 4, 'redo brings back what undo removed')
})

scenario('moves with the arrow keys are steps of undo of their own, however late the page is', async (s) => {
  const { page, context } = s
  await context.addInitScript(() => {
    const later = window.setTimeout
    window.setTimeout = (run, wait, ...rest) => later(run, wait || 400, ...rest)
  })
  await setUp(s)
  const { stored, open } = await team(s, EMPTY)
  const at = await open(page)
  const { keyboard } = page
  await page.mouse.click(...at(200, 420))
  await draw(page, 'r', at(0, 0), at(120, 80))
  const [{ x }] = await eventually(stored, (els) => els.length === 1, 'a shape is saved')
  const movedBy = (by) => (els) => els.length === 1 && els[0].x === x + by
  await keyboard.press('ArrowRight')
  await keyboard.press('ArrowRight')
  await eventually(stored, movedBy(2), 'two keys move it twice')
  await keyboard.press('Control+z')
  await eventually(stored, movedBy(1), 'the second move is undone')
  await keyboard.press('Control+z')
  await eventually(stored, movedBy(0), 'then the first, and the shape stays')

  await keyboard.down('ArrowRight')
  await eventually(stored, movedBy(1), 'a key held down moves it')
  await keyboard.press('Control+z')
  await eventually(stored, movedBy(0), 'undo with the key still down takes back the move, not the shape')
  await keyboard.up('ArrowRight')
  await keyboard.press('Control+Shift+z')
  await eventually(stored, movedBy(1), 'and redo brings it back')

  await keyboard.down('ArrowRight')
  await eventually(stored, movedBy(2), 'a key held down moves it again')
  await page.getByRole('button', { name: 'Undo', exact: true }).click()
  await eventually(stored, movedBy(1), 'the Undo button with the key still down takes back that move only')
  await keyboard.up('ArrowRight')

  await keyboard.down('ArrowRight')
  await eventually(stored, movedBy(2), 'a key is held down as the window is left')
  await page.evaluate(() => window.dispatchEvent(new Event('blur')))
  await keyboard.press('ArrowRight')
  await eventually(stored, movedBy(3), 'and pressed again after coming back')
  await keyboard.press('Control+z')
  await eventually(stored, movedBy(2), 'which is a step of its own')
})

scenario('a reader sees an old whiteboard with everything on it, and can’t change it', async (s) => {
  const { page } = s
  await setUp(s)
  const { join, stored, open, url } = await team(s, OLD)
  await open(page)
  const before = await stored()
  assert.deepEqual(before.map((e) => e.originalText).filter(Boolean), ['Launch plan', 'Server', 'Friday'])
  assert.equal(of(before, 'line').length, 1)

  const eve = await join('Eve', 'viewer')
  const reader = await eve.newPage()
  const sent = []
  reader.on('request', (r) => r.url().endsWith('/ops') && sent.push(r.url()))
  const at = await open(reader)
  await reader.getByText('You can read this whiteboard, but not change it.').waitFor()
  await reader.mouse.click(...at(100, 100))
  await draw(reader, 'r', at(0, 300), at(100, 400))
  await reader.keyboard.press('Control+a')
  await reader.keyboard.press('Delete')
  await reader.getByRole('button', { name: /^Shapes \(/ }).click()
  const list = reader.getByRole('list', { name: 'Shapes, from back to front' })
  assert.deepEqual(await list.getByRole('button').allTextContents(), [
    'Note: Launch plan',
    'Rectangle: Server',
    'Line',
    'Text: Friday',
  ])
  await list.getByRole('button', { name: 'Rectangle: Server' }).click()
  await reader.keyboard.press('Delete')
  await reader.keyboard.press('ArrowLeft')
  assert.equal(await reader.getByRole('button', { name: 'Add a shape' }).count(), 0)
  await reader.waitForTimeout(500)
  assert.deepEqual(sent, [])
  const refused = await eve.request.post(`${url}/ops`, { data: { format: 2, ops: [{ op: 'delete', id: 'box' }] } })
  assert.equal(refused.status(), 403)
  assert.deepEqual(await stored(), before)
  await eve.close()
})

scenario('no whiteboard feature contacts another server, whatever is pasted or opened', async (s) => {
  const { page, context, base } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { url, stored, open } = await team(s, EMPTY)
  const outside = new Set()
  await context.addInitScript(() => {
    delete window.showSaveFilePicker
    delete window.showOpenFilePicker
  })
  context.on('request', (r) => {
    const { protocol, host } = new URL(r.url())
    if (/^(https?|wss?):$/.test(protocol) && host !== new URL(base).host) outside.add(r.url())
  })
  const fonts = [1, 2, 3, 5, 6, 7, 8, 9].map((fontFamily, i) => ({
    op: 'add',
    element: {
      id: `font-${fontFamily}`,
      type: 'text',
      x: 0,
      y: i * 30,
      width: 200,
      height: 25,
      index: `a${'123456789'[i]}`,
      text: `Font ${fontFamily} ação 漢字 Привет`,
      fontFamily,
      fontSize: 20,
    },
  }))
  await api(context, 'POST', `${url}/ops`, { format: 2, ops: fonts })
  const at = await open(page)
  const paste = async (type, text) => {
    await page.evaluate(
      ([t, v]) => navigator.clipboard.write([new ClipboardItem({ [t]: new Blob([v], { type: t }) })]),
      [type, text],
    )
    await page.mouse.click(...at(380, 520))
    await page.keyboard.press('Control+v')
    await page.waitForTimeout(400)
  }
  await page.getByRole('button', { name: /^Shapes \(/ }).click()
  for (const { element } of fonts) {
    await page.getByRole('button', { name: `Text: ${element.text}` }).click()
    await page.getByRole('button', { name: 'Edit text' }).click()
    await page.keyboard.press('Control+End')
    await page.keyboard.type(' 写中文')
    await page.getByRole('button', { name: 'Save' }).click()
  }
  await eventually(stored, (els) => els.every((e) => e.text.endsWith('写中文')), 'Chinese is typed in every font')
  await page.getByRole('button', { name: /^Shapes \(/ }).click()
  await paste('text/plain', 'https://www.youtube.com/watch?v=abc')
  await paste('text/plain', 'flowchart TD\n A-->B')
  await paste('text/html', '<p>words</p><img src="https://images.example.org/x.png">')
  const scene = {
    type: 'excalidraw/clipboard',
    elements: [
      { id: 'e', type: 'embeddable', x: 0, y: 0, width: 90, height: 90, link: 'https://www.youtube.com/embed/abc' },
      { id: 'i', type: 'image', x: 0, y: 0, width: 90, height: 90, fileId: 'f', status: 'saved', scale: [1, 1] },
      { id: 'k', type: 'diamond', x: 0, y: 0, width: 90, height: 90, link: 'javascript:alert(1)' },
    ],
    files: { f: { id: 'f', mimeType: 'image/png', dataURL: 'https://images.example.org/y.png', created: 1 } },
  }
  await paste('text/plain', JSON.stringify(scene))
  const saved = await eventually(stored, (els) => of(els, 'diamond').length === 1, 'the pasted shape is kept')
  assert.deepEqual([...new Set(saved.map((e) => e.type))].sort(), ['diamond', 'text'])
  assert.deepEqual(
    saved.filter((e) => e.link),
    [],
  )

  await page.locator('.App-toolbar__extra-tools-trigger').click()
  await page.getByTestId('toolbar-frame').waitFor()
  assert.equal(await page.getByTestId('toolbar-embeddable').filter({ visible: true }).count(), 0)
  await page.keyboard.press('Escape')
  await page.locator('.help-icon').click()
  await page.getByRole('heading', { name: 'Keyboard shortcuts' }).waitFor()
  assert.equal(await page.locator('.excalidraw a[href^="http"]').filter({ visible: true }).count(), 0)
  await page.keyboard.press('Escape')
  await page.keyboard.press('Control+Shift+e')
  await page.locator('.ImageExportModal canvas').waitFor()
  for (const format of ['PNG', 'SVG']) {
    const download = page.waitForEvent('download')
    await page.locator('.ImageExportModal__settings__buttons button', { hasText: format }).first().click()
    assert.equal(await (await download).failure(), null, `the ${format} is made`)
  }
  assert.deepEqual([...outside], [])
})

scenario('a whiteboard is read and changed by keyboard alone, through its list of shapes', async (s) => {
  const { page } = s
  await setUp(s)
  const { stored, open } = await team(s, OLD)
  await open(page)
  const { keyboard } = page
  const focused = () => page.evaluate(() => document.activeElement?.textContent)
  const tabTo = async (name) => {
    for (let i = 0; i < 40; i++) {
      if ((await focused()) === name) return
      await keyboard.press('Tab')
    }
    assert.fail(`Tab never reached ${name}, only ${await focused()}`)
  }
  await page.getByRole('button', { name: 'Shapes (4)' }).focus()
  await keyboard.press('Enter')
  await tabTo('Note: Launch plan')
  await keyboard.press('Enter')
  const before = await stored()
  const find = (els, id) => els.find((e) => e.id === id)
  await keyboard.press('ArrowRight')
  await keyboard.press('Shift+ArrowDown')
  const shifted = (id) => (els) =>
    find(els, id).x === find(before, id).x + 1 && find(els, id).y === find(before, id).y + 5
  await eventually(stored, shifted('note'), 'the arrow keys move the shape')
  await eventually(stored, shifted('note-text'), 'and its text with it')

  await tabTo('Edit text')
  await keyboard.press('Enter')
  await keyboard.press('Control+a')
  await keyboard.type('Ship')
  await keyboard.press('Enter')
  await keyboard.type('it')
  await tabTo('Save')
  await keyboard.press('Enter')
  await eventually(stored, (els) => find(els, 'note-text').originalText === 'Ship\nit', 'the text is saved')
  assert.equal(await focused(), 'Note: Ship it')

  await tabTo('Bring to the front')
  await keyboard.press('Enter')
  await eventually(stored, (els) => els.at(-1).id === 'note-text' && els.at(-2).id === 'note', 'it is in front')

  await page.getByRole('button', { name: /^Shapes \(/ }).focus()
  await tabTo('Rectangle: Server')
  await keyboard.press('Enter')
  await keyboard.press('Delete')
  await eventually(stored, (els) => !find(els, 'box') && els.every((e) => e.containerId !== 'box'), 'it is deleted')
  assert.equal(await focused(), 'Line')
  assert.equal(await page.locator('.wb-shapes [role=status]').textContent(), 'Rectangle: Server deleted.')
  await keyboard.press('Control+z')
  await eventually(stored, (els) => Boolean(find(els, 'box')), 'and undone')

  await page.getByRole('button', { name: /^Shapes \(/ }).focus()
  await tabTo('Add a shape')
  await keyboard.press('Enter')
  await keyboard.press('Tab')
  await keyboard.press('d')
  await keyboard.press('Tab')
  await keyboard.type('Really?')
  await tabTo('Add')
  await keyboard.press('Enter')
  const added = await eventually(stored, (els) => of(els, 'diamond').length === 1, 'a shape is added')
  assert.equal(added.find((e) => e.containerId === of(added, 'diamond')[0].id).originalText, 'Really?')
  assert.equal(await focused(), 'Diamond: Really?')
})

scenario('an image is refused with a message, however it comes', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { stored, open, url } = await team(s, EMPTY)
  const at = await open(page)
  assert.equal(await page.getByTestId('toolbar-image').count(), 0)
  const told = page.getByText('Images and embedded pages can’t be kept on a whiteboard yet, so they were left out.')
  const dismissed = async () => {
    await told.waitFor()
    await page.getByRole('button', { name: 'Dismiss' }).click()
    await told.waitFor({ state: 'detached' })
    assert.equal(await page.locator('.excalidraw .Modal').count(), 0)
  }
  const ways = {
    picture: () =>
      page.evaluate(async () => {
        const canvas = document.createElement('canvas')
        const blob = await new Promise((done) => canvas.toBlob(done))
        await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })])
      }),
    drawing: () => page.evaluate(() => navigator.clipboard.writeText('<svg xmlns="http://www.w3.org/2000/svg"></svg>')),
    crafted: () =>
      page.evaluate(() => {
        const image = { id: 'i', type: 'image', x: 0, y: 0, width: 9, height: 9, fileId: 'f', scale: [1, 1] }
        return navigator.clipboard.writeText(JSON.stringify({ type: 'excalidraw/clipboard', elements: [image] }))
      }),
  }
  for (const copy of Object.values(ways)) {
    await copy()
    await page.mouse.click(...at(200, 300))
    await page.keyboard.press('Control+v')
    await dismissed()
  }
  await page.mouse.click(...at(200, 300))
  await page.keyboard.press('9')
  await dismissed()

  await page.locator('.excalidraw canvas.interactive').evaluate((el) => {
    const dataTransfer = new DataTransfer()
    dataTransfer.items.add(new File(['x'], 'photo.png', { type: 'image/png' }))
    for (const type of ['dragover', 'drop'])
      el.dispatchEvent(new DragEvent(type, { bubbles: true, cancelable: true, dataTransfer }))
  })
  await page.getByText('Images can’t be put on a whiteboard yet.', { exact: false }).waitFor()

  const image = { id: 'i', type: 'image', index: 'a1', x: 0, y: 0, width: 9, height: 9, fileId: 'f' }
  const direct = await context.request.post(`${url}/ops`, {
    data: { format: 2, ops: [{ op: 'add', element: image }] },
  })
  assert.deepEqual([direct.status(), (await direct.json()).code], [400, 'whiteboard_invalid'])
  assert.deepEqual(await stored(), [])
})

scenario(
  'on a phone every button of a whiteboard is at least 44px and none is out of reach',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { open } = await team(s, OLD)
    await open(page)
    assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), true)
    const wrong = () =>
      page.locator('.wb-canvas button, .wb-canvas label > .ToolIcon__icon, .wb-canvas .buttonList label').evaluateAll(
        (els, min) =>
          els
            .filter((el) => el.getClientRects().length)

            .map((el) => ({ name: el.getAttribute('aria-label') || el.textContent, r: el.getBoundingClientRect() }))
            .filter(({ r }) => r.width < min - 0.5 || r.height < min - 0.5 || r.left < 0 || r.right > innerWidth)
            .map(({ name, r }) => `${name}: ${r.width}x${r.height} at ${r.left}`),
        TOUCH_TARGET,
      )
    assert.deepEqual(await wrong(), [])
    await page.locator('.App-toolbar__extra-tools-trigger').tap()
    await page.getByTestId('toolbar-frame').waitFor()
    assert.deepEqual(await wrong(), [])
    await page.keyboard.press('Escape')
    await page.getByRole('button', { name: 'Shapes (4)' }).tap()
    await page.getByRole('button', { name: 'Note: Launch plan' }).tap()
    await page.getByRole('button', { name: 'Edit text' }).waitFor()
    assert.deepEqual(await wrong(), [])
    await page.getByRole('button', { name: 'Edit', exact: true }).tap()
    await page.getByText('Stroke width').waitFor()
    assert.deepEqual(await wrong(), [])
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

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
  assert.deepEqual(JSON.parse(Buffer.from(stored.content_base64, 'base64').toString()), EMPTY)
})

scenario('a whiteboard fills the width of its page', async (s) => {
  const { page, context } = s
  await setUp(s)

  const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
  await api(context, 'PUT', `/api/workspaces/1/spaces/${team.id}/docs/plan.whiteboard.json`, {
    content_base64: Buffer.from(JSON.stringify(EMPTY)).toString('base64'),
  })

  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto(`/w/1/knowledge/${encodeURIComponent(`${team.id}:plan.whiteboard.json`)}`)
    await page.locator('.excalidraw canvas.interactive').waitFor()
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

scenario('what is not saved yet when a whiteboard is closed inside the app is saved later, and told', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { stored, open, url } = await team(s, OLD)
  const at = await open(page)
  const x = async () => (await stored()).find((e) => e.id === 'note').x
  const move = async (to) => {
    await page.getByRole('button', { name: /^Shapes \(/ }).click()
    await page.getByRole('button', { name: 'Note: Launch plan' }).click()
    for (let i = 0; i < to; i++) await page.keyboard.press('ArrowRight')
    await page.getByRole('button', { name: /^Shapes \(/ }).click()
  }
  const leave = () => page.getByRole('link', { name: 'Boards', exact: true }).click()
  const asks = () =>
    page.evaluate(() => {
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      return event.defaultPrevented
    })
  await page.mouse.click(...at(200, 420))

  await context.setOffline(true)
  await move(3)
  await leave()
  await page.locator('.wb-stage').waitFor({ state: 'detached' })
  await page.locator('.ui-toaster').getByText('Still saving your last changes to the whiteboard “plan”.').waitFor()
  assert.equal(await asks(), true, 'closing the page would lose the change, so it asks')
  await context.setOffline(false)
  await eventually(x, (now) => now === 3, 'the change made offline is saved after the board was closed')
  await page.locator('.ui-toaster').getByText('Your last changes to the whiteboard “plan” are saved.').waitFor()
  assert.equal(await asks(), false)

  let refusals = 0
  await open(page)
  await page.route(`**${url}/ops`, (route) => {
    if (refusals++ < 2) return route.fulfill({ status: 503, json: { error: 'busy', code: 'busy_retry' } })
    return route.continue()
  })
  await move(2)
  await leave()
  await page.goBack()
  await eventually(x, (now) => now === 5, 'a batch refused for a moment is sent again')
  await page.locator('.excalidraw canvas.interactive').waitFor()
  await page.unrouteAll()
  await page.waitForTimeout(700)
  assert.equal(await x(), 5, 'opening it again brings the change along')

  await page.mouse.click(...at(200, 420))
  await page.keyboard.press('l')
  for (const [px, py] of [
    [200, 420],
    [260, 470],
    [320, 420],
  ]) {
    await page.mouse.move(...at(px, py))
    await page.mouse.click(...at(px, py))
    await page.waitForTimeout(350)
  }
  await page.mouse.move(...at(380, 470))
  const drawn = async () => of(await stored(), 'line')
  const before = (await drawn()).length
  await leave()
  const lines = await eventually(drawn, (els) => els.length === before + 1, 'a line not finished yet is saved')
  assert.ok(lines.some((line) => line.points.length >= 3))
})

scenario('a very long stroke is saved whole, and a pattern that would freeze the page is drawn plain', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { stored, open } = await team(s, EMPTY)
  const at = await open(page)
  const paste = async (element) => {
    const scene = JSON.stringify({ type: 'excalidraw/clipboard', elements: [element] })
    await page.evaluate((text) => navigator.clipboard.writeText(text), scene)
    await page.mouse.click(...at(300, 300))
    await page.keyboard.press('Control+v')
  }
  const stroke = (n) => ({
    id: 's',
    type: 'freedraw',
    x: 0,
    y: 0,
    width: 700,
    height: 200,
    points: Array.from({ length: n }, (_, i) => [((i * 700) / n) * 1.000000001, 100 + Math.sin(i / 50) * 99.123456789]),
    pressures: [],
    simulatePressure: true,
  })
  const pointsOf = (els) => of(els, 'freedraw').reduce((sum, e) => sum + e.points.length, 0)
  await paste(stroke(7_000))
  await eventually(stored, (els) => pointsOf(els) === 7_000, 'a stroke of 7,000 points is kept')
  await page.keyboard.press('Control+z')
  await eventually(stored, (els) => !els.length, 'and undone')

  await paste(stroke(45_000))
  const pieces = await eventually(stored, (els) => pointsOf(els) === 45_002, 'one of 45,000 is kept in three pieces')
  assert.equal(pieces.length, 3)
  assert.equal(new Set(pieces.map((e) => e.groupIds.at(-1))).size, 1, 'the pieces are one group')
  const moved = (by) => (els) => pieces.every((p) => Math.abs(els.find((e) => e.id === p.id)?.x - p.x - by) < 0.01)
  await page.keyboard.press('ArrowRight')
  await page.keyboard.press('ArrowRight')
  await eventually(
    stored,
    (els) => els[0]?.x !== pieces[0].x && moved(els[0].x - pieces[0].x)(els),
    'every piece moves',
  )
  await page.waitForTimeout(300)
  for (let i = 0; i < 2; i++) await page.keyboard.press('Control+z')
  await eventually(stored, moved(0), 'undoing the moves puts every piece back')
  await page.keyboard.press('Control+z')
  await eventually(stored, (els) => !els.length, 'one undo takes the whole stroke away')
  await page.keyboard.press('Control+Shift+z')
  await eventually(stored, (els) => pointsOf(els) === 45_002, 'and redoing it brings all of it back')
  await page.keyboard.press('Control+z')
  await eventually(stored, (els) => !els.length, 'undone again')

  const huge = { id: 'h', type: 'rectangle', x: 0, y: 0, width: 1e6, height: 1e6, strokeWidth: 1, roughness: 1 }
  await paste({ ...huge, backgroundColor: '#ffc9c9', fillStyle: 'cross-hatch', strokeColor: '#1e1e1e' })
  const [plain] = await eventually(stored, (els) => els.length === 1, 'the shape is kept')
  assert.equal(plain.fillStyle, 'solid')
  await page.getByText('A pattern that dense would freeze the whiteboard', { exact: false }).waitFor()
})

scenario('a whiteboard that can’t be opened says why, and not that the connection was lost', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { id } = await team(s, EMPTY)
  await api(context, 'PUT', `/api/workspaces/1/spaces/${id}/docs/notes.md`, { content: '# words' })
  await api(context, 'PATCH', `/api/workspaces/1/spaces/${id}/docs/notes.md`, { to: 'broken.whiteboard.json' })
  await page.goto(`/w/1/knowledge/${encodeURIComponent(`${id}:broken.whiteboard.json`)}`)
  await page.getByText('This file can’t be opened as a whiteboard.', { exact: false }).waitFor()
  assert.equal(await page.getByText('The connection was lost', { exact: false }).count(), 0)
})
