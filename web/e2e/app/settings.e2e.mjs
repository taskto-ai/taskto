import assert from 'node:assert/strict'
import { mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { api, owner, scenario, setUp, smallTargets } from '../support.mjs'

for (const [label, viewport] of [
  ['wide', { width: 1440, height: 900 }],
  ['a phone', { width: 390, height: 844 }],
]) {
  scenario(`a refused save of an integration is seen in the dialog, and keeps what was typed (${label})`, async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize(viewport)
    await page.goto('/w/1/admin/integrations')
    await page.getByRole('button', { name: 'Connect a service' }).click()
    const dialog = page.getByRole('dialog', { name: 'Connect an outside service' })
    const form = dialog.getByRole('form', { name: 'Connect an outside service' })
    await form.getByLabel('Name', { exact: true }).fill('shop')
    await form.getByLabel('Secret key', { exact: true }).fill('not-a-key')
    await form.getByLabel('Largest amount of one payment').fill('500')
    await form.getByRole('checkbox', { name: 'EUR' }).check()
    await dialog.getByRole('button', { name: 'Add' }).click()

    const alert = form.getByRole('alert')
    await alert.waitFor()
    assert.equal(await dialog.isVisible(), true)
    const box = await alert.boundingBox()
    const seen = await dialog.evaluate((d) => {
      const body = d.querySelector('.ui-dialog-body') ?? d
      const r = body.getBoundingClientRect()
      return { top: Math.max(r.top, 0), bottom: Math.min(r.bottom, window.innerHeight) }
    })
    assert.ok(box, 'the alert is drawn')
    assert.ok(
      box.y >= seen.top - 1 && box.y + box.height <= seen.bottom + 1,
      `the alert (${box.y}–${box.y + box.height}) is inside the dialog’s visible part (${seen.top}–${seen.bottom})`,
    )
    assert.equal(await alert.evaluate((a) => a.closest('.settings-form-error') === document.activeElement), true)
    const key = form.getByLabel('Secret key', { exact: true })
    assert.equal(await key.inputValue(), 'not-a-key')
    assert.equal(await key.getAttribute('type'), 'password')
    assert.equal(await form.getByRole('checkbox', { name: 'EUR' }).isChecked(), true)
  })
}

const CONTROLS =
  'main a, main button, main input:not([type=hidden]), main select, main textarea, main summary, main [role=switch]'

scenario(
  'on a phone every control of the settings tabs that held small ones, and the inbox link to them, is 44px high',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    await api(context, 'POST', '/api/workspaces/1/integrations', {
      provider: 'stripe',
      name: 'shop',
      secrets: { api_key: `${['sk', 'test'].join('_')}_${'a'.repeat(24)}` },
      settings: {},
      max_amount_minor: 50000,
      currencies: ['EUR'],
    })
    for (const [width, path, heading] of [
      [390, '/w/1/notifications', 'Notifications'],
      [390, '/w/1/admin/general', 'General'],
      [390, '/w/1/admin/integration-approvals', 'App requests'],
      [390, '/w/1/admin/integration-events', 'Service activity'],
      [390, '/w/1/settings/cli-accounts', 'Your coding agents'],
      [390, '/w/1/settings/about', 'About'],
      [320, '/w/1/admin/integration-approvals', 'App requests'],
      [320, '/w/1/admin/integration-events', 'Service activity'],
      [390, '/w/1/admin/voice', 'Spoken replies'],
      [390, '/w/1/server/capacity', 'Capacity'],
      [320, '/w/1/admin/voice', 'Spoken replies'],
      [320, '/w/1/server/capacity', 'Capacity'],
    ]) {
      await page.setViewportSize({ width, height: 844 })
      await page.goto(path)
      await page.getByRole('heading', { name: heading, level: 1 }).waitFor()
      await page.waitForTimeout(500)
      assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), true)
      assert.deepEqual(await smallTargets(page, CONTROLS), [], `${path} at ${width}`)
      const choices = await page.locator('.ui-segment').evaluateAll((els) =>
        els.map((el) => {
          const r = el.getBoundingClientRect()
          return { top: r.top, bottom: r.bottom, left: r.left, right: r.right }
        }),
      )
      if (path.endsWith('integration-approvals') || path.endsWith('integration-events')) {
        assert.ok(choices.length > 1, `no filter choices on ${path} at ${width}`)
        if (width === 320) {
          const rows = new Set(choices.map((c) => Math.round(c.top)))
          assert.ok(rows.size > 1, `the filter on ${path} does not wrap at ${width}`)
        }
      }
      for (const a of choices)
        for (const b of choices)
          if (a !== b && a.left < b.right && b.left < a.right) {
            assert.ok(
              a.bottom <= b.top + 0.5 || b.bottom <= a.top + 0.5,
              `two choices of a filter overlap on ${path} at ${width}`,
            )
          }
    }
  },
  { touch: true },
)

