import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const WIDTHS = [390, 700, 800, 1440]
const ROOT_FONTS = [16, 20]
const PHONE_CHAT = 768
const PHONE_BOARD = 640

async function withRootFont(page, px) {
  await page.evaluate((size) => document.documentElement.style.setProperty('font-size', `${size}px`), px)
}

for (const width of WIDTHS) {
  for (const root of ROOT_FONTS) {
    scenario(
      `an open conversation at ${width}px with a ${root}px root font keeps the shell's phone breakpoint`,
      async (s) => {
        const { page } = s
        await setUp(s)
        await page.setViewportSize({ width, height: 900 })
        await page.goto('/w/1/conversations/1')
        await page.locator('.ui-chat-layout[data-open="conversation"]').waitFor()
        await withRootFont(page, root)
        await page.waitForTimeout(200)
        const { listShown, columns } = await page.evaluate(() => {
          const layout = document.querySelector('.ui-chat-layout')
          const list = layout.querySelector('.ui-chat-list')
          return {
            listShown: getComputedStyle(list).display !== 'none',
            columns: getComputedStyle(layout).gridTemplateColumns.split(' ').length,
          }
        })
        const phone = width <= PHONE_CHAT
        assert.equal(listShown, !phone, `the list is ${listShown ? 'shown' : 'hidden'} at ${width}px`)
        assert.equal(columns, phone ? 1 : 2, `${columns} columns at ${width}px`)
      },
    )

    scenario(`the board at ${width}px with a ${root}px root font keeps its pixel threshold`, async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 900 })
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const space = spaces.find((x) => x.kind === 'private')
      const base = `/api/workspaces/1/spaces/${space.id}/boards`
      const { boards } = await api(context, 'GET', base)
      await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'A card', column: 'todo' })
      await page.goto('/w/1/boards')
      await page.getByRole('button', { name: /^A card/ }).waitFor()
      await withRootFont(page, root)
      await page.waitForTimeout(200)
      const { snap, widths } = await page.evaluate(() => {
        const columns = document.querySelector('.ui-board-columns')
        return {
          snap: getComputedStyle(columns).scrollSnapType,
          widths: [...columns.querySelectorAll('.ui-board-column')].map((c) =>
            Math.round(c.getBoundingClientRect().width),
          ),
        }
      })
      const phone = width <= PHONE_BOARD
      assert.equal(snap !== 'none', phone, `scroll snap "${snap}" at ${width}px`)
      const main = await page.getByRole('main').evaluate((el) => el.getBoundingClientRect().width)
      if (phone) assert.ok(widths[0] > main * 0.7, `a column ${widths[0]}px of ${main}px on a phone`)
      else assert.ok(widths[0] < main * 0.7, `a column ${widths[0]}px of ${main}px beside the others`)
    })
  }
}

for (const { path, maxWidth, ready = 'p' } of [
  { path: '/w/1/settings/members', maxWidth: 1040 },
  { path: '/confirm-notification-email', maxWidth: 760, ready: '.ui-notice' },
  { path: '/w/1/apps/build', maxWidth: 760, ready: 'textarea' },
  { path: '/w/1/apps/templates', maxWidth: 1040 },
  { path: '/w/1/apps', maxWidth: 1040 },
  { path: '/w/1/home', maxWidth: 1040, ready: '.ui-checklist' },
]) {
  scenario(
    `at 3440px ${path} ${maxWidth ? `centers ${maxWidth}px` : 'fills the width'} and keeps the reading measure`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width: 3440, height: 1200 })
      await page.goto(path)
      const inner = page.locator('.ui-page-inner:visible')
      await inner.getByRole('heading', { level: 1 }).waitFor()
      await inner.locator(ready).first().waitFor()
      const m = await inner.evaluate((inner) => {
        const outer = inner.parentElement
        const style = getComputedStyle(outer)
        const box = outer.getBoundingClientRect()
        const sides = style.scrollbarGutter.includes('both-edges') ? 2 : Infinity
        const gutter = (outer.offsetWidth - outer.clientWidth) / sides
        const content = outer.clientWidth - parseFloat(style.paddingInlineStart) - parseFloat(style.paddingInlineEnd)
        const widest = (selector) =>
          Math.max(0, ...[...inner.querySelectorAll(selector)].map((el) => el.getBoundingClientRect().width))
        return {
          content,
          inner: inner.getBoundingClientRect().width,
          start: inner.getBoundingClientRect().left - box.left - gutter - parseFloat(style.paddingInlineStart),
          header: inner.querySelector('.ui-page-header').getBoundingClientRect().width,
          paragraph: widest('p'),
          field: widest('.ui-field'),
        }
      })
      assert.ok(m.content > 2500, `the page is ${m.content}px`)
      const expectedWidth = maxWidth ?? m.content
      assert.ok(
        Math.abs(m.inner - expectedWidth) < 1.5,
        `the page's content is ${m.inner}px, expected ${expectedWidth}px`,
      )
      const expectedStart = (m.content - expectedWidth) / 2
      assert.ok(Math.abs(m.start - expectedStart) < 1.5, `content starts at ${m.start}px, expected ${expectedStart}px`)
      assert.ok(m.header <= m.inner + 1, `the header is ${m.header}px in ${m.inner}px`)
      assert.ok(m.paragraph <= 760.5, `a paragraph is ${m.paragraph}px`)
      assert.ok(m.field <= 760.5, `a field is ${m.field}px`)
    },
  )
}

scenario('the builder form keeps phone gutters in a narrow pane on a wide desk', async (s) => {
  const { page } = s
  await setUp(s)
  await page.setViewportSize({ width: 3440, height: 1440 })
  await page.goto('/w/1/apps/build')
  const form = page.locator('.ui-page[data-layout="form"]:visible')
  await form.locator('textarea').waitFor()
  const gutters = await form.evaluate((el) => {
    el.closest('.desk-panel').style.inlineSize = '320px'
    const style = getComputedStyle(el)
    return [el.clientWidth, style.paddingInlineStart, style.paddingInlineEnd]
  })
  assert.deepEqual(gutters, [320, '16px', '16px'])
})
