import assert from 'node:assert/strict'
import { api, scenario, setUp, smallTargets } from '../support.mjs'
import { EMPTY, eventually, NAME, of, team } from '../whiteboards.mjs'

const RED = [220, 30, 30]
const GREEN = [20, 160, 60]
const BLUE = [30, 60, 220]
const TYPES = ['image/png', 'image/jpeg', 'image/webp', 'image/gif']

const picture = async (page, color, { width = 300, height = 200, type = 'image/png' } = {}) => {
  const base64 = await page.evaluate(
    async ([fill, w, h, mime]) => {
      const canvas = new OffscreenCanvas(w, h)
      const ctx = canvas.getContext('2d')
      ctx.fillStyle = `rgb(${fill})`
      ctx.fillRect(0, 0, w, h)
      const bytes = new Uint8Array(await (await canvas.convertToBlob({ type: mime })).arrayBuffer())
      return btoa(Array.from(bytes, (b) => String.fromCharCode(b)).join(''))
    },
    [color.join(','), width, height, type],
  )
  return Buffer.from(base64, 'base64')
}

const shows = (page, color) =>
  page.evaluate((wanted) => {
    const canvas = document.querySelector('.excalidraw canvas.static')
    if (!canvas?.width) return 0
    const { data } = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height)
    let n = 0
    for (let i = 0; i < data.length; i += 16) if (wanted.every((c, at) => Math.abs(data[i + at] - c) < 12)) n++
    return n
  }, color)
const seen = (page, color, message) =>
  eventually(
    () => shows(page, color),
    (n) => n > 200,
    message,
  )
const gone = (page, color, message) =>
  eventually(
    () => shows(page, color),
    (n) => n === 0,
    message,
  )

const copy = (page, items) =>
  page.evaluate(
    (all) =>
      navigator.clipboard.write([
        new ClipboardItem(
          Object.fromEntries(
            all.map(([type, base64]) => [
              type,
              new Blob([Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))], { type }),
            ]),
          ),
        ),
      ]),
    items.map(([type, data]) => [type, Buffer.from(data).toString('base64')]),
  )

const paste = async (page, at, items) => {
  if (items) await copy(page, items)
  await page.mouse.click(...at)
  await page.keyboard.press('Control+v')
}

const drop = (page, files, [clientX, clientY]) =>
  page.locator('.excalidraw canvas.interactive').evaluate(
    (el, { all, x, y }) => {
      const dataTransfer = new DataTransfer()
      for (const { name, type, base64 } of all)
        dataTransfer.items.add(new File([Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))], name, { type }))
      for (const kind of ['dragenter', 'dragover', 'drop'])
        el.dispatchEvent(new DragEvent(kind, { bubbles: true, cancelable: true, dataTransfer, clientX: x, clientY: y }))
    },
    { all: files.map(({ data, ...file }) => ({ ...file, base64: data.toString('base64') })), x: clientX, y: clientY },
  )

const pick = async (page, files) => {
  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('button', { name: 'Add images' }).click()
  await (await chooser).setFiles(files.map(({ name, type, data }) => ({ name, mimeType: type, buffer: data })))
}

const outsiders = (context, base) => {
  const outside = new Set()
  context.on('request', (r) => {
    const { protocol, host } = new URL(r.url())
    if (/^(https?|wss?):$/.test(protocol) && host !== new URL(base).host) outside.add(r.url())
  })
  return outside
}

const dismiss = async (page, text) => {
  await page.getByText(text, { exact: false }).first().waitFor()
  await page.getByRole('button', { name: 'Dismiss' }).first().click()
  await page.getByText(text, { exact: false }).first().waitFor({ state: 'detached' })
}

const images = (n) => (elements) => of(elements, 'image').length === n

