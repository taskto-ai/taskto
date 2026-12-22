// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'
import { LISTED_ROWS_SHOWN } from './ModelPicker'

const base = '/api/workspaces/1/conversations/7'
const conversation = { id: 7, workspace_id: 1, title: 'Talk', role: 'owner', owner: { id: 1, name: 'Ana' } }

const ticked = [
  { id: 'gw/small', name: 'Small' },
  { id: 'gw/shared', name: 'Shared' },
]
const gateway = (listed: { id: string; name: string; context_window?: number }[]) => ({
  provider: 'ws1-gateway',
  name: 'Gateway',
  scope: 'workspace',
  account: 4,
  models: ticked,
  listed,
})
const catalogue = (n: number) => Array.from({ length: n }, (_, i) => ({ id: `cat/model-${i}`, name: `Catalogue ${i}` }))

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function setup(
  providers: unknown[],
  current = { provider: 'ws1-gateway', model_id: 'gw/small' },
  extra: Parameters<typeof fakeFetch>[0] = {},
) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: { ...conversation, cli_permissions: 'ask' } },
    'GET /api/workspaces/1/models': { body: { providers } },
    [`GET ${base}/model`]: { body: current },
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
    'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
    [`GET ${base}/cli-permissions`]: { body: { requests: [] } },
    ...extra,
  })
  const streams = fakeStreams()
  render(<ConversationView workspace={1} id={7} backHref="/" onChanged={() => {}} streams={streams.factory} />)
  return calls
}

const chip = () => screen.findByRole('button', { name: /^Model:/ })
const rows = (menu: HTMLElement) => within(menu).queryAllByRole('menuitemradio')
const open = async () => {
  const c = await chip()
  fireEvent.click(c)
  return { c, menu: await screen.findByRole('menu') }
}

test('the endpoint’s other models stay out of the menu until a search asks for them', async () => {
  setup([gateway([{ id: 'zeta/big', name: 'Zeta Big' }, ...catalogue(10)])])
  const { menu } = await open()
  expect(rows(menu).map((r) => r.textContent)).toEqual(['Small', 'Shared'])
  expect(within(menu).queryByText('Listed by the provider')).toBeNull()

  fireEvent.change(await screen.findByLabelText('Search models'), { target: { value: 'zeta' } })
  expect(rows(menu).map((r) => r.textContent)).toEqual(['Zeta BigListed by the provider'])
})

test('a search lists the ticked matches first, then the listed ones, and a model in both shows once', async () => {
  setup([
    gateway([
      { id: 'cat/small-extra', name: 'Small extra', context_window: 32000 },
      { id: 'gw/small', name: 'Small' },
      { id: 'cat/tiny', name: 'Tiny' },
      ...catalogue(8),
    ]),
  ])
  const { menu } = await open()
  await waitFor(() => expect(screen.queryByLabelText('Search models')).not.toBeNull())
  fireEvent.change(screen.getByLabelText('Search models'), { target: { value: 'small' } })
  expect(rows(menu).map((r) => r.textContent)).toEqual([
    'Small',
    'Small extraListed by the provider, 32K token context',
  ])
  expect(within(menu).getByRole('status').textContent).toBe('2 models found')
})

test('an account with few ticked models and a long catalogue is searchable', async () => {
  setup([gateway(catalogue(30))])
  await open()
  expect(await screen.findByLabelText('Search models')).not.toBeNull()
})

test('picking a listed model sends it once and the chip shows its name', async () => {
  const calls = setup([gateway([{ id: 'zeta/big', name: 'Zeta Big' }, ...catalogue(10)])])
  const { c, menu } = await open()
  fireEvent.change(await screen.findByLabelText('Search models'), { target: { value: 'zeta' } })
  const [row] = rows(menu)
  fireEvent.click(row)
  fireEvent.click(row)
  await waitFor(() =>
    expect(calls.filter((x) => x.method === 'PUT').map((x) => x.body)).toEqual([
      { provider: 'ws1-gateway', model_id: 'zeta/big' },
    ]),
  )
  await waitFor(() => expect(c.querySelector('.ui-menu-button-value')?.textContent).toBe('Zeta Big'))
})

test('a conversation on a listed model names it on the chip and checks it in the menu', async () => {
  setup([gateway([{ id: 'zeta/big', name: 'Zeta Big' }, ...catalogue(10)])], {
    provider: 'ws1-gateway',
    model_id: 'zeta/big',
  })
  const { c, menu } = await open()
  expect(c.querySelector('.ui-menu-button-value')?.textContent).toBe('Zeta Big')
  expect(
    rows(menu)
      .filter((r) => r.getAttribute('aria-checked') === 'true')
      .map((r) => r.textContent),
  ).toEqual(['Zeta BigListed by the provider'])
})

