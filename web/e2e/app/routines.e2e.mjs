import assert from 'node:assert/strict'
import { api, focusOn, scenario, setUp } from '../support.mjs'

const TARGET = 44

async function openRoutines(page) {
  await page.getByRole('region', { name: 'Conversations' }).getByRole('link', { name: 'Routines' }).click()
}

async function noSideScroll(page, what) {
  const [scroll, client] = await page.evaluate(() => [
    document.documentElement.scrollWidth,
    document.documentElement.clientWidth,
  ])
  assert.ok(scroll <= client, `${what}: the page scrolls sideways (${scroll} > ${client})`)
}

async function paneFits(page, what) {
  const found = await page.evaluate(() => {
    const pane = document.querySelector('.ui-routines-pane')
    const edge = pane.getBoundingClientRect()
    const outside = [...pane.querySelectorAll('.ui-routine-form *')]
      .filter((el) => {
        const box = el.getBoundingClientRect()
        return box.width > 0 && (box.right > edge.right + 0.5 || box.left < edge.left - 0.5)
      })
      .map((el) => el.className || el.tagName)
    return { client: pane.clientWidth, scroll: pane.scrollWidth, outside }
  })
  assert.ok(found.scroll <= found.client, `${what}: the pane scrolls sideways (${found.scroll} > ${found.client})`)
  assert.deepEqual(found.outside, [], `${what}: controls reach outside the pane`)
}

async function radiosAreTouchTargets(page, what) {
  const heights = await page
    .locator('.ui-routine-form input[type=radio]')
    .evaluateAll((els) => els.map((el) => el.getBoundingClientRect().height))
  assert.equal(heights.length, 6, `${what}: six radios expected`)
  for (const h of heights) assert.ok(h >= TARGET - 0.5, `${what}: a radio is ${h}px high`)
}

async function phoneSchedule(page, what, { once, at, date, endDate, zone }) {
  const form = page.locator('.ui-routine-form')
  await radiosAreTouchTargets(page, what)
  const end = form.getByLabel(endDate, { exact: true })
  await end.fill('2035-08-15')
  await paneFits(page, `${what} with an end date`)
  await noSideScroll(page, `${what} with an end date`)
  await end.clear()

  const single = form.getByRole('radio', { name: once, exact: true })
  await single.tap()
  assert.ok(await single.isChecked())
  assert.equal(await end.count(), 0)
  await form.getByLabel(date, { exact: true }).fill('2035-08-15')
  const zones = form.getByRole('combobox', { name: zone, exact: true })
  const original = await zones.inputValue()
  await zones.selectOption('America/Sao_Paulo')
  await radiosAreTouchTargets(page, `${what} set to ${once}`)
  await paneFits(page, `${what} set to ${once}`)
  await noSideScroll(page, `${what} set to ${once}`)
  await zones.selectOption(original)
  await form.getByRole('radio', { name: at, exact: true }).tap()
  assert.equal(await end.inputValue(), '')
}

const newZoneHelp = /This routine will use, and keep, .*/
const savedZoneHelp = /This routine uses .*, and changing your notification settings won’t change it\./
const promptHelp = 'The agent runs this on its own, with your access to documents, boards and apps at that moment.'

const closeTabCancelled = (page) =>
  page.evaluate(() => {
    const event = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(event)
    return event.defaultPrevented
  })

const inView = (_page, locator) =>
  locator.evaluate((el) => {
    const box = el.getBoundingClientRect()
    return { top: box.top, bottom: box.bottom, height: window.innerHeight }
  })

async function refusalIsVisible(page, notice, what) {
  const seen = await inView(page, notice)
  assert.ok(
    seen.top >= 0 && seen.bottom <= seen.height,
    `${what} is out of the viewport (top ${seen.top}, bottom ${seen.bottom}, window ${seen.height})`,
  )
}

const calendar = (over = {}) => ({
  days: ['mon', 'tue', 'wed', 'thu', 'fri'],
  at: '08:00',
  time_zone: 'Europe/Lisbon',
  ...over,
})