for (const [path, group] of [
  ['/w/1/admin/voice', 'AI and voice'],
  ['/w/1/settings/tokens', 'Security'],
  ['/w/1/server/capacity', 'Server health'],
]) {
  scenario(
    `the row of ${group} pages at ${path} stays inside a 320px screen, scrolls by itself and is walked with the arrow keys`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width: 320, height: 844 })
      await page.goto(path)
      const row = page.getByRole('navigation', { name: group })
      await row.waitFor()
      const links = await row.getByRole('link').all()
      assert.ok(links.length > 1)
      assert.equal(await row.locator('[aria-current="page"]').getAttribute('href'), path)
      const sideways = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      assert.ok(sideways <= 0, `${path}: the page is ${sideways}px wider than the screen`)
      const box = await row.boundingBox()
      assert.ok(box && box.x >= 0 && box.x + box.width <= 320.5, `${path}: the row leaves the screen`)
      await links[0].focus()
      for (const link of links.slice(1)) {
        await page.keyboard.press('ArrowRight')
        assert.ok(await link.evaluate((el) => el === document.activeElement))
        const tab = await link.boundingBox()
        assert.ok(
          tab && tab.x >= box.x - 1 && tab.x + tab.width <= box.x + box.width + 1,
          `${path}: focused link is clipped`,
        )
      }
      await page.keyboard.press('Home')
      assert.ok(await links[0].evaluate((el) => el === document.activeElement))
      await page.keyboard.press('End')
      assert.ok(await links.at(-1).evaluate((el) => el === document.activeElement))
    },
  )
}

scenario(
  'on a phone the settings section picker is set off from the page that scrolls under it by a line and its own background',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/admin/general')
    const picker = page.locator('.settings-picker')
    await picker.waitFor()
    const look = await picker.evaluate((el) => {
      const cs = getComputedStyle(el)
      const page = document.querySelector('.settings-page').getBoundingClientRect()
      return {
        line: parseFloat(cs.borderBlockEndWidth),
        background: cs.backgroundColor,
        gap: parseFloat(cs.paddingBlockEnd),
        gapToPage: Math.round(page.top - el.getBoundingClientRect().bottom),
      }
    })
    assert.ok(look.line > 0, 'no line under the picker')
    assert.ok(look.gap > 0, 'the picker touches the page under it')
    assert.notEqual(look.background, 'rgba(0, 0, 0, 0)', 'the picker has no background of its own')
    assert.equal(look.gapToPage, 0)
  },
  { contextOptions: { hasTouch: true } },
)

for (const [group, heading] of [
  ['email', 'Address and email'],
  ['signin', 'Accounts and sign-in'],
  ['retention', 'Storage and retention'],
  ['network', 'Network access'],
  ['agents', 'AI and voice'],
  ['speech', 'Voice'],
  ['setup', 'Installation'],
]) {
  scenario(
    `on a 320px touch screen every info button of the Server ${group} page is at least 44px wide and high`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width: 320, height: 844 })
      await page.goto(`/w/1/server/${group}`)
      await page.getByRole('heading', { name: heading, level: 1 }).waitFor()
      await page.locator('.ui-info-tip .ui-icon-button').first().waitFor()
      assert.equal(await page.evaluate(() => matchMedia('(pointer: coarse)').matches), true)
      const small = await page.locator('.ui-info-tip .ui-icon-button').evaluateAll((els) =>
        els
          .map((el) => {
            const r = el.getBoundingClientRect()
            return { name: el.closest('li')?.querySelector('code')?.textContent, w: r.width, h: r.height }
          })
          .filter((b) => b.w < 43.5 || b.h < 43.5),
      )
      assert.deepEqual(small, [])
    },
    { touch: true },
  )
}

