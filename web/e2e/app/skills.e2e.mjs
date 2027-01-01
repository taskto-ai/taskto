import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const TARGET = 44

const longTitle = 'How we write a quote for a customer who asks for three different options at once'
const longDescription =
  'Use when someone asks for a quote, an estimate or a price list, and say which of our three packages fits them best.'

async function boxes(locator) {
  return locator.evaluateAll((els) =>
    els.map((el) => {
      const r = (el.closest('label') ?? el).getBoundingClientRect()
      return { label: el.getAttribute('aria-label') || el.textContent.trim().slice(0, 30), w: r.width, h: r.height }
    }),
  )
}

async function noSideScroll(page, what) {
  const sizes = await page.evaluate(() => ({
    page: [document.documentElement.scrollWidth, document.documentElement.clientWidth],
  }))
  assert.ok(sizes.page[0] <= sizes.page[1], `${what}: the page scrolls sideways (${sizes.page.join(' > ')})`)
}

scenario('recommended skills are opt-in and fit on a phone', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/w/1/settings/skills')
  await page.getByRole('button', { name: 'Recommended skills' }).click()
  const pack = page.getByRole('dialog', { name: 'Recommended skills' })
  const toggle = pack.getByRole('switch', { name: 'On Meeting notes' })
  await toggle.waitFor()
  assert.equal(await toggle.isChecked(), false)
  await pack.getByText('Instructions', { exact: true }).first().click()
  await pack.getByText(/Use only the notes supplied/).waitFor()
  assert.deepEqual((await api(context, 'GET', '/api/me/workspaces/1/skills')).skills, [])
  assert.ok(await pack.evaluate((el) => el.scrollWidth <= el.clientWidth + 1))
  await toggle.click()
  await pack.getByRole('switch', { name: 'On Meeting notes', checked: true }).waitFor()
  const { skills } = await api(context, 'GET', '/api/me/workspaces/1/skills')
  assert.equal(skills.length, 1)
  assert.equal(skills[0].origin, 'recommended:en:taskto-meeting-notes')
})

for (const [label, viewport, contextOptions] of [
  ['wide', { width: 1280, height: 900 }, {}],
  ['a phone', { width: 390, height: 844 }, { hasTouch: true }],
]) {
  scenario(
    `skills: add, edit, switch off and remove one's own skill, with every control a whole target (${label})`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize(viewport)
      await page.goto('/w/1/settings/skills')
      await page.getByRole('heading', { name: 'Your skills', level: 1 }).waitFor()

      await page.getByRole('button', { name: 'New skill' }).first().click()
      const dialog = page.getByRole('dialog', { name: 'New skill' })
      await dialog.getByLabel('Title').fill(longTitle)
      await dialog.getByLabel('Name').fill('quote-writer')
      await dialog.getByLabel('When to use it').fill(longDescription)
      await dialog.getByLabel('Instructions').fill('# Quotes\n\nAlways give three options.')
      await dialog.getByRole('button', { name: 'Preview' }).click()
      await dialog.getByRole('heading', { name: 'Quotes' }).waitFor()

      const dialogBox = await dialog.boundingBox()
      assert.ok(dialogBox.x >= 0 && dialogBox.x + dialogBox.width <= viewport.width, 'the dialog fits the width')
      assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), label === 'a phone')
      if (label === 'a phone') {
        for (const b of await boxes(dialog.locator('input, textarea, button'))) {
          assert.ok(b.h >= TARGET - 1, `${b.label}: ${b.h}px high`)
        }
      }
      await dialog.getByRole('button', { name: 'Add skill' }).click()
      await dialog.waitFor({ state: 'hidden' })

      const mine = await api(context, 'GET', '/api/me/workspaces/1/skills')
      assert.equal(mine.skills.length, 1)
      assert.equal(mine.skills[0].title, longTitle)
      assert.deepEqual((await api(context, 'GET', '/api/workspaces/1/skills')).skills, [])

      const row = page.getByRole('listitem').filter({ hasText: longTitle })
      await row.waitFor()
      await noSideScroll(page, 'the list')
      if (label === 'a phone') {
        for (const b of await boxes(row.locator('button, input[type=checkbox], [role=switch]'))) {
          assert.ok(b.h >= TARGET - 1, `${b.label}: ${b.h}px high`)
        }
      }
      const rowBox = await row.boundingBox()
      assert.ok(rowBox.x >= 0 && rowBox.x + rowBox.width <= viewport.width, 'the row fits the width')

      await row.getByRole('switch', { name: /On/ }).click()
      await row.getByText('Off').waitFor()
      assert.equal((await api(context, 'GET', '/api/me/workspaces/1/skills')).skills[0].enabled, false)

      await row.getByRole('button', { name: /Edit/ }).click()
      const edit = page.getByRole('dialog', { name: 'Edit skill' })
      await edit.getByLabel('Title').fill('Quotes')
      await edit.getByRole('button', { name: 'Save skill' }).click()
      await edit.waitFor({ state: 'hidden' })
      const edited = (await api(context, 'GET', '/api/me/workspaces/1/skills')).skills[0]
      assert.equal(edited.title, 'Quotes')
      assert.equal(edited.enabled, false)

      await page
        .getByRole('listitem')
        .filter({ hasText: 'Quotes' })
        .getByRole('button', { name: /Remove/ })
        .click()
      await page.getByRole('alertdialog').getByRole('button', { name: 'Remove skill' }).click()
      await page.getByText('Quotes', { exact: true }).waitFor({ state: 'detached' })
      assert.deepEqual((await api(context, 'GET', '/api/me/workspaces/1/skills')).skills, [])
    },
    { contextOptions },
  )
}

