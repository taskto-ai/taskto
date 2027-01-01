import assert from 'node:assert/strict'
import { api, owner, scenario, setUp } from '../support.mjs'

const WIDE = { width: 1280, height: 900 }
const RAIL = { width: 820, height: 900 }

const keycap = (page) => page.locator('.ui-shell-search .ui-shell-search-keys')
const tip = (page) => page.locator('.ui-tooltip[data-open]')

async function readable(locator) {
  await locator.waitFor()
  const seen = await locator.evaluate((el) => {
    const { left, right, width, height } = el.getBoundingClientRect()
    return { inside: left >= 0 && right <= innerWidth, width, height, cut: el.scrollWidth > el.clientWidth + 1 }
  })
  assert.ok(seen.inside && seen.width > 16 && seen.height > 12 && !seen.cut, JSON.stringify(seen))
}

for (const { platform, locale, search, title, keys, press } of [
  { platform: 'Linux x86_64', locale: 'en', search: 'Search', title: 'Search', keys: 'Ctrl+K', press: 'Control+k' },
  { platform: 'macOS', locale: 'pt-BR', search: 'Buscar', title: 'Busca', keys: '⌘K', press: 'Meta+k' },
]) {
  scenario(`the search button shows ${keys} in ${locale}, in the sidebar and in the rail's tooltip`, async (s) => {
    const { page, context } = s
    await page.addInitScript((name) => {
      Object.defineProperty(navigator, 'platform', { get: () => name })
      Object.defineProperty(navigator, 'userAgentData', { get: () => ({ platform: name }) })
    }, platform)
    await setUp(s)
    await api(context, 'PATCH', '/api/me', { locale })
    await page.setViewportSize(WIDE)
    await page.goto('/w/1/home')
    const button = page.locator('.ui-shell-search')
    await button.getByText(search, { exact: true }).waitFor()
    await readable(keycap(page))
    assert.equal(await keycap(page).textContent(), keys)

    await page.keyboard.press(press)
    const palette = page.getByRole('dialog', { name: title, exact: true })
    await palette.waitFor()
    await page.keyboard.press('Escape')
    await palette.waitFor({ state: 'hidden' })

    await page.setViewportSize(RAIL)
    await page.waitForFunction(() => document.querySelector('.ui-shell-sidebar').getBoundingClientRect().width < 80)
    await button.hover()
    await readable(tip(page).locator('kbd'))
    assert.equal(await tip(page).textContent(), `${search}${keys}`)
    await page.mouse.move(600, 600)
    await tip(page).waitFor({ state: 'hidden' })

    await page.locator('.ui-shell-switcher-button').focus()
    await page.keyboard.press('Tab')
    assert.ok(await button.evaluate((el) => el === document.activeElement), 'Tab reaches the search button')
    await readable(tip(page).locator('kbd'))
    assert.equal(await tip(page).textContent(), `${search}${keys}`)
  })
}

scenario(
  'a touch tablet shows no key label on the search button',
  async (s) => {
    const { page } = s
    await setUp(s)
    await page.locator('.ui-shell-search').waitFor()
    assert.equal(await keycap(page).isVisible(), false)
    await page.setViewportSize({ width: 390, height: 844 })
    assert.equal(await page.locator('.ui-shell-bar-search .ui-shell-search-keys').isVisible(), false)
  },
  { viewport: WIDE, touch: true, contextOptions: { isMobile: true } },
)

for (const { device, settings, media } of [
  {
    device: 'a virtual screen without a pointer',
    settings: 'primaryPointerType=1,availablePointerTypes=1,primaryHoverType=1,availableHoverTypes=1',
    media: '(pointer: none)',
  },
  {
    device: 'a touch laptop with a trackpad',
    settings: 'primaryPointerType=2,availablePointerTypes=6,primaryHoverType=1,availableHoverTypes=3',
    media: '(pointer: coarse) and (hover: none) and (any-pointer: fine) and (any-hover: hover)',
  },
]) {
  scenario(`the sidebar shows the key label on ${device}`, async (s) => {
    await setUp(s)
    const browser = await s.browser.browserType().launch({ args: [`--blink-settings=${settings}`] })
    try {
      const page = await browser.newPage({ baseURL: s.base, viewport: WIDE })
      await api(page.context(), 'POST', '/api/login', { email: owner.email, password: owner.password })
      await page.goto('/w/1/home')
      assert.ok(await page.evaluate((query) => matchMedia(query).matches, media), device)
      await readable(keycap(page))
      await page.setViewportSize({ width: 390, height: 844 })
      await page.locator('.ui-shell-bar-search').waitFor()
      assert.equal(await page.locator('.ui-shell-bar-search .ui-shell-search-keys').isVisible(), false)
    } finally {
      await browser.close()
    }
  })
}
