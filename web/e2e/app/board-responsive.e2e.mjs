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
      const names = {
        archived: /^(Archived cards|Cartões arquivados)$/,
        back: /^(Back to the board|Voltar ao quadro)$/,
      }
      const menu = page.locator('[data-archived-toggle]')
      await menu.tap()
      await page.getByRole('menuitem', { name: names.archived }).tap()
      const back = page.getByRole('button', { name: names.back })
      await back.waitFor()
      assert.equal(await page.locator('.ui-board-column-nav').count(), 0)
      await menu.tap()
      await page.keyboard.press('Escape')
      assert.equal(await menu.evaluate((el) => el === document.activeElement), true)
      await back.tap()
      await page.locator('.ui-board-column-nav').waitFor()
      assert.equal(await menu.evaluate((el) => el === document.activeElement), true)
    },
    { viewport: { width: 390, height: 844 }, touch: true },
  )
}

scenario(
  'a sparse desktop board puts its actions by the title and lets cards drop near the bottom of its lanes',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const base = `/api/workspaces/1/spaces/${space.id}/boards`
    const { boards } = await api(context, 'GET', base)
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'Drag card', column: 'backlog' })
    await page.goto('/w/1/boards')
    const columns = page.getByRole('region', { name: 'Board columns' })
    const done = columns.getByRole('region', { name: 'Done' })
    await page.getByRole('button', { name: /^Drag card/ }).waitFor()
    assert.ok(await columns.evaluate((el) => el.scrollWidth - el.clientWidth <= 1))
    const title = await page.getByRole('heading', { name: 'Personal', exact: true }).boundingBox()
    const add = await page.getByRole('button', { name: 'Add a card', exact: true }).boundingBox()
    assert.ok(add.x >= title.x + title.width && add.x - title.x - title.width <= 32)
    assert.ok(add.y < title.y + title.height && title.y < add.y + add.height)
    const lane = await done.boundingBox()
    assert.ok(lane.height > 500 && lane.y + lane.height > 840)
    await page.locator('.ui-board-card', { hasText: 'Drag card' }).dragTo(done, {
      targetPosition: { x: lane.width / 2, y: lane.height - 24 },
    })
    await done.getByRole('button', { name: /^Drag card/ }).waitFor()
  },
  { viewport: { width: 1440, height: 900 } },
)
