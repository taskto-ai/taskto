import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const TARGET = 44

async function noSideScroll(page, what) {
  const [scroll, client] = await page.evaluate(() => [
    document.documentElement.scrollWidth,
    document.documentElement.clientWidth,
  ])
  assert.ok(scroll <= client, `${what}: the page scrolls sideways (${scroll} > ${client})`)
}

for (const [label, viewport, contextOptions] of [
  ['wide', { width: 1280, height: 900 }, {}],
  ['a tablet', { width: 820, height: 1100 }, {}],
  ['a phone', { width: 390, height: 844 }, { hasTouch: true, colorScheme: 'dark' }],
]) {
  const phone = label === 'a phone'
  scenario(
    `routines: make, edit, pause, resume and delete one, with the list and the form inside the width (${label})`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize(viewport)
      await page.goto('/w/1/conversations')

      await page.getByRole('button', { name: 'Routines' }).click()
      await page.getByRole('heading', { name: 'Routines', level: 1 }).waitFor()
      await page.getByText('No routines yet').waitFor()
      await noSideScroll(page, 'the empty list')

      await page.getByRole('link', { name: 'New routine' }).first().click()
      await page.getByRole('heading', { name: 'New routine', level: 2 }).waitFor()
      await page.getByLabel('Name').fill('Morning summary of every board I follow, in a single message')
      await page.getByLabel('What should the agent do?').fill('Summarize what changed on my boards since yesterday.')
      await page.getByRole('button', { name: 'Saturdays' }).click()
      assert.equal(await page.getByRole('button', { name: 'Saturdays' }).getAttribute('aria-pressed'), 'true')
      await page.getByRole('radio', { name: 'Always' }).check({ force: true })
      await noSideScroll(page, 'the new routine form')

      const model = page.getByLabel('Model')
      const offered = await model.locator('option').allTextContents()
      assert.ok(
        offered.every((o) => !/Claude Code|Codex|Grok/.test(o)),
        `a command-line model is offered: ${offered.join(', ')}`,
      )

      if (phone) {
        const boxes = await page
          .locator('.ui-routine-form')
          .locator('input:not([type=radio]), textarea, select, button[type=submit]')
          .evaluateAll((els) =>
            els.map((el) => ({ label: el.getAttribute('aria-label') || el.id, h: el.getBoundingClientRect().height })),
          )
        for (const b of boxes) assert.ok(b.h >= TARGET - 1, `${b.label}: ${b.h}px high`)
      }

      await page.getByRole('button', { name: 'Create routine' }).click()
      await page.getByRole('heading', { name: /Morning summary/, level: 2 }).waitFor()

      const made = await api(context, 'GET', '/api/workspaces/1/routines')
      assert.equal(made.routines.length, 1)
      assert.deepEqual(made.routines[0].calendar.days, ['mon', 'tue', 'wed', 'thu', 'fri', 'sat'])
      assert.equal(made.routines[0].notify, 'always')
      assert.equal(made.routines[0].last_run, null)
      await noSideScroll(page, 'the routine')

      await page.getByRole('button', { name: 'Pause' }).click()
      await page.getByRole('button', { name: 'Resume' }).waitFor()
      assert.notEqual((await api(context, 'GET', '/api/workspaces/1/routines')).routines[0].paused_at, null)
      await page.getByRole('button', { name: 'Resume' }).click()
      await page.getByRole('button', { name: 'Pause' }).waitFor()
      assert.equal((await api(context, 'GET', '/api/workspaces/1/routines')).routines[0].paused_at, null)

      await page.getByLabel('Name').fill('Weekly digest')
      await page.getByRole('button', { name: 'Save changes' }).click()
      await page.getByRole('heading', { name: 'Weekly digest', level: 2 }).waitFor()
      assert.equal((await api(context, 'GET', '/api/workspaces/1/routines')).routines[0].title, 'Weekly digest')

      if (phone) {
        assert.equal(await page.getByRole('list', { name: 'Your routines' }).isVisible(), false)
        await page.getByRole('link', { name: 'Routines' }).first().click()
        await page.getByRole('list', { name: 'Your routines' }).waitFor()
        await noSideScroll(page, 'the list with a routine')
        await page.getByRole('link', { name: 'Weekly digest' }).click()
      } else {
        const row = page.getByRole('list', { name: 'Your routines' }).getByRole('link', { name: 'Weekly digest' })
        await row.waitFor()
        const box = await row.boundingBox()
        assert.ok(box.x >= 0 && box.x + box.width <= viewport.width, 'the row fits the width')
      }

      await page.getByRole('button', { name: 'Delete' }).click()
      const dialog = page.getByRole('alertdialog')
      await dialog.getByRole('button', { name: 'Cancel' }).click()
      await dialog.waitFor({ state: 'hidden' })
      assert.equal((await api(context, 'GET', '/api/workspaces/1/routines')).routines.length, 1)

      await page.getByRole('button', { name: 'Delete' }).click()
      await page.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
      await page.getByText('No routines yet').waitFor()
      assert.deepEqual((await api(context, 'GET', '/api/workspaces/1/routines')).routines, [])
    },
    { contextOptions, touch: phone },
  )
}
