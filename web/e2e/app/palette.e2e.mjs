import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

scenario('the command palette opens a document and lists an app', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((item) => item.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}`
  const put = await context.request.fetch(`${base}/docs/lantern-field.md`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/octet-stream' },
    data: '# Lantern field notes\n\nA note kept for the command palette.',
  })
  assert.ok(put.ok(), `PUT document: ${put.status()} ${await put.text()}`)
  const { templates } = await api(context, 'GET', '/api/workspaces/1/app-templates')
  const template = templates.find((item) => !item.needs_board)
  const app = await api(context, 'POST', `${base}/app-templates/${template.id}/install`, {})
  await api(context, 'PATCH', `${base}/apps/${app.id}`, { version: app.version, name: 'Marble ledger' })

  await page.keyboard.press('Control+k')
  const palette = page.getByRole('dialog', { name: 'Search', exact: true })
  const box = palette.getByRole('combobox', { name: 'Search', exact: true })
  await box.waitFor()
  await box.fill('lantern')
  await palette.getByRole('option', { name: /Lantern field notes/ }).waitFor()
  await page.keyboard.press('Enter')
  await page.getByText('A note kept for the command palette.').waitFor()
  assert.match(new URL(page.url()).pathname, /\/w\/1\/knowledge\//)

  await palette.waitFor({ state: 'hidden' })
  await page.keyboard.press('Control+k')
  await box.fill('marble')
  await palette.getByRole('option', { name: /Marble ledger/ }).waitFor()
})

scenario(
  'two documents with one title show their paths, and the search field starts at the top of the palette',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((item) => item.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}`
    for (const path of ['notes/launch.md', 'archive/launch.md']) {
      const put = await context.request.fetch(`${base}/docs/${path}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/octet-stream' },
        data: '# Launch plan\n\nShip the beta by Friday.',
      })
      assert.ok(put.ok(), `PUT ${path}: ${put.status()} ${await put.text()}`)
    }

    await page.keyboard.press('Control+k')
    const palette = page.getByRole('dialog', { name: 'Search', exact: true })
    const box = palette.getByRole('combobox', { name: 'Search', exact: true })
    await box.waitFor()
    await box.fill('launch')
    const options = palette.getByRole('option', { name: /Launch plan/ })
    await options.nth(1).waitFor()
    assert.equal(await options.count(), 2)
    await box.press('Home')
    const first = await box.getAttribute('aria-activedescendant')
    await box.press('ArrowDown')
    const next = await box.getAttribute('aria-activedescendant')
    assert.ok(first && next && first !== next, 'the active result follows the arrow keys')
    assert.ok(await box.evaluate((input) => document.activeElement === input), 'focus stays on the search field')
    const selected = palette.getByRole('option', { selected: true })
    assert.equal(await selected.getAttribute('id'), next)
    assert.notEqual(
      await selected.evaluate((option) => getComputedStyle(option).backgroundColor),
      await palette
        .getByRole('option', { selected: false })
        .first()
        .evaluate((option) => getComputedStyle(option).backgroundColor),
      'selection is visible while the search field has keyboard focus',
    )
    const text = await options.allTextContents()
    assert.ok(
      text.some((t) => t.includes('notes/launch.md')) && text.some((t) => t.includes('archive/launch.md')),
      `the paths are missing: ${text.join(' | ')}`,
    )

    const frame = await palette.boundingBox()
    const field = await box.boundingBox()
    const close = await palette.getByRole('button', { name: 'Close' }).boundingBox()
    assert.ok(field.y - frame.y <= 24, `an empty band of ${Math.round(field.y - frame.y)}px sits above the field`)
    assert.ok(
      close.x >= field.x && close.x + close.width <= field.x + field.width + 0.5,
      `the close button is outside the field: ${JSON.stringify({ close, field })}`,
    )
    assert.ok(
      close.y >= field.y - 0.5 && close.y + close.height <= field.y + field.height + 0.5,
      'close is off the field',
    )
  },
)

scenario(
  'on a 320px phone the palette’s close button stays in the search field’s row while the results scroll',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((item) => item.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}`
    for (let n = 1; n <= 10; n++) {
      const put = await context.request.fetch(`${base}/docs/notes/plan-${n}.md`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/octet-stream' },
        data: `# Launch plan number ${n} with a title long enough to wrap over several lines\n\nShip the beta by Friday and tell everyone about launch ${n}.`,
      })
      assert.ok(put.ok(), `PUT ${n}: ${put.status()} ${await put.text()}`)
    }

    await page.setViewportSize({ width: 320, height: 480 })
    await page.keyboard.press('Control+k')
    const palette = page.getByRole('dialog', { name: 'Search', exact: true })
    const box = palette.getByRole('combobox', { name: 'Search', exact: true })
    await box.waitFor()
    const options = palette.getByRole('option')
    await options.first().waitFor()
    assert.ok(await options.evaluateAll((rows) => rows.every((row) => row.getBoundingClientRect().height >= 44)))

    await page.evaluate(() => {
      document.documentElement.dataset.keyboard = 'open'
      document.documentElement.style.setProperty('--tt-viewport-top', '32px')
      document.documentElement.style.setProperty('--tt-viewport-h', '236px')
    })
    await box.fill('launch')
    await palette.getByRole('option', { name: /Launch plan number 10/ }).waitFor()
    const frame = await palette.boundingBox()
    assert.ok(frame.y >= 32 && frame.y + frame.height <= 268, 'the palette fits above the software keyboard')
    for (let n = 0; n < 12; n++) await page.keyboard.press('ArrowDown')
    const scrolled = await palette.evaluate((el) => el.querySelector('.palette-list').scrollTop)
    assert.ok(scrolled > 0, 'the results did not scroll, so the checks below prove nothing')

    const field = await box.boundingBox()
    const close = await palette.getByRole('button', { name: 'Close' }).boundingBox()
    assert.ok(
      field.y >= 0 && close.y >= field.y - 0.5 && close.y + close.height <= field.y + field.height + 0.5,
      `close is not in the field’s row after scrolling: ${JSON.stringify({ close, field })}`,
    )
    const hit = (at) =>
      page.evaluate(
        ({ x, y }) =>
          document.elementFromPoint(x, y)?.closest('button, [role="option"], input')?.outerHTML.slice(0, 80),
        at,
      )
    assert.match(
      await hit({ x: close.x + close.width / 2, y: close.y + close.height / 2 }),
      /Close/,
      'a tap on Close lands on something else',
    )

    await page.keyboard.press('End')
    await page.keyboard.press('ArrowUp')
    await page.keyboard.press('ArrowUp')
    const active = await palette.locator('[role="option"][aria-selected="true"]').boundingBox()
    assert.match(
      await hit({ x: active.x + active.width / 2, y: active.y + 12 }),
      /role="option"/,
      'the selected result is covered by another control',
    )

    await box.fill('')
    await palette.getByRole('option', { name: /Launch plan number 10/ }).waitFor({ state: 'detached' })
    await options.first().waitFor()
    assert.equal(await options.first().getAttribute('aria-selected'), 'true')
    assert.equal(await palette.getByRole('listbox').evaluate((el) => el.scrollTop), 0)
  },
  { touch: true, contextOptions: { reducedMotion: 'reduce' } },
)
