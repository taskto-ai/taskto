import assert from 'node:assert/strict'
import { terminalServer, withComputer } from '../computer.mjs'
import { api, owner, scenario, setUp } from '../support.mjs'

const NAME = 'Studio laptop'
const HERE = `This computer: ${NAME}`
const claude = `#!/bin/sh
known="$CLAUDE_CONFIG_DIR/.credentials.json"
if [ "$1" = auth ] && [ "$2" = status ]; then
  if [ -e "$known" ]; then echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit 0; fi
  echo '{"loggedIn":false,"authMethod":"none"}'
  exit 1
fi
if [ "$1" = auth ] && [ "$2" = login ]; then
  echo "If the browser didn't open, visit: https://claude.com/cai/oauth/authorize?code=true&client_id=00000000-0000-4000-8000-000000000000&response_type=code&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback&code_challenge=fake&code_challenge_method=S256&state=fake"
  printf 'Paste code here if prompted > '
  read code
  [ "$code" = the-right-code ] || { echo 'OAuth error: Invalid code'; exit 1; }
  : > "$known"
  echo 'Login successful.'
  exit 0
fi
session=
while [ $# -gt 0 ]; do
  case "$1" in
    --session-id|--resume) session="$2"; shift ;;
    --version) echo '2.0.0 (Claude Code)'; exit 0 ;;
  esac
  shift
done
[ -n "$session" ] || exit 2
cat > /dev/null
[ -e "$known" ] || exit 1
echo '{"type":"system","subtype":"init","session_id":"'"$session"'","model":"fake"}'
echo '{"type":"assistant","session_id":"'"$session"'","parent_tool_use_id":null,"message":{"role":"assistant","model":"fake","content":[{"type":"text","text":"Hello from the login on this laptop."}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"Hello from the login on this laptop.","session_id":"'"$session"'","usage":{"input_tokens":1,"output_tokens":1}}'
`

scenario(
  'computer model choice: in the desktop app a person connects this computer, signs its coding agent in and gets a reply, all from the account menu',
  (s) => withComputer(s, flow),
  {
    serverArgs: [
      ...terminalServer,
      '-agent',
      '-cli-workers',
      'local',
      ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    ],
    contextOptions: { userAgent: 'Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0 taskto-desktop/1.0.0' },
  },
)

async function flow(s, computer) {
  const { page, context, base, messages } = s
  await setUp(s)
  computer.agent('claude', claude)
  await page.goto('/w/1/conversations')
  const message = page.getByLabel('Message', { exact: true })
  await message.fill('Say hello')
  const account = page.getByRole('button', { name: /^Account: (Automatic|Claude Code)$/ })
  await account.click()
  await page.getByRole('menuitem', { name: 'Connect this computer' }).click()

  const connect = page.getByRole('dialog', { name: 'Connect this computer' })
  await connect.getByLabel('Your password').fill(owner.password)
  await connect.getByRole('button', { name: 'Continue' }).click()
  const link = connect.getByRole('link', { name: 'Ask the app to connect' })
  const code = new URL(await link.getAttribute('href')).searchParams.get('code')
  await link.click()
  computer.acceptDockerGroup()
  computer.run('pair', '--server', base, '--code', code, '--name', NAME)
  computer.serve()

  const review = page.getByRole('dialog', { name: NAME })
  await review.getByLabel('Your password').fill(owner.password)
  assert.equal(await review.getByRole('checkbox', { name: 'Home' }).isChecked(), true)
  await review.getByRole('button', { name: 'Accept this computer' }).click()

  const here = page.getByRole('group', { name: HERE })
  await here.getByRole('menuitem', { name: /^Codex/ }).waitFor()
  await here.getByRole('menuitem', { name: /^Claude Code.*Not signed in/ }).click()

  const signIn = page.getByRole('dialog', { name: `Claude Code on ${NAME}` })
  await signIn.getByRole('button', { name: /^Sign in to Claude Code/ }).click()
  await signIn.getByRole('textbox').fill('the-right-code')
  await page.keyboard.press('Enter')
  await signIn.waitFor({ state: 'detached' })
  await page.getByRole('button', { name: 'Account: Claude Code' }).waitFor()

  await account.click()
  await here.getByRole('menuitemradio', { name: /^Claude Code/, checked: true }).waitFor()
  await page.keyboard.press('Escape')

  assert.equal(await message.inputValue(), 'Say hello')
  assert.deepEqual((await api(context, 'GET', '/api/workspaces/1/conversations')).conversations, [])
  await message.press('Enter')
  await page.getByText('Hello from the login on this laptop.').first().waitFor()

  computer.run('pause')
  const model = page.getByRole('button', { name: /^Model: Claude Code/ })
  await model.click()
  await here.getByRole('menuitem', { name: /^Paused/ }).click()
  const paused = page.getByRole('dialog', { name: `${NAME} is paused` })
  await paused.getByRole('button', { name: 'Check again' }).click()
  await paused.getByText('Nothing has changed yet.').waitFor()
  computer.run('resume')
  await paused.getByRole('button', { name: 'Check again' }).click()
  await here.getByRole('menuitemradio', { name: /^Claude Code/, checked: true }).waitFor()
  await page.keyboard.press('Escape')

  const [node] = (await api(context, 'GET', '/api/me/nodes')).nodes
  const saved = (await api(context, 'GET', '/api/me/cli-accounts')).accounts.find((a) => a.id === 'claude')
  assert.deepEqual([saved.state, saved.node_id], ['connected', node.id])
  assert.deepEqual(
    messages.filter((m) => m.startsWith('pageerror')),
    [],
  )
}
