import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

const workspace = '/api/workspaces/1'
const pack = `${workspace}/starter-packs/team-basics`

async function join(s, email, name, role) {
  const invite = await api(s.context, 'POST', `${workspace}/invites`, { email, role })
  const context = await s.browser.newContext({ baseURL: s.base })
  await api(context, 'POST', '/api/invites/accept', { token: invite.token, name, password: owner.password })
  return context
}

const status = async (context, method, path, data) =>
  (
    await context.request.fetch(path, {
      method,
      headers: { 'Content-Type': 'application/json' },
      data: data === undefined ? undefined : JSON.stringify(data),
    })
  ).status()

async function counts(context) {
  const { spaces } = await api(context, 'GET', `${workspace}/spaces`)
  const shared = spaces.filter((x) => x.kind === 'shared')
  let boards = 0
  let apps = 0
  for (const space of shared) {
    boards += (await api(context, 'GET', `${workspace}/spaces/${space.id}/boards`)).boards.length
    apps += (await api(context, 'GET', `${workspace}/spaces/${space.id}/apps`)).apps.length
  }
  const skills = (await api(context, 'GET', `${workspace}/skills`)).skills.length
  return { spaces: shared.length, boards, apps, skills }
}

const focusedName = (page) =>
  page.evaluate(() => {
    const el = document.activeElement
    if (!el) return ''
    const label = el.labels?.[0]
    return (label ? label.textContent : el.getAttribute('aria-label') || el.textContent || '').trim()
  })

async function tabTo(page, name) {
  for (let i = 0; i < 40; i += 1) {
    await page.keyboard.press('Tab')
    if ((await focusedName(page)) === name) return
  }
  assert.fail(`Tab never reached "${name}"`)
}

