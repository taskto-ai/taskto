import assert from 'node:assert/strict'
import { pairComputer, terminalServer, withComputer } from '../computer.mjs'
import { api, owner, scenario, setUp, splitFromMenu } from '../support.mjs'

const NAME = 'Studio laptop'
const reach = (folder) => `This terminal starts in ${folder}. It can reach everything your account can on ${NAME}.`

scenario(
  'computer terminal: turned on at a real computer and in Settings, opened from the desk in a chosen folder, resumed, and ended in both languages',
  (s) => withComputer(s, flow),
  { serverArgs: terminalServer },
)

scenario(
  'computer terminal: a split beside it shows both panes, and the shell’s width follows the divider both ways',
  (s) => withComputer(s, widths),
  { serverArgs: terminalServer },
)

async function flow(s, computer) {
  const { page, context, browser, base, messages } = s
  await setUp(s)
  await pairComputer(s, computer, { name: NAME, password: owner.password })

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

async function widths(s, computer) {
  const { page, messages } = s
  await page.setViewportSize({ width: 1280, height: 900 })
  await setUp(s)
  await pairComputer(s, computer, { name: NAME, password: owner.password })
  computer.run('terminal', 'on')
  await page.getByRole('button', { name: `Terminal ${NAME}` }).click()
  const settings = page.getByRole('dialog', { name: `Terminal on ${NAME}` })
  await settings.getByLabel('Your password').fill(owner.password)
  await settings.getByRole('button', { name: 'Turn on' }).click()
  await settings.getByRole('button', { name: 'Turn off' }).waitFor()
  await settings.getByRole('button', { name: 'Done' }).click()

  await page.goto('/w/1/home')
  await page.getByRole('button', { name: 'Terminal on a computer…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Open a terminal on your computer' })
  await dialog.getByLabel('Your password').fill(owner.password)
  await dialog.getByRole('button', { name: 'Open terminal' }).click()
  const terminal = page.getByRole('region', { name: `Terminal on ${NAME}` })
  await terminal.getByRole('button', { name: 'End terminal' }).waitFor()
  await terminal.getByRole('button', { name: 'Read the terminal aloud with a screen reader' }).click()

  const columns = async (step, fits) => {
    let last
    for (let i = 0; i < 20; i++) {
      const mark = `${step}${i}`
      await terminal.getByRole('textbox', { name: `Terminal on ${NAME}` }).focus()
      await page.keyboard.type(`echo "${mark}:$(stty size):"`)
      await page.keyboard.press('Enter')
      const line = terminal.locator('.xterm-accessibility-tree').getByText(new RegExp(`^${mark}:\\d+ \\d+:$`))
      last = Number((await line.textContent()).match(/ (\d+):$/)[1])
      if (fits(last)) return last
      await page.waitForTimeout(200)
    }
    assert.fail(`${step}: the shell still has ${last} columns`)
  }
  const boxes = async () => {
    const grid = await page.locator('.desk-grid').boundingBox()
    const cells = await page.locator('.desk-cell').all()
    return { grid, cells: await Promise.all(cells.map((cell) => cell.boundingBox())) }
  }
  const shares = async (step, share) => {
    const { grid, cells } = await boxes()
    assert.equal(cells.length, 2, step)
    assert.ok(Math.abs(cells[0].width / grid.width - share) < 0.02, `${step}: ${JSON.stringify({ grid, cells })}`)
    assert.ok(cells[1].x + cells[1].width <= grid.x + grid.width + 1, `${step}: the second pane is out of sight`)
  }
  const drag = async (share) => {
    const { grid } = await boxes()
    const bar = await page.getByRole('separator', { name: 'Resize panes' }).boundingBox()
    const y = bar.y + bar.height / 2
    await page.mouse.move(bar.x, y)
    await page.mouse.down()
    await page.mouse.move(grid.x + grid.width * share, y, { steps: 8 })
    await page.mouse.up()
  }

  const whole = await columns('whole', (n) => n > 90)
  await splitFromMenu(page)
  await page.getByRole('separator', { name: 'Resize panes' }).waitFor()
  await shares('split', 0.5)
  const half = await columns('split', (n) => n < whole * 0.6)
  await drag(0.7)
  await shares('wider', 0.7)
  const wide = await columns('wider', (n) => n > half * 1.2)
  await drag(0.4)
  await shares('narrower', 0.4)
  await columns('narrower', (n) => n < half && n < wide * 0.7)

  assert.deepEqual(
    messages.filter((m) => m.startsWith('pageerror')),
    [],
  )
}