scenario('an image pasted, dropped or picked is on the board, live for others and after a reload', async (s) => {
  const { page, context, base } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { id, join, stored, open, url } = await team(s, EMPTY)
  const theirs = await join('Bob', 'viewer')
  const outside = [outsiders(context, base), outsiders(theirs, base)]
  const at = await open(page)
  const other = await theirs.newPage()
  await open(other)

  await paste(page, at(100, 100), [['image/png', await picture(page, RED)]])
  await seen(page, RED, 'the pasted image is drawn at once')
  await eventually(stored, images(1), 'the pasted image is saved')
  await seen(other, RED, 'the other person sees the pasted image')

  await drop(
    page,
    [{ name: 'green.jpg', type: 'image/jpeg', data: await picture(page, GREEN, { type: 'image/jpeg' }) }],
    at(420, 100),
  )
  await eventually(stored, images(2), 'the dropped image is saved')
  await seen(other, GREEN, 'the other person sees the dropped image')
  assert.equal(await page.locator('.ui-notice').count(), 0)
  const files = await api(context, 'GET', `/api/workspaces/1/spaces/${id}/docs`)
  assert.equal(JSON.stringify(files).includes('green'), false, 'a dropped image is not a file of the space too')

  await pick(page, [{ name: 'blue.webp', type: 'image/webp', data: await picture(page, BLUE, { type: 'image/webp' }) }])
  const saved = await eventually(stored, images(3), 'the picked image is saved')
  await seen(other, BLUE, 'the other person sees the picked image')
  await page.keyboard.press('Control+z')
  await eventually(stored, images(2), 'a picked image is undone from the keyboard')
  await page.keyboard.press('Control+Shift+z')
  await eventually(stored, images(3), 'and redone')

  await page.reload()
  await other.reload()
  for (const each of [page, other])
    for (const color of [RED, GREEN, BLUE]) await seen(each, color, 'the image is there after a reload')
  for (const element of of(saved, 'image')) {
    const answer = await theirs.request.get(`${url}/images/${element.fileId}`)
    assert.equal(answer.status(), 200)
    assert.equal(TYPES.includes(answer.headers()['content-type']), true)
  }
  assert.deepEqual(
    outside.map((set) => [...set]),
    [[], []],
  )
})

scenario('a board keeps its images through undo, redo, a duplicate and a copy into another space', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { id, stored, open } = await team(s, EMPTY)
  const at = await open(page)
  await paste(page, at(200, 200), [['image/png', await picture(page, RED)]])
  const [image] = of(await eventually(stored, images(1), 'saved'), 'image')
  await page.keyboard.press('Control+z')
  await eventually(stored, images(0), 'undone')
  await gone(page, RED, 'and not drawn')
  await page.keyboard.press('Control+Shift+z')
  await eventually(stored, images(1), 'redone')
  await seen(page, RED, 'and drawn')

  await page.keyboard.press('Control+a')
  await page.keyboard.press('Control+d')
  const both = of(await eventually(stored, images(2), 'duplicated'), 'image')
  assert.deepEqual([...new Set(both.map((e) => e.fileId))], [image.fileId])

  await page.keyboard.press('Control+a')
  await page.keyboard.press('Control+c')
  const { id: second } = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Second' })
  const content_base64 = Buffer.from(JSON.stringify(EMPTY)).toString('base64')
  await api(context, 'PUT', `/api/workspaces/1/spaces/${second}/docs/${NAME}`, { content_base64 })
  await page.goto(`/w/1/knowledge/${encodeURIComponent(`${second}:${NAME}`)}`)
  await page.locator('.excalidraw canvas.interactive').waitFor()
  await page.waitForTimeout(700)
  await page.mouse.click(...at(200, 200))
  await page.keyboard.press('Control+v')
  const there = async () =>
    (await api(context, 'GET', `/api/workspaces/1/spaces/${second}/whiteboards/${NAME}?format=2`)).elements
  const copies = of(await eventually(there, images(2), 'copied into another space'), 'image')
  assert.equal(new Set(copies.map((e) => e.fileId)).size, 1)
  assert.notEqual(copies[0].fileId, image.fileId)
  await api(context, 'DELETE', `/api/workspaces/1/spaces/${id}/docs/${NAME}`)
  await page.reload()
  await seen(page, RED, 'the copy has its own bytes')
})

