// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import expense from '../../../internal/apps/templates/expense-tracker.json'
import type { App } from '../api'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { AppStage } from './AppStage'
import { AppView } from './AppView'
import type { ActionPayload } from './transport'

beforeEach(() => setPreferences({ user: 'en', workspace: null }))

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: 'en', workspace: null })
})

const inPortuguese = () => act(() => setPreferences({ user: 'pt-BR' }))
const inEnglish = () => act(() => setPreferences({ user: 'en' }))

const call = (name: string, args: Record<string, unknown>) => ({ call: name, returnType: 'string', args })
const total = { path: '/record/total' }
const plain = (text: string | null | undefined) => text?.replace(/\u00a0/g, ' ')

function messages(components: { id: string }[], record: Record<string, unknown>) {
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'app-9', catalogId: 'https://taskto.ai/catalogs/apps/v1.json' } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: 'app-9',
        components: [
          {
            id: 'root',
            component: 'Column',
            children: components.filter((c) => c.id !== 'send-label').map((c) => c.id),
          },
          ...components,
        ],
      },
    },
    { version: 'v0.9', updateDataModel: { surfaceId: 'app-9', path: '/', value: { items: [], draft: {}, record } } },
  ]
}

const text = (id: string, value: unknown) => ({ id, component: 'Text', text: value })
const stat = (label: string) => plain(screen.getByText(label).closest('dl')?.querySelector('dd')?.textContent)

function draw(components: { id: string }[], record: Record<string, unknown>, sent: ActionPayload[] = []) {
  render(
    <AppView
      surfaceId="app-9"
      label="Quotes"
      transport={{
        load: async () => messages(components, record),
        act: async (action) => {
          sent.push(action)
          return []
        },
      }}
    />,
  )
}

test('the expense tracker writes an amount the way the person’s language does, and again when they switch it', async () => {
  const detail = expense.definition.screens.find((s) => s.name === 'detail')
  const amount = detail?.components.find((c) => c.id === 'detail-amount')
  if (!amount) throw new Error('the detail shows no amount')
  draw([amount], { amount: 6400 })
  await screen.findByText('Amount')
  expect(stat('Amount')).toBe('6,400.00')
  await inPortuguese()
  expect(stat('Amount')).toBe('6.400,00')
  await inEnglish()
  expect(stat('Amount')).toBe('6,400.00')
})

test('a screen opened in Portuguese writes numbers, currency, dates and plurals in it', async () => {
  await inPortuguese()
  draw(
    [
      text('number', call('formatNumber', { value: total, decimals: 2 })),
      text('currency', call('formatCurrency', { value: total, currency: 'BRL' })),
      text('date', call('formatDate', { value: { path: '/record/due' }, format: 'd MMMM yyyy' })),
      text('plural', call('pluralize', { value: { path: '/record/none' }, one: 'singular', other: 'plural' })),
    ],
    { total: 6400, due: '2026-03-08', none: 0 },
  )
  await screen.findByText('6.400,00')
  const shown = () => plain(screen.getByRole('region', { name: 'Quotes' }).textContent)
  for (const words of ['R$ 6.400,00', '8 março 2026', 'singular']) expect(shown()).toContain(words)
  await inEnglish()
  for (const words of ['6,400.00', 'R$6,400.00', '8 March 2026', 'plural']) expect(shown()).toContain(words)
  expect(shown()).not.toContain('singular')
})

test('a number inside a sentence follows the language', async () => {
  draw([text('sentence', call('formatString', { value: `Total: \${formatNumber(value: \${/record/total})}` }))], {
    total: 6400,
  })
  await screen.findByText('Total: 6,400')
  await inPortuguese()
  expect(screen.getByText('Total: 6.400')).toBeTruthy()
})

test('switching the language keeps what the person typed in a form', async () => {
  draw(
    [
      text('number', call('formatNumber', { value: total, decimals: 2 })),
      { id: 'name', component: 'TextField', label: 'Name', value: { path: '/draft/name' } } as { id: string },
    ],
    { total: 6400 },
  )
  await screen.findByText('6,400.00')
  const field = () => screen.getByLabelText('Name') as HTMLInputElement
  fireEvent.input(field(), { target: { value: 'Half typed' } })
  await waitFor(() => expect(field().value).toBe('Half typed'))
  await inPortuguese()
  expect(screen.getByText('6.400,00')).toBeTruthy()
  expect(field().value).toBe('Half typed')
})

test('what an action sends is the same in every language, so no number is read back with its marks swapped', async () => {
  await inPortuguese()
  const sent: ActionPayload[] = []
  draw(
    [
      text('number', call('formatNumber', { value: total })),
      text('send-label', 'Send'),
      {
        id: 'send',
        component: 'Button',
        child: 'send-label',
        action: {
          event: {
            name: 'send',
            context: {
              total: call('formatNumber', { value: total }),
              note: call('formatString', { value: `Total \${formatNumber(value: \${/record/total})}` }),
            },
          },
        },
      } as { id: string },
    ],
    { total: 6400 },
    sent,
  )
  await screen.findByText('6.400')
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0].context).toEqual({ total: '6,400', note: 'Total 6,400' })
})

test('the builder’s preview of a draft follows the language too', async () => {
  const base = '/api/workspaces/1/spaces/2/apps/9'
  const calls = fakeFetch({
    [`POST ${base}/preview`]: {
      body: {
        messages: messages([text('number', call('formatNumber', { value: total, decimals: 2 }))], { total: 6400 }),
      },
    },
  })
  const app = {
    id: 9,
    name: 'Quotes',
    version: 1,
    draft: { definition_version: 3, requires: [] },
    live: null,
    unpublished_changes: true,
    access: { design: true, publish: true },
  } as unknown as App
  render(<AppStage base={base} app={app} builder />)
  await screen.findByText('6,400.00')
  expect(calls.some((c) => c.path === `${base}/preview`)).toBe(true)
  await inPortuguese()
  expect(screen.getByText('6.400,00')).toBeTruthy()
})