for (const [width, dir, touch] of [
  [1440, 'ltr', false],
  [320, 'ltr', true],
  [320, 'rtl', true],
]) {
  scenario(
    `a setting’s info button opens its panel inside the screen at ${width}px, ${dir}, and Escape or a press outside closes it`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 700 })
      await page.goto('/w/1/server/email')
      await page.evaluate((d) => {
        document.documentElement.dir = d
      }, dir)
      const button = page.getByRole('button', { name: 'About SMTP server', exact: true })
      const panel = page.getByRole('region', { name: 'About SMTP server', exact: true })
      await button.waitFor()
      const inside = async () => {
        const box = await panel.boundingBox()
        assert.ok(box && box.x >= 0 && box.x + box.width <= width + 0.5, JSON.stringify(box))
        assert.ok(box.y >= 0 && box.y + box.height <= 700.5, JSON.stringify(box))
      }
      if (touch) await button.tap()
      else {
        await button.hover()
        await panel.waitFor()
        await panel.hover()
        await page.waitForTimeout(400)
        assert.equal(await panel.isVisible(), true, 'the pointer moved into the panel')
        await page.mouse.move(2, 2)
        await panel.waitFor({ state: 'hidden' })
        await button.click()
      }
      await panel.waitFor()
      await inside()
      await context.grantPermissions(['clipboard-read', 'clipboard-write'])
      const copy = panel.getByRole('button', { name: 'Copy smtp_host' })
      if (touch) await copy.tap()
      else await copy.click()
      await panel.getByText('Copied').waitFor()
      assert.equal(await page.evaluate(() => navigator.clipboard.readText()), 'smtp_host')
      await page.keyboard.press('Escape')
      await panel.waitFor({ state: 'hidden' })
      assert.equal(await button.evaluate((el) => el === document.activeElement), true)
      await page.keyboard.press('Enter')
      await panel.waitFor()
      if (touch) await page.touchscreen.tap(2, 350)
      else await page.mouse.click(2, 350)
      await panel.waitFor({ state: 'hidden' })
      for (const about of await page.locator('.ui-info-tip .ui-icon-button').all()) {
        await about.press('Enter')
        const open = page.locator('.ui-info-tip-panel[data-open]')
        assert.equal(await open.count(), 1)
        const box = await open.boundingBox()
        assert.ok(box && box.x >= 0 && box.x + box.width <= width + 0.5 && box.y >= 0 && box.y + box.height <= 700.5)
        await page.keyboard.press('Escape')
      }
    },
    { touch },
  )
}