scenario('an image that can’t be added says why, and nothing broken reaches the others', async (s) => {
  const { page, context, base } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { join, stored, open, url } = await team(s, EMPTY)
  const outside = outsiders(context, base)
  const at = await open(page)
  const big = Buffer.concat([await picture(page, RED), Buffer.alloc(11 << 20)])
  await pick(page, [{ name: 'huge.png', type: 'image/png', data: big }])
  await dismiss(page, '“huge.png” wasn’t added. An image can be at most 10 MB.')
  const drawing = Buffer.from('<svg xmlns="http://www.w3.org/2000/svg"><script>1</script></svg>')
  await drop(page, [{ name: 'drawing.svg', type: 'image/svg+xml', data: drawing }], at(200, 200))
  await dismiss(page, '“drawing.svg” wasn’t added. Only PNG, JPEG, WebP and GIF images')
  await drop(page, [{ name: 'photo.png', type: 'image/png', data: Buffer.from('not a picture') }], at(200, 200))
  await dismiss(page, '“photo.png” wasn’t added. Only PNG, JPEG, WebP and GIF images')
  await paste(page, at(200, 200), [['text/plain', drawing]])
  await dismiss(page, 'An image wasn’t added. Only PNG, JPEG, WebP and GIF images')
  await paste(page, at(200, 200), [['text/html', '<p>words</p><img src="https://images.example.org/x.png">']])
  await dismiss(page, 'points to an image on a website')
  const element = (fileId) => ({
    id: 'i',
    type: 'image',
    x: 0,
    y: 0,
    width: 90,
    height: 90,
    fileId,
    status: 'saved',
    scale: [1, 1],
  })
  for (const [dataURL, told] of [
    [undefined, 'names an image but doesn’t contain it'],
    ['https://images.example.org/y.png', 'names an image but doesn’t contain it'],
    ['data:image/svg+xml;base64,PHN2Zy8+', 'Only PNG, JPEG, WebP and GIF images'],
  ]) {
    const files = dataURL ? { f: { id: 'f', mimeType: 'image/png', dataURL, created: 1 } } : {}
    const scene = { type: 'excalidraw/clipboard', elements: [element('f')], files }
    await paste(page, at(200, 200), [['text/plain', JSON.stringify(scene)]])
    await dismiss(page, told)
  }
  const crafted = { ...element('0'.repeat(32)), index: 'a1' }
  const direct = await context.request.post(`${url}/ops`, {
    data: { format: 2, ops: [{ op: 'add', element: crafted }] },
  })
  assert.deepEqual([direct.status(), (await direct.json()).code], [409, 'whiteboard_image_missing'])

  const refuse = (route) =>
    route.fulfill({ status: 507, json: { error: 'full', code: 'quota_workspace', params: { limit: 1, used: 1 } } })
  await page.route('**/images/*', refuse)
  await paste(page, at(200, 200), [['image/png', await picture(page, GREEN)]])
  await page.getByText('An image wasn’t added.', { exact: false }).waitFor()
  await gone(page, GREEN, 'a refused image is taken off the board')
  assert.deepEqual(of(await stored(), 'image'), [])
  await page.unroute('**/images/*', refuse)
  await page.getByRole('button', { name: 'Dismiss' }).click()

  const theirs = await join('Bob', 'viewer')
  const reader = await theirs.newPage()
  const where = await open(reader)
  assert.equal(await reader.getByRole('button', { name: 'Add images' }).count(), 0)
  await drop(reader, [{ name: 'red.png', type: 'image/png', data: await picture(reader, RED) }], where(200, 200))
  await reader.waitForTimeout(500)
  assert.equal(await shows(reader, RED), 0)
  assert.deepEqual(of(await stored(), 'image'), [])
  assert.deepEqual([...outside], [])
})

scenario('an image sent over a bad connection arrives, also when its board is closed', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { stored, open } = await team(s, EMPTY)
  const at = await open(page)
  let cut = true
  let hold
  await page.route('**/images/*', async (route) => {
    if (route.request().method() !== 'PUT') return route.continue()
    if (cut) return route.abort('connectionfailed')
    await hold
    return route.continue()
  })
  await paste(page, at(150, 150), [['image/png', await picture(page, RED)]])
  await page.locator('.wb-adding', { hasText: 'waiting for the connection' }).waitFor()
  await seen(page, RED, 'the image is shown to the person who added it')
  assert.deepEqual(await stored(), [])
  cut = false
  await eventually(stored, images(1), 'the image arrives once the connection is back')
  await page
    .locator('.wb-notices')
    .getByText('waiting for the connection', { exact: false })
    .waitFor({ state: 'detached' })

  let release
  hold = new Promise((done) => {
    release = done
  })
  await paste(page, at(450, 150), [['image/png', await picture(page, GREEN)]])
  await page.locator('.wb-adding', { hasText: 'Adding an image' }).waitFor()
  await page.getByRole('link', { name: 'Home', exact: true }).first().click()
  await page.locator('.excalidraw').waitFor({ state: 'detached' })
  assert.equal(of(await stored(), 'image').length, 1)
  release()
  await eventually(stored, images(2), 'an image still on its way when the board closed is saved')
})

const taken = (jpeg) => {
  const note = Buffer.from('SECRET-PLACE')
  const size = Buffer.alloc(2)
  size.writeUInt16BE(note.length + 2)
  return Buffer.concat([jpeg.subarray(0, 2), Buffer.from([0xff, 0xfe]), size, note, jpeg.subarray(2)])
}

const copied = async (page) => {
  await page.keyboard.press('Control+a')
  await page.keyboard.press('Control+c')
  const { files } = JSON.parse(await page.evaluate(() => navigator.clipboard.readText()))
  return Object.values(files).map(({ dataURL }) => Buffer.from(dataURL.split(',')[1], 'base64').toString('latin1'))
}