scenario(
  'starter packs: an admin previews a pack in both languages, applies a subset by keyboard, and applying again makes nothing',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const member = await join(s, 'bob@example.com', 'Bob', 'member')
    const english = await api(context, 'POST', `${pack}/preview`, { locale: 'en', selected: [] })
    const portuguese = await api(context, 'POST', `${pack}/preview`, { locale: 'pt-BR', selected: [] })
    const firstLine = (plan) =>
      plan.items
        .find((x) => x.kind === 'skill')
        .body.split('\n')[0]
        .trim()
    const termsOf = (plan) => plan.items.find((x) => x.kind === 'glossary').terms
    const before = await counts(context)

    await page.goto('/w/1/admin/starter-packs')
    await page.getByRole('heading', { name: 'Starter packs', level: 1 }).waitFor()
    await page.getByRole('heading', { name: 'Team basics', level: 3 }).waitFor()
    await page.getByRole('button', { name: 'Choose items from Team basics' }).click()
    const dialog = page.getByRole('dialog', { name: 'Starter pack: Team basics' })
    await dialog.getByText(firstLine(english), { exact: false }).first().waitFor()
    for (const term of termsOf(english)) await dialog.getByRole('listitem').filter({ hasText: term }).first().waitFor()
    assert.equal(await dialog.getByRole('checkbox', { checked: true }).count(), 0)
    assert.ok(await dialog.getByRole('button', { name: 'Apply' }).isDisabled())
    await dialog.getByText('Nothing is sent anywhere, no member is added').waitFor()

    await dialog.getByLabel('Language of the pack’s text').selectOption('pt-BR')
    await dialog.getByText(firstLine(portuguese), { exact: false }).first().waitFor()
    for (const term of termsOf(portuguese))
      await dialog.getByRole('listitem').filter({ hasText: term }).first().waitFor()
    await dialog.getByLabel('Language of the pack’s text').selectOption('en')
    await dialog.getByText(firstLine(english), { exact: false }).first().waitFor()

    const inside = () => page.evaluate(() => document.activeElement?.closest('dialog') !== null)
    assert.ok(await inside(), 'focus is inside the dialog')

    await tabTo(page, 'Board: Team tasks')
    await page.keyboard.press('Space')
    await dialog.getByText('Selected together because Team tasks needs it').first().waitFor()
    assert.ok(await dialog.getByRole('checkbox', { name: 'Shared space: Team', exact: true }).isChecked())
    await tabTo(page, 'Skill: taskto-meeting-notes')
    await page.keyboard.press('Space')
    await tabTo(page, 'App: Team tasks')
    await page.keyboard.press('Space')
    await dialog.getByText('4 items will be created').waitFor()
    assert.equal(await dialog.getByRole('checkbox', { checked: true }).count(), 4)

    await tabTo(page, 'Apply')
    await page.keyboard.press('Enter')
    const done = dialog.getByRole('status')
    await done.getByText('Created 4, already applied 0').waitFor()
    assert.equal(await page.evaluate(() => document.activeElement?.textContent), 'Applied: Team basics')
    await dialog.getByRole('link', { name: 'Open the space Team' }).waitFor()
    await dialog.getByRole('link', { name: 'Open the board Team tasks' }).waitFor()
    await dialog.getByRole('link', { name: 'Open the app Team tasks' }).waitFor()
    await dialog.getByRole('link', { name: 'Open Skills to turn the new skills on' }).waitFor()

    const afterFirst = await counts(context)
    assert.deepEqual(afterFirst, {
      spaces: before.spaces + 1,
      boards: before.boards + 1,
      apps: before.apps + 1,
      skills: before.skills + 1,
    })
    const { spaces } = await api(context, 'GET', `${workspace}/spaces`)
    const team = spaces.find((x) => x.kind === 'shared' && x.name === 'Team')
    const members = await api(context, 'GET', `${workspace}/spaces/${team.id}/members`)
    assert.deepEqual(
      members.members.map((m) => m.email),
      [owner.email],
    )
    const { apps } = await api(context, 'GET', `${workspace}/spaces/${team.id}/apps`)
    assert.equal(
      (await api(context, 'GET', `${workspace}/spaces/${team.id}/apps/${apps[0].id}/records`)).records.length,
      0,
    )
    const { skills } = await api(context, 'GET', `${workspace}/skills`)
    assert.ok(skills.every((x) => x.enabled === false))

    await dialog.getByRole('link', { name: 'Open the space Team' }).click()
    await page.waitForURL(`**/w/1/knowledge/${team.id}`)

    await page.goto('/w/1/admin/starter-packs')
    await page.getByText('4 of 9 already applied').waitFor()
    await page.getByRole('button', { name: 'Choose items from Team basics' }).click()
    const again = page.getByRole('dialog', { name: 'Starter pack: Team basics' })
    await again.getByText('Already applied').first().waitFor()
    assert.ok(await again.getByRole('checkbox', { name: 'Shared space: Team', exact: true }).isDisabled())
    assert.ok(await again.getByRole('button', { name: 'Apply' }).isDisabled())
    await page.keyboard.press('Escape')
    await again.waitFor({ state: 'detached' })
    await page.setViewportSize({ width: 390, height: 800 })
    await page.reload()
    await page.getByText('4 of 9 already applied').waitFor()
    await page.getByRole('button', { name: 'Choose items from Team basics' }).click()
    const phone = page.getByRole('dialog', { name: 'Starter pack: Team basics' })
    await phone.getByText('Already applied').first().waitFor()
    const overflow = await phone.evaluate((el) => el.scrollWidth - el.clientWidth)
    assert.ok(overflow <= 0, `the dialog scrolls sideways by ${overflow}px at phone width`)
    const replan = await api(context, 'POST', `${pack}/preview`, { locale: 'en', selected: ['team', 'team-tasks'] })
    const repeat = await api(context, 'POST', `${pack}/apply`, {
      locale: 'en',
      selected: ['team', 'team-tasks'],
      digest: replan.digest,
    })
    assert.equal(repeat.created, 0)
    assert.deepEqual(await counts(context), afterFirst)

    const other = await member.newPage()
    await other.goto('/w/1/admin/starter-packs')
    assert.equal(await other.getByRole('heading', { name: 'Starter packs', level: 1 }).count(), 0)
    assert.equal(await status(member, 'GET', `${workspace}/starter-packs?locale=en`), 403)
    assert.equal(await status(member, 'POST', `${pack}/preview`, { locale: 'en', selected: [] }), 403)
    assert.equal(
      await status(member, 'POST', `${pack}/apply`, { locale: 'en', selected: [], digest: replan.digest }),
      403,
    )
  },
)
