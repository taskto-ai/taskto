import assert from 'node:assert/strict'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { api, owner, scenario, setUp } from '../support.mjs'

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
const askWrite = 'Ask the person every time for Write tools'

async function join(s, email, name, role) {
  const invite = await api(s.context, 'POST', `${workspace}/invites`, { email, role })
  const context = await s.browser.newContext({ baseURL: s.base })
  await api(context, 'POST', '/api/invites/accept', { token: invite.token, name, password: owner.password })
  return context
}

async function until(what, read, ok = Boolean, ms = 60_000) {
  const deadline = Date.now() + ms
  let last
  while (Date.now() < deadline) {
    last = await read()
    if (ok(last)) return last
    await delay(300)
  }
  assert.fail(`${what}: gave up waiting, last seen ${JSON.stringify(last)}`)
}

const status = async (context, method, path, data) =>
  (
    await context.request.fetch(path, {
      method,
      headers: { 'Content-Type': 'application/json' },
      data: data === undefined ? undefined : JSON.stringify(data),
    })
  ).status()

scenario(
  'agent approvals: an admin makes write tools ask the owner, who allows once, denies, and is asked even with allow everything',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const bob = await join(s, 'bob@example.com', 'Bob', 'member')
    const second = await join(s, 'second@example.com', 'Second', 'admin')
    const { spaces } = await api(context, 'GET', `${workspace}/spaces`)
    const space = spaces.find((x) => x.kind === 'private')
    const docs = `${workspace}/spaces/${space.id}/docs`
    const write = (path) => `tool:write_doc ${JSON.stringify({ space_id: space.id, path, content: `text of ${path}` })}`
    const exists = async (path) => (await status(context, 'GET', `${docs}/${path}`)) === 200

    await page.goto('/w/1/admin/agent-policy')
    await page.getByRole('heading', { name: 'Agent policy', level: 1 }).waitFor()
    const group = page.getByRole('group', { name: 'Tools that need an approval every time' })
    await group.waitFor()
    assert.equal(await group.getByRole('checkbox').count(), 5)
    assert.equal(await group.getByRole('checkbox', { name: /Read/ }).count(), 0)
    await group.getByRole('checkbox', { name: askWrite }).check()
    await page.getByRole('button', { name: 'Save the limits' }).click()
    await page.getByRole('region', { name: 'Notifications' }).getByText('The limits were saved.').waitFor()
    assert.deepEqual((await api(context, 'GET', `${workspace}/agent-policy`)).approval_classes, ['write'])
    await page.reload()
    await group.getByRole('checkbox', { name: askWrite }).waitFor()
    assert.equal(await group.getByRole('checkbox', { name: askWrite }).isChecked(), true)

    const chat = await api(context, 'POST', `${workspace}/conversations`, {})
    const base = `${workspace}/conversations/${chat.id}`
    await page.goto(`/w/1/conversations/${chat.id}`)
    const finished = async (count) =>
      until(
        `${count} finished write calls`,
        async () => {
          const { messages } = await api(context, 'GET', `${base}/messages`)
          return messages.filter((m) => m.role === 'assistant' && /finished write_doc/.test(m.text))
        },
        (found) => found.length >= count,
      ).then((found) => found.at(-1).text)
    const say = async (text) => {
      await page.getByPlaceholder('Message the agent').fill(text)
      await page.getByRole('button', { name: 'Send', exact: true }).click()
    }
    const card = page.getByRole('region', { name: 'Your approval is needed for write_doc' })
    const questions = async () => (await api(context, 'GET', `${base}/cli-permissions`)).requests
    const ask = async (path) => {
      await say(write(path))
      await until('the question', questions, (waiting) => waiting.length === 1)
      await page.reload()
      await card.waitFor()
    }

    await ask('allowed.md')
    await card
      .getByText(
        'Needs your approval: your admin asks for it for write tools, or the agent has looked at mail or a calendar in this chat.',
      )
      .waitFor()
    assert.equal(await exists('allowed.md'), false)
    const [asked] = await questions()
    assert.match(asked.id, /^ta_/)
    assert.equal(asked.class, 'write')
    await card.getByRole('button', { name: 'Allow this call' }).click()
    await finished(1)
    assert.equal(await exists('allowed.md'), true)
    const history = await api(context, 'GET', `${workspace}/spaces/${space.id}/history/allowed.md`)
    assert.equal(history.commits.length, 1)
    assert.deepEqual(await questions(), [])

    await ask('denied.md')
    await card.getByRole('button', { name: 'Deny' }).click()
    assert.match(await finished(2), /error/)
    assert.equal(await exists('denied.md'), false)

    await api(context, 'PATCH', base, { cli_permissions: 'allow_all' })
    assert.equal((await api(context, 'GET', base)).cli_permissions, 'allow_all')
    await ask('everything.md')
    assert.equal(await exists('everything.md'), false)
    await card.getByRole('button', { name: 'Allow this call' }).click()
    await finished(3)
    assert.equal(await exists('everything.md'), true)

    await ask('watched.md')
    const [waiting] = await questions()
    for (const [who, context] of [
      ['a member', bob],
      ['another admin', second],
    ]) {
      assert.equal(await status(context, 'GET', `${base}/cli-permissions`), 404, `${who} lists the question`)
      assert.equal(await status(context, 'GET', base), 404, `${who} reads the conversation`)
      assert.equal(
        await status(context, 'POST', `${base}/cli-permissions/${waiting.id}`, { allow: true }),
        404,
        `${who} answers the question`,
      )
    }
    assert.equal(
      await status(context, 'POST', `${base}/cli-permissions/${waiting.id}`, { allow: true }),
      204,
      'the owner can answer',
    )
    await finished(4)
    assert.equal(await exists('watched.md'), true)
    assert.equal(await exists('denied.md'), false)

    const models = await api(context, 'GET', `${workspace}/models`)
    const model = models.providers.flatMap((p) => p.models ?? []).find(Boolean)
    const routine = await api(context, 'POST', `${workspace}/routines`, {
      title: 'Nightly write',
      prompt: write('routine.md'),
      calendar: { days: ['mon'], at: '08:00', time_zone: 'Europe/Lisbon' },
      model: { provider: 'script', model_id: model.id },
      notify: 'agent',
    })
    await api(context, 'POST', `${workspace}/routines/${routine.id}/run`, {})
    const run = await until(
      'the routine run',
      async () => (await api(context, 'GET', `${workspace}/routines/${routine.id}/runs`)).runs[0],
      (r) => r?.refused_class,
    )
    assert.equal(run.refused_class, 'write')
    assert.equal(await exists('routine.md'), false)
    await page.goto('/w/1/conversations')
    await page.getByRole('region', { name: 'Conversations' }).getByRole('link', { name: 'Routines' }).click()
    await page.getByRole('link', { name: 'Nightly write', exact: true }).click()
    await page
      .getByRole('list', { name: 'Run history' })
      .getByText(/requires approval for Write tools, and this way of calling them can’t ask for it/)
      .waitFor()

    await page.goto('/w/1/admin/agent-policy')
    await page.getByRole('navigation', { name: 'Agent policy' }).getByRole('link', { name: 'Activity' }).click()
    await page.getByRole('heading', { name: 'Agent activity', level: 1 }).waitFor()
    const table = page.getByRole('table', { name: 'Approvals' })
    const cells = async () => {
      if ((await table.count()) === 0) return null
      const row = table.getByRole('row').filter({ hasText: 'Write' })
      if ((await row.count()) === 0) return null
      return (await row.getByRole('cell').allInnerTexts()).map((text) => text.trim())
    }
    let seen = null
    for (let tries = 0; tries < 30; tries++) {
      seen = await cells()
      if (seen && seen[1] === '4' && seen[5] === '1') break
      await delay(1000)
      await page.reload()
      await page.getByRole('heading', { name: 'Agent activity', level: 1 }).waitFor()
    }
    assert.deepEqual(seen, ['Write', '4', '3', '1', '0', '1', '0'])

    await bob.close()
    await second.close()
  },
  scripted,
)