scenario('the page of who adds a photo keeps the server’s copy of it, not the original', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { stored, open } = await team(s, EMPTY)
  await open(page)
  let release
  let lost = false
  const hold = new Promise((done) => {
    release = done
  })
  await page.route('**/images/*', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    if (lost) return route.fulfill({ status: 404, json: { error: 'gone', code: 'whiteboard_image_missing' } })
    await hold
    return route.continue()
  })
  const photo = taken(await picture(page, RED, { type: 'image/jpeg' }))
  await pick(page, [{ name: 'photo.jpg', type: 'image/jpeg', data: photo }])
  await eventually(stored, images(1), 'the photo is saved')
  await seen(page, RED, 'and drawn')
  assert.match((await copied(page))[0], /SECRET-PLACE/)
  await page.evaluate(() => {
    const canvas = document.querySelector('.excalidraw canvas.static')
    window.leastRed = Number.POSITIVE_INFINITY
    const look = () => {
      const { data } = canvas.getContext('2d').getImageData(0, 0, canvas.width, canvas.height)
      let n = 0
      for (let i = 0; i < data.length; i += 64) if (data[i] > 200 && data[i + 1] < 60 && data[i + 2] < 60) n++
      window.leastRed = Math.min(window.leastRed, n)
      requestAnimationFrame(look)
    }
    look()
  })
  release()
  const [clean] = await eventually(
    () => copied(page),
    ([file]) => !file.includes('SECRET-PLACE'),
    'the original is replaced by the server’s copy',
  )
  assert.ok(clean.length > 100)
  assert.ok((await page.evaluate(() => window.leastRed)) > 50, 'the photo is never off the board meanwhile')
  await page.keyboard.press('Control+z')
  await eventually(stored, images(0), 'adding it is still one step to undo')
  await page.keyboard.press('Control+Shift+z')
  await eventually(stored, images(1), 'and to redo')
  await seen(page, RED, 'with its picture')

  lost = true
  await page.keyboard.press('Escape')
  await pick(page, [
    { name: 'other.jpg', type: 'image/jpeg', data: taken(await picture(page, GREEN, { type: 'image/jpeg' })) },
  ])
  await eventually(stored, images(2), 'a second photo is saved')
  await page.waitForTimeout(500)
  await seen(page, GREEN, 'and stays when the server’s copy can’t be fetched')
  assert.equal((await copied(page)).length, 2)
  assert.equal(await page.locator('.wb-failed').count(), 0)
})

scenario('an image is described in the list of shapes, and its description is saved', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { stored, open, join } = await team(s, EMPTY)
  const at = await open(page)
  await paste(page, at(150, 150), [['image/png', await picture(page, RED)]])
  await eventually(stored, images(1), 'saved')
  await page.getByRole('button', { name: 'Shapes (1)' }).click()
  await page.getByRole('button', { name: 'Image without a description' }).click()
  await page.getByRole('button', { name: 'Describe the image' }).click()
  await page.getByLabel('Description').fill('The red door of the workshop')
  await page.getByRole('button', { name: 'Save' }).click()
  await eventually(stored, ([e]) => e.customData?.alt === 'The red door of the workshop', 'the description is saved')
  const theirs = await (await join('Bob', 'viewer')).newPage()
  await open(theirs)
  await theirs.getByRole('button', { name: 'Shapes (1)' }).click()
  await theirs.getByRole('button', { name: 'Image: The red door of the workshop' }).waitFor()
})

scenario('the menu’s Paste adds an image too', async (s) => {
  const { page, context } = s
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await setUp(s)
  const { stored, open } = await team(s, EMPTY)
  const at = await open(page)
  await copy(page, [['image/png', await picture(page, RED)]])
  await page.mouse.click(...at(200, 200), { button: 'right' })
  await page.locator('.context-menu [data-testid="paste"]').click()
  await eventually(stored, images(1), 'the image is added')
  await page.locator('.excalidraw .Modal').waitFor({ state: 'detached' })
})

scenario(
  'on a phone images are picked or photographed, with buttons of 44px',
  async (s) => {
    const { page } = s
    await setUp(s)
    const { stored, open } = await team(s, EMPTY)
    await open(page)
    await pick(page, [
      { name: 'one.jpg', type: 'image/jpeg', data: await picture(page, RED, { type: 'image/jpeg' }) },
      { name: 'two.png', type: 'image/png', data: await picture(page, GREEN) },
    ])
    await eventually(stored, images(2), 'both images are saved')
    await seen(page, RED, 'the first is drawn')
    await seen(page, GREEN, 'and the second')
    const camera = page.waitForEvent('filechooser')
    await page.getByLabel('Take a photo').click()
    await (await camera).setFiles([
      { name: 'photo.jpg', mimeType: 'image/jpeg', buffer: await picture(page, BLUE, { type: 'image/jpeg' }) },
    ])
    await eventually(stored, images(3), 'the photo is saved')
    assert.deepEqual(await smallTargets(page, '.wb-canvas-top :is(button, label)'), [])
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true)
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)