scenario('routines: Run now queues a paused routine and shows its history', async (s) => {
  const { page, context } = s
  await setUp(s)
  const title = 'Manual summary'
  const routine = await api(context, 'POST', '/api/workspaces/1/routines', {
    title,
    prompt: 'Summarize my boards',
    calendar: calendar(),
    model: { provider: '', model_id: '' },
    notify: 'agent',
  })
  const path = `/api/workspaces/1/routines/${routine.id}`
  const paused = await api(context, 'PATCH', path, { paused: true })
  await page.goto('/w/1/conversations')
  await openRoutines(page)
  await page.getByRole('link', { name: title, exact: true }).click()
  await page.getByRole('button', { name: 'Resume', exact: true }).waitFor()
  await page.getByText('No runs yet.').waitFor()

  const queued = page.waitForResponse(
    (res) => res.request().method() === 'POST' && new URL(res.url()).pathname === `${path}/run`,
  )
  await page.getByRole('button', { name: 'Run now', exact: true }).click()
  const response = await queued
  assert.equal(response.status(), 202)
  const run = await response.json()
  assert.equal(run.state, 'starting')
  await page
    .getByRole('list', { name: 'Run history' })
    .getByText(/^(Starting|Running|Failed)$/)
    .waitFor()
  const current = await api(context, 'GET', path)
  assert.equal(current.paused_at, paused.paused_at)
  assert.equal(current.next_run_at, paused.next_run_at)
  assert.equal(current.last_run.id, run.id)
})

