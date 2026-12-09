import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

for (const locale of ['en', 'pt-BR']) {
  scenario(
    `board navigation and filters on a touch screen, ${locale}`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const space = spaces.find((x) => x.kind === 'private')
      const base = `/api/workspaces/1/spaces/${space.id}/boards`
      const { boards } = await api(context, 'GET', base)
      await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'Touch card', column: 'done' })
      await page.evaluate((lang) => localStorage.setItem('taskto.locale', lang), locale)
      await page.goto('/w/1/boards')
      const nav = page.locator('.ui-board-column-nav')
      const last = nav.getByRole('button').last()
      const size = await last.evaluate((el) => ({ width: el.offsetWidth, height: el.offsetHeight }))
      assert.ok(size.width >= 44 && size.height >= 44)
      await last.tap()
      await page.waitForFunction(() => {
        const el = document.querySelector('.ui-board-columns')
        return Math.abs(el.scrollLeft) > 100
      })
      await page.locator('.ui-board-mobile-filters button').tap()
      const archived = page.getByRole('menuitemcheckbox').last()
      assert.equal(await archived.getAttribute('aria-checked'), 'false')
      await archived.tap()
      await page.locator('.ui-board-mobile-filters button').tap()
      assert.equal(await page.getByRole('menuitemcheckbox').last().getAttribute('aria-checked'), 'true')
      await page.keyboard.press('Escape')
      assert.equal(
        await page.locator('.ui-board-mobile-filters button').evaluate((el) => el === document.activeElement),
        true,
      )
    },
    { viewport: { width: 390, height: 844 }, touch: true },
  )
}

scenario(
  'desktop board fits five columns and cards can still be dragged',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}/boards`
    const { boards } = await api(context, 'GET', base)
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'Drag card', column: 'backlog' })
    await page.goto('/w/1/boards')
    const columns = page.locator('.ui-board-columns')
    await page.getByRole('button', { name: /^Drag card/ }).waitFor()
    assert.ok(await columns.evaluate((el) => el.scrollWidth - el.clientWidth <= 1))
    await page
      .locator('.ui-board-card', { hasText: 'Drag card' })
      .dragTo(page.locator('[data-column="done"].ui-board-column'))
    await page
      .locator('[data-column="done"].ui-board-column')
      .getByRole('button', { name: /^Drag card/ })
      .waitFor()
  },
  { viewport: { width: 1440, height: 900 } },
)