for (const [width, dir, touch] of [
  [1440, 'ltr', false],
  [390, 'ltr', true],
  [320, 'rtl', true],
]) {
  scenario(
    `the pages that explain themselves keep it in info buttons that open inside the screen at ${width}px, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 844 })
      for (const [path, names] of [
        ['/w/1/settings/dictation', ['About Dictation']],
        ['/w/1/settings/connections', ['About Cloud files']],
        ['/w/1/settings/skills', ['About Skills']],
        ['/w/1/admin/audit', ['About Audit log']],
        ['/w/1/admin/agent-activity', ['About Approvals']],
        [
          '/w/1/server/capacity',
          ['About Data disk', 'About Storage in this workspace', 'About Load', 'About By area', 'About Chats'],
        ],
      ]) {
        await page.goto(path)
        await page.evaluate((d) => {
          document.documentElement.dir = d
        }, dir)
        for (const name of names) {
          const button = page.getByRole('button', { name, exact: true })
          const panel = page.getByRole('region', { name, exact: true })
          await button.waitFor()
          assert.equal(await panel.isVisible(), false, `${name} starts closed`)
          if (touch) await button.tap()
          else await button.click()
          await panel.waitFor()
          const box = await panel.boundingBox()
          assert.ok(box && box.x >= 0 && box.x + box.width <= width + 0.5, `${name}: ${JSON.stringify(box)}`)
          assert.ok(box.y >= 0 && box.y + box.height <= 844.5, `${name}: ${JSON.stringify(box)}`)
          await page.keyboard.press('Escape')
          await panel.waitFor({ state: 'hidden' })
        }
        if (touch) assert.deepEqual(await smallTargets(page, '.ui-info-tip .ui-icon-button'), [], path)
        const [scroll, client] = await page.evaluate(() => [
          document.documentElement.scrollWidth,
          document.documentElement.clientWidth,
        ])
        assert.ok(scroll <= client, `${path} scrolls sideways at ${width}`)
      }
    },
    { touch },
  )
}

for (const [width, dir] of [
  [1440, 'ltr'],
  [390, 'ltr'],
  [320, 'ltr'],
  [320, 'rtl'],
]) {
  const contact = `https://${'a'.repeat(160)}.example`
  const configFile = join(mkdtempSync(join(tmpdir(), 'tt-server-settings-')), 'taskto.conf')
  writeFileSync(configFile, 'kb_max_unversioned_size = "9007199254740992"\n')
  scenario(
    `the operator’s server pages list every setting inside the screen at ${width}px, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 844 })
      const shownValue = (name) =>
        page
          .locator('.server-setting', { has: page.locator('code', { hasText: new RegExp(`^${name}$`) }) })
          .locator('.server-setting-value')
          .textContent()
      let listed = 0
      for (const [group, heading] of [
        ['email', 'Address and email'],
        ['signin', 'Accounts and sign-in'],
        ['retention', 'Storage and retention'],
        ['network', 'Network access'],
        ['agents', 'AI and voice'],
        ['speech', 'Voice'],
        ['setup', 'Installation'],
      ]) {
        await page.goto(`/w/1/server/${group}`)
        await page.evaluate((d) => {
          document.documentElement.dir = d
        }, dir)
        await page.getByRole('heading', { name: heading, level: 1 }).waitFor()
        const rows = page.locator('.server-setting')
        await rows.first().waitFor()
        listed += await rows.count()
        const sideways = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
        assert.ok(sideways <= 0, `${group}: the page is ${sideways}px wider than the screen`)
        const outside = await rows.evaluateAll((els) =>
          els
            .map((el) => el.getBoundingClientRect())
            .filter((r) => r.left < -0.5 || r.right > window.innerWidth + 0.5)
            .map((r) => `${Math.round(r.left)}–${Math.round(r.right)}`),
        )
        assert.deepEqual(outside, [], group)
        const metaOutside = await page
          .locator('.server-setting-marks > *, .server-setting-marks .ui-state-mark')
          .evaluateAll((els) =>
            els
              .map((el) => ({ text: el.textContent, box: el.getBoundingClientRect() }))
              .filter(({ box }) => box.left < -0.5 || box.right > window.innerWidth + 0.5)
              .map(({ text }) => text),
          )
        assert.deepEqual(metaOutside, [], group)
        const clipped = await page
          .locator('.server-setting-value')
          .evaluateAll((els) => els.filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.textContent))
        assert.deepEqual(clipped, [], group)
        if (group === 'email') {
          assert.equal(await page.locator('.server-setting', { hasText: 'smtp_password' }).first().isVisible(), true)
          assert.equal(await shownValue('push_contact'), contact)
        }
        if (group === 'retention') {
          assert.equal(await shownValue('storage_quota_workspace'), 'Unlimited')
          assert.equal(await shownValue('kb_max_unversioned_size'), '1,024 TiB')
        }
        if (group === 'setup') assert.equal(await shownValue('browser_chromium'), 'Detected automatically')
      }
      assert.ok(listed >= 50, 'every setting of the configuration reference is listed')
    },
    { serverArgs: ['-push-contact', contact, '-config', configFile] },
  )
}

for (const [width, dir] of [
  [1440, 'ltr'],
  [320, 'ltr'],
  [320, 'rtl'],
]) {
  scenario(
    `the operator saves an SMTP server and a quota on the Server screen and they stay after a reload at ${width}px, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 844 })
      const open = async (group, heading) => {
        await page.goto(`/w/1/server/${group}`)
        await page.evaluate((d) => {
          document.documentElement.dir = d
        }, dir)
        await page.getByRole('heading', { name: heading, level: 1 }).waitFor()
      }
      await open('email', 'Address and email')
      const row = (name) =>
        page.locator('.server-setting', { has: page.locator('code', { hasText: new RegExp(`^${name}$`) }) })

      const smtp = row('smtp_host')
      await smtp.getByRole('button', { name: /^Edit / }).click()
      await smtp.getByLabel('SMTP server', { exact: true }).fill('mail.example.org')
      await smtp.getByLabel('Email sender', { exact: true }).fill('taskto@example.org')
      const inside = await smtp.locator('input, button, select').evaluateAll((els) =>
        els
          .map((el) => ({ box: el.getBoundingClientRect(), text: el.textContent || el.getAttribute('aria-label') }))
          .filter(({ box }) => box.left < -0.5 || box.right > window.innerWidth + 0.5)
          .map(({ text }) => text),
      )
      assert.deepEqual(inside, [])
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth <= 0), true)
      await smtp.getByRole('button', { name: 'Save' }).click()
      await smtp.getByText('Saved. It is in use now.').waitFor()
      assert.equal(await smtp.locator('.server-setting-value').textContent(), 'mail.example.org')
      assert.match(await row('smtp_from').locator('.server-setting-value').textContent(), /taskto@example\.org/)
      assert.match(await smtp.locator('.ui-info-tip-panel').textContent(), /Saved on this screen/)
      const focused = await page.evaluate(() => document.activeElement?.getAttribute('aria-label'))
      assert.equal(focused, 'Edit SMTP server')

      const bad = row('smtp_port')
      await bad.getByRole('button', { name: /^Edit / }).click()
      await bad.getByLabel('SMTP port', { exact: true }).fill('99999')
      await bad.getByRole('button', { name: 'Save' }).click()
      await bad.locator('.ui-field-error').waitFor()
      assert.equal(await bad.locator('.ui-field-error').isVisible(), true)

      await open('retention', 'Storage and retention')
      const quota = row('storage_quota_workspace')
      await quota.getByRole('button', { name: /^Edit / }).click()
      await quota.getByLabel('Storage quota per workspace', { exact: true }).fill('2GiB')
      await quota.getByRole('button', { name: 'Save' }).click()
      const lowering = page.getByRole('alertdialog', { name: 'Lower this limit?' })
      await lowering.waitFor()
      assert.match(await lowering.textContent(), /0 of 1 workspaces are over the new quota\./)
      assert.match(await lowering.textContent(), /Nothing is removed\./)
      await lowering.getByRole('button', { name: 'Lower and save' }).click()
      await quota.getByText('Saved. It is in use now.').waitFor()
      assert.equal(await quota.locator('.server-setting-value').textContent(), '2 GiB')

      await page.reload()
      await page.getByRole('heading', { name: 'Storage and retention', level: 1 }).waitFor()
      assert.equal(await row('storage_quota_workspace').locator('.server-setting-value').textContent(), '2 GiB')
      await open('email', 'Address and email')
      assert.equal(await row('smtp_host').locator('.server-setting-value').textContent(), 'mail.example.org')
      await page.getByRole('button', { name: 'Send a test email' }).waitFor()
    },
  )
}

