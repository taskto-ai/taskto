import assert from 'node:assert/strict'
import { openReply, streamReply } from '../replies.mjs'
import { scenario } from '../support.mjs'

const F = '```'
const fenced = (view) => `${F}taskto-view\n${JSON.stringify(view)}\n${F}`
const days = Array.from({ length: 90 }, (_, i) => new Date(Date.UTC(2026, 8, 1 + i)).toISOString().slice(0, 10))
const chart = {
  type: 'chart',
  title: 'Sales by channel',
  variant: 'bar',
  stacked: true,
  unit: '€',
  x: ['2026-08', '2026-09', '2026-10', '2026-11'],
  series: [
    { name: 'Store', values: [1200, 1350, 980, 1600] },
    { name: 'Online', values: [800, null, 1240, 1900] },
  ],
}
const NAMES = {
  Spending: [
    'Rent',
    'Groceries',
    'Transport',
    'Utilities',
    'Dining',
    'Other',
    'Health insurance',
    'Clothing',
    'Entertainment',
    'Education',
    'Subscriptions',
    'Travel',
  ],
  Gastos: [
    'Aluguel',
    'Supermercado',
    'Transporte',
    'Água e energia',
    'Restaurantes',
    'Outros',
    'Plano de saúde',
    'Vestuário',
    'Entretenimento',
    'Educação',
    'Assinaturas',
    'Viagens',
  ],
}
const spending = Object.entries(NAMES).map(([title, x]) => ({
  type: 'chart',
  title,
  variant: 'bar',
  unit: '$',
  x,
  series: [{ name: `${title} 2026`, values: x.map((_, i) => (i === 3 ? null : 900 - i * 75)) }],
}))
const flow = {
  type: 'chart',
  title: 'Cash flow',
  variant: 'bar',
  stacked: true,
  x: ['Q1', 'Q2'],
  series: [
    { name: 'In', values: [100, 80] },
    { name: 'Out', values: [-60, -90] },
    { name: 'Tax', values: [-40, 0] },
  ],
}
const visits = {
  type: 'chart',
  title: 'Visits a day',
  variant: 'line',
  x: days,
  series: [{ name: 'Visits', values: days.map((_, i) => 300 + ((i * 37) % 90)) }],
}
const stats = {
  type: 'stats',
  title: 'This month',
  items: [
    { label: 'Revenue', value: 3500.5, unit: '€' },
    { label: 'Orders', value: 128 },
    { label: 'Best day', value: '2026-11-27' },
  ],
}
const table = {
  type: 'table',
  title: 'Stock by item',
  columns: ['Item', 'Shelf', 'Left', 'Price', 'Supplier', 'Since', 'Note'],
  rows: Array.from({ length: 200 }, (_, i) => [
    `Item ${i + 1}`,
    `B${i % 9}`,
    i % 7 === 0 ? null : 1000 + i,
    9.5,
    'The tea house',
    '2026-09-01',
    i % 5 ? '' : 'Ask before the next order, since the price changes in the new year',
  ]),
}

const sideways = (page) =>
  page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)

for (const [width, touch] of [
  [390, true],
  [1440, false],
]) {
  scenario(
    `charts, numbers and tables are drawn in the reply at ${width}px`,
    async (s) => {
      const { page } = s
      await page.setViewportSize({ width, height: 900 })
      await openReply(
        s,
        `Here:\n\n${[chart, visits, stats, table, ...spending, flow].map(fenced).join('\n\n')}\n\nDone.`,
      )
      const bars = page.getByRole('figure', { name: 'Chart: Sales by channel' })
      const picture = bars.getByRole('img', { name: 'Sales by channel' })
      await picture.waitFor()
      const [frame, drawn] = [await bars.boundingBox(), await picture.boundingBox()]
      assert.ok(drawn.width > 250 && drawn.x >= frame.x && drawn.x + drawn.width <= frame.x + frame.width)
      assert.equal(await bars.getByRole('cell', { name: '1,350 €' }).count(), 1)

      for (const [title, names] of Object.entries(NAMES)) {
        const figure = page.getByRole('figure', { name: `Chart: ${title}` })
        const drawing = figure.getByRole('img', { name: title })
        await drawing.waitFor()
        const cutOff = await drawing.evaluate((svg, wanted) => {
          const edge = svg.getBoundingClientRect()
          return wanted.filter((name) => {
            const text = [...svg.querySelectorAll('text')].find((el) => el.textContent === name)
            const box = text?.getBoundingClientRect()
            return (
              !box ||
              box.left < edge.left - 1 ||
              box.right > edge.right + 1 ||
              box.top < edge.top - 1 ||
              box.bottom > edge.bottom + 1
            )
          })
        }, names)
        assert.deepEqual(cutOff, [], 'names missing or cut on the axis')
        await figure.getByRole('listitem').getByText(`${title} 2026`).waitFor()
        await figure.getByRole('button', { name: 'Show data' }).click()
        const data = figure.getByRole('table', { name: `Data of ${title}` })
        assert.equal(await data.getByRole('rowheader').count(), names.length)
        await figure.getByRole('button', { name: 'Hide data' }).click()
      }

      const rows = page.getByRole('table', { name: 'Stock by item' }).getByRole('row')
      assert.equal(await rows.count(), 21)
      const more = page.getByRole('button', { name: 'Show all 200 rows' })
      await more.scrollIntoViewIfNeeded()
      if (touch) assert.ok((await more.boundingBox()).height >= 44)
      await more.focus()
      await page.keyboard.press('Enter')
      assert.equal(await rows.count(), 201)
      const fewer = page.getByRole('button', { name: 'Show fewer rows' })
      assert.equal(await fewer.evaluate((el) => el === document.activeElement), true)
      await fewer.click()

      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        const mark = bars.locator('.ui-chart-mark').first()
        const [ink, paper] = await mark.evaluate((el) => [
          getComputedStyle(el).fill,
          getComputedStyle(el.closest('.ui-code')).backgroundColor,
        ])
        assert.notEqual(ink, paper)
        assert.equal(await sideways(page), 0, 'the page scrolls sideways')
      }

      await bars.getByRole('radio', { name: 'Preview' }).focus()
      await page.keyboard.press('ArrowRight')
      assert.equal(await bars.locator('pre').textContent(), JSON.stringify(chart))
    },
    { touch },
  )
}

scenario('a chart that streams in shows no code, and one that is wrong ends as its code', async (s) => {
  const { page } = s
  const { write, save } = await streamReply(s)
  const right = `Here:\n\n${fenced(chart)}`
  for (const end of [12, 20, 60, right.length - 5]) {
    await write(right.slice(0, end))
    assert.equal(await page.locator('.ui-chat-markdown pre').count(), 0)
  }
  await page.getByRole('figure', { name: 'A chart or table is on its way' }).waitFor()
  await write(right)
  const figure = page.getByRole('figure', { name: 'Chart: Sales by channel' })
  await figure.waitFor()
  await figure.evaluate((el) => {
    el.dataset.same = 'yes'
  })
  const wrong = { ...chart, action: 'open' }
  await save(`${right}\n\n${fenced(wrong)}`)
  await page.locator('.ui-chat-markdown pre').waitFor()
  assert.equal(await page.locator('.ui-chat-markdown pre').textContent(), JSON.stringify(wrong))
  assert.equal(await figure.getAttribute('data-same'), 'yes')
})
