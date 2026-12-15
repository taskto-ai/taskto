import assert from 'node:assert/strict'
import { api, owner, scenario, setUp, smallTargets } from '../support.mjs'

const CAPACITY = '/w/1/server/capacity'
const DESK = '/api/workspaces/1/desks/main'

async function assertFits(pane) {
  const overflow = await pane.locator('.settings-frame, .settings-page').evaluateAll((els) => {
    return Math.max(...els.map((el) => el.scrollWidth - el.clientWidth))
  })
  assert.ok(overflow <= 1, `${overflow}px of horizontal overflow`)
}

scenario('Settings siblings share one centered measure across reports, forms and tables', async (s) => {
  const { page, context, browser, base } = s
  await setUp(s)
  const invite = await api(context, 'POST', '/api/workspaces/1/invites', {
    email: 'member@example.com',
    role: 'member',
  })
  const member = await browser.newContext({ baseURL: base })
  await api(member, 'POST', '/api/invites/accept', {
    token: invite.token,
    name: 'LongDisplayName'.repeat(5),
    password: owner.password,
  })
  await member.close()
  for (const width of [1912, 3440, 390]) {
    await page.setViewportSize({ width, height: 925 })
    const pages = [
      ['/w/1/server/status', '.server-health'],
      ['/w/1/server/email', '.server-settings'],
      [CAPACITY, '.capacity-overview'],
      ['/w/1/settings/profile', '.settings-form'],
      ['/w/1/admin/members', '.ui-table-scroll'],
    ]
    const starts = []
    for (const [path, selector] of pages) {
      if (width > 390 && path.endsWith('/email')) {
        const link = page.locator('.settings-nav').getByRole('link', { name: 'Address and email' })
        await link.focus()
        await link.press('Enter')
        await page.waitForURL('**/server/email')
      } else {
        await page.goto(path)
      }
      const body = page.locator(selector).first()
      await body.waitFor()
      await assertFits(page)
      const header = await page.locator('.settings-page .ui-page-header').boundingBox()
      const content = await body.boundingBox()
      starts.push(header.x)
      assert.ok(Math.abs(content.x - header.x) <= 1, `${path} starts at ${content.x}, header at ${header.x}`)
      assert.ok(content.width <= header.width + 1, `${path} exceeds the collection measure`)
      if (selector === '.settings-form') assert.ok(content.width <= 760.5)
      if (width > 390) assert.ok(Math.abs(header.width - 1040) <= 1)
      if (width === 390 && selector === '.ui-table-scroll') {
        await page.setViewportSize({ width: 320, height: 925 })
        await assertFits(page)
        const identitiesFit = await body
          .locator('.settings-person-text')
          .evaluateAll((identities) => identities.every((identity) => identity.scrollWidth <= identity.clientWidth + 1))
        assert.ok(identitiesFit, 'member names and emails fit their cells')
        await page.waitForFunction(() => {
          const table = document.querySelector('.ui-table-scroll')
          return table?.scrollWidth > table?.clientWidth && table.tabIndex === 0
        })
        await body.press('ArrowRight')
        await page.waitForFunction(() => document.querySelector('.ui-table-scroll').scrollLeft > 0)
      }
    }
    assert.ok(Math.max(...starts) - Math.min(...starts) <= 1, `headers start at ${starts.join(', ')} at ${width}px`)
  }
})

