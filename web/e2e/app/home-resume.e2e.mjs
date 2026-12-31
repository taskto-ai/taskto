import assert from 'node:assert/strict'
import { api, scenario, setUp, smallTargets } from '../support.mjs'

const base = '/api/workspaces/1'
const home = `${base}/home`
const at = '2026-12-10T12:00:00Z'
const conversation = (id, title, extra) => ({
  id,
  workspace_id: 1,
  title,
  created_at: at,
  updated_at: at,
  archived_at: null,
  role: 'owner',
  owner: { id: 1, name: 'Owner' },
  running: false,
  pending_questions: 0,
  ...extra,
})

scenario(
  'Resume work is opt-in, verifies results, and fits phones and saved desk panes',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    // Leave the initial Conversations page before counting requests made by Home.
    await page.goto('about:blank')
    const { spaces } = await api(context, 'GET', `${base}/spaces`)
    const space = spaces.find((item) => item.kind === 'private')
    const apps = `${base}/spaces/${space.id}/apps`
    const app = await api(context, 'POST', apps, {
      name: 'Checkout tracker',
      definition: {
        entry: 'main',
        screens: [{ name: 'main', root: 'start', components: [{ id: 'start', component: 'Text', text: 'Checkout' }] }],
        actions: { open: { kind: 'navigate', screen: 'main' } },
        contributions: {
          widgets: [{ id: 'checkout', title: 'Checkout widget', kind: 'shortcut' }],
          pin: { label: 'Checkout tracker', screen: 'main' },
        },
      },
    })
    const name = 'EquipmentCheckout'.repeat(6)
    const builder = conversation(37, name)
    const waiting = conversation(38, 'Choose a deadline', { running: true, pending_questions: 1 })
    const idle = conversation(39, 'Completed review')
    const restricted = conversation(40, 'Someone else’s draft', { role: 'viewer', running: true })
    const archived = conversation(41, 'Archived review', { archived_at: at, running: true })
    let conversations = []
    let reads = 0
    let resultReads = 0
    let identityMatches = true
    let resultDenied = false
    await page.route(`**${base}/conversations`, (route) => {
      reads++
      return route.fulfill({ json: { conversations } })
    })
    await page.route(`**${base}/conversations/${builder.id}`, (route) => route.fulfill({ json: builder }))
    await page.route(`**${apps}/${app.id}`, async (route) => {
      resultReads++
      if (resultDenied) return route.fulfill({ status: 404, json: { error: 'Not found' } })
      if (identityMatches) return route.continue()
      const response = await route.fetch()
      return route.fulfill({ response, json: { ...(await response.json()), created_at: '2026-12-11T12:00:00Z' } })
    })

    await page.goto('/w/1/home')
    const resume = page.getByRole('region', { name: 'Resume work' })
    await page.getByRole('button', { name: 'Customize', exact: true }).click()
    const add = page.getByRole('button', { name: 'Add Resume work to Home' })
    await add.waitFor()
    assert.equal(await resume.count(), 0)
    assert.equal(reads, 0)
    assert.equal(resultReads, 0)
    await add.press('Enter')
    await resume.getByText('No active conversations or app builds to resume.').waitFor()
    await page.getByRole('button', { name: 'Done', exact: true }).click()

    await page.evaluate(
      ({ app, builder, space }) => {
        localStorage.setItem('taskto:drafts-of', '1')
        localStorage.setItem('taskto:builder:1:1:last', String(builder.id))
        localStorage.setItem(
          `taskto:builder:1:1:${builder.id}`,
          JSON.stringify({
            space: space.id,
            app: app.id,
            conversationCreatedAt: builder.created_at,
            appCreatedAt: app.created_at,
          }),
        )
      },
      { app, builder, space },
    )
    conversations = [builder, waiting, idle, restricted, archived]
    await page.reload()
    const result = resume.getByRole('link', { name: app.name })
    await result.waitFor()
    assert.deepEqual(await resume.getByRole('link').allTextContents(), [name, app.name, waiting.title])
    assert.equal(await result.getAttribute('href'), '/w/1/apps/result-37')
    assert.equal(await resume.getByRole('link', { name }).getAttribute('href'), '/w/1/apps/build-37')
    await result.focus()
    assert.equal(await result.evaluate((el) => el.matches(':focus-visible')), true)
    await result.press('Enter')
    await page.waitForURL('**/apps/result-37')
    await page.getByRole('heading', { name: app.name, exact: true }).waitFor()
    await page.getByRole('link', { name: 'Back to builder', exact: true }).waitFor()

    await page.goto('/w/1/home')
    await result.waitFor()
    for (const [width, height] of [
      [320, 800],
      [390, 844],
      [844, 390],
      [820, 1180],
      [1280, 720],
      [1440, 900],
      [1920, 1080],
      [2560, 1080],
      [3440, 1440],
    ]) {
      await page.setViewportSize({ width, height })
      await assertResumeFits(resume)
    }
    await page.setViewportSize({ width: 320, height: 800 })
    await assertResumeFits(resume)
    assert.deepEqual(await smallTargets(page, '.ui-home-recent .ui-row'), [])

    conversations = [{ ...builder, archived_at: at }]
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await resume.getByText('No active conversations or app builds to resume.').waitFor()
    assert.equal(await resume.getByRole('button', { name: 'Try again' }).count(), 0)
    conversations = [builder, waiting]
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await result.waitFor()

    identityMatches = false
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    const unavailable = resume.getByText('Some work could not be checked.')
    await unavailable.waitFor()
    assert.equal(await result.count(), 0)
    identityMatches = true
    resultDenied = true
    const deniedRead = page.waitForResponse(
      (response) => response.url().endsWith(`${apps}/${app.id}`) && response.status() === 404,
    )
    await resume.getByRole('button', { name: 'Try again' }).click()
    await deniedRead
    await unavailable.waitFor()
    assert.equal(await result.count(), 0)
    resultDenied = false
    await resume.getByRole('button', { name: 'Try again' }).click()
    await result.waitFor()

    await context.setOffline(true)
    await resume.getByText('Resume work is unavailable offline.').waitFor()
    assert.equal(await resume.getByRole('link').count(), 0)
    await context.setOffline(false)
    await result.waitFor()

    await api(context, 'POST', `${apps}/${app.id}/publish`, { version: app.version, acknowledge: [] })
    await api(context, 'POST', `${home}/items`, { kind: 'pin', app_id: app.id, space_id: space.id })
    await api(context, 'PUT', `${home}/built-ins/boards`, {})
    const beforePin = resultReads
    await page.reload()
    await page.getByRole('region', { name: 'Your apps' }).getByRole('link', { name: app.name }).waitFor()
    await resume.getByRole('link', { name }).waitFor()
    assert.equal(await result.count(), 0)
    assert.equal(resultReads, beforePin)

    const placement = await api(context, 'POST', `${home}/items`, {
      kind: 'widget',
      app_id: app.id,
      space_id: space.id,
      widget: 'checkout',
    })
    await page.reload()
    await page.getByRole('heading', { name: 'Checkout widget' }).waitFor()
    await result.waitFor()
    assert.equal(await page.getByRole('region', { name: 'Your apps' }).count(), 0)
    await api(context, 'DELETE', `${home}/items/${placement.id}`)
    await api(context, 'DELETE', `${home}/items/${(await api(context, 'GET', home)).pins[0].id}`)
    await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
    await page.setViewportSize({ width: 1280, height: 720 })
    const desk = `${base}/desks/main`
    const { version } = await api(context, 'GET', desk)
    const group = (id, section) => ({
      group: id,
      active: `${id}tab`,
      tabs: [{ id: `${id}tab`, path: `/w/1/${section}` }],
    })
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'left',
        root: { split: 'row', sizes: [0.34, 0.66], children: [group('left', 'home'), group('right', 'boards')] },
      },
    })
    await page.reload()
    const portuguese = page.getByRole('region', { name: 'Retomar trabalho' })
    await portuguese.getByText('Aguardando você').waitFor()
    await page.evaluate(() => {
      document.documentElement.dir = 'rtl'
      document.documentElement.style.fontSize = '20px'
    })
    await assertResumeFits(portuguese)
    const pane = page.locator('.desk-pane').filter({ has: portuguese })
    assert.ok((await pane.boundingBox()).width < 420)
    assert.equal((await api(context, 'GET', desk)).layout.root.children[0].tabs[0].path, '/w/1/home')

    await api(context, 'PATCH', '/api/me', { locale: 'en' })
    await page.reload()
    await result.waitFor()
    await page.getByRole('button', { name: 'Customize', exact: true }).click()
    await page.getByRole('button', { name: 'Remove Resume work', exact: true }).press('Enter')
    await resume.waitFor({ state: 'hidden' })
    const disabledReads = reads
    await page.reload()
    await page.getByRole('navigation', { name: 'Workspace shortcuts' }).getByRole('link', { name: 'Boards' }).waitFor()
    assert.equal(reads, disabledReads)
    assert.deepEqual((await api(context, 'GET', home)).built_ins, ['boards'])
  },
  { viewport: { width: 320, height: 800 }, touch: true },
)

async function assertResumeFits(section) {
  await section.page().waitForFunction(() => {
    const desk = matchMedia('(max-width: 56.25rem)').matches ? '.desk-narrow' : '.desk-grid'
    const section = document.querySelector(`${desk} .ui-home-recent`)
    if (!section) return false
    const pane = section.closest('.desk-pane') ?? document.documentElement
    const bounds = pane.getBoundingClientRect()
    const rows = [...section.querySelectorAll('.ui-row')]
    return (
      rows.length === 3 &&
      rows.every((row) => {
        const box = row.getBoundingClientRect()
        return box.width >= 44 && box.height >= 44 && box.left >= bounds.left - 1 && box.right <= bounds.right + 1
      })
    )
  })
}
