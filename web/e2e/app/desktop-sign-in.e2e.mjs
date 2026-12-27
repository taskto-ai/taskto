import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { createServer } from 'node:http'
import { owner, scenario, setUp } from '../support.mjs'

const secret = () => randomBytes(32).toString('base64url')

async function appListener(base) {
  let arrived
  const answer = new Promise((resolve) => {
    arrived = resolve
  })
  const listener = createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1')
    if (url.pathname === '/signin') arrived(url.searchParams)
    res.writeHead(303, { Location: `${base}/desktop/done` }).end()
  })
  await new Promise((resolve) => listener.listen(0, '127.0.0.1', resolve))
  return { answer, port: listener.address().port, close: () => listener.close() }
}

scenario('a sign-in in the browser is handed to the desktop app once', async (s) => {
  const { page, browser, base } = s
  await setUp(s)

  const verifier = secret()
  const state = secret()
  const challenge = createHash('sha256').update(verifier).digest('base64url')
  const app = await appListener(base)
  const system = await browser.newContext({ baseURL: base })
  const window = await browser.newContext({ baseURL: base })
  try {
    const tab = await system.newPage()
    await tab.goto(`/desktop/sign-in#challenge=${challenge}&state=${state}&port=${app.port}`)
    await tab.getByLabel('Email').fill(owner.email)
    await tab.getByLabel('Password', { exact: true }).fill(owner.password)
    await tab.getByRole('button', { name: 'Sign in' }).click()
    await tab.getByRole('heading', { name: 'Sign in to the desktop app' }).waitFor()
    await tab.getByRole('button', { name: 'Sign in to the app' }).click()
    const answer = await app.answer
    assert.equal(answer.get('state'), state)
    await tab.getByRole('heading', { name: 'Go back to the app' }).waitFor()

    const exchange = `/desktop/exchange#code=${answer.get('code')}&verifier=${verifier}`
    const view = await window.newPage()
    await view.goto(exchange)
    const yes = view.getByRole('button', { name: `Sign in as ${owner.email}` })
    await yes.waitFor()
    assert.equal(new URL(view.url()).hash, '')
    await yes.click()
    await view.getByRole('navigation', { name: 'Sections' }).waitFor()
    await view.reload()
    await view.getByRole('navigation', { name: 'Sections' }).waitFor()

    await page.goto(exchange)
    await page.getByRole('alert').getByText('already used').waitFor()
  } finally {
    app.close()
    await system.close()
    await window.close()
  }
})
