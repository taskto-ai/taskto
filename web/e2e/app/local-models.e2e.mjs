import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { fileURLToPath } from 'node:url'
import { pairComputer, withComputer } from '../computer.mjs'
import { api, owner, scenario, setUp } from '../support.mjs'

const NAME = 'Studio laptop'
const file = (path) => fileURLToPath(new URL(path, import.meta.url))
const model = (key, context) => ({
  type: 'llm',
  key,
  max_context_length: 131072,
  loaded_instances: [{ config: { context_length: context } }],
  capabilities: { trained_for_tool_use: true },
})

async function startProgram() {
  const asked = []
  const server = createServer(async (req, res) => {
    if (`${req.method} ${req.url}` === 'GET /api/v1/models') {
      res.end(JSON.stringify({ models: [model('large', 65536), model('small', 8192)] }))
      return
    }
    let body = ''
    for await (const chunk of req) body += chunk
    asked.push(JSON.parse(body))
    res.setHeader('Content-Type', 'text/event-stream')
    const event = (delta, finish_reason) =>
      res.write(
        `data: ${JSON.stringify({ id: 'x', object: 'chat.completion.chunk', choices: [{ index: 0, delta, finish_reason }] })}\n\n`,
      )
    event({ role: 'assistant', content: 'Answered on this laptop.' }, null)
    event({}, 'stop')
    res.end('data: [DONE]\n\n')
  })
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  return {
    address: `127.0.0.1:${server.address().port}`,
    asked,
    stop: () => {
      server.closeAllConnections()
      server.close()
    },
  }
}

scenario(
  'local models: a person turns on the models of a program on their computer and chats with one',
  (s) =>
    withComputer(s, async (_, computer) => {
      const program = await startProgram()
      try {
        await flow(s, computer, program)
      } finally {
        program.stop()
      }
    }),
  {
    serverArgs: [
      '-paired-computers',
      '-agent',
      '-cli-workers',
      'off',
      ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
      '-agent-entry',
      file('../../../agent/dist/test-entry.js'),
      '-agent-providers',
      file('../testdata/delegation.json'),
    ],
  },
)

async function flow(s, computer, program) {
  const { page, context, messages } = s
  await setUp(s)
  await pairComputer(s, computer, { name: NAME, password: owner.password })

  await page.getByRole('button', { name: `Models ${NAME}` }).click()
  const dialog = page.getByRole('dialog', { name: `Models on ${NAME}` })
  await dialog.getByText('node model set lmstudio').waitFor()
  assert.equal(await dialog.getByRole('button', { name: 'Turn on' }).count(), 0)

  computer.run('model', 'set', 'lmstudio', '--address', program.address)
  await dialog.getByRole('button', { name: 'Refresh' }).click()
  await dialog.getByText('The whole conversation is still kept on this server.', { exact: false }).waitFor()
  await dialog.getByLabel('Your password').fill(owner.password)
  await dialog.getByRole('button', { name: 'Turn on' }).click()
  await dialog.getByRole('button', { name: 'Turn off' }).waitFor()
  const list = dialog.getByRole('list', { name: `Models on ${NAME}` })
  await list.getByRole('listitem').filter({ hasText: 'large' }).getByText('Uses tools').waitFor()
  await list.getByRole('listitem').filter({ hasText: 'small' }).getByText('No tools').waitFor()
  await dialog.getByRole('button', { name: 'Done' }).click()

  await page.goto('/w/1/conversations')
  const message = page.getByLabel('Message', { exact: true })
  await message.fill('Say hello')
  await page.getByRole('button', { name: /^Model/ }).click()
  const own = page.getByRole('group', { name: `${NAME} (your computer)` })
  await own.getByRole('menuitemradio', { name: /^large/ }).waitFor()
  await own.getByRole('menuitemradio', { name: /^small.*No tools/ }).click()
  await page.getByRole('button', { name: `Model: small on ${NAME}` }).waitFor()
  await message.press('Enter')
  await page.getByText('Answered on this laptop.').first().waitFor()
  assert.equal(program.asked.at(-1).model, 'small')
  assert.equal(program.asked.at(-1).tools, undefined)

  const [node] = (await api(context, 'GET', '/api/me/nodes')).nodes
  await api(context, 'DELETE', `/api/me/nodes/${node.id}/model`)
  const { providers } = await api(context, 'GET', '/api/workspaces/1/models')
  assert.deepEqual(
    providers.filter((p) => p.scope === 'computer'),
    [],
  )
  assert.deepEqual(
    messages.filter((m) => m.startsWith('pageerror')),
    [],
  )
}
