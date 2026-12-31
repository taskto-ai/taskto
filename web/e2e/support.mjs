import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test } from 'playwright/test'
import { copyTemplate } from './prepare.mjs'

const repo = fileURLToPath(new URL('../..', import.meta.url))

export const resultsDir = process.env.TASKTO_WEB_E2E_RESULTS || join(repo, 'web/e2e-results')

export const owner = {
  email: 'owner@example.com',
  name: 'Owner',
  password: 'correct horse battery staple',
  workspace: 'Home',
}

function freePort() {
  return new Promise((resolve, reject) => {
    const probe = createServer()
    probe.on('error', reject)
    probe.listen(0, '127.0.0.1', () => {
      const { port } = probe.address()
      probe.close(() => resolve(port))
    })
  })
}

const PORT_TRIES = 5

export async function startServer({ pickPort = freePort, ...options } = {}) {
  for (let tries = 1; ; tries++) {
    try {
      return await launchServer({ pickPort, ...options })
    } catch (err) {
      const portTaken = options.publicUrl && err.message.includes('bind: address already in use')
      if (!portTaken || tries === PORT_TRIES) throw err
    }
  }
}

async function launchServer({ pickPort, publicUrl = false, serverArgs = [], serverEnv = {}, template }) {
  const addr = publicUrl ? `127.0.0.1:${await pickPort()}` : '127.0.0.1:0'
  const dir = mkdtempSync(join(tmpdir(), 'tt-web-e2e-'))
  try {
    if (template) copyTemplate(template, join(dir, 'data'))
    if (typeof serverArgs === 'function') serverArgs = serverArgs(dir)
    if (typeof serverEnv === 'function') serverEnv = serverEnv(dir)
  } catch (err) {
    rmSync(dir, { recursive: true, force: true })
    throw err
  }
  const bin = process.env.TASKTO_WEB_E2E_BIN || join(repo, 'bin/taskto')
  const env = {
    ...Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('TASKTO_'))),
    ...serverEnv,
  }
  const server = spawn(
    bin,
    [
      '-addr',
      addr,
      '-data-dir',
      join(dir, 'data'),
      '-insecure-cookies',
      ...(publicUrl ? ['-public-url', `http://${addr}`] : []),
      ...serverArgs,
    ],
    {
      env,
      stdio: ['ignore', 'ignore', 'pipe'],
    },
  )
  let logs = ''
  const diagnostics = () => logs.replace(/setup_token=\S+/g, 'setup_token=[redacted]')
  const listening = new Promise((resolve, reject) => {
    const giveUp = setTimeout(() => reject(new Error(`the server didn't start in a minute:\n${diagnostics()}`)), 60_000)
    server.stderr.on('data', (b) => {
      logs += b
      const addr = logs.match(/taskto listening addr=(\S+).*web_app_built=(\w+)/)
      const token = logs.match(/setup_token=([A-Za-z0-9_-]{43})/)
      if (addr && token) {
        clearTimeout(giveUp)
        resolve({ addr: addr[1], built: addr[2], token: token[1] })
      }
    })
    const fail = (e) => {
      clearTimeout(giveUp)
      reject(e)
    }
    server.on('error', (e) => fail(new Error(`the server didn't start: ${e.message}`)))
    server.on('close', (code) => fail(new Error(`the server exited (${code}):\n${diagnostics()}`)))
  })
  const stop = async () => {
    server.removeAllListeners('close')
    if (server.pid && server.exitCode === null && server.signalCode === null) {
      await new Promise((resolve) => {
        const kill = setTimeout(() => server.kill('SIGKILL'), 10_000)
        server.once('exit', () => {
          clearTimeout(kill)
          resolve()
        })
        server.kill('SIGTERM')
      })
    }
    rmSync(dir, { recursive: true, force: true })
  }
  try {
    const { addr, built, token } = await listening
    assert.equal(built, 'true', 'the web app isn’t built into the binary: run make web-e2e (it builds first)')
    return { base: `http://${addr}`, token, dir, logs: diagnostics, stop }
  } catch (err) {
    await stop()
    throw err
  }
}

