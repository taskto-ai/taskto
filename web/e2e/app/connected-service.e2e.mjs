import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { delimiter, join } from 'node:path'
import { scenario, setUp } from '../support.mjs'

const opencode = `#!/bin/sh
case "$*" in
"auth list --standalone --format json") printf '%s' '[]' ;;
"acp")
  IFS= read -r req
  printf '%s\\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
  IFS= read -r req
  printf '%s\\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_free"}}'
  IFS= read -r req
  printf '%s\\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_free","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Answered by the free models."}}}}'
  printf '%s\\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn","usage":{"inputTokens":6,"outputTokens":2}}}'
  ;;
*) exit 1 ;;
esac
`

async function startService() {
  const asked = []
  const server = createServer(async (req, res) => {
    if (req.method === 'GET') return res.end(JSON.stringify({ data: [{ id: 'small' }] }))
    let body = ''
    for await (const chunk of req) body += chunk
    asked.push(JSON.parse(body))
    res.setHeader('Content-Type', 'text/event-stream')
    const event = (delta, finish_reason) =>
      res.write(
        `data: ${JSON.stringify({ id: 'x', object: 'chat.completion.chunk', choices: [{ index: 0, delta, finish_reason }] })}\n\n`,
      )
    event({ role: 'assistant', content: 'Answered by the connected service.' }, null)
    event({}, 'stop')
    res.end('data: [DONE]\n\n')
  })
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve))
  return {
    address: `http://127.0.0.1:${server.address().port}/v1`,
    asked,
    stop: () => {
      server.closeAllConnections()
      server.close()
    },
  }
}

const checklist = (page) => page.getByRole('region', { name: 'Set up your workspace' })
const serviceStep = (page) => checklist(page).getByRole('listitem').filter({ hasText: 'Connect an AI service' })

async function ask(page, text, answer) {
  await page.goto('/w/1/conversations')
  await page.getByLabel('Message', { exact: true }).fill(text)
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await page.waitForURL(/\/conversations\/\d+$/)
  await page.getByText(answer).first().waitFor({ timeout: 60_000 })
  return Number(new URL(page.url()).pathname.split('/').at(-1))
}

async function askAgain(page, id, text, answer) {
  await page.goto(`/w/1/conversations/${id}`)
  await page.getByText(answer).first().waitFor()
  await page.getByLabel('Message', { exact: true }).fill(text)
  await page.getByRole('button', { name: 'Send', exact: true }).click()
  await page.getByText(answer).nth(1).waitFor({ timeout: 60_000 })
}

async function flow(s, service) {
  const { page, messages } = s
  await setUp(s)
  await page.goto('/w/1/home')
  const step = serviceStep(page)
  await step.getByText('OpenCode’s free models, an outside service', { exact: false }).waitFor()
  await step.getByText('To do', { exact: true }).waitFor({ state: 'attached' })
  const first = await ask(page, 'Hello', 'Answered by the free models.')

  await page.goto('/w/1/home')
  await step.getByRole('link', { name: 'Connect a service' }).click()
  await page.getByRole('button', { name: 'Add an AI service' }).first().click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name', { exact: true }).fill('Team service')
  await dialog.getByLabel('Address of the AI service').fill(service.address)
  await dialog.getByLabel('Models', { exact: true }).fill('small')
  await dialog
    .getByRole('button', { name: /^(Add|Save)/ })
    .last()
    .click()
  await dialog.waitFor({ state: 'detached' })

  await ask(page, 'Hello again', 'Answered by the connected service.')
  assert.equal(service.asked.at(-1).model, 'small')
  const calls = service.asked.length
  await askAgain(page, first, 'And now?', 'Answered by the free models.')
  assert.equal(service.asked.length, calls)

  await page.goto('/w/1/home')
  await step.getByText('Done', { exact: true }).waitFor({ state: 'attached' })
  assert.equal(await step.getByText('free models', { exact: false }).count(), 0)
  assert.deepEqual(
    messages.filter((m) => m.startsWith('pageerror')),
    [],
  )
}

scenario(
  'connected service: the setup list says chats run on the free models, and new chats move once a service is connected',
  async (s) => {
    const service = await startService()
    try {
      await flow(s, service)
    } finally {
      service.stop()
    }
  },
  {
    serverArgs: [
      '-agent',
      '-cli-workers',
      'local',
      '-provider-egress-workspace',
      'any',
      ...(process.env.TASKTO_UNSAFE_PRIVILEGED_AGENTS === 'true' ? ['-unsafe-privileged-agents'] : []),
    ],
    serverEnv: (dir) => {
      writeFileSync(join(dir, 'opencode'), opencode, { mode: 0o755 })
      return { PATH: `${dir}${delimiter}${process.env.PATH}` }
    },
  },
)
