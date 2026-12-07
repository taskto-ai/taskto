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
      toward: mask.match(/to (left|right)/)?.[1] ?? null,
    }
  })
}

async function settled(page, expected) {
  await page.waitForFunction(
    (more) => document.querySelector('.ui-board-columns')?.getAttribute('data-more') === more,
    expected,
  )
}

for (const [scheme, dir] of [
  ['light', 'ltr'],
  ['dark', 'ltr'],
  ['light', 'rtl'],
  ['dark', 'rtl'],
]) {
  scenario(
    `a board wider than its pane at 1024px shows a fade at the edge that scrolls, ${scheme}, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.emulateMedia({ colorScheme: scheme })
      await page.setViewportSize({ width: 1024, height: 768 })
      await seed(s)
      await page.evaluate((d) => {
        document.documentElement.lang = d === 'rtl' ? 'ar' : 'en'
        document.documentElement.dir = d
      }, dir)
      const forward = dir === 'ltr' ? 'right' : 'left'
      const back = dir === 'ltr' ? 'left' : 'right'
      const columns = page.locator('.ui-board-columns')

      await settled(page, 'end')
      const start = await measure(page)
      assert.ok(start.room > 1, `the board is ${start.room}px wider than its pane`)
      assert.equal(start.toward, forward, `the fade at the start of the board runs to the ${forward}: ${start.mask}`)

      await columns.evaluate((el) => {
        el.scrollLeft = (el.scrollWidth - el.clientWidth) * (getComputedStyle(el).direction === 'rtl' ? -0.5 : 0.5)
      })
      await settled(page, 'both')
      const middle = await measure(page)
      assert.notEqual(middle.mask, 'none', 'both edges fade in the middle of the board')

      await columns.evaluate((el) => {
        el.scrollLeft = (el.scrollWidth - el.clientWidth) * (getComputedStyle(el).direction === 'rtl' ? -1 : 1)
      })
      await settled(page, 'start')
      const end = await measure(page)
      assert.equal(end.toward, back, `the fade at the end of the board runs to the ${back}: ${end.mask}`)
    },
    { viewport: { width: 1024, height: 768 } },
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
