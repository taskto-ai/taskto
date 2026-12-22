import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { api, openRecords, scenario, setUp, smallTargets, splitFromMenu } from '../support.mjs'

const template = JSON.parse(
  readFileSync(new URL('../../../internal/apps/templates/expense-tracker.json', import.meta.url), 'utf8'),
)

async function createApp(context, definition = template.definition, name = template.name) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((s) => s.kind === 'private')
  const apps = `/api/workspaces/1/spaces/${space.id}/apps`
  const app = await api(context, 'POST', apps, { name, definition })
  return { app, space, base: `${apps}/${app.id}`, item: `${space.id}-${app.id}` }
}

async function inspect(page, label) {
  const directory = process.env.TASKTO_APP_BUILDER_SCREENSHOTS
  if (directory) await page.screenshot({ path: join(directory, `${label}.png`), animations: 'disabled' })
}

async function fits(locator) {
  const sizes = await locator.evaluate((el) => ({
    visible: el.clientWidth,
    needed: el.scrollWidth,
  }))
  assert.ok(sizes.visible > 0 && sizes.needed <= sizes.visible + 1, JSON.stringify(sizes))
}

scenario(
  'the builder fits its desk pane and keeps the conversation and draft form while switching views',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { app, space, base } = await createApp(context)
    const conversation = {
      id: 7,
      workspace_id: 1,
      title: 'Expense tracker',
      archived_at: null,
      created_at: '2026-12-10T12:00:00Z',
      updated_at: '2026-12-10T12:00:00Z',
      cli_permissions: 'ask',
      role: 'owner',
      owner: { id: 1, name: 'Owner', agent: false },
    }
    const builder = `/w/1/apps/build-${conversation.id}`
    await page.route(`**/api/workspaces/1/conversations/${conversation.id}`, (route) =>
      route.fulfill({ json: conversation }),
    )
    await page.route(`**/api/workspaces/1/conversations/${conversation.id}/entries`, (route) =>
      route.fulfill({ json: { entries: [] } }),
    )
    const entries = [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [{ type: 'toolCall', id: 'draft', name: 'create_app', arguments: { space_id: space.id } }],
          },
        ],
      },
      {
        id: 2,
        kind: 'pi.tool',
        model: [
          {
            role: 'toolResult',
            toolCallId: 'draft',
            toolName: 'create_app',
            content: [{ type: 'text', text: JSON.stringify(app) }],
          },
        ],
      },
    ]
    await page.addInitScript(
      ([path, value]) => {
        const Real = window.EventSource
        class Open {
          constructor(url) {
            this.url = url
            this.readyState = 1
            setTimeout(() => {
              this.onopen?.(new Event('open'))
              this.onmessage?.({ data: JSON.stringify({ type: 'value', value }) })
            }, 0)
          }
          close() {
            this.readyState = 2
          }
        }
        window.EventSource = function EventSource(url, init) {
          return String(url).includes(path) ? new Open(url) : new Real(url, init)
        }
      },
      [`/conversations/${conversation.id}/events`, { entries, docs: { 'pi.live': {} } }],
    )
    await page.evaluate(
      ([id, spaceId, conversationCreatedAt]) => {
        localStorage.setItem('taskto:drafts-of', '1')
        localStorage.setItem(
          `taskto:builder:1:1:${id}`,
          JSON.stringify({ space: spaceId, since: 0, conversationCreatedAt }),
        )
      },
      [conversation.id, space.id, conversation.created_at],
    )
    await page.goto(builder)
    const root = page.locator('.apps-builder')
    const build = page.getByRole('region', { name: 'Build', exact: true })
    const preview = page.getByRole('region', { name: 'Preview', exact: true })
    const switcher = page.getByRole('radiogroup', { name: 'Builder view' })
    const message = build.getByPlaceholder('Message the agent')
    await preview.getByRole('button', { name: 'New expense' }).waitFor()

    for (const [width, height, narrow] of [
      [1440, 900, false],
      [1280, 720, false],
      [1920, 1080, false],
      [2560, 1080, false],
      [3440, 1440, false],
      [820, 1100, true],
      [844, 390, true],
      [390, 844, true],
      [320, 568, true],
    ]) {
      await page.setViewportSize({ width, height })
      await switcher.waitFor({ state: narrow ? 'visible' : 'hidden' })
      await fits(root.locator('.apps-builder-bar'))
      const a = await build.boundingBox()
      assert.ok(a.height > 0 && a.y + a.height <= height + 1)
      if (narrow) {
        assert.equal(await preview.count(), 0)
        assert.deepEqual(await smallTargets(page, '.apps-builder-switch input'), [])
      } else {
        const b = await preview.boundingBox()
        assert.ok(a.x + a.width <= b.x + 1 && a.width >= 360 && b.width >= 440)
        assert.ok(a.width + b.width <= 1800)
      }
      await inspect(page, `builder-${width}x${height}`)
    }

    await message.fill('Keep the receipt attached to the expense.')
    await page.evaluate(() => {
      const viewport = window.visualViewport
      Object.defineProperty(viewport, 'height', { value: 250, configurable: true })
      viewport.dispatchEvent(new Event('resize'))
    })
    const send = await build.getByRole('button', { name: 'Send', exact: true }).boundingBox()
    assert.ok(send.y >= 0 && send.y + send.height <= 250, JSON.stringify(send))
    await page.evaluate(() => {
      Reflect.deleteProperty(window.visualViewport, 'height')
      window.visualViewport.dispatchEvent(new Event('resize'))
    })
    await switcher.getByRole('radio', { name: 'Build' }).press('ArrowRight')
    await preview.getByRole('button', { name: 'New expense' }).click()
    const description = preview.getByRole('textbox', { name: 'What was it for?' })
    await description.fill('Train fare')
    await switcher.getByRole('radio', { name: 'Preview' }).press('ArrowLeft')
    assert.equal(await message.inputValue(), 'Keep the receipt attached to the expense.')
    await switcher.getByRole('radio', { name: 'Preview' }).check()
    assert.equal(await description.inputValue(), 'Train fare')
    await fits(preview)
    await inspect(page, 'builder-phone-preview')

    await page.setViewportSize({ width: 1640, height: 900 })
    await switcher.waitFor({ state: 'hidden' })
    // Returning to a single view keeps the field being edited, even after using the other tab.
    for (const [field, view] of [
      [message, 'Build'],
      [preview.getByRole('textbox', { name: /What changed/ }), 'Preview'],
    ]) {
      const value = `Draft in ${view}`
      await field.fill(value)
      await page.setViewportSize({ width: 1024, height: 720 })
      await switcher.waitFor()
      assert.ok(await switcher.getByRole('radio', { name: view }).isChecked(), view)
      assert.ok(await field.evaluate((el) => el === document.activeElement), view)
      assert.equal(await field.inputValue(), value)
      await page.setViewportSize({ width: 1640, height: 900 })
      await switcher.waitFor({ state: 'hidden' })
    }
    await splitFromMenu(page)
    await switcher.waitFor()
    const deskWidth = (await root.boundingBox()).width
    assert.ok(deskWidth > 600 && deskWidth <= 820, `builder pane: ${deskWidth}`)
    await preview.getByRole('heading', { name: template.name }).waitFor()
    assert.equal(await build.count(), 0)
    await inspect(page, 'builder-in-split-desk')
    for (const [width, height] of [
      [1640, 900],
      [390, 844],
      [320, 568],
    ]) {
      await page.setViewportSize({ width, height })
      const open = preview.getByRole('link', { name: `Review app ${template.name}` })
      await open.click()
      const back = page.getByRole('link', { name: 'Back to builder', exact: true })
      await back.waitFor()
      await page.getByRole('heading', { name: template.name, level: 1 }).waitFor()
      await fits(back.locator('..'))
      assert.deepEqual(await smallTargets(page, 'a[href$="/apps/build-7"]'), [])
      await back.click()
      await open.waitFor()
    }

    await preview.getByRole('link', { name: `Review app ${template.name}` }).click()
    await page.getByRole('heading', { name: template.name, level: 1 }).waitFor()
    const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Team' })
    await api(context, 'POST', `${base}/move`, { version: app.version, space_id: team.id })
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await page.getByRole('heading', { name: 'App', level: 1, exact: true }).waitFor()
    assert.equal(await page.getByRole('heading', { name: template.name, level: 1 }).count(), 0)
    await page.getByRole('link', { name: 'Back to builder', exact: true }).click()
    await preview.getByText(/This app isn’t available/).waitFor()
  },
  { touch: true },
)

