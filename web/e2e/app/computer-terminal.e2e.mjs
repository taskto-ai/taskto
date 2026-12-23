import assert from 'node:assert/strict'
import { startComputer } from '../computer.mjs'
import { api, owner, scenario, setUp } from '../support.mjs'

const NAME = 'Studio laptop'
const reach = (folder) => `This terminal starts in ${folder}. It can reach everything your account can on ${NAME}.`

scenario(
  'computer terminal: turned on at a real computer and in Settings, opened from the desk in a chosen folder, resumed, and ended in both languages',
  async (s) => {
    const computer = startComputer()
    if (computer.why) {
      assert.notEqual(process.env.GITHUB_ACTIONS, 'true', computer.why)
      s.skip(computer.why)
      return
    }
    try {
      await flow(s, computer)
    } catch (e) {
      console.error(`the computer's log:\n${computer.logs()}`)
      throw e
    } finally {
      await computer.remove()
    }
  },
  { serverArgs: ['-paired-computers', '-computer-terminals'] },
)

async function flow(s, computer) {
  const { page, context, browser, base, messages } = s
  await setUp(s)
  await page.goto('/w/1/settings/computers')
  await page.getByRole('button', { name: 'Pair a computer' }).first().click()
  await page.getByLabel('Your password').fill(owner.password)
  await page.getByRole('button', { name: 'Make a code' }).click()
  const code = await page.getByRole('dialog').getByRole('status').locator('code').innerText()
  computer.run('pair', '--server', base, '--code', code, '--name', NAME)
  computer.run('folder', 'add', computer.folder)
  computer.serve()
  await page.getByRole('button', { name: 'Done' }).click()
  await page.getByRole('button', { name: `Check and accept ${NAME}` }).click()
  await page.getByRole('checkbox', { name: 'Home' }).check()
  await page.getByRole('dialog').getByLabel('Your password').fill(owner.password)
  await page.getByRole('button', { name: 'Accept this computer' }).click()
  await page.getByText('Online', { exact: true }).waitFor()

  await page.getByRole('button', { name: `Terminal ${NAME}` }).click()
  const settings = page.getByRole('dialog', { name: `Terminal on ${NAME}` })
  await settings.getByText(/\/taskto node terminal on$/).waitFor()
  await settings.getByText(/whoever controls the server could read it/).waitFor()
  await settings.getByLabel('Your password').fill('not the password')
  await settings.getByRole('button', { name: 'Turn on' }).click()
  await settings.getByText('The current password is wrong.').waitFor()
  await settings.getByLabel('Your password').fill(owner.password)
  await settings.getByRole('button', { name: 'Turn on' }).click()
  await settings.getByRole('button', { name: 'Turn off' }).waitFor()
  await settings.getByRole('button', { name: 'Done' }).click()

  await page.goto('/w/1/home')
  await page.getByRole('button', { name: 'Terminal on a computer…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Open a terminal on your computer' })
  await dialog.getByText(`Terminals are off at ${NAME} itself`).waitFor()
  assert.equal(await dialog.getByRole('button', { name: 'Open terminal' }).isDisabled(), true)
  computer.run('terminal', 'on')
  await dialog.getByRole('button', { name: 'Check again' }).click()
  await dialog.getByLabel('Start in').selectOption({ label: 'Notes' })
  await dialog.getByText(reach('Notes')).waitFor()
  await dialog.getByLabel('Your password').fill(owner.password)
  await dialog.getByRole('button', { name: 'Open terminal' }).click()

  const terminal = page.getByRole('region', { name: `Terminal on ${NAME}` })
  const keys = terminal.getByRole('textbox', { name: `Terminal on ${NAME}` })
  const lines = terminal.locator('.xterm-accessibility-tree')
  await terminal.getByText(reach('Notes')).waitFor()
  await terminal.getByRole('button', { name: 'End terminal' }).waitFor()
  await terminal.getByRole('button', { name: 'Read the terminal aloud with a screen reader' }).click()
  const type = async (text) => {
    await keys.focus()
    await page.keyboard.type(text)
    await page.keyboard.press('Enter')
  }
  await type('echo "at:$(basename "$PWD")"')
  await lines.getByText('at:Notes', { exact: true }).waitFor()
  await type('cd .. && echo "up:$(ls -d Notes)"')
  await lines.getByText('up:Notes', { exact: true }).waitFor()
  await page.keyboard.press('Control+Shift+Enter')
  assert.equal(
    await terminal
      .getByRole('button', { name: 'Hide terminal' })
      .evaluate((button) => button === document.activeElement),
    true,
  )

  await page.reload()
  await page.getByRole('button', { name: 'Terminal', exact: true }).click()
  await page.getByRole('menuitem', { name: new RegExp(`^Resume \\w+ on ${NAME}$`) }).click()
  await lines.getByText('up:Notes', { exact: true }).waitFor()
  await terminal.getByText(reach('Notes')).waitFor()

  const other = await browser.newContext({ baseURL: base })
  await api(other, 'POST', '/api/login', { email: owner.email, password: owner.password })
  const [node] = (await api(other, 'GET', '/api/me/nodes')).nodes
  const seen = await api(other, 'GET', `/api/me/nodes/${node.id}/terminals`)
  assert.deepEqual(
    seen.terminals.map((x) => x.attachable),
    [false],
  )
  assert.equal(seen.password_needed, true)
  await other.close()

  await type('exit')
  await terminal.getByText('The terminal ended by itself, as it does after the command “exit”.').waitFor()

  await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
  await page.reload()
  await page.getByRole('button', { name: 'Terminal em um computador…' }).click()
  const pt = page.getByRole('dialog', { name: 'Abrir um terminal no seu computador' })
  await pt
    .getByText(`Este terminal começa em sua pasta pessoal. Ele alcança tudo o que a sua conta alcança em ${NAME}.`)
    .waitFor()
  assert.equal(await pt.getByLabel('Sua senha').count(), 0)
  await pt.getByRole('button', { name: 'Abrir terminal' }).click()
  const ptTerminal = page.getByRole('region', { name: `Terminal em ${NAME}` })
  await ptTerminal.getByRole('button', { name: 'Encerrar terminal' }).waitFor()
  computer.run('terminal', 'off')
  await ptTerminal.getByText(`Encerrado porque os terminais foram desativados em ${NAME}.`).waitFor()

  const stored = await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))
  assert.doesNotMatch(stored, /at:|up:|basename/)
  assert.deepEqual(
    messages.filter((m) => m.startsWith('pageerror')),
    [],
  )
}
