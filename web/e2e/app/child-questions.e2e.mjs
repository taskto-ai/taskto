import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { startFakeWorker } from '../fake-worker.mjs'
import { api, focusOn, owner, scenario, setUp } from '../support.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const base = '/api/workspaces/1/conversations'
const command = 'make test-of-the-parser'
const asks = (text, options) => `tool:ask_question ${JSON.stringify({ text, options })}`
const jobs = [
  { title: 'Colour', key: 'colour', prompt: asks('Which colour?', ['Blue', 'Red']) },
  { title: 'Size', key: 'size', prompt: asks('Which size?') },
  { title: 'Parser', key: 'parser', prompt: 'fix the parser', provider: 'cli-claude', model_id: 'default' },
]
const stripOf = (page) => page.locator('.ui-chat-ask').filter({ has: page.locator('[role="status"]') })
let worker

async function look(page, name) {
  if (process.env.TASKTO_WEB_E2E_LOOK) {
    await page.screenshot({ path: `${process.env.TASKTO_WEB_E2E_LOOK}/child-questions-${name}.png` })
  }
}

async function fits(page) {
  const wide = await stripOf(page).evaluate((strip) => {
    const edge = document.documentElement.clientWidth
    return [strip, ...strip.querySelectorAll('*')]
      .filter((el) => el.checkVisibility() && el.getBoundingClientRect().right > edge + 1)
      .map((el) => el.outerHTML.slice(0, 120))
  })
  assert.deepEqual(wide, [], 'part of the strip is wider than the phone')
}

async function asksInEveryLook(page, context) {
  const size = page.viewportSize()
  for (const [locale, region] of [
    ['en', 'Question from Colour'],
    ['pt-BR', 'Pergunta de Colour'],
  ]) {
    await page.setViewportSize(size)
    await api(context, 'PATCH', '/api/me', { locale })
    await page.evaluate((lang) => localStorage.setItem('taskto.locale', lang), locale)
    await page.reload()
    await page.getByRole('region', { name: region }).waitFor()
    for (const width of [size.width, 390]) {
      await page.setViewportSize({ width, height: size.height })
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        await fits(page)
        await look(page, `${width}-${colorScheme}-${locale}`)
      }
    }
  }
  await api(context, 'PATCH', '/api/me', { locale: 'en' })
  await page.evaluate(() => localStorage.setItem('taskto.locale', 'en'))
  await page.emulateMedia({ colorScheme: 'light' })
  await page.setViewportSize(size)
  await page.reload()
}

scenario(
  'child conversations: questions for information and for permission are told apart and answered in the parent chat',
  async (s) => {
    try {
      const { page, context, messages } = s
      await setUp(s)
      await worker.signIn(context, { tool: { name: 'Bash', input: { command } } })
      const { id } = await api(context, 'POST', base, {})
      const chat = `${base}/${id}`
      await page.goto(`/w/1/conversations/${id}`)
      await page.getByRole('button', { name: 'Allow child conversations for this message' }).click()
      await page.getByLabel('Coding agent account for child conversations').selectOption({ index: 1 })
      await page.getByPlaceholder('Message the agent').fill(`delegate-many:${JSON.stringify(jobs)}`)
      await page.getByRole('button', { name: 'Send', exact: true }).click()

      const colour = page.getByRole('region', { name: 'Question from Colour' })
      const sizes = page.getByRole('region', { name: 'Question from Size' })
      const parser = page.getByRole('region', { name: 'Claude Code asks for permission in Parser' })
      const heading = stripOf(page).getByRole('status').first()
      await page.getByText('Waiting for you (3)', { exact: true }).waitFor({ timeout: 45_000 })
      await parser.getByText(command).first().waitFor()
      assert.equal(await parser.getByRole('textbox').count(), 0)
      assert.equal(await parser.getByText('Waits for your permission').count(), 1)
      assert.equal(await colour.getByRole('button', { name: /^(Allow|Deny)/ }).count(), 0)
      assert.equal(await colour.getByText('Waits for your answer').count(), 1)
      await asksInEveryLook(page, context)

      await colour.getByRole('button', { name: 'Blue' }).focus()
      await page.keyboard.press('Enter')
      await colour.waitFor({ state: 'detached' })
      await focusOn(heading)

      await sizes.getByRole('textbox').fill('The large one')
      const { children } = await api(context, 'GET', `${chat}/children`)
      const asked = children.find((c) => c.title === 'Size')
      await api(context, 'POST', `${chat}/children/answer`, { id: asked.id, round: asked.round, text: 'Small' })
      await page.getByText('This question can no longer be answered.', { exact: false }).waitFor()
      await page.getByText('The large one', { exact: true }).waitFor()
      await page.getByRole('button', { name: 'Close: Size', exact: true }).click()

      await parser.getByRole('button', { name: 'Allow this request' }).focus()
      await page.keyboard.press('Enter')
      const results = page.locator('.ui-chat-children')
      await page.getByText('Combined results (3)', { exact: true }).waitFor({ timeout: 45_000 })
      await results.getByText('echo: Blue').waitFor()
      await results.getByText('echo: Small').waitFor()
      await results.getByText(/fix the parser/).waitFor()
      assert.equal(await stripOf(page).count(), 0)

      const invite = await api(context, 'POST', '/api/workspaces/1/invites', {
        email: 'bob@example.com',
        role: 'member',
      })
      const bob = await s.browser.newContext({ baseURL: s.base })
      const { user } = await api(bob, 'POST', '/api/invites/accept', {
        token: invite.token,
        name: 'Bob',
        password: owner.password,
      })
      assert.equal((await bob.request.get(`${chat}/children`)).status(), 404)
      await api(context, 'PUT', `${chat}/members/${user.id}`, { role: 'viewer' })
      assert.equal((await bob.request.get(chat)).status(), 200)
      assert.equal((await bob.request.get(`${chat}/children`)).status(), 403)
      assert.deepEqual(
        messages.filter((m) => m.startsWith('pageerror')),
        [],
      )
    } finally {
      await worker.stop()
    }
  },
  {
    serverArgs: (dir) => {
      worker = startFakeWorker(dir)
      return [
        ...worker.serverArgs,
        '-agent',
        ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
        '-agent-entry',
        file('../../../agent/dist/test-entry.js'),
        '-agent-providers',
        file('../testdata/delegation.json'),
      ]
    },
  },
)