for (const [width, dir] of [
  [1440, 'ltr'],
  [320, 'ltr'],
  [320, 'rtl'],
]) {
  scenario(
    `the operator narrows an egress policy, trusts a proxy after its check, and adds a sign-in provider at ${width}px, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 844 })
      await page.goto('/w/1/server/network')
      await page.evaluate((d) => {
        document.documentElement.dir = d
      }, dir)
      await page.getByRole('heading', { name: 'Network access', level: 1 }).waitFor()
      const row = (name) =>
        page.locator('.server-setting', { has: page.locator('code', { hasText: new RegExp(`^${name}$`) }) })
      const noOverflow = async () =>
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth <= 0), true)

      const later = async () => {
        const ask = page.getByRole('alertdialog', { name: 'Restart the server now?' })
        await ask.waitFor()
        await noOverflow()
        await ask.getByRole('button', { name: 'Later' }).click()
        await ask.waitFor({ state: 'detached' })
      }

      const egress = row('provider_egress_workspace')
      await egress.getByRole('button', { name: /^Edit / }).click()
      await egress.getByLabel('Where workspace AI services may connect', { exact: true }).fill('public')
      await egress.getByLabel('Your password', { exact: true }).fill(owner.password)
      await egress.getByRole('button', { name: 'Save' }).click()
      await later()
      await egress.getByText('Saved. It takes effect after the server restarts.').waitFor()
      assert.equal(
        await egress.locator('.server-setting-value').textContent(),
        'Saved for next restart: Public internet only',
      )

      const proxies = row('trusted_proxies')
      await proxies.getByRole('button', { name: /^Edit / }).click()
      await proxies.getByLabel('Trusted proxies', { exact: true }).fill('10.0.0.0/8')
      await proxies.getByRole('button', { name: 'Preview' }).click()
      await proxies.getByText('What the server would see for you').waitFor()
      assert.match(await proxies.locator('.server-proxy-facts').textContent(), /127\.0\.0\.1/)
      await proxies.getByLabel('Confirmation phrase', { exact: true }).fill('trust these addresses')
      await proxies.getByLabel('Your password', { exact: true }).fill(owner.password)
      await noOverflow()
      await proxies.getByRole('button', { name: 'Save' }).click()
      await later()
      await proxies.getByText('Saved. It takes effect after the server restarts.').waitFor()
      assert.equal(await proxies.locator('.server-setting-value').textContent(), 'Saved for next restart: 10.0.0.0/8')

      await page.goto('/w/1/server/signin')
      await page.getByRole('heading', { name: 'Accounts and sign-in', level: 1 }).waitFor()
      const panel = page.locator('.server-providers')
      await panel.getByRole('button', { name: 'Add a provider' }).click()
      await panel.getByLabel('Short name', { exact: true }).fill('okta')
      await panel.getByLabel('Name people see', { exact: true }).fill('Okta')
      await panel.getByLabel('Provider’s address', { exact: true }).fill('https://login.example.org')
      await panel.getByLabel('Client ID', { exact: true }).fill('client-1')
      await panel.getByLabel('Client secret', { exact: true }).fill('e2e-secret-value')
      await panel.getByLabel('Your password', { exact: true }).fill(owner.password)
      await noOverflow()
      await panel.getByRole('button', { name: 'Save' }).click()
      await later()
      await panel.getByText('Okta', { exact: true }).waitFor()
      assert.equal(await panel.getByText('Secret set').isVisible(), true)
      assert.equal(
        await page
          .locator('body')
          .textContent()
          .then((t) => t.includes('e2e-secret-value')),
        false,
      )
      await noOverflow()

      await page.reload()
      await page.getByRole('heading', { name: 'Accounts and sign-in', level: 1 }).waitFor()
      await page.locator('.server-providers').getByText('Okta', { exact: true }).waitFor()
      assert.equal(await page.locator('.server-providers').getByText('A saved change waits for a restart').count(), 1)
      await page.goto('/w/1/server/network')
      await page.getByRole('heading', { name: 'Network access', level: 1 }).waitFor()
      assert.equal(
        await row('provider_egress_workspace').locator('.server-setting-value').textContent(),
        'Saved for next restart: Public internet only',
      )
      assert.equal(
        await row('trusted_proxies').locator('.server-setting-value').textContent(),
        'Saved for next restart: 10.0.0.0/8',
      )
    },
    { publicUrl: true },
  )
}

scenario(
  'the providers and the proxy check keep their buttons and fields at a size a finger can hit',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/server/signin')
    await page.getByRole('heading', { name: 'Accounts and sign-in', level: 1 }).waitFor()
    const panel = page.locator('.server-providers')
    await panel.getByRole('button', { name: 'Add a provider' }).click()
    assert.deepEqual(
      await smallTargets(page, '.server-providers button, .server-providers input, .server-providers [role=switch]'),
      [],
    )
    await panel.getByRole('button', { name: 'Cancel' }).click()
    await page.goto('/w/1/server/network')
    await page.getByRole('heading', { name: 'Network access', level: 1 }).waitFor()
    const proxies = page.locator('.server-setting', { has: page.locator('code', { hasText: /^trusted_proxies$/ }) })
    await proxies.getByRole('button', { name: /^Edit / }).click()
    await proxies.getByLabel('Trusted proxies', { exact: true }).fill('10.0.0.0/8')
    await proxies.getByRole('button', { name: 'Preview' }).click()
    await proxies.getByText('What the server would see for you').waitFor()
    assert.deepEqual(await smallTargets(page, '.server-setting button, .server-setting input'), [])
  },
  { contextOptions: { hasTouch: true }, publicUrl: true },
)

for (const [width, dir] of [
  [1440, 'ltr'],
  [320, 'ltr'],
  [320, 'rtl'],
]) {
  scenario(
    `a shorter audit retention is confirmed with its counts, saved with its receipt and kept after a reload at ${width}px, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 844 })
      await page.goto('/w/1/server/retention')
      await page.evaluate((d) => {
        document.documentElement.dir = d
      }, dir)
      await page.getByRole('heading', { name: 'Storage and retention', level: 1 }).waitFor()
      const row = page.locator('.server-setting', { has: page.locator('code', { hasText: /^audit_retention$/ }) })
      const before = await row.locator('.server-setting-value').textContent()

      await row.getByRole('button', { name: /^Edit / }).click()
      await row.getByLabel('Audit log retention', { exact: true }).fill('30')
      await row.getByRole('button', { name: 'Save' }).click()
      const dialog = page.getByRole('alertdialog', { name: 'Keep records for a shorter time?' })
      await dialog.waitFor()
      assert.match(await dialog.textContent(), /\d+ audit events? would be removed\./)
      assert.match(await dialog.textContent(), /Audit log cleanup runs hourly/)
      assert.match(await dialog.textContent(), /can’t be brought back/)
      const box = await dialog.boundingBox()
      assert.ok(box && box.x >= -0.5 && box.x + box.width <= width + 0.5, 'the dialog is inside the screen')
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth <= 0), true)
      assert.equal(await page.evaluate(() => document.activeElement?.textContent), 'Cancel')

      await dialog.getByRole('button', { name: 'Cancel' }).click()
      await dialog.waitFor({ state: 'hidden' })
      assert.equal(await row.getByLabel('Audit log retention', { exact: true }).inputValue(), '30')
      assert.equal(await page.getByText('Saved. It is in use now.').count(), 0)

      await row.getByRole('button', { name: 'Save' }).click()
      await dialog.waitFor()
      await dialog.getByRole('button', { name: 'Shorten and save' }).click()
      await row.getByText('Saved. It is in use now.').waitFor()
      assert.equal(await row.locator('.server-setting-value').textContent(), '30 days')
      assert.notEqual(before, '30 days')
      assert.match(await row.locator('.ui-info-tip-panel').textContent(), /Saved on this screen/)

      await page.reload()
      await page.getByRole('heading', { name: 'Storage and retention', level: 1 }).waitFor()
      assert.equal(await row.locator('.server-setting-value').textContent(), '30 days')

      await row.getByRole('button', { name: /^Edit / }).click()
      await row.getByLabel('Audit log retention', { exact: true }).fill('90')
      await row.getByRole('button', { name: 'Save' }).click()
      await row.getByText('Saved. It is in use now.').waitFor()
      assert.equal(await page.getByRole('alertdialog').count(), 0)
      assert.equal(await row.locator('.server-setting-value').textContent(), '90 days')
    },
  )
}

