import assert from 'node:assert/strict'
import { api, scenario, setUp, splitFromMenu } from '../support.mjs'

const viewports = [
  [320, 568],
  [390, 844],
  [844, 390],
  [820, 1180],
  [1280, 720],
  [1440, 900],
  [1920, 1080],
  [2560, 1080],
  [3440, 1440],
]

async function fitsInside(control) {
  const { width, height, left, right, start, end } = await control.evaluate((link) => {
    const { width, height, left, right } = link.getBoundingClientRect()
    const { left: start, right: end } = link.closest('section').getBoundingClientRect()
    return { width, height, left, right, start, end }
  })
  assert.ok(left >= start - 1 && right <= end + 1)
  assert.ok(height >= 44 && width >= 44)
}

scenario(
  'a named space keeps its app destination from the index through templates and custom creation',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const spaces = '/api/workspaces/1/spaces'
    const name = 'Equipment readiness and maintenance across the regional operations team'
    const team = await api(context, 'POST', spaces, { name })
    const { spaces: all } = await api(context, 'GET', spaces)
    const personal = all.find((space) => space.kind === 'private')
    const base = `${spaces}/${team.id}`
    await page.goto('/w/1/apps')

    const region = page.getByRole('region', { name, exact: true })
    const add = region.getByRole('link', { name: `Add app in ${name}` })
    await add.waitFor()
    for (const [width, height] of viewports) {
      await page.setViewportSize({ width, height })
      await page.goto('/w/1/apps')
      await fitsInside(add)
    }
    await page.setViewportSize({ width: 1280, height: 720 })
    await splitFromMenu(page)
    await page.waitForFunction(() => document.querySelectorAll('.desk-pane').length === 2)
    await fitsInside(add)

    await add.click()
    await page.getByRole('link', { name: 'Build an app' }).click()
    const what = page.getByRole('textbox', { name: 'What should the app do?' })
    await what.fill('Track equipment checks')
    await page.getByRole('link', { name: 'Start from a template' }).click()
    await page.getByRole('link', { name: 'Build an app' }).click()
    assert.equal(await what.inputValue(), 'Track equipment checks')
    await page.getByRole('link', { name: 'Start from a template' }).click()
    await page.getByRole('button', { name: 'Use this template: Expense tracker', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'Use this template: Expense tracker' })
    await dialog.getByText(name, { exact: true }).waitFor()
    await dialog.getByRole('button', { name: 'Create draft in this space' }).click()
    await page.waitForURL(`**/installed-${team.id}-*`)

    const { apps } = await api(context, 'GET', `${base}/apps`)
    assert.equal(apps.length, 1)
    assert.equal(apps[0].icon, '🧾')
    assert.equal(apps[0].live, null)
    assert.deepEqual((await api(context, 'GET', `${spaces}/${personal.id}/apps`)).apps, [])

    await page.goto(`/w/1/apps/templates-in-${team.id}`)
    await page.getByRole('button', { name: 'Use this template: Daily report', exact: true }).click()
    await api(context, 'PATCH', base, { archived: true })
    await page.getByRole('button', { name: 'Create draft in this space' }).click()
    await page
      .getByRole('dialog')
      .getByText(/no longer have write access/)
      .waitFor()
    await page.goto('/w/1/apps')
    await region.waitFor()
    assert.equal(await add.count(), 0)
  },
  { touch: true },
)

scenario(
  'the compact rail distinguishes matching app icons and keeps the chosen art in the expanded sidebar',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const { id: space } = spaces.find((s) => s.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space}`
    const home = '/api/workspaces/1/home/items'
    let remindersId
    for (const template of ['expense-tracker', 'reminders']) {
      const draft = await api(context, 'POST', `${base}/app-templates/${template}/install`, {})
      const app = await api(context, 'PATCH', `${base}/apps/${draft.id}`, { version: draft.version, icon: '⭐' })
      await api(context, 'POST', `${base}/apps/${app.id}/publish`, { version: app.version, acknowledge: [] })
      await api(context, 'POST', home, { kind: 'pin', space_id: space, app_id: app.id })
      if (template === 'reminders') remindersId = app.id
      if (template === 'expense-tracker') {
        await api(context, 'POST', home, { kind: 'widget', space_id: space, app_id: app.id, widget: 'spending' })
      }
    }
    await page.goto('/w/1/home')
    await page.getByRole('article', { name: 'Expenses', exact: true }).getByText('⭐').waitFor()
    const homePins = page.getByRole('region', { name: 'Your apps' })
    assert.equal(await homePins.count(), 0)
    const { widgets } = await api(context, 'GET', '/api/workspaces/1/home')
    await api(context, 'DELETE', `${home}/${widgets[0].id}`)
    await page.reload()
    for (const name of ['Expenses', 'Reminders']) {
      const row = homePins.getByRole('listitem').filter({ has: page.getByRole('link', { name }) })
      await row.getByText('⭐').waitFor()
    }
    await homePins.getByRole('link', { name: /Reminders/ }).click()
    await page.waitForURL(`**/apps/${space}-${remindersId}`)

    await page.goto('/w/1/apps')
    const pins = page.locator('.ui-shell-pin-list')
    const expenses = pins.getByRole('link', { name: 'Expenses' })
    const reminders = pins.getByRole('link', { name: 'Reminders' })
    const expanded = pins.locator('.ui-shell-pin-art:visible')
    await expenses.waitFor()
    assert.deepEqual(await expanded.allTextContents(), ['⭐', '⭐'])

    await page.setViewportSize({ width: 820, height: 1180 })
    const marks = pins.locator('.ui-shell-pin-mark:visible')
    await marks.last().waitFor()
    assert.equal(await expanded.count(), 0)
    assert.equal(new Set(await marks.allTextContents()).size, 2)
    await page.evaluate(() => document.fonts.ready)
    for (const mark of await marks.all()) {
      const offset = await mark.evaluate((el) => {
        const range = document.createRange()
        range.selectNodeContents(el)
        const text = range.getBoundingClientRect()
        const box = el.getBoundingClientRect()
        return text.x + text.width / 2 - (box.x + box.width / 2)
      })
      assert.ok(Math.abs(offset) <= 1, 'the compact pin label is centered')
    }
    await reminders.focus()
    await page.keyboard.press('Enter')
    await page.waitForURL(`**/apps/${space}-${remindersId}`)
  },
)