const appTest = test.extend({
  options: {},
  server: async ({ options }, use) => {
    const server = await startServer({ ...options, template: process.env.TASKTO_WEB_E2E_TEMPLATE })
    try {
      await use(server)
    } finally {
      await server.stop()
    }
  },
  baseURL: async ({ server }, use) => use(server.base),
  diagnostics: async ({ page, server, browser }, use, info) => {
    const messages = []
    page.on('console', (m) => m.type() === 'error' && messages.push(`console: ${m.text()}`))
    page.on('pageerror', (e) => messages.push(`pageerror: ${e.message}`))
    await use(messages)
    if (info.status !== info.expectedStatus) {
      console.error(
        `${info.title}: page errors: ${messages.join(' | ') || 'none'}\nserver log (last lines):\n${server.logs().trim().split('\n').slice(-15).join('\n')}`,
      )
    }
    await Promise.all(
      browser
        .contexts()
        .filter((ctx) => ctx !== page.context())
        .map((ctx) => ctx.close()),
    )
  },
})

async function interceptFromTheStart(page) {
  await page.route('**/matches-no-request', (route) => route.fallback())
}

export function scenario(name, fn, options = {}) {
  const { viewport = { width: 1280, height: 900 }, touch = false, interception = true, contextOptions = {} } = options
  const run = appTest.extend({ options, viewport, hasTouch: touch, ...contextOptions })
  run(name, async ({ page, context, browser, server, diagnostics }) => {
    if (interception) await interceptFromTheStart(page)
    await fn({
      page,
      context,
      browser,
      server,
      base: server.base,
      messages: diagnostics,
      skip: (why) => test.skip(true, why),
    })
  })
}

export function uninterceptedScenario(name, fn, options = {}) {
  scenario(name, fn, { ...options, interception: false })
}

export async function setUp({ page, server }, who = owner) {
  await api(page.context(), 'POST', '/api/setup', {
    email: who.email,
    name: who.name,
    password: who.password,
    workspace_name: who.workspace,
    setup_token: server.token,
  })
  await page.goto('/')
  await waitForShell(page)
}

export async function setUpThroughUI({ page, server }, who = owner) {
  await page.goto('/')
  await page.getByRole('heading', { name: 'Set up this server' }).waitFor()
  await page.getByLabel('Setup token').fill(server.token)
  await page.getByLabel('Your name').fill(who.name)
  await page.getByLabel('Email').fill(who.email)
  await page.getByLabel('Password', { exact: true }).fill(who.password)
  await page.getByLabel('Workspace name').fill(who.workspace)
  await page.getByRole('button', { name: 'Create account and workspace' }).click()
  await waitForShell(page)
}

async function waitForShell(page) {
  await page
    .getByRole('navigation', { name: 'Sections' })
    .or(page.getByRole('banner', { name: 'App bar' }))
    .first()
    .waitFor()
}

export async function api(context, method, path, body) {
  const res = await context.request.fetch(path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    data: body === undefined ? undefined : JSON.stringify(body),
  })
  assert.ok(res.ok(), `${method} ${path}: ${res.status()} ${await res.text()}`)
  return res.status() === 204 ? null : res.json()
}

export async function inTime(promise, missing, ms = 15_000) {
  const late = Promise.withResolvers()
  const giveUp = setTimeout(() => late.reject(new Error(`${missing} in ${ms / 1000} seconds`)), ms)
  try {
    return await Promise.race([promise, late.promise])
  } finally {
    clearTimeout(giveUp)
  }
}

export async function focusOn(locator, what = 'the focus is on it') {
  await expect(locator, what).toBeFocused({ timeout: 5_000 })
}

export async function holdReply(page, method, matches) {
  const held = Promise.withResolvers()
  const released = Promise.withResolvers()
  await page.route(matches, async (route) => {
    if (route.request().method() !== method) return route.fallback()
    held.resolve()
    await released.promise
    await route.continue()
  })
  const waitForHeld = async () => {
    try {
      await inTime(held.promise, `no ${method} request matching ${matches}`)
    } catch (err) {
      released.resolve()
      throw err
    }
  }
  return { waitForHeld, release: released.resolve }
}

