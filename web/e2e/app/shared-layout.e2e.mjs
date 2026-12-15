import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

scenario(
  'Inbox, templates and the builder align actions with titles independently of breadcrumbs and help',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((item) => item.kind === 'private')
    for (const rtl of [false, true]) {
      if (rtl) {
        await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
        await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
      }
      const edges = []
      for (const path of ['notifications', `apps/templates-in-${space.id}`, 'apps/build']) {
        await page.goto(`/w/1/${path}`)
        const header = page.locator('.ui-page-header:visible')
        await header.locator('.ui-page-header-actions > .ui-button').first().waitFor()
        await page.evaluate(async (rtl) => {
          if (rtl) document.documentElement.dir = 'rtl'
          await document.fonts.ready
        }, rtl)
        for (const width of [null, 320]) {
          const m = await header.evaluate((el, width) => {
            const panel = el.closest('.desk-panel')
            if (width) panel.style.inlineSize = `${width}px`
            const rect = (selector) => el.querySelector(selector).getBoundingClientRect()
            const title = rect('h1')
            const action = rect('.ui-page-header-actions')
            const help = rect('.ui-page-header-help')
            const inner = el.closest('.ui-page-inner').getBoundingClientRect()
            const rtl = getComputedStyle(el).direction === 'rtl'
            return {
              start: rtl ? inner.right : inner.left,
              titleStart: rtl ? title.right : title.left,
              actionEnd: rtl ? action.left : action.right,
              end: rtl ? inner.left : inner.right,
              offset: action.top + action.height / 2 - title.top - title.height / 2,
              actionHeight: action.height,
              helpAfter: help.top >= Math.max(title.bottom, action.bottom),
              wrapped: action.top >= title.bottom,
              paneWidth: panel.clientWidth,
              overflow: el.scrollWidth - el.clientWidth,
            }
          }, width)
          const detail = `${path} at ${m.paneWidth}px ${JSON.stringify(m)}`
          assert.ok(Math.abs(m.start - m.titleStart) < 1, detail)
          assert.ok(m.actionHeight >= 44 && m.overflow <= 1 && m.helpAfter, detail)
          if (width) {
            assert.equal(m.paneWidth, width)
            assert.ok(m.wrapped, detail)
          } else {
            assert.ok(Math.abs(m.offset) < 1 && Math.abs(m.end - m.actionEnd) < 1, detail)
            if (path !== 'apps/build') edges.push(m.start)
          }
        }
      }
      assert.ok(Math.abs(edges[0] - edges[1]) < 1, `collection starts at ${edges.join(', ')}`)
    }
  },
  { viewport: { width: 1920, height: 925 }, touch: true },
)