scenario(
  'the retention dialog keeps its buttons at a size a finger can hit',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/server/retention')
    await page.getByRole('heading', { name: 'Storage and retention', level: 1 }).waitFor()
    const row = page.locator('.server-setting', { has: page.locator('code', { hasText: /^audit_retention$/ }) })
    await row.getByRole('button', { name: /^Edit / }).click()
    await row.getByLabel('Audit log retention', { exact: true }).fill('30')
    await row.getByRole('button', { name: 'Save' }).click()
    await page.getByRole('alertdialog').waitFor()
    await page.evaluate(() => Promise.all(document.getAnimations().map((a) => a.finished)))
    assert.deepEqual(await smallTargets(page, '[role=alertdialog] button'), [])
    await page.keyboard.press('Escape')
    await page.getByRole('alertdialog').waitFor({ state: 'hidden' })
  },
  { contextOptions: { hasTouch: true } },
)

scenario(
  'the Server screen keeps its edit buttons and fields at a size a finger can hit',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/w/1/server/email')
    await page.getByRole('heading', { name: 'Address and email', level: 1 }).waitFor()
    const smtp = page.locator('.server-setting', { has: page.locator('code', { hasText: /^smtp_host$/ }) })
    await smtp.getByRole('button', { name: /^Edit / }).click()
    assert.deepEqual(
      await smallTargets(page, '.server-setting button, .server-setting input, .server-setting select'),
      [],
    )
    await page.keyboard.press('Escape')
  },
  { contextOptions: { hasTouch: true } },
)