scenario('a skill picked with the keyboard stays in the draft and loses its place when disabled', async (s) => {
  const { page, context } = s
  await setUp(s)
  const path = '/api/me/workspaces/1/skills'
  const skill = await api(context, 'POST', path, {
    name: 'quote-writer',
    title: longTitle,
    description: longDescription,
    body: 'Always give three options.',
  })
  await page.goto('/w/1/home')
  const input = page.locator('.ui-home-composer').getByRole('combobox', { name: 'Message' })
  await input.fill('/estimate')
  const option = page.getByRole('option', { name: /quote-writer/ })
  await option.waitFor()
  await input.press('ArrowDown')
  await input.press('Enter')
  await option.waitFor({ state: 'detached' })
  assert.equal(await input.inputValue(), 'Use the quote-writer skill. ')
  await input.fill('/')
  await option.waitFor()
  await api(context, 'PATCH', `${path}/${skill.id}`, { enabled: false })
  await input.press('Tab')
  await option.waitFor({ state: 'detached' })
  assert.equal(await input.inputValue(), '/')
})

scenario('community preview and local confirmation stay separate on a phone', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.setViewportSize({ width: 390, height: 844 })
  await api(context, 'POST', '/api/me/workspaces/1/skills', {
    name: 'private-notes',
    title: 'Private notes',
    description: 'Summarize an internal meeting',
    body: 'Summarize details for customer@example.org.',
  })
  await page.goto('/w/1/settings/skills')
  const submissions = '/api/workspaces/1/skill-reviews'
  await page.getByRole('button', { name: /Submit skill/ }).click()
  const preview = page.getByRole('dialog', { name: 'Review the community copy' })
  await preview.getByText('Summarize key points', { exact: true }).waitFor()
  assert.ok(!(await preview.textContent()).includes('customer@example.org'))
  const send = preview.getByRole('button', { name: 'Send for review' })
  assert.ok(await send.isDisabled())
  assert.deepEqual((await api(context, 'GET', submissions)).reviews, [])
  await noSideScroll(page, 'community copy')
  await preview.getByRole('checkbox').check()
  await send.click()
  await preview.getByText(/Waiting for review/).waitFor()
  await page.keyboard.press('Escape')
  await page.getByRole('combobox', { name: 'Show', exact: true }).selectOption({ label: 'My submissions' })
  await page.getByText(/Pending, skill-/).click()
  await page.getByText('Summarize key points', { exact: true }).waitFor()
  await noSideScroll(page, 'pending submission')
})
