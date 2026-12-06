// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import expenses from '../../../internal/apps/templates/expense-tracker.json'
import reminders from '../../../internal/apps/templates/reminders.json'
import { ApiError } from '../api'
import { AppView } from './AppView'
import { APPS_CATALOG_ID, DEFINITION_VERSION } from './catalog'
import type { ActionPayload } from './transport'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

type Screen = { name: string; root: string; components: unknown[] }
type Definition = { screens: Screen[] }

function opened(definition: Definition, screenName: string) {
  const components = definition.screens.flatMap((s) => s.components)
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'app-1', catalogId: APPS_CATALOG_ID } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: 'app-1',
        components: [
          {
            id: 'root',
            component: 'Screens',
            current: { path: '/screen' },
            screens: definition.screens.map((s) => ({ name: s.name, child: s.root })),
          },
          ...components,
        ],
      },
    },
    { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/screen', value: screenName } },
    { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/draft', value: {} } },
  ]
}

function view(
  definition: Definition,
  screenName: string,
  act: (action: ActionPayload) => Promise<unknown[]> = async () => [],
) {
  render(
    <AppView
      surfaceId="app-1"
      label="App"
      release={{ definition_version: DEFINITION_VERSION, requires: [] }}
      transport={{ load: async () => opened(definition, screenName), act }}
    />,
  )
}

const refusal = (field: string) =>
  new ApiError(422, 'refused', { code: 'app_field_required', error: 'refused', params: { field } })

test('every text, number and date field of the expense form has its label as its name', async () => {
  view(expenses.definition as never, 'new')
  await screen.findByRole('heading', { name: 'New expense' })
  expect(screen.getByRole('textbox', { name: 'What was it for?' })).toBeTruthy()
  expect(screen.getByRole('spinbutton', { name: 'Amount' })).toBeTruthy()
  expect(screen.getByLabelText('Date')).toBeTruthy()
})

test('every text and notes field of the reminder form has its label as its name', async () => {
  view(reminders.definition as never, 'new')
  await screen.findByRole('heading', { name: /New reminder/ })
  expect(screen.getByRole('textbox', { name: 'What?' })).toBeTruthy()
  expect(screen.getByRole('textbox', { name: 'Notes' })).toBeTruthy()
  expect(screen.getByLabelText('Date')).toBeTruthy()
  expect(screen.getByLabelText('Time (optional)')).toBeTruthy()
})

test('a refused submit moves focus to the error and marks the field it names as invalid', async () => {
  view(expenses.definition as never, 'new', async () => {
    throw refusal('amount')
  })
  await screen.findByRole('heading', { name: 'New expense' })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))

  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Amount is required.')
  await waitFor(() => expect(alert.parentElement).toBe(document.activeElement))
  const amount = screen.getByRole('spinbutton', { name: 'Amount' })
  expect(amount.getAttribute('aria-invalid')).toBe('true')
  expect(amount.getAttribute('aria-describedby')).toBe(alert.parentElement?.id)
  expect(screen.getByRole('textbox', { name: 'What was it for?' }).getAttribute('aria-invalid')).toBeNull()
})

test('a second refusal with the same text brings focus back to the error', async () => {
  view(expenses.definition as never, 'new', async () => {
    throw refusal('amount')
  })
  await screen.findByRole('heading', { name: 'New expense' })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  const alert = await screen.findByRole('alert')
  await waitFor(() => expect(alert.parentElement).toBe(document.activeElement))
  screen.getByRole('textbox', { name: 'What was it for?' }).focus()
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(screen.getByRole('alert').parentElement).toBe(document.activeElement))
})

test('the marks on a field go when the next submit works', async () => {
  let fail = true
  view(expenses.definition as never, 'new', async () => {
    if (fail) throw refusal('amount')
    return []
  })
  await screen.findByRole('heading', { name: 'New expense' })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await screen.findByRole('alert')
  const amount = screen.getByRole('spinbutton', { name: 'Amount' })
  expect(amount.getAttribute('aria-invalid')).toBe('true')
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(amount.getAttribute('aria-invalid')).toBeNull()
  expect(amount.getAttribute('aria-describedby')).toBeNull()
})

const listed = [
  { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/items', value: [] } },
  { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/draft', value: {} } },
  { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/screen', value: 'list' } },
]
const navigated = [{ version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/screen', value: 'list' } }]

test('a saved record says so, in a status the screen reader announces, and brings it into view', async () => {
  const scrolled = vi.fn()
  Element.prototype.scrollIntoView = scrolled
  view(expenses.definition as never, 'new', async () => listed)
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  expect(status.textContent).toBe('')
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(status.textContent).toContain('Saved.'))
  expect(scrolled).toHaveBeenCalled()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('moving between screens clears the saved note', async () => {
  let answer: unknown[] = listed
  view(expenses.definition as never, 'new', async () => answer)
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(status.textContent).toContain('Saved.'))

  answer = navigated
  fireEvent.click(await screen.findByRole('button', { name: 'New expense' }))
  await waitFor(() => expect(status.textContent).toBe(''))
})