for (const [width, dir, touch] of [
  [1440, 'ltr', false],
  [390, 'ltr', true],
  [320, 'rtl', true],
]) {
  scenario(
    `the operator sees the local models with their sizes, and picking one before saving sends nothing at ${width}px, ${dir}`,
    async (s) => {
      const { page } = s
      await setUp(s)
      await page.setViewportSize({ width, height: 844 })
      const writes = []
      page.on('request', (req) => {
        if (req.method() !== 'GET' && req.url().includes('/server-settings')) writes.push(req.url())
      })
      await page.goto('/w/1/server/speech')
      await page.evaluate((d) => {
        document.documentElement.dir = d
      }, dir)
      await page.getByRole('heading', { name: 'Voice', level: 1 }).waitFor()
      const row = page.locator('.server-setting', { has: page.locator('code', { hasText: /^dictation_local$/ }) })
      await row.locator('.server-model').first().waitFor()
      await row.getByRole('button', { name: /^Edit / }).click()
      const select = row.getByLabel('Local dictation model', { exact: true })
      const options = await select.locator('option').allTextContents()
      assert.equal(options.length, 3)
      assert.match(options[0], /^Parakeet v3: 25 European languages, including Portuguese \([\d.,]+ [A-Z]?B, /)
      assert.match(options[1], /^Whistle: 7 languages, without Portuguese \([\d.,]+ [A-Z]?B, /)
      assert.equal(options[2], 'Off')
      await select.selectOption('whistle')
      assert.match(await row.textContent(), /Saving starts the download of Whistle|already downloading|Downloaded/)
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth <= 0), true)
      const outside = await row.locator('.server-model, select, button').evaluateAll((els) =>
        els
          .map((el) => el.getBoundingClientRect())
          .filter((r) => r.left < -0.5 || r.right > window.innerWidth + 0.5)
          .map((r) => `${Math.round(r.left)}–${Math.round(r.right)}`),
      )
      assert.deepEqual(outside, [])
      if (touch) assert.deepEqual(await smallTargets(page, '.server-edit select, .server-edit button'), [])
      await row.getByRole('button', { name: 'Cancel' }).click()
      assert.deepEqual(writes, [])
    },
    { touch },
  )
}

