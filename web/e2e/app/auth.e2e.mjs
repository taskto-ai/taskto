import assert from 'node:assert/strict'
import { owner, scenario, setUp } from '../support.mjs'

scenario('first-run setup creates the owner, and the owner can log out and back in', async (s) => {
  const { page, context, base } = s

  await page.goto('/')
  await page.getByRole('heading', { name: 'Set up this server' }).waitFor()
  await page.getByLabel('Setup token').fill('x'.repeat(43))
  await page.getByLabel('Your name').fill(owner.name)
  await page.getByLabel('Email').fill(owner.email)
  await page.getByLabel('Password', { exact: true }).fill(owner.password)
  await page.getByRole('button', { name: 'Create account and workspace' }).click()
  await page.getByLabel('Setup token').and(page.locator('[aria-invalid="true"]')).waitFor()
  assert.equal(await page.getByRole('navigation', { name: 'Sections' }).count(), 0)

  await setUp(s)
  await page.getByRole('link', { name: 'Library' }).waitFor()

  await page.reload()
  await page.getByRole('navigation', { name: 'Sections' }).waitFor()

  const cookies = await context.cookies()
  assert.ok(cookies.length > 0, 'the browser has a session cookie')
  const cookie = cookies.map((c) => `${c.name}=${c.value}`).join('; ')
  assert.equal((await fetch(`${base}/api/me`, { headers: { cookie } })).status, 200)

  await page.getByRole('button', { name: `Account: ${owner.name}` }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await page.getByRole('heading', { name: 'Sign in' }).waitFor()
  assert.equal((await fetch(`${base}/api/me`, { headers: { cookie } })).status, 401)
  await page.getByLabel('Email').fill(owner.email)
  await page.getByLabel('Password', { exact: true }).fill('not the password at all')
  await page.getByRole('button', { name: 'Sign in' }).click()
  await page.getByRole('alert').waitFor()
  assert.equal(await page.getByRole('navigation', { name: 'Sections' }).count(), 0)

  await page.getByLabel('Password', { exact: true }).fill(owner.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await page.getByRole('navigation', { name: 'Sections' }).waitFor()
})

scenario('setup is closed once the owner exists', async ({ page, server, context }) => {
  const first = await context.request.post('/api/setup', {
    headers: { 'Content-Type': 'application/json' },
    data: {
      email: owner.email,
      name: owner.name,
      password: owner.password,
      workspace_name: owner.workspace,
      setup_token: server.token,
    },
  })
  assert.equal(first.status(), 201, await first.text())
  const again = await context.request.post('/api/setup', {
    headers: { 'Content-Type': 'application/json' },
    data: {
      email: 'second@example.com',
      name: 'Second',
      password: owner.password,
      workspace_name: 'Other',
      setup_token: server.token,
    },
  })
  assert.equal(again.status(), 409, await again.text())
  assert.equal((await again.json()).code, 'setup_done')
  await context.clearCookies()
  await page.goto('/')
  await page.getByRole('heading', { name: 'Sign in' }).waitFor()
})

for (const width of [390, 320]) {
  scenario(
    `first-run setup finishes on a ${width}px phone, where the sections are in the closed drawer`,
    async (s) => {
      const { page } = s
      await setUp(s)
      assert.equal(
        await page.getByRole('banner', { name: 'App bar' }).isVisible(),
        true,
        'setUp returned on the app bar',
      )
      assert.equal(await page.getByRole('navigation', { name: 'Sections' }).count(), 0, 'the drawer is closed')
      assert.equal(page.viewportSize().width, width)
    },
    { viewport: { width, height: 844 }, touch: true },
  )
}
