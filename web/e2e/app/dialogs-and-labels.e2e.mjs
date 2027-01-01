import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { api, scenario, setUp } from '../support.mjs'

const repo = join(dirname(fileURLToPath(import.meta.url)), '../../..')
const expenses = JSON.parse(readFileSync(join(repo, 'internal/apps/templates/expense-tracker.json'), 'utf8'))

const appNamed = (name) => ({ name, definition: expenses.definition })

const near = (a, b, what) => assert.ok(Math.abs(a - b) <= 1.5, `${what}: ${a} and ${b}`)

const views = [
  { touch: false, sizes: [1440, 768] },
  { touch: true, sizes: [390, 320] },
]

async function eachLook({ page }, sizes, check) {
  for (const colorScheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' })
    for (const width of sizes) {
      await page.setViewportSize({ width, height: 844 })
      await frames(page)
      await check(width, `${width}px, ${colorScheme}`)
    }
  }
}

const frames = (page) =>
  page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))))

async function scrolled(page, body, place) {
  await body.evaluate((el, end) => {
    const top = end ? el.scrollHeight - el.clientHeight : 0
    if (Math.abs(el.scrollTop - top) < 1) return
    return new Promise((done) => {
      el.addEventListener('scroll', () => done(), { once: true })
      el.scrollTo(0, top)
    })
  }, place === 'end')
  await frames(page)
}

const measure = (dialog) =>
  dialog.evaluate((el) => {
    const box = (node) => {
      const { left, right, top, bottom, width, height } = node.getBoundingClientRect()
      return { left, right, top, bottom, width, height }
    }
    const content = (node) => {
      const range = document.createRange()
      range.selectNodeContents(node)
      return box(range)
    }
    const foot = el.querySelector('.ui-dialog-actions')
    const body = el.querySelector('.ui-dialog-body')
    const hint = foot.querySelector('.ui-dialog-hint')
    const style = getComputedStyle(foot)
    const outer = box(foot)
    const ground = getComputedStyle(el).backgroundColor
    const line = (node, side) => {
      const colour = getComputedStyle(node)[`border${side}Color`]
      return colour !== 'rgba(0, 0, 0, 0)' && colour !== ground
    }
    const describer = foot.querySelector('.ui-button-primary, .ui-button-danger')?.getAttribute('aria-describedby')
    return {
      start: outer.left + Number.parseFloat(style.paddingLeft),
      end: outer.right - Number.parseFloat(style.paddingRight),
      buttons: [...foot.querySelectorAll('button, a')].map((node) => ({
        ...box(node),
        main: node.matches('.ui-button-primary, .ui-button-danger'),
      })),
      hint: hint?.textContent ? { ...content(hint), described: describer?.split(' ').includes(hint.id) } : null,
      title: content(el.querySelector('.ui-dialog-title')),
      close: box(el.querySelector('.ui-dialog-header .ui-icon-button svg path')),
      cutBelow: body.scrollHeight - body.scrollTop - body.clientHeight > 1,
      cutAbove: body.scrollTop > 1,
      lineBelow: line(foot, 'Top'),
      lineAbove: line(el.querySelector('.ui-dialog-header'), 'Bottom'),
      scrollers: [...el.querySelectorAll('*')].filter(
        (node) =>
          ['auto', 'scroll'].includes(getComputedStyle(node).overflowY) && node.scrollHeight > node.clientHeight + 1,
      ).length,
      triangles: [...el.querySelectorAll('summary')].filter((node) => getComputedStyle(node).display === 'list-item')
        .length,
    }
  })

function checkFoot(foot, width, look) {
  const last = foot.buttons.at(-1)
  near(last.right, foot.end, `${look}: the last action ends with the content`)
  assert.equal(last.main, true, `${look}: the main action is last`)
  assert.equal(foot.buttons.filter((button) => button.main).length, 1, `${look}: there is one main action`)
  for (const [i, button] of foot.buttons.entries()) {
    if (i === 0) continue
    const before = foot.buttons[i - 1]
    const follows = button.top >= before.bottom || button.left >= before.right
    assert.ok(follows, `${look}: the actions are in reading order`)
  }
  near(foot.title.left, foot.start, `${look}: the title starts with the content`)
  near(foot.close.right, foot.end, `${look}: the close mark ends with the content`)
  near((foot.close.top + foot.close.bottom) / 2, foot.title.top + 13, `${look}: the close mark is on the title’s line`)
  assert.equal(foot.lineBelow, foot.cutBelow, `${look}: a line above the actions only over cut off content`)
  assert.equal(foot.lineAbove, foot.cutAbove, `${look}: a line below the title only under cut off content`)
  assert.ok(foot.scrollers <= 1, `${look}: ${foot.scrollers} areas scroll`)
  assert.equal(foot.triangles, 0, `${look}: no browser triangle`)
  if (width > 640) return
  near(foot.buttons[0].left, foot.start, `${look}: the actions fill the line`)
  for (const button of foot.buttons) assert.ok(button.height >= 44, `${look}: an action is ${button.height} tall`)
}