export async function installExpenseTracker({ page, context }) {
  await page.getByRole('link', { name: 'Apps', exact: true }).click()
  await page.getByRole('link', { name: 'Templates', exact: true }).click()
  await page.getByRole('button', { name: 'Use this template: Expense tracker' }).click()
  await page.getByRole('button', { name: 'Install as a draft' }).click()
  await page.getByText('This is a draft: nothing is live yet.').waitFor()
  await page.getByRole('button', { name: 'Publish', exact: true }).click()
  await page.getByText('Published as version 1.').waitFor()
  await page.getByRole('link', { name: 'All apps' }).click()
  await page.getByRole('link', { name: 'Expense tracker', exact: true }).click()
  await page.getByRole('button', { name: 'New expense' }).waitFor()

  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((s) => s.kind === 'private')
  const { apps } = await api(context, 'GET', `/api/workspaces/1/spaces/${space.id}/apps`)
  return { records: `/api/workspaces/1/spaces/${space.id}/apps/${apps[0].id}/records` }
}

export async function addExpense(page, { what, amount }) {
  await page.getByRole('button', { name: 'New expense' }).click()
  await page.getByRole('textbox', { name: 'What was it for?' }).fill(what)
  await page.getByLabel('Amount').fill(String(amount))
  await page.getByLabel('Date').fill('2026-11-20')
  await page.getByRole('button', { name: 'Food', exact: true }).click()
  await page.getByRole('button', { name: 'Save expense' }).click()
}

export async function chooseFromHeaderMenu(page, name, role = 'menuitem') {
  const header = page.locator('.ui-page-header').first()
  await header.getByRole('button', { name: 'More actions' }).click()
  await page.getByRole(role, { name }).click()
}

export async function openAbout(page) {
  const toggle = page.getByRole('button', { name: 'About this app' })
  await toggle.waitFor()
  for (let tries = 0; tries < 4 && (await toggle.getAttribute('aria-expanded')) !== 'true'; tries++)
    await toggle.click()
}

export const openRecords = (page) => chooseFromHeaderMenu(page, 'Records and changes', 'menuitemcheckbox')

export const TOUCH_TARGET = 44

export async function smallTargets(page, selector) {
  return page.locator(selector).evaluateAll(
    (els, min) =>
      els
        .map((el) => {
          const target = el.type === 'file' ? el : (el.closest('label') ?? el)
          const r = target.getBoundingClientRect()
          const name = (el.getAttribute('aria-label') || el.textContent || el.className || '').trim().slice(0, 40)
          return { name, w: Math.round(r.width), h: Math.round(r.height) }
        })
        .filter((b) => b.w > 0 && b.h > 0 && b.h < min - 0.5),
    TOUCH_TARGET,
  )
}

export const DESK_SWITCHER = '.ui-shell-desk-slot button, .desk-bar button'

export async function deskReady(page) {
  await page.locator('.desk-pane').first().waitFor()
}

export async function newTab(page) {
  const strip = page.getByRole('button', { name: 'New tab' })
  if ((await strip.count()) > 0) return strip.first().click()
  await page.locator(DESK_SWITCHER).first().click()
  await page.getByRole('menuitem', { name: 'New tab' }).click()
}

export async function splitFromMenu(page) {
  await page.locator(DESK_SWITCHER).first().click()
  await page.getByRole('menuitem', { name: 'Split to the side' }).click()
}

export async function openDesksList(page, dialog = 'Desktops') {
  await deskReady(page)
  const menu = page.getByRole('button', { name: 'Open the menu' })
  if (await menu.isVisible()) await menu.click()
  await page.getByRole('button', { name: `Account: ${owner.name}` }).click()
  await page.getByRole('menuitem', { name: 'Desktops' }).click()
  await page.getByRole('dialog', { name: dialog }).waitFor()
}
