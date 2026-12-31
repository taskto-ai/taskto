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

const controlName = 'Open screens and change settings via MCP desk agent'
const controlInput = `input[role=switch][aria-label="${controlName}"]`
const reachedOneWindow = /windows\\?":\s*1\b/

scenario(
  'an agent’s token opens a tab and runs a command in the open window only after its owner turns that on',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { token } = await api(context, 'POST', '/api/workspaces/1/tokens', { name: 'desk agent' })
    const toasts = page.getByRole('region', { name: 'Notifications' })
    const theme = () => page.evaluate(() => document.documentElement.dataset.theme ?? 'system')

    assert.match(await callTool(context, token, 'open_in_app', { screen: 'boards' }), /token_app_control_off/)
    assert.match(await callTool(context, token, 'run_app_command', { command: 'theme_dark' }), /token_app_control_off/)
    assert.equal(await theme(), 'system')

    await page.goto('/w/1/settings/tokens')
    const control = page.getByRole('switch', { name: controlName })
    await control.click()
    const question = page.getByRole('dialog')
    await question.getByText(/open tabs in the taskto.ai windows you have open/).waitFor()
    await question.getByLabel('Your password').fill(owner.password)
    await question.getByRole('button', { name: 'Allow' }).click()
    await page.locator(`${controlInput}:checked`).waitFor()
    await page.reload()
    await control.waitFor()
    assert.equal(await control.isChecked(), true)

    let ran = ''
    for (let tries = 0; !reachedOneWindow.test(ran) && tries < 20; tries++) {
      if (tries > 0) await page.waitForTimeout(500)
      ran = await callTool(context, token, 'run_app_command', { command: 'theme_dark' })
    }
    assert.match(ran, reachedOneWindow)
    await toasts.getByText('Your agent ran “Dark theme”').first().waitFor()
    assert.equal(await theme(), 'dark')

    assert.match(await callTool(context, token, 'open_in_app', { screen: 'apps' }), reachedOneWindow)
    await toasts.getByText('Your agent opened a tab').waitFor()
    const tabs = page.getByRole('tablist')
    await tabs.getByRole('tab', { name: 'Apps' }).waitFor()
    await page.getByRole('heading', { name: 'Apps', level: 1 }).waitFor()
    assert.equal(await tabs.getByRole('tab').count(), 2)
    assert.equal(context.pages().length, 1)

    const language = (tag) => page.waitForFunction((want) => document.documentElement.lang === want, tag)
    await language('en')
    assert.match(await callTool(context, token, 'update_my_settings', { locale: 'pt-BR' }), /pt-BR/)
    await language('pt-BR')
    await page.getByRole('link', { name: 'Quadros' }).waitFor()
    assert.match(await callTool(context, token, 'update_my_settings', { locale: 'en' }), /"en\\?"/)
    await language('en')
    await page.getByRole('link', { name: 'Boards' }).waitFor()

    await tabs.getByRole('tab', { name: 'Access tokens' }).click()
    await control.click()
    await page.locator(`${controlInput}:not(:checked)`).waitFor()
    assert.match(await callTool(context, token, 'open_in_app', { screen: 'boards' }), /token_app_control_off/)
    assert.equal(await tabs.getByRole('tab').count(), 2)
  },
)

scenario('chat defaults an agent changes show at once on the open page, and it can’t set the permission', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { token } = await api(context, 'POST', '/api/workspaces/1/tokens', { name: 'desk agent', app_control: true })
  await page.goto('/w/1/settings/chat-defaults')
  const effort = page.getByRole('combobox', { name: 'Effort', exact: true })
  const activity = page.getByRole('combobox', { name: 'Show agent activity' })
  await effort.waitFor()
  assert.equal(await effort.inputValue(), '')

  let ran = ''
  for (let tries = 0; !reachedOneWindow.test(ran) && tries < 20; tries++) {
    if (tries > 0) await page.waitForTimeout(500)
    ran = await callTool(context, token, 'run_app_command', { command: 'theme_dark' })
  }
  assert.match(ran, reachedOneWindow)

  const refused = await callTool(context, token, 'update_my_settings', {
    chat_defaults: { effort: 'low', cli_permissions: 'allow_all' },
  })
  assert.match(refused, /no tool sets the default permission/)
  const change = { chat_defaults: { effort: 'high', agent_activity: 'hidden' } }
  assert.match(await callTool(context, token, 'update_my_settings', change), /hidden/)
  await page.waitForFunction(() => [...document.querySelectorAll('select')].some((el) => el.value === 'hidden'))
  assert.equal(await effort.inputValue(), 'high')
  assert.equal(await activity.inputValue(), 'hidden')
  assert.equal(await page.getByRole('combobox', { name: 'Permissions', exact: true }).inputValue(), 'ask')
})
