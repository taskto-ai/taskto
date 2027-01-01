import assert from 'node:assert/strict'
import { api, focusOn, holdReply, scenario, setUp } from '../support.mjs'

const LONG = 'Launch of the redesigned customer onboarding across every region, partner and language in spring'

const SIZES = [
  [1440, 900],
  [844, 390],
  [390, 844],
  [320, 568],
]

const WORDS = {
  en: { add: 'Add a card', switch: /^Switch board/, filter: /^Filter the cards/ },
  'pt-BR': { add: 'Adicionar cartão', switch: /^Trocar de quadro/, filter: /^Filtrar os cartões/ },
}

const near = (a, b, what) => assert.ok(Math.abs(a - b) <= 1, `${what}: ${a} and ${b}`)

async function seed(context) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const mine = spaces.find((x) => x.kind === 'private')
  const team = await api(context, 'POST', '/api/workspaces/1/spaces', { name: 'Product team' })
  const at = (space) => `/api/workspaces/1/spaces/${space.id}/boards`
  const own = (await api(context, 'GET', at(mine))).boards[0]
  const long = await api(context, 'POST', at(team), { name: LONG })
  for (const [space, board] of [
    [mine, own],
    [team, long],
  ])
    await api(context, 'POST', `${at(space)}/${board.id}/cards`, {
      title: 'Labelled card',
      column: 'backlog',
      labels: ['copy'],
    })
  return { own: `/w/1/boards/${mine.id}:${own.id}`, long: `/w/1/boards/${team.id}:${long.id}` }
}

const layout = (scope) =>
  scope.locator('.ui-board').evaluate((el) => {
    const box = (each) => {
      const { left, right, top, bottom, height } = each.getBoundingClientRect()
      return { left, right, top, bottom, height }
    }
    const page = el.closest('.ui-page')
    const title = el.querySelector('h1')
    const seen = el.querySelector('.ui-page-header').cloneNode(true)
    for (const hidden of seen.querySelectorAll('.ui-visually-hidden, [role="menu"]')) hidden.remove()
    return {
      header: box(el.querySelector('.ui-page-header')),
      title: box(title),
      cut: title.scrollWidth - title.clientWidth,
      columns: box(el.querySelector('.ui-board-columns')),
      heads: [...el.querySelectorAll('.ui-board-column-head')].map((each) => each.getBoundingClientRect().bottom),
      actions: [...el.querySelectorAll('.ui-page-header-actions button')].map(box),
      overflow: page.scrollWidth - page.clientWidth,
      text: seen.textContent,
    }
  })

for (const locale of ['en', 'pt-BR']) {
  for (const [width, height] of SIZES) {
    const touch = width < 1440
    scenario(
      `a board's header says its name once and ends with its columns at ${width}px, ${locale}`,
      async (s) => {
        const { page, context } = s
        await setUp(s)
        const words = WORDS[locale]
        const paths = await seed(context)
        await api(context, 'PATCH', '/api/me', { locale })
        for (const [path, name] of [
          [paths.own, 'Personal'],
          [paths.long, LONG],
        ]) {
          await page.goto(path)
          await page.locator(`html[lang="${locale}"]`).waitFor()
          await page.getByRole('button', { name: words.filter }).waitFor()
          for (const dir of ['ltr', 'rtl']) {
            await page.evaluate((value) => document.documentElement.setAttribute('dir', value), dir)
            const at = await layout(page)
            const [start, end] = dir === 'ltr' ? ['left', 'right'] : ['right', 'left']
            assert.equal(at.text.split(name).length, 2, `${at.text} says ${name} once`)
            assert.ok(!at.text.includes('Pessoal'), 'the name is not said again in another language')
            near(at.title[start], at.columns[start], `the title starts with the columns, ${dir}`)
            near(at.actions.at(-1)[end], at.columns[end], `the actions end with the columns, ${dir}`)
            assert.ok(at.cut <= 0 && at.overflow <= 1, `nothing is cut or scrolls sideways, ${dir}`)
            for (const box of at.actions) {
              assert.ok(box.left >= 0 && box.right <= width, `an action is inside ${width}px, ${dir}`)
              if (touch) assert.ok(box.height >= 44, `an action is ${box.height}px high`)
            }
          }
          await page.evaluate(() => document.documentElement.setAttribute('dir', 'ltr'))
        }
        await page.getByRole('button', { name: words.switch }).focus()
        await page.keyboard.press('Enter')
        await page.getByRole('menuitem', { name: locale === 'en' ? 'Personal' : 'Pessoal' }).focus()
        await page.keyboard.press('Enter')
        await page.getByRole('heading', { level: 1, name: 'Personal' }).waitFor()
        await focusOn(page.getByRole('button', { name: words.switch }))
      },
      { viewport: { width, height }, touch },
    )
  }
}

