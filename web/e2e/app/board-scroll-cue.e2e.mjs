import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const COLUMNS = ['backlog', 'todo', 'doing', 'review', 'done']

async function seed({ page, context }) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/boards`
  const { boards } = await api(context, 'GET', base)
  for (const column of COLUMNS)
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: `In ${column}`, column })
  await page.goto('/w/1/boards')
  await page.getByRole('button', { name: /^In done/ }).waitFor()
}

function measure(page) {
  return page.locator('.ui-board-columns').evaluate((el) => {
    const style = getComputedStyle(el)
    const mask = style.maskImage || style.webkitMaskImage
    return {
      room: el.scrollWidth - el.clientWidth,
      more: el.getAttribute('data-more'),
      mask,
    }
  })
}

async function settled(page, expected) {
  await page.waitForFunction(
    (more) => document.querySelector('.ui-board-columns')?.getAttribute('data-more') === more,
    expected,
  )
}

scenario(
  'a board that fits its pane has no fade, and a pane that grows or shrinks adds or drops it',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 1920, height: 900 })
    await seed(s)
    const wide = await measure(page)
    assert.ok(wide.room <= 1, `the board fits at 1920px (${wide.room}px over)`)
    assert.equal(wide.more, null)
    assert.equal(wide.mask, 'none')

    await page.setViewportSize({ width: 1024, height: 768 })
    await settled(page, 'end')
    assert.notEqual((await measure(page)).mask, 'none')

    await page.setViewportSize({ width: 1920, height: 900 })
    await page.waitForFunction(() => !document.querySelector('.ui-board-columns')?.hasAttribute('data-more'))
    assert.equal((await measure(page)).mask, 'none')
  },
  { viewport: { width: 1920, height: 900 } },
)
