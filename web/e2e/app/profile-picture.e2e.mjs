import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

async function picture(page, color) {
  const data = await page.evaluate((fill) => {
    const canvas = document.createElement('canvas')
    canvas.width = 120
    canvas.height = 40
    const ctx = canvas.getContext('2d')
    ctx.fillStyle = fill
    ctx.fillRect(40, 0, 40, 40)
    return canvas.toDataURL().split(',')[1]
  }, color)
  return { name: 'photo.png', mimeType: 'image/png', buffer: Buffer.from(data, 'base64') }
}

async function checkPhoto(photo, expected) {
  await photo.waitFor()
  const pixels = await photo.evaluate(async (img) => {
    await img.decode()
    const ctx = document.createElement('canvas').getContext('2d')
    ctx.drawImage(img, 0, 0)
    return [img.naturalWidth, img.naturalHeight, ...ctx.getImageData(12, 12, 1, 1).data]
  })
  assert.deepEqual(pixels, [256, 256, ...expected, 255])
}

scenario('the account menu shows a saved crop, survives reload, and returns to initials on removal', async (s) => {
  const { page, context } = s
  await setUp(s)
  const account = page.locator('.ui-shell-account-button')
  await account.click()
  await page.getByRole('menuitem', { name: 'Your account' }).click()
  const upload = page.getByRole('button', { name: /^Choose a picture/ })
  const [picker] = await Promise.all([page.waitForEvent('filechooser'), upload.press('Enter')])
  await picker.setFiles(await picture(page, 'red'))
  const preview = page.locator('.profile-picture img')
  await checkPhoto(preview, [255, 0, 0])
  assert.equal((await api(context, 'GET', '/api/me')).user.picture, undefined)
  const save = page.getByRole('button', { name: 'Save picture' })
  await save.click()
  await checkPhoto(account.locator('img'), [255, 0, 0])
  assert.equal(await upload.evaluate((el) => el === document.activeElement), true)
  await page.reload()
  await checkPhoto(account.locator('img'), [255, 0, 0])
  const drop = page.getByRole('group', { name: 'Profile picture' })
  const data = await picture(page, 'blue')
  const transfer = await page.evaluateHandle((base64) => {
    const file = new File([Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))], 'new.png', { type: 'image/png' })
    const dataTransfer = new DataTransfer()
    dataTransfer.items.add(file)
    return dataTransfer
  }, data.buffer.toString('base64'))
  const outlined = () => drop.evaluate((el) => getComputedStyle(el).outlineStyle === 'dashed')
  assert.equal(await outlined(), false)
  for (const end of ['dragleave', 'drop']) {
    await drop.dispatchEvent('dragover', { dataTransfer: transfer })
    await page.waitForFunction(() => document.querySelector('.profile-picture[data-dragging]'))
    assert.equal(await outlined(), true)
    await drop.dispatchEvent(end, { dataTransfer: transfer })
    await page.locator('.profile-picture[data-dragging]').waitFor({ state: 'detached' })
    assert.equal(await outlined(), false)
  }
  await transfer.dispose()
  await save.waitFor()
  await page.setViewportSize({ width: 390, height: 844 })
  await page.getByRole('button', { name: 'Keep editing' }).click()
  await page.setViewportSize({ width: 1280, height: 900 })
  await checkPhoto(preview, [0, 0, 255])
  await checkPhoto(account.locator('img'), [255, 0, 0])
  const old = await account.locator('img').getAttribute('src')
  await save.click()
  await page.waitForFunction(
    (before) => document.querySelector('.ui-shell-account-button img')?.getAttribute('src') !== before,
    old,
  )
  await checkPhoto(account.locator('img'), [0, 0, 255])
  const remove = page.getByRole('button', { name: 'Remove', exact: true })
  await remove.click()
  await page.getByRole('button', { name: 'Cancel', exact: true }).click()
  await checkPhoto(preview, [0, 0, 255])
  await remove.click()
  await page.getByRole('button', { name: 'Remove picture' }).click()
  await account.locator('img').waitFor({ state: 'detached' })
  assert.equal(await account.locator('.ui-avatar').textContent(), 'O')
  assert.equal((await api(context, 'GET', '/api/me')).user.picture, undefined)
  assert.deepEqual(s.messages, [])
})

scenario(
  'on a phone an image can be pasted, retried or cancelled without sending the original',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await page.goto('/w/1/settings/profile')
    const upload = page.getByRole('button', { name: /^Choose a picture/ })
    await upload.waitFor()
    const files = page.locator('.profile-picture input[type=file]')
    await files.setInputFiles({ name: 'broken.png', mimeType: 'image/png', buffer: Buffer.from('broken') })
    await page.getByRole('alert').filter({ hasText: 'JPEG' }).waitFor()
    await context.grantPermissions(['clipboard-read', 'clipboard-write'])
    const data = await picture(page, 'lime')
    await page.evaluate(async (base64) => {
      const blob = new Blob([Uint8Array.from(atob(base64), (c) => c.charCodeAt(0))], { type: 'image/png' })
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': blob })])
    }, data.buffer.toString('base64'))
    await upload.focus()
    await page.keyboard.press('ControlOrMeta+v')
    const save = page.getByRole('button', { name: 'Save picture' })
    await save.waitFor()
    await checkPhoto(page.locator('.profile-picture img'), [0, 255, 0])
    await page.getByRole('button', { name: 'Cancel', exact: true }).click()
    assert.equal((await api(context, 'GET', '/api/me')).user.picture, undefined)
    await page.waitForFunction(() => document.activeElement?.classList.contains('profile-picture-zone'))
    await page.keyboard.press('ControlOrMeta+v')
    await save.waitFor()
    assert.equal(await page.locator('.settings-page').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), true)
    await page.route('**/api/me/picture', (route) => route.abort(), { times: 1 })
    await save.click()
    await page.getByRole('alert').waitFor()
    await checkPhoto(page.locator('.profile-picture img'), [0, 255, 0])
    await save.click()
    await save.waitFor({ state: 'detached' })
    await page.reload()
    await checkPhoto(page.locator('.profile-picture img'), [0, 255, 0])
  },
  { viewport: { width: 320, height: 568 }, touch: true, contextOptions: { colorScheme: 'dark' } },
)
