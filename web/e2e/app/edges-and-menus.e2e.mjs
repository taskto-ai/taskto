import assert from 'node:assert/strict'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

const near = (a, b, what) => assert.ok(Math.abs(a - b) <= 1, `${what}: ${a} and ${b}`)

const textEdges = (locator) =>
  locator.evaluate((el) => {
    const range = document.createRange()
    range.selectNodeContents(el)
    const { left, right } = range.getBoundingClientRect()
    return { left, right }
  })

async function privateSpace(context) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  return spaces.find((space) => space.kind === 'private')
}

scenario('a document’s menu: the labels share one edge, and Delete is last, after a line', async (s) => {
  const { page, context } = s
  await setUp(s)
  const space = await privateSpace(context)
  await api(context, 'PUT', `/api/workspaces/1/spaces/${space.id}/docs/plan.md`, { content: '# Plan' })
  await page.goto('/w/1/knowledge')
  await page.getByRole('button', { name: 'Actions for plan.md' }).click()
  const menu = page.getByRole('menu')
  await menu.getByRole('menuitem', { name: 'Delete' }).waitFor()
  const { edges, last, before } = await menu.evaluate((el) => ({
    edges: [...el.querySelectorAll('.ui-menu-item-label')].map((label) =>
      Math.round(label.getBoundingClientRect().left),
    ),
    last: el.lastElementChild.textContent,
    before: el.lastElementChild.previousElementSibling.tagName,
  }))
  assert.equal(new Set(edges).size, 1, `the labels start at ${edges}`)
  assert.equal(last, 'Delete')
  assert.equal(before, 'HR')
  await page.keyboard.press('End')
  assert.equal(await page.evaluate(() => document.activeElement.textContent), 'Delete')
})

scenario('a menu with an icon on some items starts every label at the same place', async (s) => {
  const { page } = s
  await setUp(s)
  await page.goto('/w/1/home')
  await page.getByRole('button', { name: /^Account: / }).click()
  const menu = page.getByRole('menu')
  await menu.waitFor()
  const { edges, bare } = await menu.evaluate((el) => {
    const labels = [...el.querySelectorAll('.ui-menu-item-label')]
    return {
      edges: labels.map((label) => Math.round(label.getBoundingClientRect().left)),
      bare: labels.filter((label) => label === label.parentElement.firstElementChild).length,
    }
  })
  assert.ok(bare > 0 && bare < edges.length, `${bare} of ${edges.length} items have no icon`)
  assert.equal(new Set(edges).size, 1, `the labels start at ${edges}`)
})

for (const dir of ['ltr', 'rtl']) {
  scenario(`text buttons meet the page’s edges, ${dir}`, async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 1440, height: 900 })
    const [start, end] = dir === 'rtl' ? ['right', 'left'] : ['left', 'right']
    const turn = () => page.evaluate((value) => document.documentElement.setAttribute('dir', value), dir)

    await page.goto('/w/1/notifications')
    const settings = page.getByRole('link', { name: 'Notification settings' })
    await settings.waitFor()
    await turn()
    const header = await page.locator('.ui-page-header').evaluate((el) => {
      const { left, right } = el.getBoundingClientRect()
      return { left, right }
    })
    near(
      (await textEdges(settings.locator('.ui-button-label')))[end],
      header[end],
      'the last action ends with the page',
    )

    await page.goto('/w/1/conversations/routines')
    const back = page.locator('.ui-page-header-path .ui-button')
    await back.waitFor()
    await turn()
    const title = await page.locator('.ui-page-header').evaluate((el) => {
      const { left, right } = el.getBoundingClientRect()
      return { left, right }
    })
    const arrow = await back.locator('svg path').evaluate((el) => {
      const { left, right } = el.getBoundingClientRect()
      return { left, right }
    })
    near(arrow[start], title[start], 'the back arrow starts with the title')
  })
}

scenario(
  'text buttons on an edge keep their touch size and stay inside a phone’s window',
  async (s) => {
    const { page } = s
    await setUp(s)
    for (const path of ['/w/1/home', '/w/1/notifications', '/w/1/conversations/routines']) {
      await page.goto(path)
      await page.locator('[data-edge]').first().waitFor()
      assert.deepEqual(await smallTargets(page, '[data-edge]'), [], path)
      const out = await page.locator('[data-edge]').evaluateAll(
        (els) =>
          els.filter((el) => {
            const box = el.getBoundingClientRect()
            return box.width > 0 && (box.left < 0 || box.right > window.innerWidth)
          }).length,
      )
      assert.equal(out, 0, `${path} keeps its buttons in the window`)
    }
  },
  { viewport: { width: 390, height: 844 }, touch: true },
)

const spilling = (page) =>
  page.locator('[data-edge]:visible').evaluateAll((buttons) => {
    const spills = new Set()
    for (const button of buttons) {
      for (let el = button.parentElement; el; el = el.parentElement) {
        if (el.clientWidth > 0 && el.scrollWidth - el.clientWidth > 1)
          spills.add(`${button.textContent} in ${el.tagName}.${el.className}: ${el.scrollWidth - el.clientWidth}px`)
      }
    }
    return [...spills]
  })

for (const [name, viewport] of Object.entries({
  desktop: { width: 1440, height: 900 },
  phone: { width: 390, height: 844 },
})) {
  scenario(
    `no text button on an edge makes what holds it wider, on a ${name}, in both directions`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const space = await privateSpace(context)
      const inSpace = `/api/workspaces/1/spaces/${space.id}`
      const { boards } = await api(context, 'GET', `${inSpace}/boards`)
      const [board] = boards
      const card = await api(context, 'POST', `${inSpace}/boards/${board.id}/cards`, {
        title: 'Plan the week',
        body: 'Monday first.',
        column: 'todo',
      })
      for (const path of [
        'home',
        'notifications',
        'conversations/routines',
        'apps',
        `apps/templates-in-${space.id}`,
        `boards/${space.id}:${board.id}:${card.id}`,
      ]) {
        await page.goto(`/w/1/${path}`)
        await page.locator('[data-edge]:visible').first().waitFor()
        for (const dir of ['ltr', 'rtl']) {
          await page.evaluate(async (value) => {
            document.documentElement.setAttribute('dir', value)
            const moving = document.getAnimations().filter((each) => each instanceof CSSTransition)
            await Promise.allSettled(moving.map((each) => each.finished))
          }, dir)
          assert.deepEqual(await spilling(page), [], `${path}, ${dir}`)
        }
      }
    },
    { viewport, touch: name === 'phone' },
  )
}
