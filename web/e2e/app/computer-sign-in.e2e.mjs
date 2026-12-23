import assert from 'node:assert/strict'
import { pairComputer, terminalServer, withComputer } from '../computer.mjs'
import { api, owner, scenario, setUp } from '../support.mjs'

const NAME = 'Studio laptop'
const curiousClaude = `#!/bin/sh
if [ "$2" = status ]; then
  if [ -e "$CLAUDE_CONFIG_DIR/answered" ]; then echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit 0; fi
  echo '{"loggedIn":false}'
  exit 1
fi
if [ "$2" = login ]; then
  if [ ! -e "$CLAUDE_CONFIG_DIR/tried" ]; then : > "$CLAUDE_CONFIG_DIR/tried"; exit 1; fi
  printf 'Which theme do you want? '
  read theme
  [ "$theme" = dark ] || exit 0
  : > "$CLAUDE_CONFIG_DIR/answered"
fi
`

scenario(
  'computer sign-in: a coding agent that asks an unexpected question is signed in from the browser, in a terminal that runs only that',
  (s) => withComputer(s, flow),
  {
    serverArgs: [
      ...terminalServer,
      '-cli-workers',
      'local',
      ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    ],
  },
)

async function flow(s, computer) {
  const { page, context, messages } = s
  await setUp(s)
  computer.agent('claude', curiousClaude)
  await pairComputer(s, computer, { name: NAME, password: owner.password })
  computer.run('terminal', 'on')
  const [node] = (await api(context, 'GET', '/api/me/nodes')).nodes
  const account = async () =>
    (await api(context, 'GET', '/api/me/cli-accounts')).accounts.find((a) => a.id === 'claude')

  await page.goto('/w/1/settings/cli-accounts')
  const card = page.getByRole('region', { name: 'Claude Code', exact: true })
  await card.getByLabel('Runs on').selectOption({ label: NAME })
  await card.getByRole('button', { name: /^Connect/ }).click()
  await card.getByText('The coding agent ended the sign-in without accepting it.').waitFor()
  await card.getByRole('button', { name: 'Sign in in a terminal' }).click()
  await card.getByText(`Terminals on ${NAME} are off in taskto.ai.`).waitFor()
  await api(context, 'PUT', `/api/me/nodes/${node.id}/terminal`, { on: true, password: owner.password })
  await card.locator('form').getByRole('button', { name: 'Check again' }).click()

  const terminal = card.getByRole('region', { name: `Sign in to Claude Code on ${NAME}` })
  const lines = terminal.locator('.xterm-accessibility-tree')
  const answer = async (text) => {
    await terminal.getByRole('button', { name: 'End terminal' }).waitFor()
    const aloud = terminal.getByRole('button', { name: 'Read the terminal aloud with a screen reader' })
    if ((await aloud.getAttribute('aria-pressed')) !== 'true') await aloud.click()
    await lines.getByText('Which theme do you want?').waitFor()
    await terminal.getByRole('textbox').focus()
    await page.keyboard.type(text)
    await page.keyboard.press('Enter')
  }
  await card.getByLabel('Your password').fill(owner.password)
  await card.getByRole('button', { name: 'Start signing in' }).click()
  await answer('no idea')
  await terminal.getByText('The sign-in command has ended.').waitFor()
  await card.getByText(`Claude Code still isn’t signed in on ${NAME}.`).waitFor()
  assert.notEqual((await account())?.state, 'connected')

  await terminal.getByRole('button', { name: 'Hide terminal' }).click()
  await card.getByRole('button', { name: 'Sign in in a terminal' }).click()
  assert.equal(await card.getByLabel('Your password').count(), 0)
  await card.getByRole('button', { name: 'Start signing in' }).click()
  await answer('dark')
  await card.getByText('Connected', { exact: true }).waitFor()
  const saved = await account()
  assert.deepEqual([saved.state, saved.node_id], ['connected', node.id])
  assert.deepEqual((await api(context, 'GET', `/api/me/nodes/${node.id}/terminals`)).terminals, [])
  assert.deepEqual(
    messages.filter((m) => m.startsWith('pageerror')),
    [],
  )
}
