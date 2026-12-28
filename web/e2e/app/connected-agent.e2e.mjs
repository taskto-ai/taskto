import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { createServer } from 'node:http'
import { api, scenario, setUp } from '../support.mjs'

const issuer = 'https://workspace.example'
const resource = `${issuer}/mcp`
const CHOICES = ['Write documents', 'Use boards', 'Use apps']
const SIZES = [
  { width: 1280, height: 900 },
  { width: 390, height: 844 },
  { width: 320, height: 640 },
]

async function agentListener() {
  let arrived
  const answer = new Promise((resolve) => {
    arrived = resolve
  })
  const listener = createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1')
    if (url.pathname === '/callback') arrived(url.searchParams)
    res.writeHead(200, { 'Content-Type': 'text/html' }).end('<h1>Back in the agent</h1>')
  })
  await new Promise((resolve) => listener.listen(0, '127.0.0.1', resolve))
  return {
    answer,
    callback: `http://127.0.0.1:${listener.address().port}/callback`,
    close: () => listener.close(),
  }
}

async function toolNames(base, token) {
  const res = await fetch(`${base}/mcp`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
    },
    body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list' }),
  })
  assert.equal(res.status, 200)
  return (await res.json()).result.tools.map((tool) => tool.name)
}

scenario(
  'an agent connected in the browser gets only what was ticked on the approval page',
  async (s) => {
    const { page, context, base } = s
    await setUp(s)
    const agent = await agentListener()
    try {
      const registered = await fetch(`${base}/oauth/register`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ client_name: 'Laptop agent', redirect_uris: [agent.callback] }),
      })
      const { client_id } = await registered.json()
      const verifier = randomBytes(32).toString('base64url')
      const query = new URLSearchParams({
        client_id,
        redirect_uri: agent.callback,
        resource,
        response_type: 'code',
        code_challenge: createHash('sha256').update(verifier).digest('base64url'),
        code_challenge_method: 'S256',
        boards: 'true',
        apps: 'true',
      })
      await page.goto(`/oauth/authorize?${query}`)
      const group = page.getByRole('region', { name: 'Documents, boards and apps' })
      await group.waitFor()
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        for (const size of SIZES) {
          await page.setViewportSize(size)
          const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
          assert.ok(wide <= 0, `${size.width}px in ${colorScheme} is ${wide}px too wide`)
        }
      }
      await page.setViewportSize(SIZES[0])
      for (const name of CHOICES) assert.equal(await group.getByRole('switch', { name }).isChecked(), false, name)
      await group.getByRole('switch', { name: 'Use boards' }).check()
      await page.getByRole('button', { name: 'Allow access' }).click()
      const code = (await agent.answer).get('code')
      const exchanged = await fetch(`${base}/oauth/token`, {
        method: 'POST',
        body: new URLSearchParams({
          grant_type: 'authorization_code',
          client_id,
          redirect_uri: agent.callback,
          resource,
          code,
          code_verifier: verifier,
        }),
      })
      assert.equal(exchanged.status, 200)
      const names = await toolNames(base, (await exchanged.json()).access_token)
      assert.ok(names.includes('list_boards') && names.includes('create_card'), names.join(' '))
      for (const name of ['write_doc', 'read_doc', 'list_apps', 'run_app_action']) {
        assert.ok(!names.includes(name), `${name} was not chosen`)
      }
      const me = await api(context, 'GET', '/api/me')
      const { tokens } = await api(context, 'GET', `/api/workspaces/${me.workspaces[0].id}/tokens`)
      assert.equal(tokens.length, 1)
      assert.equal(tokens[0].assistant.boards, true)
      assert.equal(tokens[0].assistant.write_docs, undefined)

      await page.goto(`/w/${me.workspaces[0].id}/settings/tokens`)
      const row = page.getByRole('listitem').filter({ hasText: 'Laptop agent' })
      await row.getByText('may use boards').waitFor()
      assert.equal(await row.getByText('may write documents').count(), 0)
    } finally {
      agent.close()
    }
  },
  { serverArgs: ['-public-url', issuer] },
)
