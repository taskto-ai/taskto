import assert from 'node:assert/strict'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { api, scenario, setUp } from '../support.mjs'

const captures = process.env.TASKTO_CALCULATED_CAPTURES

const multiply = { op: 'multiply', fields: ['quantity', 'price'], decimals: 2 }

const words = {
  en: { quantity: 'Quantity', price: 'Price', total: 'Total', save: 'Add order', publish: 'Publish' },
  'pt-BR': { quantity: 'Quantidade', price: 'Preço', total: 'Total', save: 'Adicionar pedido', publish: 'Publicar' },
}

function orders(calculation, label = words.en) {
  const names = ['quantity', 'price', 'total']
  const bound = Object.fromEntries(names.map((name) => [name, { path: `/draft/${name}` }]))
  return {
    collection: {
      fields: [
        { name: 'quantity', type: 'number' },
        { name: 'price', type: 'number' },
        { name: 'total', type: 'number', ...(calculation ? { calculation } : {}) },
      ],
    },
    actions: { add: { kind: 'insert' }, edit: { kind: 'update' } },
    components: [
      { id: 'root', component: 'Column', children: [...names, 'save', 'rows'] },
      ...names.map((name) => ({
        id: name,
        component: 'TextField',
        variant: 'number',
        label: label[name],
        value: bound[name],
      })),
      { id: 'save', component: 'Button', child: 'save-label', action: { event: { name: 'add', context: bound } } },
      { id: 'save-label', component: 'Text', text: label.save },
      {
        id: 'rows',
        component: 'Table',
        items: { path: '/items' },
        label: 'Orders',
        columns: names.map((field) => ({ field, label: label[field] })),
      },
    ],
  }
}

async function published(context, definition) {
  const { spaces } = await api(context, 'GET', '/api/workspaces/1/spaces')
  const space = spaces.find((x) => x.kind === 'private')
  const base = `/api/workspaces/1/spaces/${space.id}/apps`
  const app = await api(context, 'POST', base, { name: 'Orders', definition })
  const live = await api(context, 'POST', `${base}/${app.id}/publish`, { version: app.version, acknowledge: [] })
  return { base: `${base}/${app.id}`, address: `/w/1/apps/${space.id}-${app.id}`, live }
}

scenario(
  'A calculated field follows what is typed, is saved by the server and fills the records that exist',
  async (s) => {
    const { page, context } = s
    await setUp(s)
    const { base, address, live } = await published(context, orders(undefined))

    await page.goto(address)
    await page.getByLabel('Quantity').fill('2')
    await page.getByLabel('Price').fill('5')
    await page.getByRole('button', { name: 'Add order' }).click()
    await page.getByRole('cell', { name: '5', exact: true }).waitFor()

    const draft = await api(context, 'PATCH', base, { version: live.version, definition: orders(multiply) })
    await api(context, 'POST', `${base}/publish`, { version: draft.version, acknowledge: [] })
    await page.reload()
    await page.getByRole('cell', { name: '10', exact: true }).waitFor()

    const total = page.getByLabel('Total')
    assert.equal(await total.getAttribute('readonly'), '')
    assert.equal((await total.boundingBox()).width, (await page.getByLabel('Price').boundingBox()).width)
    await page.getByLabel('Quantity').pressSequentially('3')
    await page.getByLabel('Price').pressSequentially('1.335')
    await page.waitForFunction(() => [...document.querySelectorAll('input[readonly]')].some((i) => i.value === '4.01'))
    await page.getByRole('button', { name: 'Add order' }).click()
    await page.getByRole('cell', { name: '4.01', exact: true }).waitFor()
    assert.equal(await total.inputValue(), '')

    const { records } = await api(context, 'GET', `${base}/records`)
    assert.deepEqual(records.map((r) => r.data.total).sort(), [10, 4.01].sort())
  },
)

if (captures) {
  for (const locale of ['en', 'pt-BR']) {
    scenario(`Captures of a calculated field in ${locale}`, async (s) => {
      const { page, context } = s
      await setUp(s)
      await api(context, 'PATCH', '/api/me', { locale })
      mkdirSync(captures, { recursive: true })
      const label = words[locale]
      const typed = await published(context, orders(undefined, label))
      await page.goto(typed.address)
      for (const [name, value] of Object.entries({ quantity: '2', price: '5', total: '99' })) {
        await page.getByLabel(label[name]).fill(value)
      }
      await page.getByRole('button', { name: label.save }).click()
      await page.getByRole('cell', { name: '99', exact: true }).waitFor()
      await api(context, 'PATCH', typed.base, { version: typed.live.version, definition: orders(multiply, label) })
      await page.goto(typed.address)
      await page.getByRole('button', { name: label.publish, exact: true }).click()
      await page.waitForTimeout(500)
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        for (const width of [1280, 390]) {
          await page.setViewportSize({ width, height: 800 })
          await page.screenshot({
            path: join(captures, `publish-${locale}-${colorScheme}-${width}.png`),
            fullPage: true,
          })
        }
      }
      for (const [when, calculation] of [
        ['before', undefined],
        ['after', multiply],
      ]) {
        const { address } = await published(context, orders(calculation, words[locale]))
        for (const colorScheme of ['light', 'dark']) {
          await page.emulateMedia({ colorScheme })
          for (const width of [1280, 390]) {
            await page.setViewportSize({ width, height: 800 })
            await page.goto(address)
            await page.getByLabel(words[locale].quantity).fill('3')
            await page.getByLabel(words[locale].price).fill('1250.5')
            await page.waitForTimeout(300)
            await page.screenshot({ path: join(captures, `${when}-${locale}-${colorScheme}-${width}.png`) })
          }
        }
      }
    })
  }
}
