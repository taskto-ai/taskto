import assert from 'node:assert/strict'
import { api, scenario, setUp } from '../support.mjs'

const base = '/api/workspaces/1'

for (const viewport of [
  { width: 1280, height: 900 },
  { width: 390, height: 844 },
]) {
  scenario(
    `Home reopens the files used last, and Customize takes the card away at ${viewport.width}px`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.goto('/w/1/home')
      await page.getByRole('button', { name: 'Add to Home', exact: true }).waitFor()
      const card = page.getByRole('region', { name: 'Recent files' })
      assert.equal(await card.count(), 0, 'no card without files')
      await api(context, 'PUT', `${base}/home/built-ins/files`, {})
      await page.reload()
      await card.getByText('No recent files.', { exact: true }).waitFor()
      await api(context, 'DELETE', `${base}/home/built-ins/files`, {})

      const { spaces } = await api(context, 'GET', `${base}/spaces`)
      const personal = spaces.find((space) => space.kind === 'private')
      const team = await api(context, 'POST', `${base}/spaces`, { name: 'Team' })
      const long = `${'quarterly-report-'.repeat(8)}final.md`
      await api(context, 'PUT', `${base}/spaces/${personal.id}/docs/ideas.md`, { content: '# Ideas\n' })
      await api(context, 'PUT', `${base}/spaces/${team.id}/docs/${long}`, { content: '# Report\n' })
      await page.reload()
      await card.getByRole('link', { name: 'ideas.md' }).waitFor()
      assert.equal(await card.getByText('Team', { exact: true }).count(), 1)
      const fits = await card.evaluate((el) => {
        const edge = el.getBoundingClientRect()
        return [...el.querySelectorAll('.ui-row, .ui-row-status')].every((row) => {
          const box = row.getBoundingClientRect()
          return box.left >= edge.left && box.right <= edge.right
        })
      })
      assert.ok(fits, 'a long name stays inside the card')

      await card.getByRole('link', { name: 'ideas.md' }).click()
      await page.getByRole('article', { name: 'ideas.md' }).waitFor()
      await page.waitForFunction(() => Object.keys(localStorage).some((key) => key.startsWith('taskto:viewed:')))
      await page.goto('/w/1/home')
      await card.getByRole('link', { name: 'ideas.md' }).waitFor()

      await api(context, 'PATCH', `${base}/spaces/${team.id}`, { archived: true })
      await page.reload()
      await card.getByRole('link', { name: 'ideas.md' }).waitFor()
      assert.equal(await card.getByText('Team', { exact: true }).count(), 0, 'an archived space is left out')

      await api(context, 'PUT', `${base}/home/built-ins/files`, {})
      await page.reload()
      await card.waitFor()
      await page.getByRole('button', { name: 'Customize', exact: true }).click()
      await page.getByRole('button', { name: 'Remove Recent files', exact: true }).click()
      await card.waitFor({ state: 'hidden' })
      assert.deepEqual((await api(context, 'GET', `${base}/home`)).built_ins, [])
    },
    { viewport, touch: viewport.width < 500 },
  )
}
