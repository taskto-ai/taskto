import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const routines = '/w/1/conversations/routines'
const inbox = '/w/1/notifications'
const longTitle = 'QuarterlyOperationsReview'.repeat(6)

scenario(
  'routines switch to one column in a narrow desk pane and keep the discard confirmation reachable',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'POST', '/api/workspaces/1/routines', {
      title: longTitle,
      prompt: 'Summarize changes in the workspace.',
      calendar: { days: ['mon'], at: '08:00', time_zone: 'UTC' },
      model: { provider: '', model_id: '' },
      notify: 'agent',
    })
    const desk = '/api/workspaces/1/desks/main'
    const { version } = await api(context, 'GET', desk)
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'left',
        root: {
          split: 'row',
          sizes: [0.35, 0.65],
          children: [
            { group: 'left', active: 'routines', tabs: [{ id: 'routines', path: routines }] },
            { group: 'right', active: 'inbox', tabs: [{ id: 'inbox', path: inbox }] },
          ],
        },
      },
    })
    await page.goto(routines)
    const list = page.getByRole('region', { name: 'Your routines' })
    const row = list.getByRole('link', { name: longTitle })
    await row.press('Enter')
    await page.getByRole('heading', { name: longTitle }).waitFor()
    assert.equal(await list.isVisible(), false)
    const back = page.locator('.ui-routines-pane').getByRole('link', { name: 'Routines' })
    assert.equal(await back.isVisible(), true)
    assert.ok(await back.evaluate((el) => el === document.activeElement))
    await page.getByRole('button', { name: 'Edit routine' }).press('Enter')
    await page.getByLabel('What should the agent do?').fill('Summarize changes since Monday.')
    await back.press('Enter')
    const dialog = page.getByRole('alertdialog', { name: 'Discard your changes' })
    const keep = dialog.getByRole('button', { name: 'Keep editing' })
    await keep.waitFor()
    // The opening animation scales the dialog, including its touch targets.
    await dialog.evaluate((el) => Promise.all(el.getAnimations().map((animation) => animation.finished)))
    assert.ok(await keep.evaluate((el) => el === document.activeElement && el.getBoundingClientRect().height >= 44))
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'hidden' })
    assert.ok(await back.evaluate((el) => el === document.activeElement))
    assert.equal(await page.getByLabel('What should the agent do?').inputValue(), 'Summarize changes since Monday.')
  },
  { viewport: { width: 1280, height: 720 }, touch: true },
)

scenario(
  'the unread mark stays with its notification at 320px with enlarged text in RTL',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    await page.route('**/api/workspaces/1/notifications?*', (route) =>
      route.fulfill({
        json: {
          notifications: [
            {
              id: 1,
              workspace_id: 1,
              kind: 'routine_failed',
              params: { title: longTitle, note: 'Confira o histórico para ver o que aconteceu.' },
              target: { section: 'conversations', item: 'routines:1' },
              read: false,
              created_at: new Date().toISOString(),
            },
          ],
          more: false,
          unread: 1,
        },
      }),
    )
    await page.goto(inbox)
    const row = page.getByRole('listitem').filter({ hasText: longTitle })
    await row.waitFor()
    await page.evaluate(() => {
      document.documentElement.dir = 'rtl'
      document.documentElement.style.fontSize = '24px'
    })
    assert.ok(
      await row.evaluate((el) => {
        const row = el.getBoundingClientRect()
        const dot = el.querySelector('[data-unread]').getBoundingClientRect()
        const title = el.querySelector('a').getBoundingClientRect()
        return (
          row.left >= 0 &&
          row.right <= innerWidth &&
          dot.left >= title.right &&
          dot.top >= title.top &&
          dot.bottom <= title.top + 20
        )
      }),
      'the marker should stay on the inline-start side of the first text line',
    )
    await page.setViewportSize({ width: 3440, height: 1440 })
    const wideRow = page.locator('.desk-pane[data-pane]').locator(row)
    await wideRow.waitFor()
    const wide = await wideRow.boundingBox()
    assert.ok(wide.width <= 1040, 'the row keeps the list’s reading measure on an ultrawide')
  },
  { viewport: { width: 320, height: 568 }, touch: true, contextOptions: { colorScheme: 'dark' } },
)

scenario(
  'the mobile update notice keeps a quiet reload action and gives space back when the software keyboard opens',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.route('**/api/**', async (route) => {
      const response = await route.fetch()
      await route.fulfill({
        response,
        headers: { ...response.headers(), 'x-taskto-version': 'next-test-release' },
      })
    })
    await page.getByRole('button', { name: 'Open the menu' }).tap()
    await page.getByRole('link', { name: 'Notifications', exact: true }).tap()
    const warning = page.getByText(/changes you haven’t saved will be lost/)
    await warning.waitFor()
    // Translating the banner can give a 44px button a fractional bounding height mid-animation.
    await page.locator('.ui-update').evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)))
    const later = page.getByRole('button', { name: 'Later' })
    const reload = page.getByRole('button', { name: 'Reload to update' })
    for (const button of [later, reload]) {
      const box = await button.boundingBox()
      assert.ok(box.height >= 44 && box.x >= 0 && box.x + box.width <= 320, JSON.stringify(box))
    }
    assert.match(await reload.getAttribute('class'), /\bui-button-secondary\b/)
    await page.evaluate(() => {
      document.documentElement.dataset.keyboard = 'open'
      document.documentElement.style.setProperty('--tt-viewport-h', '280px')
      document.documentElement.style.setProperty('--tt-viewport-top', '0px')
    })
    await warning.waitFor({ state: 'hidden' })
    await page.evaluate(() => {
      delete document.documentElement.dataset.keyboard
    })
    await later.tap()
    await reload.waitFor({ state: 'detached' })
  },
  { viewport: { width: 320, height: 568 }, touch: true },
)
