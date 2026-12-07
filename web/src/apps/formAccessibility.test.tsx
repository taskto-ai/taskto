// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import dailyReport from '../../../internal/apps/templates/daily-report.json'
import expenses from '../../../internal/apps/templates/expense-tracker.json'
import reminders from '../../../internal/apps/templates/reminders.json'
import { ApiError } from '../api'
import ptBR from '../i18n/locales/pt-BR.json'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { AppView } from './AppView'
import { APPS_CATALOG_ID, DEFINITION_VERSION } from './catalog'
import { confirmDelete } from './confirmDelete.testing'
import type { ActionPayload } from './transport'

afterEach(() => {
  cleanup()
  window.localStorage.clear()
  resetSession()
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
  extra: unknown[] = [],
  asksBefore?: (name: string) => boolean,
  simulate?: () => Promise<[]>,
) {
  render(
    <AppView
      surfaceId="app-1"
      label="App"
      release={{ definition_version: DEFINITION_VERSION, requires: [] }}
      transport={{ load: async () => [...opened(definition, screenName), ...extra], act, asksBefore, simulate }}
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

test('the marks on a field arrive and go in the same commit as the error', async () => {
  let fail = true
  view(expenses.definition as never, 'new', async () => {
    if (fail) throw refusal('amount')
    return []
  })
  await screen.findByRole('heading', { name: 'New expense' })
  const amount = screen.getByRole('spinbutton', { name: 'Amount' })
  const section = document.querySelector('section.ui-app') as HTMLElement
  const marks: (string | null)[] = []
  let shown = false
  const watch = new MutationObserver(() => {
    const now = document.querySelector('[role="alert"]') !== null
    if (now === shown) return
    shown = now
    marks.push(amount.getAttribute('aria-invalid'))
  })
  watch.observe(section, { childList: true, subtree: true })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await screen.findByRole('alert')
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  watch.disconnect()
  expect(marks).toEqual(['true', null])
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

const items = (...ids: number[]) => ({
  version: 'v0.9',
  updateDataModel: {
    surfaceId: 'app-1',
    path: '/items',
    value: ids.map((id) => ({ id, _revision: 1, description: `Item ${id}` })),
  },
})

test('a refusal after a save takes the saved note away and it stays away', async () => {
  let fail = false
  view(expenses.definition as never, 'new', async () => {
    if (fail) throw refusal('amount')
    return [items(1)]
  })
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(status.textContent).toContain('Saved.'))
  fail = true
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await screen.findByRole('alert')
  expect(status.textContent).toBe('')
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(status.textContent).toBe('')
})

test('both Portuguese messages of the saved note exist', () => {
  expect(ptBR.apps.screen.saved).toBeTruthy()
  expect(ptBR.apps.screen.deleted).toBeTruthy()
  expect(ptBR.apps.screen.savedPreview).toBeTruthy()
  expect(ptBR.apps.screen.deletedPreview).toBeTruthy()
})

test('a required Markdown field the server names is marked invalid', async () => {
  view(dailyReport.definition as never, 'new', async () => {
    throw refusal('done')
  })
  await screen.findByRole('heading', { name: 'New report' })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  const alert = await screen.findByRole('alert')
  const done = screen.getByRole('textbox', { name: 'Done' })
  expect(done.getAttribute('aria-invalid')).toBe('true')
  expect(done.getAttribute('aria-describedby')).toContain(alert.parentElement?.id)
  expect(screen.getByRole('textbox', { name: 'Next' }).getAttribute('aria-invalid')).toBeNull()
})

test('a save that changed no record says nothing', async () => {
  view(expenses.definition as never, 'new', async () => [items(1)], [items(1)])
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Save expense' })).toBeTruthy())
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(status.textContent).toBe('')
})

test('two fields with the same label are not marked when the server names one of them', async () => {
  const twins = structuredClone(expenses.definition) as unknown as Definition
  for (const c of twins.screens.flatMap((x) => x.components) as { id: string; label?: string }[]) {
    if (c.id === 'new-description') c.label = 'Amount'
  }
  view(twins, 'new', async () => {
    throw refusal('amount')
  })
  await screen.findByRole('heading', { name: 'New expense' })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await screen.findByRole('alert')
  expect(document.querySelectorAll('[aria-invalid="true"]').length).toBe(0)
})

test('a second save on the same screen announces and scrolls to a new note', async () => {
  const scrolled = vi.fn()
  Element.prototype.scrollIntoView = scrolled
  let n = 0
  view(expenses.definition as never, 'new', async () => [items(...Array.from({ length: ++n }, (_, i) => i + 1))])
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(status.textContent).toContain('Saved.'))
  const first = status.firstElementChild
  const calls = scrolled.mock.calls.length
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(scrolled.mock.calls.length).toBeGreaterThan(calls))
  expect(status.firstElementChild).not.toBe(first)
})

function held() {
  let release: (messages: unknown[]) => void = () => {}
  let fail: (e: unknown) => void = () => {}
  const answer = new Promise<unknown[]>((resolve, reject) => {
    release = resolve
    fail = reject
  })
  return { answer, release, fail }
}

test('a reply that comes after a newer login of the same account says nothing', async () => {
  beginSession(1)
  rememberLogin(1, 'first', 100)
  const reply = held()
  const sent = vi.fn(() => reply.answer)
  view(expenses.definition as never, 'new', sent)
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(sent).toHaveBeenCalled())
  rememberLogin(1, 'second', 200)
  reply.release([items(1)])
  await new Promise((resolve) => setTimeout(resolve, 30))
  expect(status.textContent).toBe('')
})

test('a refusal that comes after a newer login of the same account takes no focus', async () => {
  beginSession(1)
  rememberLogin(1, 'first', 100)
  const reply = held()
  const sent = vi.fn(() => reply.answer)
  view(expenses.definition as never, 'new', sent)
  await screen.findByRole('heading', { name: 'New expense' })
  const save = screen.getByRole('button', { name: 'Save expense' })
  fireEvent.click(save)
  await waitFor(() => expect(sent).toHaveBeenCalled())
  rememberLogin(1, 'second', 200)
  save.focus()
  reply.fail(refusal('amount'))
  const alert = await screen.findByRole('alert')
  await new Promise((resolve) => setTimeout(resolve, 30))
  expect(document.activeElement).not.toBe(alert.parentElement)
})

const listing = (...rows: { id: number; _revision: number; description: string }[]) => ({
  version: 'v0.9',
  updateDataModel: { surfaceId: 'app-1', path: '/items', value: rows },
})
const record = (id: number) => ({
  version: 'v0.9',
  updateDataModel: { surfaceId: 'app-1', path: '/record', value: { id, description: `Item ${id}` } },
})

test('an action on a record that did not change says nothing while another record changed', async () => {
  const first = { id: 1, _revision: 1, description: 'A' }
  view(
    expenses.definition as never,
    'detail',
    async () => [listing(first, { id: 2, _revision: 2, description: 'B' })],
    [listing(first, { id: 2, _revision: 1, description: 'B' }), record(1)],
  )
  await screen.findByRole('button', { name: 'Delete' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await new Promise((resolve) => setTimeout(resolve, 30))
  expect(status.textContent).toBe('')
})

test('a save in a preview says it was kept in the preview, not saved', async () => {
  view(
    expenses.definition as never,
    'new',
    async () => listed,
    [],
    undefined,
    async () => [],
  )
  await screen.findByRole('heading', { name: 'New expense' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(status.textContent).toBe('Saved in the preview.'))
})

test('a delete in a preview says it was deleted in the preview', async () => {
  const first = { id: 1, _revision: 1, description: 'A' }
  view(
    expenses.definition as never,
    'detail',
    async () => [listing()],
    [listing(first), record(1)],
    (name) => name === 'delete_expense',
    async () => [],
  )
  await screen.findByRole('button', { name: 'Delete' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await confirmDelete()
  await waitFor(() => expect(status.textContent).toBe('Deleted in the preview.'))
})

test('an action the transport asks before says deleted, not saved', async () => {
  const first = { id: 1, _revision: 1, description: 'A' }
  view(
    expenses.definition as never,
    'detail',
    async () => [listing()],
    [listing(first), record(1)],
    (name) => name === 'delete_expense',
  )
  await screen.findByRole('button', { name: 'Delete' })
  const status = document.querySelector('[aria-live="polite"]') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await confirmDelete()
  await waitFor(() => expect(status.textContent).toContain('Deleted.'))
})

test('a refusal that comes after a newer login marks the field its own text names', async () => {
  beginSession(1)
  rememberLogin(1, 'first', 100)
  const reply = held()
  let calls = 0
  const sent = vi.fn(() => {
    calls += 1
    if (calls === 1) return Promise.reject(refusal('amount'))
    return reply.answer
  })
  view(expenses.definition as never, 'new', sent)
  await screen.findByRole('heading', { name: 'New expense' })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await screen.findByRole('alert')
  const amount = screen.getByRole('spinbutton', { name: 'Amount' })
  expect(amount.getAttribute('aria-invalid')).toBe('true')
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  await waitFor(() => expect(sent).toHaveBeenCalledTimes(2))
  rememberLogin(1, 'second', 200)
  ;(document.activeElement as HTMLElement).blur()
  reply.fail(refusal('description'))
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('What was it for?'))
  const named = screen.getByRole('textbox', { name: 'What was it for?' })
  await waitFor(() => expect(named.getAttribute('aria-invalid')).toBe('true'))
  expect(amount.getAttribute('aria-invalid')).toBeNull()
  expect(document.activeElement).toBe(document.body)
})

test('a choice group the server names is described by the error', async () => {
  view(expenses.definition as never, 'new', async () => {
    throw refusal('category')
  })
  await screen.findByRole('heading', { name: 'New expense' })
  fireEvent.click(screen.getByRole('button', { name: 'Save expense' }))
  const alert = await screen.findByRole('alert')
  const group = screen.getByRole('group', { name: 'Category' })
  expect(group.getAttribute('aria-describedby')).toBe(alert.parentElement?.id)
})

test('opening a record says nothing when a field of the list was edited while the reply was on its way', async () => {
  const typed = structuredClone(expenses.definition) as unknown as Definition
  for (const c of typed.screens.flatMap((x) => x.components) as Record<string, unknown>[]) {
    if (c.id === 'row-description') {
      c.component = 'TextField'
      c.label = 'Description'
      c.value = { path: 'description' }
      delete c.text
    }
  }
  const reply = held()
  const sent = vi.fn(() => reply.answer)
  view(typed, 'list', sent, [listing({ id: 1, _revision: 1, description: 'A' })])
  const open = await screen.findByRole('button', { name: 'Open' })
  fireEvent.click(open)
  await waitFor(() => expect(sent).toHaveBeenCalled())
  fireEvent.input(screen.getByRole('textbox', { name: 'Description' }), { target: { value: 'Edited' } })
  reply.release([
    { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/screen', value: 'detail' } },
    record(1),
  ])
  await screen.findByRole('button', { name: 'Delete' })
  await new Promise((resolve) => setTimeout(resolve, 30))
  expect(screen.queryByText('Saved.')).toBeNull()
})