scenario(
  'Capacity keeps the report reachable from a phone to an ultrawide display',
  async (s) => {
    const { page } = s
    await setUp(s)
    for (const [width, height, compact] of [
      [320, 568, true],
      [390, 844, true],
      [844, 390, true],
      [820, 1100, true],
      [1280, 720, false],
      [1440, 900, false],
      [1920, 1080, false],
      [2560, 1080, false],
      [3440, 1440, false],
    ]) {
      await page.setViewportSize({ width, height })
      await page.goto(CAPACITY)
      const disk = page.getByRole('region', { name: 'Data disk' })
      const storage = page.getByRole('region', { name: 'Storage in this workspace' })
      await disk.waitFor()
      assert.equal(await page.locator('.settings-picker').isVisible(), compact, `chooser at ${width}×${height}`)
      assert.equal(await page.locator('.settings-nav').isVisible(), !compact, `section list at ${width}×${height}`)
      await assertFits(page)
      if (width === 320) assert.deepEqual(await smallTargets(page, '.settings-side :is(input, select, a)'), [])
      const a = await disk.boundingBox()
      const b = await storage.boundingBox()
      if (compact) assert.ok(b.y >= a.y + a.height - 1)
      if (width >= 1920) {
        assert.ok(Math.abs(a.y - b.y) < 1, 'the disk and workspace figures share the first row')
        const report = await page.locator('.capacity-overview').boundingBox()
        assert.ok(report.width <= 1040.5, `the report is ${report.width}px wide`)
      }
      const host = page.getByRole('heading', { name: 'Updates, images and backups' })
      await host.scrollIntoViewIfNeeded()
      const box = await host.boundingBox()
      assert.ok(box.y >= 0 && box.y + box.height <= height, `the host heading is reachable at ${width}×${height}`)
    }
  },
  { touch: true, contextOptions: { colorScheme: 'dark', reducedMotion: 'reduce' } },
)

scenario('settings search and server forms use the space inside both directions of a desk split', async (s) => {
  const { page, context } = s
  await setUp(s)
  await page.setViewportSize({ width: 1440, height: 720 })
  for (const split of ['row', 'column']) {
    const { version } = await api(context, 'GET', DESK)
    await api(context, 'PUT', `${DESK}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'admin',
        root: {
          split,
          sizes: [0.23, 0.77],
          children: [
            { group: 'admin', active: 'email', tabs: [{ id: 'email', path: '/w/1/server/email' }] },
            { group: 'other', active: 'home', tabs: [{ id: 'home', path: '/w/1/home' }] },
          ],
        },
      },
    })
    await page.goto('/w/1/server/email')
    const pane = page.locator('[data-place="email"]')
    await pane.getByRole('heading', { name: 'Address and email', level: 1 }).waitFor()
    const chooser = pane.getByRole('combobox', { name: 'Server admin page' })
    await chooser.waitFor()
    const search = pane.getByRole('searchbox', { name: 'Find a settings page' })
    await search.fill('smtp')
    const result = pane.getByRole('link', { name: 'SMTP server', exact: true })
    await result.focus()
    await page.keyboard.press('Escape')
    assert.equal(await search.evaluate((el) => el === document.activeElement), true)
    await search.fill('smtp')
    await result.click()
    const row = pane.locator('.server-setting', { has: page.locator('code', { hasText: /^smtp_host$/ }) })
    await row.getByRole('button', { name: 'Edit SMTP server' }).click()
    const input = row.getByLabel('SMTP server', { exact: true })
    await input.fill('mail.example.com')
    await assertFits(pane)
    await row.getByRole('button', { name: 'Cancel' }).click()
  }
})

scenario(
  'the active server link is visible when the chooser expands into a short navigation list',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.goto('/w/1/server/setup')
    await page.getByRole('combobox', { name: 'Server admin page' }).waitFor()
    await page.setViewportSize({ width: 1280, height: 530 })
    const current = page.locator('.settings-nav [aria-current="page"]')
    await current.waitFor()
    await page.waitForFunction(() => {
      const list = document.querySelector('.settings-nav')
      const link = list?.querySelector('[aria-current="page"]')
      if (!link) return false
      const box = link.getBoundingClientRect()
      const viewport = list.getBoundingClientRect()
      return box.top >= viewport.top - 1 && box.bottom <= viewport.bottom + 1
    })
    assert.match(await current.getAttribute('href'), /\/server\/setup$/)
  },
  { viewport: { width: 1040, height: 530 }, touch: true },
)
