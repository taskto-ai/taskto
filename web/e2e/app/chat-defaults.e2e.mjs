import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const scripted = {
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
const preferences = `${workspace}/chat-preferences`
const makeAgent = (context, title, name) =>
  api(context, 'POST', '/api/me/workspaces/1/agents', {
    name,
    title,
    description: `${title} for quotes`,
    icon: 'file',
    instructions: 'Answer briefly.',
    skills_mode: 'all',
    skill_ids: [],
    enabled: true,
  })

async function openDefaults(page) {
  await page.goto('/w/1/settings/chat-defaults')
  await page.getByRole('heading', { name: 'Chat defaults', level: 1 }).waitFor()
}

const chatOf = (page) => Number(new URL(page.url()).pathname.split('/').at(-1))

async function firstMessage(page, text) {
  await page.getByPlaceholder('Message the agent').fill(text)
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await page.waitForURL(/\/conversations\/\d+$/)
  return chatOf(page)
}

async function allowAll(context, value) {
  const { updated_at: _, ...policy } = await api(context, 'GET', `${workspace}/agent-policy`)
  await api(context, 'PUT', `${workspace}/agent-policy`, { ...policy, allow_all: value })
}

const permission = (page, now) => page.getByRole('button', { name: `Permissions: ${now}` })
const told = (page, text) => page.getByRole('region', { name: 'Notifications' }).getByText(text).first().waitFor()

scenario(
  'chat defaults: an agent kept for new chats answers the next one, and stays after a reload',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const sales = await makeAgent(context, 'Sales helper', 'sales-helper')

    await page.goto('/w/1/conversations')
    await page.getByRole('button', { name: 'Choose an agent, currently Standard assistant' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Sales helper' }).click()
    await page.getByRole('button', { name: 'Choose an agent, currently Sales helper' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Use for new chats' }).click()
    await page.getByText('Sales helper is used for new chats.').waitFor()
    assert.equal((await api(context, 'GET', preferences)).agent_id, sales.id)

    await openDefaults(page)
    const agent = page.getByRole('combobox', { name: 'Agent', exact: true })
    await agent.getByRole('option', { name: 'Sales helper' }).waitFor({ state: 'attached' })
    assert.equal(await agent.inputValue(), String(sales.id))
    await page.getByRole('combobox', { name: 'Show agent activity' }).selectOption('hidden')
    await told(page, 'Saved.')
    await page.reload()
    await page.getByRole('heading', { name: 'Chat defaults', level: 1 }).waitFor()
    assert.equal(await page.getByRole('combobox', { name: 'Show agent activity' }).inputValue(), 'hidden')

    await page.goto('/w/1/home')
    await page.getByRole('button', { name: 'Choose an agent, currently Sales helper' }).waitFor()
    const chat = await firstMessage(page, 'Hello there')
    const agentOf = async () => (await api(context, 'GET', `${workspace}/conversations/${chat}`)).agent?.title
    assert.equal(await agentOf(), 'Sales helper')
    await page.reload()
    await page.getByText('Hello there').first().waitFor()
    assert.equal(await agentOf(), 'Sales helper')
  },
  scripted,
)

scenario(
  'chat defaults: allowing everything asks first, reaches the next chat, and gives way to a policy of never',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const permissionOf = async (chat) =>
      (await api(context, 'GET', `${workspace}/conversations/${chat}`)).cli_permissions
    await openDefaults(page)
    const permissions = page.getByRole('combobox', { name: 'Permissions', exact: true })
    const question = page.getByRole('alertdialog', { name: 'Let every new chat act without asking?' })

    await permissions.selectOption('allow_all')
    await question.getByText('This covers every new chat you start in this workspace').waitFor()
    await question.getByRole('button', { name: 'Cancel' }).click()
    await question.waitFor({ state: 'detached' })
    assert.equal(await permissions.inputValue(), 'ask')
    assert.equal((await api(context, 'GET', preferences)).cli_permissions, 'ask')

    await permissions.selectOption('allow_all')
    await question.getByRole('button', { name: 'Allow everything in new chats' }).click()
    await told(page, 'Saved.')
    assert.equal((await api(context, 'GET', preferences)).cli_permissions, 'allow_all')

    await page.setViewportSize({ width: 1024, height: 900 })
    await page.goto('/w/1/conversations')
    await permission(page, 'Acts without asking').waitFor()
    const cut = await page
      .locator('.ui-chat-toolbar-chip .ui-menu-button-value, .ui-chat-profile .ui-button-label')
      .evaluateAll((all) => all.filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.textContent))
    assert.deepEqual(cut, [], 'every chip of the message box can be read')
    const open = await firstMessage(page, 'Hello there')
    assert.equal(await permissionOf(open), 'allow_all')
    await page.reload()
    await permission(page, 'Acts without asking').waitFor()
    await permission(page, 'Acts without asking').focus()
    await page.keyboard.press('Enter')
    await page.getByRole('menu').getByText('If a coding agent answers here, it runs commands').waitFor()
    await page.keyboard.press('Escape')

    await page.goto('/w/1/admin/agent-policy')
    await page.getByRole('combobox', { name: 'Acting without asking' }).selectOption('never')
    await page.getByRole('button', { name: 'Save the limits' }).click()
    await told(page, 'The limits were saved.')

    await openDefaults(page)
    const denied = page.getByText('policy doesn’t let chats act without asking')
    await denied.waitFor()
    assert.equal(
      await permissions.evaluate((el) => el.selectedOptions[0].textContent),
      'Asks (act without asking not in force)',
    )
    await page.goto('/w/1/conversations')
    await denied.waitFor()
    assert.equal(await permission(page, 'Acts without asking').count(), 0)
    const asked = await firstMessage(page, 'Hello again')
    assert.equal(await permissionOf(asked), 'ask')
    await page.reload()
    await page.getByText('Hello again').first().waitFor()
    assert.equal(await denied.count(), 0, 'the box said why before the message was sent')

    await page.goto('/w/1/conversations')
    await page.getByRole('button', { name: 'New', exact: true }).click()
    await page.waitForURL(/\/conversations\/\d+$/)
    const unboxed = chatOf(page)
    await denied.waitFor()
    await page.reload()
    await denied.waitFor()

    await page.goto('/w/1/conversations')
    await denied.waitFor()
    await allowAll(context, 'owner_may')
    const raced = await firstMessage(page, 'Hello once more')
    assert.equal(await permissionOf(raced), 'ask', 'a chat shown as asking asks')
    await api(context, 'PATCH', `${workspace}/conversations/${unboxed}`, { cli_permissions: 'allow_all' })
    await page.goto(`/w/1/conversations/${unboxed}`)
    await permission(page, 'Acts without asking').waitFor()
    assert.equal(await denied.count(), 0, 'a chat that allows everything does not say it asks')
    await allowAll(context, 'never')

    await openDefaults(page)
    await permissions.selectOption('ask')
    await denied.waitFor({ state: 'detached' })
    await permissions.selectOption('allow_all')
    await question.getByRole('button', { name: 'Allow everything in new chats' }).click()
    await page.getByRole('alert').getByText('agent policy doesn’t let anyone allow everything').waitFor()
    assert.equal((await api(context, 'GET', preferences)).cli_permissions, 'ask')
  },
  scripted,
)

for (const scheme of ['light', 'dark']) {
  scenario(
    `chat defaults: the page fits a 320px touch phone with 20px text, ${scheme}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.emulateMedia({ colorScheme: scheme })
      await openDefaults(page)
      await page.addStyleTag({ content: 'html { font-size: 20px }' })
      const wide = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      )
      assert.ok(wide <= 0, `the page scrolls sideways by ${wide}px`)
      assert.deepEqual(await smallTargets(page, '.chat-default select, .chat-default button'), [])
    },
    { viewport: { width: 320, height: 700 }, touch: true },
  )
}
