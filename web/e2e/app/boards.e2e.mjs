import assert from 'node:assert/strict'
import { api, deskReady, holdReply, scenario, setUp } from '../support.mjs'

scenario('a card is added to a board, moved between columns and commented on', async (s) => {
  const { page } = s
  await setUp(s)

  await page.getByRole('link', { name: 'Boards', exact: true }).click()
  await page.getByRole('button', { name: 'Add a card to To do' }).waitFor()

  await page.getByRole('button', { name: 'Add a card to To do' }).click()
  await page.getByLabel('Title').fill('Write the release notes')
  await page.getByRole('button', { name: 'Add', exact: true }).click()
  const column = (name) => page.getByRole('region', { name })
  await column('To do')
    .getByRole('button', { name: /^Write the release notes/ })
    .waitFor()

  await column('To do')
    .getByRole('button', { name: /^Write the release notes/ })
    .click()
  const card = page.getByRole('region', { name: 'Write the release notes' })
  await card.getByRole('button', { name: 'Status: To do' }).click()
  await card.getByRole('menuitem', { name: 'Doing' }).click()
  await card.getByRole('button', { name: 'Status: Doing' }).waitFor()

  await page.getByLabel('Comment', { exact: true }).fill('Started on the draft.')
  await page.getByRole('button', { name: 'Comment', exact: true }).click()
  await card.getByRole('region', { name: 'Comments', exact: true }).getByText('Started on the draft.').waitFor()

  await page.getByRole('button', { name: 'Close', exact: true }).click()
  await column('Doing')
    .getByRole('button', { name: /^Write the release notes/ })
    .waitFor()
  await column('To do')
    .getByRole('button', { name: /^Write the release notes/ })
    .waitFor({ state: 'detached' })
  await page.reload()
  await column('Doing')
    .getByRole('button', { name: /^Write the release notes/ })
    .waitFor()

  await column('Doing')
    .getByRole('button', { name: /^Write the release notes/ })
    .click()
  await page.getByText('Started on the draft.').waitFor()

  await page.getByRole('button', { name: 'Close', exact: true }).click()
  await card.waitFor({ state: 'detached' })
  await column('Doing').getByRole('button', { name: 'Move “Write the release notes”' }).click()
  await page.getByRole('menuitem', { name: 'To the “Done” column' }).click()
  await column('Done')
    .getByRole('button', { name: /^Write the release notes/ })
    .waitFor()
})

async function teamBoard(context) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const own = spaces.find((sp) => sp.kind === 'private').id
  const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Service' })
  const board = await api(context, 'POST', `/api/workspaces/1/spaces/${team.id}/boards`, { name: 'Service jobs' })
  return { own: String(own), team: String(team.id), linked: `${team.id}:${board.id}` }
}

const item = (path) => decodeURIComponent(path.split('/boards/')[1] ?? '')

scenario('a space chosen after a board link stays after a reload, and a fresh link still wins', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { own, linked } = await teamBoard(context)
  const title = (name) => page.getByRole('main').getByRole('heading', { level: 1, name, exact: true })
  await page.goto(`/w/1/boards/${linked}`)
  await title('Service jobs').waitFor()
  const entries = await page.evaluate(() => history.length)
  await page.getByRole('button', { name: /^Switch board/ }).click()
  await page.getByRole('menuitem', { name: 'Personal', exact: true }).click()
  await title('Personal').waitFor()
  await page.waitForFunction((id) => location.pathname === `/w/1/boards/${id}`, own)
  assert.equal(await page.evaluate(() => history.length), entries)
  await page.reload()
  await title('Personal').waitFor()
  await page.goto(`/w/1/boards/${linked}`)
  await title('Service jobs').waitFor()
})

scenario(
  'two Boards panes side by side each keep the space chosen in them, in focus or not, after a reload',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { own, team, linked } = await teamBoard(context)
    await page.goto('/w/1/home')
    await deskReady(page)
    const desk = '/api/workspaces/1/desks/main'
    const { version } = await api(context, 'GET', desk)
    const pane = (group, tab) => ({ group, active: tab, tabs: [{ id: tab, path: `/w/1/boards/${linked}` }] })
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'gb',
        root: { split: 'row', sizes: [0.5, 0.5], children: [pane('ga', 'ta'), pane('gb', 'tb')] },
      },
    })
    await page.goto(`/w/1/boards/${linked}`)
    const shown = (at, name) =>
      page.locator('.desk-pane').nth(at).getByRole('heading', { level: 1, name, exact: true }).waitFor()
    const pick = async (at, name) => {
      await page
        .locator('.desk-pane')
        .nth(at)
        .getByRole('button', { name: /^Switch board/ })
        .click()
      await page.getByRole('menuitem', { name, exact: true }).click()
    }
    const saved = async (...items) => {
      for (let i = 0; ; i++) {
        const { layout } = await api(context, 'GET', desk)
        const now = layout.root.children.map((g) => item(g.tabs[0].path))
        if (JSON.stringify(now) === JSON.stringify(items)) return
        if (i === 40) assert.deepEqual(now, items)
        await page.waitForTimeout(250)
      }
    }
    await shown(0, 'Service jobs')
    await shown(1, 'Service jobs')
    await pick(0, 'Personal')
    await shown(0, 'Personal')
    await saved(own, linked)
    await pick(1, 'Personal')
    await shown(1, 'Personal')
    await saved(own, own)
    await pick(1, 'Service')
    await shown(1, 'Service jobs')
    await shown(0, 'Personal')
    await saved(own, team)
    await page.reload()
    await shown(0, 'Personal')
    await shown(1, 'Service jobs')
  },
  { viewport: { width: 1600, height: 900 } },
)

scenario('a board whose reply comes after the person went back leaves them where they are, and exists', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { team, linked } = await teamBoard(context)
  await page.goto('/w/1/home')
  await page.getByRole('link', { name: 'Boards', exact: true }).click()
  const title = (name) => page.getByRole('main').getByRole('heading', { level: 1, name, exact: true })
  await title('Personal').waitFor()
  await page.getByRole('button', { name: /^Switch board/ }).click()
  await page.getByRole('menuitem', { name: 'Service', exact: true }).click()
  await title('Service jobs').waitFor()
  await page.getByRole('button', { name: 'Board actions' }).click()
  await page.getByRole('menuitem', { name: 'New board' }).click()
  const reply = await holdReply(page, 'POST', (url) => url.pathname.endsWith(`/spaces/${team}/boards`))
  await page.getByLabel('Name', { exact: true }).fill('Late board')
  await page.getByRole('button', { name: 'Create', exact: true }).click()
  await reply.waitForHeld()
  await page.goBack()
  await page.waitForURL('**/w/1/home')
  const answered = page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/boards'))
  reply.release()
  await (await answered).finished()
  await page.waitForTimeout(500)
  assert.equal(new URL(page.url()).pathname, '/w/1/home')
  await page.goto(`/w/1/boards/${linked}`)
  await title('Service jobs').waitFor()
  await page.getByRole('button', { name: /^Switch board/ }).click()
  await page.getByRole('menuitem', { name: 'Late board', exact: true }).waitFor()
})