test('a model in neither list still shows as unavailable', async () => {
  setup([gateway(catalogue(10))], { provider: 'ws1-gateway', model_id: 'gone/model' })
  const c = await chip()
  expect(c.querySelector('.ui-menu-button-value')?.textContent).toBe('gone/model (ws1-gateway, not available)')
})

test('a catalogue of two thousand models draws a capped list and says how many more match', async () => {
  setup([gateway(catalogue(2000))])
  const { menu } = await open()
  const search = await screen.findByLabelText('Search models')
  const started = performance.now()
  fireEvent.change(search, { target: { value: 'catalogue 1' } })
  expect(performance.now() - started).toBeLessThan(20_000)
  expect(rows(menu)).toHaveLength(LISTED_ROWS_SHOWN)
  expect(within(menu).getByText(/more matches/).textContent).toMatch(/^1,061 more matches/)
  expect(within(menu).getByRole('status').textContent).toBe('1,111 models found')

  fireEvent.change(search, { target: { value: 'catalogue 1999' } })
  expect(rows(menu)).toHaveLength(1)
  expect(within(menu).queryByText(/more match/)).toBeNull()
})

test('Enter in the search picks the first match, a listed one when no ticked model matches', async () => {
  const calls = setup([gateway([{ id: 'zeta/big', name: 'Zeta Big' }, ...catalogue(10)])])
  await open()
  const search = await screen.findByLabelText('Search models')
  fireEvent.change(search, { target: { value: 'zeta' } })
  fireEvent.keyDown(search, { key: 'Enter' })
  await waitFor(() =>
    expect(calls.filter((x) => x.method === 'PUT').map((x) => x.body)).toEqual([
      { provider: 'ws1-gateway', model_id: 'zeta/big' },
    ]),
  )
})

test('an account without listed models behaves as before', async () => {
  setup([{ provider: 'ws1-gateway', name: 'Gateway', scope: 'workspace', account: 4, models: ticked }])
  const { menu } = await open()
  expect(rows(menu).map((r) => r.textContent)).toEqual(['Small', 'Shared'])
  expect(screen.queryByLabelText('Search models')).toBeNull()
})

test('a listed model the runtime rejects tells the owner and leaves the chip on the model held', async () => {
  const calls = setup([gateway([{ id: 'zeta/big', name: 'Zeta Big' }, ...catalogue(10)])], undefined, {
    [`PUT ${base}/model`]: { status: 400, body: { error: 'unknown model', code: 'model_unknown' } },
  })
  const { c, menu } = await open()
  fireEvent.change(await screen.findByLabelText('Search models'), { target: { value: 'zeta' } })
  fireEvent.click(rows(menu)[0])
  expect((await screen.findByRole('alert')).textContent).not.toBe('')
  expect(calls.filter((x) => x.method === 'PUT')).toHaveLength(1)
  expect(c.querySelector('.ui-menu-button-value')?.textContent).toBe('Small')
  expect((c as HTMLButtonElement).disabled).toBe(false)
})

test('opening the menu fetches the model list again and shows a model listed since the first load', async () => {
  let served = [{ id: 'zeta/big', name: 'Zeta Big' }, ...catalogue(10)]
  const calls = setup([], undefined, {
    'GET /api/workspaces/1/models': () => ({ body: { providers: [gateway(served)] } }),
  })
  const c = await chip()
  const loads = () => calls.filter((x) => x.method === 'GET' && x.path === '/api/workspaces/1/models').length
  expect(loads()).toBe(1)

  served = [...served, { id: 'new/fresh', name: 'Fresh Arrival' }]
  fireEvent.click(c)
  const menu = await screen.findByRole('menu')
  await waitFor(() => expect(loads()).toBe(2))
  fireEvent.change(await screen.findByLabelText('Search models'), { target: { value: 'fresh' } })
  await waitFor(() => expect(rows(menu).map((r) => r.textContent)).toEqual(['Fresh ArrivalListed by the provider']))
})

test('a refreshed list that no longer needs the search field keeps the focus inside the menu', async () => {
  let served = catalogue(7)
  let release = () => {}
  let hold: Promise<void> | null = null
  setup([], undefined, {
    'GET /api/workspaces/1/models': async () => {
      if (hold) await hold
      return { body: { providers: [gateway(served)] } }
    },
  })
  const c = await chip()
  await waitFor(() => expect(c.textContent).toContain('Small'))

  served = catalogue(3)
  hold = new Promise<void>((resolve) => {
    release = resolve
  })
  fireEvent.click(c)
  const menu = await screen.findByRole('menu')
  const search = await screen.findByLabelText('Search models')
  await waitFor(() => expect(document.activeElement).toBe(search))

  release()
  await waitFor(() => expect(screen.queryByLabelText('Search models')).toBeNull())
  expect(menu.contains(document.activeElement)).toBe(true)
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
})