for (const [width, height] of SIZES) {
  scenario(
    `nothing in a board moves while it loads at ${width}px`,
    async (s) => {
      const { page, context } = s
      await setUp(s)
      const paths = await seed(context)
      const boards = await holdReply(page, 'GET', /\/spaces\/\d+\/boards$/)
      const cards = await holdReply(page, 'GET', /\/boards\/\d+\/cards$/)
      const steady = (a, b, when) => {
        near(a.header.height, b.header.height, `the header's height ${when}`)
        near(a.columns.top, b.columns.top, `the columns' top ${when}`)
        near(a.heads[0], b.heads[0], `the column names' line ${when}`)
      }
      await page.goto(paths.own)
      await boards.waitForHeld()
      await page.locator('.ui-board-columns[aria-busy]').waitFor()
      const first = await layout(page)
      boards.release()
      await page.getByRole('heading', { level: 1, name: 'Personal' }).waitFor()
      await cards.waitForHeld()
      const named = await layout(page)
      steady(first, named, 'when the name arrives')
      cards.release()
      await page.getByRole('button', { name: /^Filter the cards/ }).waitFor()
      const ready = await layout(page)
      steady(named, ready, 'when the cards arrive')
      near(named.actions.at(-1).left, ready.actions.at(-1).left, 'Add a card stays')
    },
    { viewport: { width, height }, touch: width < 1440 },
  )
}

scenario(
  'a long board name and its actions stay inside a narrow desk pane',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { long } = await seed(context)
    const desk = '/api/workspaces/1/desks/main'
    const { version } = await api(context, 'GET', desk)
    await api(context, 'PUT', `${desk}/layout`, {
      version,
      layout: {
        v: 1,
        focus: 'a',
        root: {
          split: 'row',
          sizes: [0.3, 0.7],
          children: [
            { group: 'a', active: 'board', tabs: [{ id: 'board', path: long }] },
            { group: 'b', active: 'home', tabs: [{ id: 'home', path: '/w/1/home' }] },
          ],
        },
      },
    })
    await page.goto(long)
    const pane = page.locator('[data-pane="a"] .desk-panel')
    await pane.getByRole('button', { name: /^Filter the cards/ }).waitFor()
    const at = await layout(pane)
    const host = await pane.boundingBox()
    near(at.actions.at(-1).right, at.columns.right, 'the actions end with the columns')
    assert.ok(at.cut <= 0 && at.overflow <= 1)
    for (const box of at.actions) assert.ok(box.left >= host.x && box.right <= host.x + host.width)
  },
  { viewport: { width: 1440, height: 900 } },
)

scenario('a blocked card is drawn like any other, with its mark in words beside what is late', async (s) => {
  const { page, context } = s
  await setUp(s)
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const base = `/api/workspaces/1/spaces/${spaces.find((x) => x.kind === 'private').id}/boards`
  const { boards } = await api(context, 'GET', base)
  const me = (await api(context, 'GET', '/api/me')).user.id
  const assignee = { kind: 'user', id: me }
  for (const card of [
    { title: 'Plain card' },
    { title: 'Stuck card', blocked_reason: 'waiting for legal', due: '2001-02-03', labels: ['copy'], assignee },
    { title: 'Late card', due: '2001-02-03', assignee },
    { title: 'Held card', assignee },
  ])
    await api(context, 'POST', `${base}/${boards[0].id}/cards`, { column: 'todo', ...card })
  await page.goto('/w/1/boards')
  const look = (name) =>
    page.locator('[data-card-open]', { hasText: name }).evaluate((el) => {
      const { backgroundColor, borderColor } = getComputedStyle(el)
      return { backgroundColor, borderColor }
    })
  await page.getByRole('button', { name: /^Stuck card/ }).waitFor()
  assert.deepEqual(await look('Stuck card'), await look('Plain card'))
  const badges = await page
    .locator('.ui-board-card .ui-badge')
    .evaluateAll((els) => els.map((el) => ({ text: el.textContent, height: el.offsetHeight })))
  assert.equal(badges.length, 3)
  for (const { text, height } of badges) assert.ok(height <= 24, `${text} is on one line (${height}px)`)
  const recent = new Date(Date.now() - 3 * 86_400_000).toISOString().slice(0, 10)
  await api(context, 'POST', `${base}/${boards[0].id}/cards`, { title: 'Recent card', column: 'doing', due: recent })
  await api(context, 'PATCH', '/api/me', { locale: 'pt-BR' })
  await page.reload()
  const lately = page.locator('[data-card-open]', { hasText: 'Recent card' }).locator('.ui-badge')
  await lately.waitFor()
  const line = await lately.evaluate((el) => ({ text: el.textContent, height: el.offsetHeight }))
  assert.match(line.text, /^Atrasado: /)
  assert.ok(line.height <= 24, `${line.text} is on one line (${line.height}px)`)
  const ends = await page
    .locator('.ui-board-card-who')
    .evaluateAll((els) =>
      els.map((el) => el.parentElement.getBoundingClientRect().right - el.getBoundingClientRect().right),
    )
  assert.equal(ends.length, 3)
  for (const gap of ends) near(gap, 0, 'who has a card is at its end')
})
