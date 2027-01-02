import assert from 'node:assert/strict'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const scripted = {
  serverEnv: { TASKTO_AGENT_TEST_APPROVAL_POLL_MS: '200' },
  serverArgs: [
    '-agent',
    '-cli-workers',
    'off',
    ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    '-agent-entry',
    file('../../../agent/dist/test-entry.js'),
    '-agent-providers',
    file('../testdata/delegation.json'),
  ],
}

const workspace = '/api/workspaces/1'

scenario(
  'Home lists a chat that asks for permission, and the row and the number go once it is answered',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { spaces } = await api(context, 'GET', `${workspace}/spaces`)
    const space = spaces.find((x) => x.kind === 'private')
    const { updated_at: _, ...policy } = await api(context, 'GET', `${workspace}/agent-policy`)
    await api(context, 'PUT', `${workspace}/agent-policy`, { ...policy, approval_classes: ['write'] })

    const sections = page.getByRole('navigation', { name: 'Sections' })
    const needs = page.getByRole('region', { name: /^Needs you/ })
    const empty = page.waitForResponse((r) => r.url().endsWith(`${workspace}/waiting`) && r.ok())
    await page.goto('/w/1/home')
    assert.deepEqual(await (await empty).json(), { items: [], unread: [] })
    await sections.getByRole('link', { name: 'Conversations', exact: true }).waitFor()
    assert.equal(await needs.count(), 0)
    assert.equal(await page.getByRole('region', { name: /^Working now/ }).count(), 0)

    const chat = await api(context, 'POST', `${workspace}/conversations`, {})
    await api(context, 'PATCH', `${workspace}/conversations/${chat.id}`, { title: 'Quarterly report' })
    const args = JSON.stringify({ space_id: space.id, path: 'report.md', content: 'text' })
    await api(context, 'POST', `${workspace}/conversations/${chat.id}/messages`, { content: `tool:write_doc ${args}` })

    const deadline = Date.now() + 60_000
    while ((await api(context, 'GET', `${workspace}/waiting`)).items.length === 0) {
      assert.ok(Date.now() < deadline, 'the question is never listed')
      await delay(300)
    }
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await page.getByRole('region', { name: 'Needs you (1)' }).waitFor()
    await sections.getByRole('link', { name: 'Conversations, 1 needs you' }).waitFor()
    await needs.getByText('Asks for permission').waitFor()
    await needs.getByText(/^Expires in/).waitFor()
    assert.ok(!(await needs.textContent()).includes('report.md'))
    for (const [width, height] of [
      [320, 800],
      [1280, 720],
    ]) {
      await page.setViewportSize({ width, height })
      await needs.waitFor()
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth))
    }
    await page.setViewportSize({ width: 320, height: 800 })
    assert.deepEqual(await smallTargets(page, '.ui-home-card-wide .ui-row'), [])
    await page.setViewportSize({ width: 1280, height: 720 })

    const row = needs.getByRole('link', { name: 'Quarterly report' })
    await row.focus()
    await row.press('Enter')
    await page.waitForURL(`**/conversations/${chat.id}`)
    const question = page.getByRole('region', { name: 'Your approval is needed for write_doc' })
    await question.getByRole('button', { name: 'Allow this call' }).click()
    await sections.getByRole('link', { name: 'Conversations', exact: true }).waitFor()
    await sections.getByRole('link', { name: 'Home', exact: true }).click()
    await page.getByRole('heading', { level: 1 }).first().waitFor()
    await needs.waitFor({ state: 'hidden' })
    assert.deepEqual(await api(context, 'GET', `${workspace}/waiting`), { items: [], unread: [] })
  },
  { ...scripted, viewport: { width: 1280, height: 720 } },
)