for (const touch of [false, true]) {
  scenario(
    `at tablet and laptop widths a Settings and a Workspace admin page is either folded into the picker or at least 640px wide (${touch ? 'touch' : 'mouse'})`,
    async (s) => {
      const { page } = s
      await setUp(s)
      for (const path of ['/w/1/settings/profile', '/w/1/admin/audit']) {
        for (const width of [820, 901, 937, 1024, 1200]) {
          await page.setViewportSize({ width, height: 900 })
          await page.goto(path)
          await page.locator('.settings-page').waitFor()
          const seen = await page.evaluate(() => ({
            menuShown: getComputedStyle(document.querySelector('.settings-nav')).display !== 'none',
            pickerShown: getComputedStyle(document.querySelector('.settings-picker')).display !== 'none',
            page: document.querySelector('.settings-page').getBoundingClientRect().width,
          }))
          assert.equal(
            seen.menuShown !== seen.pickerShown,
            true,
            `${path} at ${width}: the menu or the picker, not both`,
          )
          assert.ok(
            !seen.menuShown || seen.page >= 640,
            `${path} at ${width}: the menu is open and the page is ${seen.page}px`,
          )
          if (path.endsWith('/audit') && width >= 820) {
            const lines = await page
              .locator('.settings-audit-when > time')
              .first()
              .evaluate((el) => {
                const line = parseFloat(getComputedStyle(el).lineHeight)
                return Math.round(el.getBoundingClientRect().height / line)
              })
            assert.equal(lines, 1, `the audit log’s date is on ${lines} lines at ${width}`)
          }
        }
      }
    },
    { touch },
  )
}

scenario(
  'on a phone the folded Settings header puts the page title near the top and the picker shows the page name in full',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.setViewportSize({ width: 390, height: 844 })
    for (const [path, name] of [
      ['/w/1/settings/sessions', 'Security'],
      ['/w/1/admin/audit', 'Audit log'],
    ]) {
      await page.goto(path)
      const title = page.getByRole('heading', { level: 1 })
      await title.waitFor()
      const top = await title.evaluate((h) => h.getBoundingClientRect().top)
      assert.ok(top <= 220, `${path}: the title starts ${top}px down`)
      const closed = await page.locator('.settings-picker select').evaluate((el) => el.selectedOptions[0].textContent)
      assert.equal(closed, name)
      assert.equal(await page.locator('.settings-picker .settings-nav-description').count(), 0)
    }
  },
  { touch: true },
)
