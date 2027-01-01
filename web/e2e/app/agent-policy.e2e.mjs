import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

async function callTool(context, token, name, args) {
  const res = await context.request.fetch('/mcp', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
      Authorization: `Bearer ${token}`,
    },
    data: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } }),
  })
  assert.equal(res.status(), 200, await res.text())
  return res.text()
}

scenario(
  'agent policy: an admin blocks write tools, an agent is refused, and the activity shows the refusal',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { token } = await api(context, 'POST', '/api/workspaces/1/tokens', { name: 'policy check' })
    const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
    const space = spaces.find((x) => x.kind === 'private')
    const write = { space_id: space.id, path: 'note.md', content: 'hello' }

    assert.doesNotMatch(await callTool(context, token, 'write_doc', write), /agent_tool_denied/)

    await page.goto('/w/1/admin/agent-policy')
    await page.getByRole('heading', { name: 'Agent policy', level: 1 }).waitFor()
    const writeBox = page.getByRole('checkbox', { name: /^Write:/ })
    assert.equal(await writeBox.isChecked(), false)
    await writeBox.check()
    await page.getByRole('combobox', { name: 'Acting without asking' }).selectOption('never')
    await page.getByRole('button', { name: 'Save the limits' }).click()
    await page.getByRole('region', { name: 'Notifications' }).getByText('The limits were saved.').waitFor()

    await page.reload()
    await page.getByRole('heading', { name: 'Agent policy', level: 1 }).waitFor()
    assert.equal(await page.getByRole('checkbox', { name: /^Write:/ }).isChecked(), true)
    assert.equal(await page.getByRole('combobox', { name: 'Acting without asking' }).inputValue(), 'never')

    assert.match(await callTool(context, token, 'write_doc', write), /agent_tool_denied/)

    await page.getByRole('navigation', { name: 'Agent policy' }).getByRole('link', { name: 'Activity' }).click()
    await page.getByRole('heading', { name: 'Agent activity', level: 1 }).waitFor()
    await page.getByRole('button', { name: 'Show members by name' }).click()
    const dialog = page.getByRole('alertdialog')
    assert.equal(await dialog.getByRole('button', { name: 'Turn on' }).isDisabled(), true)
    await dialog.getByRole('checkbox', { name: /I have told this workspace’s members/ }).check()
    await dialog.getByRole('button', { name: 'Turn on' }).click()
    await page.getByRole('button', { name: 'Show totals only' }).waitFor()
    const refused = page.getByRole('table', { name: 'Refused calls' })
    for (let tries = 0; (await refused.count()) === 0 && tries < 20; tries++) {
      await page.waitForTimeout(1000)
      await page.reload()
      await page.getByRole('heading', { name: 'Agent activity', level: 1 }).waitFor()
    }
    await refused.waitFor()
    const rows = refused.getByRole('row').filter({ hasText: 'A kind of tool was blocked' })
    assert.equal(await rows.count(), 2)
    const everyone = rows.filter({ has: page.getByRole('rowheader', { name: 'Everyone' }) })
    const theirs = rows.filter({ has: page.getByRole('rowheader', { name: owner.name }) })
    assert.match(await everyone.innerText(), /\b1\b/)
    assert.match(await theirs.innerText(), /\b1\b/)
  },
)