for (const [label, viewport, contextOptions] of [
  ['wide', { width: 1440, height: 964 }, {}],
  ['a tablet', { width: 820, height: 993 }, {}],
  ['a phone', { width: 390, height: 844 }, { hasTouch: true, colorScheme: 'dark' }],
]) {
  const phone = label === 'a phone'
  scenario(
    `routines: make, edit and leave one, with the list and the form inside the width (${label})`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize(viewport)
      await page.goto('/w/1/conversations')

      await openRoutines(page)
      await page.getByRole('heading', { name: 'Routines', level: 1 }).waitFor()
      await page.getByText('No routines yet').waitFor()
      await page.getByText(/Each run opens its own conversation that you can read afterwards\./).waitFor()
      assert.equal(await page.locator('.ui-routines-pane').isVisible(), false)
      const layout = await page.locator('.ui-routines-layout').boundingBox()
      const list = await page.locator('.ui-routines-list .ui-page-inner').boundingBox()
      assert.ok(Math.abs(list.x + list.width / 2 - layout.x - layout.width / 2) <= 1, 'the empty list is centered')
      await noSideScroll(page, 'the empty list')

      await page.getByRole('link', { name: 'New routine' }).first().click()
      await page.getByRole('heading', { name: 'New routine', level: 1 }).waitFor()
      await paneFits(page, 'the new routine form')
      await noSideScroll(page, 'the new routine form')
      await page.locator('.ui-routine-form').getByText(newZoneHelp).waitFor()
      await page.locator('.ui-routine-form').getByText(promptHelp).waitFor()
      if (phone) {
        await phoneSchedule(page, 'the new routine form', {
          once: 'Once',
          at: 'At a time',
          date: 'Run date',
          endDate: 'End date (optional)',
          zone: 'Time zone',
        })
      }

      const name = page.getByLabel('Name')
      await name.fill('😀'.repeat(150))
      assert.equal(await name.evaluate((el) => [...el.value].length), 150, 'the title is cut by the browser')
      await name.fill('Morning summary of every board I follow, in a single message')
      await page.getByLabel('What should the agent do?').fill('Summarize what changed on my boards since yesterday.')
      await page.getByRole('button', { name: 'Saturdays' }).click()
      assert.equal(await page.getByRole('button', { name: 'Saturdays' }).getAttribute('aria-pressed'), 'true')
      await page.getByRole('radio', { name: 'After every run' }).check({ force: true })

      const model = page.getByLabel('Model')
      await page.getByText(/Claude Code and Codex can’t run routines on this server/).waitFor()
      const offered = await model.locator('option:enabled').allTextContents()
      assert.ok(
        offered.every((o) => !/Claude Code|Codex|Grok/.test(o)),
        `a command-line model is offered: ${offered.join(', ')}`,
      )

      let refusing = true
      await page.route('**/api/workspaces/1/routines', async (route) => {
        if (route.request().method() !== 'POST' || !refusing) return route.fallback()
        refusing = false
        await route.fulfill({
          status: 400,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'refused', code: 'routine_notify_mode' }),
        })
      })
      const create = page.getByRole('button', { name: 'Create routine' })
      await create.evaluate((el) => el.scrollIntoView({ block: 'end' }))
      await create.click()
      const notice = page.locator('.ui-routine-form .ui-notice')
      await notice.waitFor()
      await refusalIsVisible(page, notice, 'the refusal')

      await create.click()
      await page.getByRole('heading', { name: /Morning summary/, level: 1 }).waitFor()
      await page
        .locator('.ui-routine-when')
        .getByText(/^Next run: /)
        .waitFor()

      const made = await api(context, 'GET', '/api/workspaces/1/routines')
      assert.equal(made.routines.length, 1)
      assert.deepEqual(made.routines[0].calendar.days, ['mon', 'tue', 'wed', 'thu', 'fri', 'sat'])
      assert.equal(made.routines[0].notify, 'always')
      assert.equal(made.routines[0].last_run, null)
      await noSideScroll(page, 'the routine')
      await paneFits(page, 'the routine')
      await page
        .locator('.ui-routine-when')
        .getByText(/at 8:00 AM/)
        .waitFor()

      assert.equal(await page.locator('.ui-routine-form').count(), 0, 'a routine opens as a summary, not a form')
      assert.equal(
        await page.locator('.ui-routines-pane .ui-button-primary').count(),
        0,
        'the summary has a primary button',
      )
      await page.getByRole('button', { name: 'More actions' }).click()
      await page.getByRole('menuitem', { name: 'Delete' }).waitFor()
      await page.keyboard.press('Escape')
      await page.getByRole('button', { name: 'Edit routine' }).click()
      assert.equal(await page.locator('.ui-button-primary').count(), 1, 'editing has more than one primary button')
      await page.locator('.ui-routine-form').getByText(savedZoneHelp).waitFor()
      await page.locator('.ui-routine-form').getByText(promptHelp).waitFor()
      assert.equal(await closeTabCancelled(page), false, 'a form with nothing changed holds the tab')
      await page.getByLabel('Name').fill('Weekly digest')
      assert.equal(await closeTabCancelled(page), true, 'a changed form lets the tab close')
      await page.getByRole('button', { name: 'Save changes' }).click()
      await page.getByRole('heading', { name: 'Weekly digest', level: 1 }).waitFor()
      await page.getByRole('button', { name: 'Edit routine' }).waitFor()
      assert.equal(await closeTabCancelled(page), false, 'a saved form holds the tab')
      assert.equal((await api(context, 'GET', '/api/workspaces/1/routines')).routines[0].title, 'Weekly digest')

      if (phone) {
        assert.equal(await page.getByRole('list', { name: 'Your routines' }).isVisible(), false)
        await page.getByRole('link', { name: 'Routines' }).first().click()
        await page.getByRole('list', { name: 'Your routines' }).waitFor()
        await noSideScroll(page, 'the list with a routine')
      } else {
        const row = page.getByRole('list', { name: 'Your routines' }).getByRole('link', { name: 'Weekly digest' })
        await row.waitFor()
        const box = await row.boundingBox()
        assert.ok(box.x >= 0 && box.x + box.width <= viewport.width, 'the row fits the width')
      }

      const ninety = await api(context, 'POST', '/api/workspaces/1/routines', {
        title: 'Every ninety minutes',
        prompt: 'Check the boards',
        calendar: { days: ['mon', 'tue'], every_minutes: 90, time_zone: 'UTC' },
        model: { provider: '', model_id: '' },
        notify: 'agent',
      })
      await page.goto(`/w/1/conversations/routines%3A${ninety.id}`)
      await page.getByRole('button', { name: 'Edit routine' }).click()
      await page.getByLabel('Name').fill('Every ninety, renamed')
      await page.getByRole('button', { name: 'Save changes' }).click()
      await page.getByRole('heading', { name: 'Every ninety, renamed', level: 1 }).waitFor()
      const kept = await api(context, 'GET', `/api/workspaces/1/routines/${ninety.id}`)
      assert.equal(kept.calendar.every_minutes, 90)
      await page.getByRole('button', { name: 'Edit routine' }).click()

      await page.getByLabel('What should the agent do?').fill('Something else')
      if (phone) await page.getByRole('link', { name: 'Routines' }).first().click()
      else await page.getByRole('list', { name: 'Your routines' }).getByRole('link', { name: 'Weekly digest' }).click()
      const dialog = page.getByRole('alertdialog')
      await dialog.waitFor()
      await dialog.getByRole('button', { name: 'Keep editing' }).click()
      await dialog.waitFor({ state: 'hidden' })
      assert.equal(await page.getByLabel('What should the agent do?').inputValue(), 'Something else')
      assert.ok(page.url().includes(`routines%3A${ninety.id}`), 'the page was left')

      await page.goto('/w/1/conversations/routines%3A99999')
      await page
        .getByText('That routine isn’t there any more: it may have been deleted. Go back to your routines.')
        .waitFor()
      const back = page.locator('.ui-routines-pane').getByRole('link', { name: 'Routines' })
      assert.equal(await back.isVisible(), true, 'the way back from a missing routine is hidden')
      await back.press('Enter')
      await page.getByRole('list', { name: 'Your routines' }).waitFor()
      const heading = page.locator('.ui-routines-list').getByRole('heading', { name: 'Routines', level: 1 })
      await heading.waitFor()
      await focusOn(heading)
      const populated = await page.locator('.ui-routines-list .ui-page-inner').boundingBox()
      assert.ok(Math.abs(populated.x - list.x) < 1 && Math.abs(populated.width - list.width) < 1)

      let failed = false
      await page.route('**/api/workspaces/1/routines', async (route) => {
        if (route.request().method() !== 'GET' || failed) return route.fallback()
        failed = true
        await route.fulfill({
          status: 500,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'down' }),
        })
      })
      await page.goto('/w/1/conversations/routines')
      await page.getByRole('button', { name: 'Try again' }).click()
      await page.getByRole('list', { name: 'Your routines' }).getByRole('link', { name: 'Weekly digest' }).waitFor()
    },
    { contextOptions, touch: phone },
  )
}