scenario(
  'a short standalone app keeps tables local and the record drawer above an open keyboard',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const definition = structuredClone(template.definition)
    const longLabel = 'DescriçãoDaDespesaApresentadaParaReembolsoPeloDepartamentoFinanceiro'.repeat(2)
    definition.screens
      .find((screen) => screen.name === 'new')
      .components.find((c) => c.id === 'new-description').label = longLabel
    const list = definition.screens.find((screen) => screen.name === 'list')
    list.components.find((c) => c.id === list.root).children.push('expenses-table', 'report-modal')
    list.components.push(
      {
        id: 'expenses-table',
        component: 'Table',
        items: { path: '/items' },
        label: 'Expense report',
        open: 'open_expense',
        columns: [
          { field: 'description', label: longLabel },
          { field: 'spent_on', label: 'Data de lançamento da despesa' },
          { field: 'amount', label: 'Valor total para reembolso' },
          { field: 'category', label: 'Categoria contábil da despesa' },
        ],
      },
      { id: 'report-modal', component: 'Modal', trigger: 'report-trigger', content: 'report-body' },
      { id: 'report-trigger', component: 'Text', text: 'Report details' },
      { id: 'report-body', component: 'TextField', label: longLabel, value: { path: '/draft/description' } },
    )
    definition.actions.edit_expense = { kind: 'update' }
    const { app, base, item } = await createApp(context, definition)
    await api(context, 'POST', `${base}/publish`, { version: app.version, acknowledge: [] })
    await page.setViewportSize({ width: 320, height: 568 })
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
    await page.goto(`/w/1/run/${item}`)
    await page.getByRole('heading', { name: template.name }).waitFor()
    await page.getByRole('button', { name: 'New expense' }).click()
    const description = page.getByRole('textbox', { name: longLabel })
    await description.fill('Train fare')
    await page.getByRole('spinbutton', { name: 'Amount' }).fill('19')
    await page.getByLabel('Date', { exact: true }).fill('2026-12-10')
    await page.getByRole('button', { name: 'Transport', exact: true }).click()
    await page.setViewportSize({ width: 320, height: 265 })
    await fits(page.locator('.ui-launched-app .ui-app'))
    const saveExpense = page.getByRole('button', { name: 'Save expense' })
    await saveExpense.scrollIntoViewIfNeeded()
    await inspect(page, 'standalone-short-form')
    await saveExpense.tap()
    const table = page.getByRole('region', { name: 'Expense report', exact: true })
    await table.waitFor()
    await fits(page.locator('.ui-launched-app'))
    assert.ok(await table.evaluate((el) => el.scrollWidth > el.clientWidth && el.tabIndex === 0))
    await table.focus()
    await page.keyboard.press('End')
    await page.getByRole('button', { name: 'Categoria contábil da despesa' }).click()
    assert.equal(
      await page.getByRole('columnheader', { name: 'Categoria contábil da despesa' }).getAttribute('aria-sort'),
      'ascending',
    )
    await page.getByText('Report details', { exact: true }).tap()
    const modal = page.getByRole('dialog')
    await modal.getByRole('textbox', { name: longLabel }).fill('Rail travel')
    const modalBox = await modal.locator('.a2ui-modal-content').boundingBox()
    assert.ok(modalBox.x >= 11 && modalBox.x + modalBox.width <= 309 && modalBox.y + modalBox.height <= 265)
    await modal.getByRole('button', { name: 'Close' }).tap()

    await page.setViewportSize({ width: 390, height: 844 })
    await page.getByRole('link', { name: 'Open in taskto.ai' }).click()
    await openRecords(page)
    await page
      .getByRole('button', { name: /^Open record/ })
      .first()
      .click()
    const drawer = page.locator('.ui-record-drawer')
    const field = drawer.getByRole('textbox', { name: longLabel })
    await field.fill('Train fare and luggage')
    await page.evaluate(() => {
      const viewport = window.visualViewport
      Object.defineProperties(viewport, { height: { value: 290 }, offsetTop: { value: 28 } })
      viewport.dispatchEvent(new Event('resize'))
      document.documentElement.dir = 'rtl'
    })
    const saveRecord = drawer.getByRole('button', { name: 'Save changes', exact: true })
    const bounds = await saveRecord.boundingBox()
    assert.ok(bounds.y >= 28 && bounds.y + bounds.height <= 318, JSON.stringify(bounds))
    assert.ok(bounds.height >= 44)
    assert.equal(await field.inputValue(), 'Train fare and luggage')
    await fits(drawer.locator('.ui-drawer-body'))
    await inspect(page, 'record-drawer-keyboard-rtl')
    await saveRecord.tap()
    await drawer.getByText('Saved.', { exact: true }).waitFor()
    const result = await api(context, 'GET', `${base}/records`)
    assert.equal(result.records[0].data.description, 'Train fare and luggage')
  },
  { touch: true },
)