scenario('agent policy: an admin denies a team space, an agent is refused there, and the space says so', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { token } = await api(context, 'POST', '/api/workspaces/1/tokens', { name: 'space check' })
  const made = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Finance' })
  const write = { space_id: made.id, path: 'note.md', content: 'hello' }
  const spaceBox = () =>
    page.getByRole('group', { name: 'Team spaces the agent may not use' }).getByRole('checkbox', { name: 'Finance' })

  assert.doesNotMatch(await callTool(context, token, 'write_doc', write), /agent_space_denied/)

  await page.goto('/w/1/admin/agent-policy')
  await page.getByRole('heading', { name: 'Agent policy', level: 1 }).waitFor()
  await spaceBox().waitFor()
  assert.equal(await spaceBox().isChecked(), false)
  await spaceBox().check()
  await page.getByRole('button', { name: 'Save the limits' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('The limits were saved.').waitFor()

  await page.reload()
  await page.getByRole('heading', { name: 'Agent policy', level: 1 }).waitFor()
  await spaceBox().waitFor()
  assert.equal(await spaceBox().isChecked(), true)

  assert.match(await callTool(context, token, 'write_doc', write), /agent_space_denied/)

  await page.goto('/w/1/admin/spaces')
  await page.getByRole('button', { name: 'Manage Finance' }).click()
  const dialog = page.getByRole('dialog', { name: 'Finance' })
  await dialog.getByText('Agents may not use this space.').waitFor()
  await dialog.getByRole('link', { name: 'See the agent policy' }).click()
  await page.waitForURL('**/w/1/admin/agent-policy')
  await spaceBox().waitFor()

  await spaceBox().uncheck()
  await page.getByRole('button', { name: 'Save the limits' }).click()
  await page.getByRole('region', { name: 'Notifications' }).getByText('The limits were saved.').waitFor()
  assert.doesNotMatch(await callTool(context, token, 'write_doc', write), /agent_space_denied/)
})

scenario('agent policy: a member has neither screen and the API refuses them', async (s) => {
  const { context, browser } = s
  await setUp(s)
  const invite = await api(context, 'POST', '/api/workspaces/1/invites', { email: 'bob@example.com', role: 'member' })
  const bob = await browser.newContext({ baseURL: s.base, viewport: { width: 1280, height: 900 } })
  try {
    await api(bob, 'POST', '/api/invites/accept', { token: invite.token, name: 'Bob', password: owner.password })
    const theirs = await bob.newPage()
    await theirs.goto('/w/1/settings/profile')
    await theirs.getByRole('navigation', { name: 'Settings' }).waitFor()
    assert.equal(await theirs.getByRole('navigation', { name: 'Workspace admin' }).count(), 0)
    assert.equal(await theirs.getByRole('link', { name: 'Agent policy' }).count(), 0)

    for (const [path, landing] of [
      ['/w/1/admin/agent-policy', '**/w/1/settings/profile'],
      ['/w/1/admin/agent-activity', '**/w/1/settings/agent-activity'],
    ]) {
      await theirs.goto(path)
      await theirs.waitForURL(landing)
      assert.equal(await theirs.getByRole('heading', { name: /^Agent (policy|activity)$/ }).count(), 0)
    }

    for (const [path, method] of [
      ['/api/workspaces/1/agent-policy', 'GET'],
      ['/api/workspaces/1/agent-activity/view', 'POST'],
      ['/api/workspaces/1/agent-activity/settings', 'GET'],
      ['/api/workspaces/1/agent-activity/settings', 'PUT'],
    ]) {
      const data = method === 'PUT' ? { by_name: true, members_told: true } : {}
      const res = await bob.request.fetch(path, method === 'GET' ? {} : { method, data })
      assert.equal(res.status(), 403, path)
      assert.equal((await res.json()).code, 'admin_only')
    }
  } finally {
    await bob.close()
  }
})

scenario(
  'agent activity: a member is told at first use and when the view by name changes, and sees their own counts',
  async (s) => {
    const { context, browser } = s
    await setUp(s)
    const invite = await api(context, 'POST', '/api/workspaces/1/invites', { email: 'bob@example.com', role: 'member' })
    const bob = await browser.newContext({ baseURL: s.base, viewport: { width: 1280, height: 900 } })
    try {
      await api(bob, 'POST', '/api/invites/accept', { token: invite.token, name: 'Bob', password: owner.password })
      const { token } = await api(bob, 'POST', '/api/workspaces/1/tokens', { name: 'own counts' })
      await callTool(bob, token, 'list_spaces', {})
      const theirs = await bob.newPage()
      const notice = theirs.locator('.ui-notice', { hasText: 'What your workspace’s admins see' })
      const confirm = notice.getByRole('button', { name: 'Got it' })

      await theirs.goto('/w/1/conversations')
      await notice.getByText('what everyone’s agents did together').waitFor()
      await notice.getByRole('button', { name: 'Details' }).click()
      await notice.getByText('The view by name is off in this workspace').waitFor()
      await notice.getByText('kept for 400 days').waitFor()
      await confirm.click()
      await notice.waitFor({ state: 'detached' })

      await api(context, 'PUT', '/api/workspaces/1/agent-activity/settings', { by_name: true, members_told: true })
      await theirs.reload()
      await notice.getByText('what your agents did, and your spending, by name').waitFor()
      await notice.getByRole('button', { name: 'Details' }).click()
      await notice.getByText('The view by name is on in this workspace').waitFor()
      await notice.getByRole('link', { name: 'See your own counts' }).click()
      await theirs.getByRole('heading', { name: 'Your agent activity', level: 1 }).waitFor()
      const tools = theirs.getByRole('table', { name: 'Tools used' })
      for (let tries = 0; (await tools.count()) === 0 && tries < 20; tries++) {
        await theirs.waitForTimeout(1000)
        await theirs.getByRole('button', { name: 'Refresh' }).click()
      }
      await tools.getByText('list_spaces').waitFor()
      assert.equal(await theirs.getByText(owner.name, { exact: true }).count(), 0)
      const { member } = await api(bob, 'GET', '/api/workspaces/1/agent-activity/me')
      const { members } = await api(context, 'POST', '/api/workspaces/1/agent-activity/view', {})
      assert.deepEqual(
        member,
        members.find((m) => m.name === 'Bob'),
      )
    } finally {
      await bob.close()
    }
  },
)
