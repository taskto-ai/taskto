import assert from 'node:assert/strict'
import { devices } from 'playwright/test'
import { api, scenario, setUp } from '../support.mjs'

const { viewport, userAgent, deviceScaleFactor, isMobile } = devices['Pixel 7']
const phone = {
  viewport,
  touch: true,
  contextOptions: {
    userAgent,
    deviceScaleFactor,
    isMobile,
    permissions: ['geolocation'],
    geolocation: { latitude: 43.71, longitude: -69.81 },
  },
}

async function openInspection(s) {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((sp) => sp.kind === 'private').id
  const at = `/api/workspaces/1/spaces/${space}`
  const { boards } = await api(context, 'GET', `${at}/boards`)
  const app = await api(context, 'POST', `${at}/app-templates/inspection/install`, {
    board: { space_id: space, board_id: boards[0].id },
  })
  await api(context, 'POST', `${at}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
  await page.goto(`/w/1/apps/${space}-${app.id}`)
  await page.getByRole('button', { name: 'New inspection' }).tap()
  await page.locator('.ui-signature-canvas').scrollIntoViewIfNeeded()
}

async function signQuicklyAndTapSave({ page, context }) {
  const pad = await page.locator('.ui-signature-canvas').boundingBox()
  const save = await page.getByRole('button', { name: 'Save signature' }).boundingBox()
  const cdp = await context.newCDPSession(page)
  const touch = (type, ...touchPoints) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints })
  await touch('touchStart', { x: pad.x + 20, y: pad.y + 40 })
  for (let i = 1; i <= 8; i++) await touch('touchMove', { x: pad.x + 20 + i * 25, y: pad.y + 40 + (i % 2) * 30 })
  await touch('touchEnd')
  await touch('touchStart', { x: save.x + save.width / 2, y: save.y + save.height / 2 })
  await touch('touchEnd')
}

scenario(
  'on a phone, the first tap on Save signature counts right after a quick stroke',
  async (s) => {
    await openInspection(s)
    await signQuicklyAndTapSave(s)
    await s.page.getByRole('img', { name: 'The saved signature' }).waitFor()
  },
  phone,
)

scenario(
  'on a phone, a record shows its whole signature, and its photo as a square',
  async (s) => {
    const { page } = s
    await openInspection(s)
    const pad = await page.locator('.ui-signature-canvas').boundingBox()
    await page.mouse.move(pad.x + 5, pad.y + 20)
    await page.mouse.down()
    await page.mouse.move(pad.x + pad.width - 5, pad.y + pad.height - 10, { steps: 5 })
    await page.mouse.up()
    await page.getByRole('button', { name: 'Save signature' }).click()
    await page.getByRole('img', { name: 'The saved signature' }).waitFor()
    await page.getByRole('textbox', { name: 'Site or item' }).fill('Kitchen')
    await page.getByText('Pass', { exact: true }).tap()
    await page
      .locator('.ui-photo-file')
      .last()
      .setInputFiles({
        name: 'wide.png',
        mimeType: 'image/png',
        buffer: await page.screenshot({ clip: { x: 0, y: 0, width: 390, height: 130 } }),
      })
    await page.locator('.ui-photo img').waitFor()
    await page.getByRole('button', { name: 'Submit inspection' }).tap()
    await page.getByRole('button', { name: 'Open', exact: true }).tap()

    const shape = async (name) => {
      const img = page.getByRole('figure', { name }).getByRole('img')
      await img.scrollIntoViewIfNeeded()
      await page.waitForFunction((el) => el.complete && el.naturalWidth > 0, await img.elementHandle())
      return img.evaluate((el) => ({
        shown: el.clientWidth / el.clientHeight,
        picture: el.naturalWidth / el.naturalHeight,
        width: el.clientWidth,
      }))
    }
    const signature = await shape('Signature')
    assert.ok(signature.picture > 2.5, 'the signature is a wide picture')
    assert.ok(Math.abs(signature.shown - signature.picture) < 0.1, `cropped: ${JSON.stringify(signature)}`)
    assert.ok(signature.width > 250, `too small to read: ${JSON.stringify(signature)}`)
    const photo = await shape('Photos')
    assert.ok(Math.abs(photo.shown - 1) < 0.02, `not a square: ${JSON.stringify(photo)}`)
  },
  phone,
)

scenario(
  'on a phone, a space chosen on Boards asks for nothing of the one left behind, and stays after a reload',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const service = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Service' })
    await api(context, 'POST', `/api/workspaces/1/spaces/${service.id}/boards`, { name: 'Service jobs' })
    const refused = []
    page.on('response', (r) => r.status() >= 400 && refused.push(`${r.status()} ${new URL(r.url()).pathname}`))
    await page.goto('/w/1/boards')
    await page.getByRole('region', { name: 'To do' }).waitFor()
    await page.getByRole('button', { name: 'Switch board' }).tap()
    await page.getByRole('menuitem', { name: 'Service', exact: true }).tap()
    await page.getByRole('heading', { level: 1, name: 'Service jobs' }).waitFor()
    await page.getByRole('region', { name: 'To do' }).waitFor()
    assert.deepEqual(refused, [])
    await page.reload()
    await page.getByRole('heading', { level: 1, name: 'Service jobs' }).waitFor()
  },
  phone,
)