for (const [label, viewport, contextOptions] of [
  ['a phone', { width: 390, height: 844 }, { hasTouch: true }],
  ['a tablet', { width: 820, height: 993 }, {}],
  ['wide', { width: 1440, height: 964 }, {}],
]) {
  const phone = label === 'a phone'
  scenario(
    `routines: the form in Portuguese stays inside the pane, light and dark, and shows a refusal whole (${label})`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize(viewport)
      await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
      for (const scheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme: scheme })
        await page.goto('/w/1/conversations/routines%3Anew')
        await page.locator('.ui-routine-form').waitFor()
        await paneFits(page, `the new form in ${scheme}`)
        await noSideScroll(page, `the new form in ${scheme}`)
        if (phone) {
          await phoneSchedule(page, `the new form in ${scheme}`, {
            once: 'Uma vez',
            at: 'Em um horário',
            date: 'Data da execução',
            endDate: 'Data de término (opcional)',
            zone: 'Fuso horário',
          })
        }
      }
      const made = await api(context, 'POST', '/api/workspaces/1/routines', {
        title: 'Resumo',
        prompt: 'Resuma',
        calendar: calendar(),
        model: { provider: '', model_id: '' },
        notify: 'agent',
      })
      await page.goto(`/w/1/conversations/routines%3A${made.id}`)
      await page.getByRole('button', { name: 'Editar rotina' }).click()
      await page.locator('.ui-routine-form').waitFor()
      await paneFits(page, 'the edit form')
      await noSideScroll(page, 'the edit form')
      await page
        .locator('.ui-routine-form')
        .getByText(/Esta rotina usa .*, e mudar suas configurações de notificações não a alterará\./)
        .waitFor()
      await page
        .locator('.ui-routine-form')
        .getByText(
          'O agente executa isso por conta própria, com seu acesso a documentos, quadros e apps naquele momento.',
        )
        .waitFor()

      await page.goto('/w/1/conversations/routines%3Anew')
      await page.getByLabel('Nome').fill('Resumo novo')
      await page.getByLabel('O que o agente deve fazer?').fill('Resuma')
      await page.route('**/api/workspaces/1/routines', async (route) => {
        if (route.request().method() !== 'POST') return route.fallback()
        await route.fulfill({
          status: 400,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'refused', code: 'routine_notify_mode' }),
        })
      })
      const create = page.locator('.ui-routine-form button[type=submit]')
      await create.evaluate((el) => el.scrollIntoView({ block: 'end' }))
      await create.click()
      const notice = page.locator('.ui-routine-form .ui-notice')
      await notice.waitFor()
      await refusalIsVisible(page, notice, 'the Portuguese refusal')
    },
    { contextOptions, touch: phone },
  )
}