function checkHint(foot, width, look) {
  assert.ok(foot.hint, `${look}: the reason is at the foot`)
  near(foot.hint.left, foot.start, `${look}: the reason starts with the content`)
  assert.equal(foot.hint.described, true, `${look}: the main action is described by the reason`)
  const [first] = foot.buttons
  if (width <= 640) {
    assert.ok(foot.hint.bottom <= first.top, `${look}: the reason is above the actions`)
    return
  }
  assert.ok(foot.hint.right <= first.left, `${look}: the reason is before the actions`)
  near(
    (foot.hint.top + foot.hint.bottom) / 2,
    (first.top + first.bottom) / 2,
    `${look}: the reason is on the actions’ centre line`,
  )
}

for (const { touch, sizes } of views) {
  const where = sizes.join(' and ')

  scenario(
    `a dialog’s reason, actions, title and lines keep their places at ${where}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.goto('/w/1/admin/integrations')
      await page.getByRole('button', { name: 'Connect a service' }).click()
      const dialog = page.getByRole('dialog', { name: 'Connect an outside service' })
      await dialog.waitFor()
      const body = dialog.locator('.ui-dialog-body')
      await eachLook(s, sizes, async (width, look) => {
        await scrolled(page, body, 'start')
        const top = await measure(dialog)
        checkFoot(top, width, look)
        checkHint(top, width, look)
        assert.equal(top.cutBelow, true, `${look}: the form is longer than the dialog`)
        await scrolled(page, body, 'end')
        const end = await measure(dialog)
        assert.equal(end.cutAbove && !end.cutBelow, true, `${look}: the form is at its end`)
        checkFoot(end, width, `${look}, at the end`)
      })
    },
    { touch },
  )

  scenario(
    `the actions of a publish, a rename and a confirm dialog follow one rule at ${where}`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const base = `/api/workspaces/1/spaces/${spaces.find((space) => space.kind === 'private').id}/apps`
      const live = await api(context, 'POST', base, appNamed('Live tracker'))
      await api(context, 'POST', `${base}/${live.id}/publish`, { version: live.version, acknowledge: [] })
      await api(context, 'POST', base, appNamed('Draft tracker'))
      await page.goto('/w/1/apps')
      for (const [app, item] of [
        ['Draft tracker', /^Publish/],
        ['Draft tracker', /^Rename/],
        ['Live tracker', /^Turn off for everyone/],
      ]) {
        await page.setViewportSize({ width: sizes[0], height: 844 })
        await page.getByRole('button', { name: `More actions for ${app}` }).click()
        await page.getByRole('menuitem', { name: item }).click()
        const dialog = page.locator('dialog[open]')
        await dialog.locator('.ui-dialog-actions button').first().waitFor()
        await eachLook(s, sizes, async (width, look) => checkFoot(await measure(dialog), width, `${item}, ${look}`))
        await page.keyboard.press('Escape')
        await dialog.waitFor({ state: 'detached' })
      }
    },
    { touch },
  )

  scenario(
    `the labels of the Apps list are in a column and say their state without colour at ${where}`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
      const base = `/api/workspaces/1/spaces/${spaces.find((space) => space.kind === 'private').id}/apps`
      const live = await api(context, 'POST', base, appNamed('Live tracker'))
      await api(context, 'POST', `${base}/${live.id}/publish`, { version: live.version, acknowledge: [] })
      await api(context, 'POST', base, appNamed('A tracker with a much longer name than the others'))
      await api(context, 'POST', base, appNamed('Draft'))
      await page.goto('/w/1/apps')
      await page.locator('.apps-group .ui-row .ui-badge').nth(2).waitFor()
      await eachLook(s, sizes, async (width, look) => {
        const rows = await page.locator('.apps-group .ui-row').evaluateAll((all) =>
          all.map((row) => {
            const box = (selector) => {
              const { left, right, top, bottom } = row.querySelector(selector).getBoundingClientRect()
              return { left, right, top, bottom }
            }
            const badge = row.querySelector('.ui-badge')
            return {
              label: box('.ui-badge'),
              title: box('.ui-row-title'),
              main: box('.ui-row-main'),
              action: box('.ui-row-actions > *'),
              text: badge.textContent,
              tone: badge.className,
              mark: (badge.querySelector('svg')?.getBoundingClientRect().width ?? 0) > 0,
              wide: document.documentElement.scrollWidth > window.innerWidth,
            }
          }),
        )
        assert.equal(rows.length, 3)
        for (const row of rows) {
          near(row.label.left, rows[0].label.left, `${look}: “${row.text}” is in the column`)
          assert.equal(row.mark, true, `${look}: “${row.text}” has a mark beside its words`)
          assert.equal(row.wide, false, `${look}: the page doesn’t scroll sideways`)
          const beside = row.label.bottom > row.action.top && row.label.top < row.action.bottom
          if (beside)
            assert.ok(row.action.left - row.label.right >= 12, `${look}: “${row.text}” has room from the button`)
          if (width > 640) continue
          assert.ok(row.label.top >= row.main.bottom, `${look}: “${row.text}” is under the name`)
          near(row.label.left, row.title.left, `${look}: “${row.text}” starts with the name`)
        }
        const drafts = rows.filter((row) => row.text === 'Draft')
        assert.equal(drafts.length, 2)
        for (const draft of drafts) assert.match(draft.tone, /ui-badge-neutral/, `${look}: a draft is not a warning`)
      })
    },
    { touch },
  )
}
