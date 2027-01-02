// @vitest-environment jsdom

import { MessageProcessor, STRICT_VALIDATION } from '@a2ui/web_core/v0_9'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { z } from 'zod'
import goCatalog from '../../../internal/apps/testdata/catalog.json'
import expectedAction from '../../../internal/apps/testdata/expenses.action.json'
import afterAdd from '../../../internal/apps/testdata/expenses.after-add.json'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { ApiError } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { AppView } from './AppView'
import { CALCULATED_FIELD } from './CalculatedField'
import { appsCatalog, catalogCapabilities, DEFINITION_VERSION } from './catalog'
import { cancelDelete, confirmDelete, DELETE_QUESTION } from './confirmDelete.testing'
import { forgetOperations } from './operations'
import { type ActionPayload, type AppTransport, httpTransport } from './transport'

afterEach(() => {
  cleanup()
  forgetOperations()
  vi.unstubAllGlobals()
})

function stat(label: string): string {
  return screen.getByText(label).closest('dl')?.querySelector('dd')?.textContent ?? ''
}

function field(label: string): HTMLInputElement {
  const input = screen.getByText(label).closest('a2ui-basic-textfield')?.querySelector('input')
  if (!input) throw new Error(`no input for ${label}`)
  return input
}

test('draws a saved app, sends the button action, and shows the result', async () => {
  const sent: ActionPayload[] = []
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => surface,
        act: async (action) => {
          sent.push(action)
          return afterAdd
        },
      }}
    />,
  )

  await screen.findByText('Expense tracker')
  expect(stat('Total spent')).toBe('4.50')
  expect(screen.getByText('Coffee')).toBeTruthy()

  fireEvent.input(field('Description'), { target: { value: 'Lunch' } })
  fireEvent.input(field('Amount'), { target: { value: '12.25' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))

  await waitFor(() => expect(sent).toHaveLength(1))
  const { timestamp: _sentAt, ...action } = sent[0] as unknown as Record<string, unknown>
  const { timestamp: _goldenAt, ...golden } = expectedAction
  expect(action).toEqual(golden)

  await screen.findByText('Lunch')
  expect(stat('Total spent')).toBe('16.75')
})

test("a row's button sends the row's id", async () => {
  const sent: ActionPayload[] = []
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => surface,
        act: async (action) => {
          sent.push(action)
          return afterAdd
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await confirmDelete()
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'delete_expense', surfaceId: 'app-1', context: { id: 1 } })
})

function deletingTransport(sent: ActionPayload[], extra: Partial<AppTransport> = {}): AppTransport {
  return {
    load: async () => surface,
    act: async (action) => {
      sent.push(action)
      return afterAdd
    },
    ...extra,
  }
}

test('a delete on a screen asks first and sends nothing until the person says yes', async () => {
  const sent: ActionPayload[] = []
  render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(DELETE_QUESTION)).toBeTruthy()
  expect(sent).toEqual([])
  await confirmDelete()
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'delete_expense', context: { id: 1 } })
  await screen.findByText('Lunch')
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test('Cancel and Escape on the question change nothing and send nothing', async () => {
  const sent: ActionPayload[] = []
  render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await cancelDelete()
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  fireEvent.keyDown(await screen.findByRole('alertdialog'), { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent).toEqual([])
  expect(screen.getByText('Coffee')).toBeTruthy()
  expect(screen.queryByText('Lunch')).toBeNull()
})

test('the question opens with focus on Cancel, not on the destructive button', async () => {
  render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport([])} />)
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  await waitFor(() => expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: 'Cancel' })))
})

test('a second press while the question is open still sends one delete', async () => {
  const sent: ActionPayload[] = []
  render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
  await screen.findByText('Coffee')
  const button = screen.getByRole('button', { name: 'Delete' })
  fireEvent.click(button)
  fireEvent.click(button)
  await confirmDelete()
  await waitFor(() => expect(sent).toHaveLength(1))
  await screen.findByText('Lunch')
  expect(sent).toHaveLength(1)
})

test('an add or any other action that is not a delete runs at once', async () => {
  const sent: ActionPayload[] = []
  render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
  await screen.findByText('Coffee')
  fireEvent.input(field('Description'), { target: { value: 'Lunch' } })
  fireEvent.input(field('Amount'), { target: { value: '12.25' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test('a transport that knows an action deletes asks even when the screen does not name it', async () => {
  const sent: ActionPayload[] = []
  const bare = JSON.parse(JSON.stringify(surface).replace('"_confirm":["delete_expense"],', ''))
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => bare,
        act: async (action) => {
          sent.push(action)
          return afterAdd
        },
        asksBefore: (name) => name === 'delete_expense',
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  expect(sent).toEqual([])
})

test('a question still open when the screen goes away sends nothing', async () => {
  const sent: ActionPayload[] = []
  const { unmount } = render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  unmount()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(sent).toEqual([])
})

test('a yes given after the person signed out sends nothing', async () => {
  const sent: ActionPayload[] = []
  beginSession(1)
  try {
    render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
    await screen.findByText('Coffee')
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await screen.findByRole('alertdialog')
    act(() => endSession())
    await confirmDelete()
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(sent).toEqual([])
  } finally {
    resetSession()
  }
})

test('a yes given after a newer login of the same account sends nothing', async () => {
  const sent: ActionPayload[] = []
  beginSession(1)
  rememberLogin(1, 'first', 100)
  try {
    render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
    await screen.findByText('Coffee')
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await screen.findByRole('alertdialog')
    rememberLogin(1, 'second', 200)
    await confirmDelete()
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(sent).toEqual([])
  } finally {
    window.localStorage.clear()
    resetSession()
  }
})

test('an input bound to the list of questions cannot make a delete skip the question', async () => {
  const sent: ActionPayload[] = []
  const bound = JSON.parse(JSON.stringify(surface).replace('"/draft/description"', '"/_confirm/0"'))
  render(
    <AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent, { load: async () => bound })} />,
  )
  await screen.findByText('Coffee')
  fireEvent.input(field('Description'), { target: { value: 'Lunch' } })
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  expect(sent).toEqual([])
})

test('after Escape focus is on the screen, not on the Delete button, and the delete is not sent', async () => {
  const sent: ActionPayload[] = []
  render(<AppView surfaceId="app-1" label="Expenses" transport={deletingTransport(sent)} />)
  await screen.findByText('Coffee')
  const button = screen.getByRole('button', { name: 'Delete' })
  button.focus()
  let refocused = false
  button.addEventListener('focus', () => {
    refocused = true
  })
  fireEvent.click(button)
  fireEvent.keyDown(await screen.findByRole('alertdialog'), { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('region', { name: 'Expenses' })))
  expect(refocused).toBe(false)
  expect(sent).toEqual([])
})

test('a screen that is loaded again closes the question and sends nothing', async () => {
  const sent: ActionPayload[] = []
  const transport = deletingTransport(sent)
  const { rerender } = render(<AppView surfaceId="app-1" label="Expenses" transport={transport} reloadKey={0} />)
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  rerender(<AppView surfaceId="app-1" label="Expenses" transport={transport} reloadKey={1} />)
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent).toEqual([])
})

test('a delete names the revision of the row the person saw, and an add names none', async () => {
  const sent: ActionPayload[] = []
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => surface,
        act: async (action) => {
          sent.push(action)
          return afterAdd
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await confirmDelete()
  fireEvent.input(field('Description'), { target: { value: 'Lunch' } })
  fireEvent.input(field('Amount'), { target: { value: '12.25' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent).toHaveLength(2))
  expect(sent[0]).toMatchObject({ name: 'delete_expense', expectedRevision: 1 })
  expect(sent[1]).not.toHaveProperty('expectedRevision')
})

test('an action is sent with the list of questions its screen had when it was pressed', async () => {
  const asked: (string[] | undefined)[] = []
  const bare = JSON.parse(JSON.stringify(surface).replace('"_confirm":["delete_expense"],', ''))
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => bare,
        act: async (_action, confirm) => {
          asked.push(confirm)
          return afterAdd
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  const add = async (text: string) => {
    fireEvent.input(field('Description'), { target: { value: text } })
    fireEvent.input(field('Amount'), { target: { value: '1' } })
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))
    await waitFor(() => expect(asked.length).toBeGreaterThan(0))
  }
  await add('one')
  await waitFor(() => expect(asked).toHaveLength(1))
  await screen.findByText('Lunch')
  await add('two')
  await waitFor(() => expect(asked).toHaveLength(2))
  expect(asked).toEqual([[], ['delete_expense']])
})

test('a screen told that the app changed meanwhile draws it again and does not send the action twice', async () => {
  let loads = 0
  let acts = 0
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => {
          loads++
          return loads === 1 ? surface : afterAdd
        },
        act: async () => {
          acts++
          throw new ApiError(409, 'it changed since you read it', { code: 'app_changed' })
        },
        asksBefore: () => false,
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.input(field('Description'), { target: { value: 'Lunch' } })
  fireEvent.input(field('Amount'), { target: { value: '1' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await screen.findByRole('alert')
  await waitFor(() => expect(loads).toBe(2))
  expect(acts).toBe(1)
})

test('a question opened before an earlier action answered is sent with the list the screen had at the press', async () => {
  const asked: { name: string; confirm: string[] | undefined }[] = []
  let release: (messages: unknown[]) => void = () => {}
  const bare = JSON.parse(JSON.stringify(surface).replace('"_confirm":["delete_expense"],', ''))
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => bare,
        act: (action, confirm) => {
          asked.push({ name: action.name, confirm })
          if (action.name !== 'add_expense') return Promise.resolve(afterAdd)
          return new Promise((resolve) => {
            release = resolve
          })
        },
        asksBefore: (name) => name === 'delete_expense',
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  fireEvent.input(field('Description'), { target: { value: 'one' } })
  fireEvent.input(field('Amount'), { target: { value: '1' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(asked).toHaveLength(1))
  await act(async () => release(afterAdd))
  await screen.findByText('Lunch')
  await confirmDelete()
  await waitFor(() => expect(asked).toHaveLength(2))
  expect(asked[1]).toEqual({ name: 'delete_expense', confirm: [] })
})

test('a question open when the screen is drawn again after a change of the app is closed and sends nothing', async () => {
  const sent: ActionPayload[] = []
  let loads = 0
  let failAdd: (e: unknown) => void = () => {}
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => {
          loads++
          return surface
        },
        act: (action) => {
          sent.push(action)
          if (action.name !== 'add_expense') return Promise.resolve(afterAdd)
          return new Promise((_, reject) => {
            failAdd = reject
          })
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  fireEvent.input(field('Description'), { target: { value: 'one' } })
  fireEvent.input(field('Amount'), { target: { value: '1' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  await act(async () => failAdd(new ApiError(409, 'it changed', { code: 'app_changed' })))
  await screen.findByRole('alert')
  await waitFor(() => expect(loads).toBe(2))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent.map((a) => a.name)).toEqual(['add_expense'])
})

test('a screen drawn again after a change of the app asks about the deletes of the new draft', async () => {
  const sent: ActionPayload[] = []
  const bare = JSON.parse(JSON.stringify(surface).replace('"_confirm":["delete_expense"],', ''))
  let loads = 0
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => (++loads === 1 ? bare : surface),
        act: async (action) => {
          sent.push(action)
          if (action.name === 'add_expense') throw new ApiError(409, 'it changed', { code: 'app_changed' })
          return afterAdd
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.input(field('Description'), { target: { value: 'one' } })
  fireEvent.input(field('Amount'), { target: { value: '1' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(loads).toBe(2))
  await screen.findByRole('alert')
  await waitFor(() => expect(screen.getByRole('button', { name: 'Delete' }).hasAttribute('disabled')).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await screen.findByRole('alertdialog')
  expect(sent.map((a) => a.name)).toEqual(['add_expense'])
})

test("a conflict is told in the user's language and the screen shows the record as it is now", async () => {
  let loads = 0
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => {
          loads++
          return loads === 1 ? surface : afterAdd
        },
        act: async () => {
          throw new ApiError(409, 'the record changed since you read it', {
            code: 'app_record_conflict',
            params: { id: 1 },
          })
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await confirmDelete()
  expect((await screen.findByRole('alert')).textContent).toBe(
    'Someone else changed this record since you opened it. It is shown as it is now: check it and try again.',
  )
  await screen.findByText('Lunch')
  expect(loads).toBe(2)
})

test('loads the screen again when told the data changed behind it', async () => {
  let loads = 0
  const transport = {
    load: async () => {
      loads++
      return surface
    },
    act: async () => afterAdd,
  }
  const { rerender } = render(<AppView surfaceId="app-1" label="Expenses" transport={transport} reloadKey={0} />)
  await screen.findByText('Coffee')
  rerender(<AppView surfaceId="app-1" label="Expenses" transport={transport} reloadKey={1} />)
  await waitFor(() => expect(loads).toBe(2))
})

test('shows what the server refused', async () => {
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={{
        load: async () => surface,
        act: async () => {
          throw new Error('you can only read this space')
        },
      }}
    />,
  )
  await screen.findByText('Coffee')
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
  await confirmDelete()
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened')
})

const strict = () => new MessageProcessor([appsCatalog], undefined, { validationConfig: STRICT_VALIDATION })

test('a new transport object on re-render does not reload the app', async () => {
  let loads = 0
  const transport = () => ({
    load: async () => {
      loads++
      return surface
    },
    act: async () => afterAdd,
  })
  const { rerender } = render(<AppView surfaceId="app-1" label="Expenses" transport={transport()} />)
  await screen.findByText('Expense tracker')
  rerender(<AppView surfaceId="app-1" label="Expenses" transport={transport()} />)
  rerender(<AppView surfaceId="app-1" label="Expenses" transport={transport()} />)
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(loads).toBe(1)
})

test('the catalog is the one the server checks apps against', () => {
  expect(appsCatalog.id).toBe(goCatalog.id)
  const components: Record<string, string[]> = {}
  for (const [name, api] of appsCatalog.components) {
    if (name === CALCULATED_FIELD) continue
    components[name] = Object.keys((api.schema as z.AnyZodObject).shape).sort()
  }
  expect(components).toEqual(goCatalog.components)
  expect([...appsCatalog.functions.keys()].sort()).toEqual(goCatalog.functions)
})

test('the capabilities and definition version are the ones the server speaks', () => {
  expect([...catalogCapabilities].sort()).toEqual(goCatalog.capabilities)
  expect(DEFINITION_VERSION).toBe(goCatalog.definition_version)
})

const never = { load: vi.fn(async () => surface), act: vi.fn(async () => afterAdd) }

test('a release that needs a capability this client lacks shows "update required", not a broken app', async () => {
  never.load.mockClear()
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={never}
      release={{ definition_version: 1, requires: ['component.Text', 'component.Gauge', 'function.sparkline'] }}
    />,
  )
  await screen.findByText('Update required')
  expect(screen.getByText(/published with features this version of taskto.ai doesn’t have yet/)).toBeTruthy()
  expect(screen.getByText('Needs: component.Gauge, function.sparkline')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Update taskto.ai' })).toBeTruthy()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(never.load).not.toHaveBeenCalled()
  expect(screen.queryByText('Coffee')).toBeNull()
})

test('a definition format newer than the client reads shows "update required" too', async () => {
  never.load.mockClear()
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={never}
      release={{ definition_version: DEFINITION_VERSION + 1, requires: ['component.Text'] }}
    />,
  )
  await screen.findByText('Update required')
  expect(screen.getByText(`Needs: definition_version.${DEFINITION_VERSION + 1}`)).toBeTruthy()
  expect(never.load).not.toHaveBeenCalled()
})

test('a release the client can draw is drawn', async () => {
  render(
    <AppView
      surfaceId="app-1"
      label="Expenses"
      transport={never}
      release={{ definition_version: DEFINITION_VERSION, requires: [...catalogCapabilities] }}
    />,
  )
  await screen.findByText('Coffee')
  expect(screen.queryByText('Update required')).toBeNull()
})

test('the app is drawn from the release it names, and its actions name that release', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces/2/apps/1/surface?release=3': { body: surface },
    'POST /api/workspaces/1/spaces/2/apps/1/actions': { body: afterAdd },
  })
  const base = '/api/workspaces/1/spaces/2/apps/1'
  const transport = httpTransport(base, 3)
  await transport.load()
  await transport.act({
    name: 'add_expense',
    surfaceId: 'app-1',
    sourceComponentId: 'add',
    timestamp: 't',
    context: {},
  })
  expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([`GET ${base}/surface?release=3`, `POST ${base}/actions`])
  expect(calls[1].body).toMatchObject({ name: 'add_expense', release: 3 })
  expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([`GET ${base}/surface?release=3`, `POST ${base}/actions`])
})

test("a draft is tried on sample rows the server makes, and its actions never reach the app's own", async () => {
  const sample = [{ id: 1, revision: 1, data: { description: 'Coffee' } }]
  const grown = [...sample, { id: 2, revision: 1, data: { description: 'Tea' } }]
  const calls = fakeFetch({
    'POST /api/workspaces/1/spaces/2/apps/1/preview': (call) =>
      (call.body as { action?: unknown }).action
        ? { body: { messages: afterAdd, rows: grown } }
        : { body: { messages: surface, rows: sample } },
  })
  const base = '/api/workspaces/1/spaces/2/apps/1'
  const preview = httpTransport(base, 'draft')
  expect(await preview.load()).toEqual(surface)
  const action = { name: 'add_expense', surfaceId: 'app-1', sourceComponentId: 'add', timestamp: 't', context: {} }
  expect(await preview.act(action, ['delete_expense'])).toEqual(afterAdd)
  await preview.act(action, ['delete_expense'])
  expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
    `POST ${base}/preview`,
    `POST ${base}/preview`,
    `POST ${base}/preview`,
  ])
  expect(calls[0].body).toEqual({})
  expect(calls[1].body).toEqual({ rows: sample, action, confirm: ['delete_expense'] })
  expect(calls[2].body).toEqual({ rows: grown, action, confirm: ['delete_expense'] })
  await preview.load()
  expect(calls[3].body).toEqual({})
})

test('each queued tap on a preview carries the list its screen had when it was pressed, whatever an earlier reply says', async () => {
  const base = '/api/workspaces/1/spaces/2/apps/1'
  const calls = fakeFetch({
    [`POST ${base}/preview`]: (call) => ({
      body: {
        messages: (call.body as { action?: unknown }).action ? afterAdd : surface,
        rows: [{ id: 1, revision: 1, data: {} }],
      },
    }),
  })
  const preview = httpTransport(base, 'draft')
  const tap = (name: string) => ({ name, surfaceId: 'app-1', sourceComponentId: 'b', timestamp: 't', context: {} })
  await preview.load()
  await Promise.all([preview.act(tap('one'), []), preview.act(tap('two'), ['delete_expense'])])
  expect(calls.slice(1).map((c) => (c.body as { confirm: string[] }).confirm)).toEqual([[], ['delete_expense']])
  await Promise.all([preview.act(tap('three'), []), preview.act(tap('four'), [])])
  expect(calls.slice(3).map((c) => (c.body as { confirm: string[] }).confirm)).toEqual([[], []])
})

test('two taps on a preview in quick succession each go on from the rows the other left', async () => {
  const base = '/api/workspaces/1/spaces/2/apps/1'
  const sent: { rows?: unknown[]; action?: { name: string } }[] = []
  const answers: ((rows: unknown[] | 'fail') => void)[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (_url: string, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body))
      sent.push(body)
      const rows = await new Promise<unknown[] | 'fail'>((resolve) => answers.push(resolve))
      return new Response(JSON.stringify(rows === 'fail' ? { error: 'x', code: 'internal' } : { messages: [], rows }), {
        status: rows === 'fail' ? 500 : 200,
        headers: { 'Content-Type': 'application/json' },
      })
    }),
  )
  const preview = httpTransport(base, 'draft')
  const tap = (name: string) => ({ name, surfaceId: 'app-1', sourceComponentId: 'b', timestamp: 't', context: {} })
  const load = preview.load()
  await waitFor(() => expect(sent).toHaveLength(1))
  answers[0]([{ id: 1, revision: 1, data: {} }])
  await load

  const first = preview.act(tap('one'))
  const second = preview.act(tap('two'))
  await waitFor(() => expect(sent).toHaveLength(2))
  await new Promise((r) => setTimeout(r, 20))
  expect(sent).toHaveLength(2)
  const afterOne = [
    { id: 1, revision: 1, data: {} },
    { id: 2, revision: 1, data: { by: 'one' } },
  ]
  answers[1](afterOne)
  await first
  await waitFor(() => expect(sent).toHaveLength(3))
  expect(sent[2]).toMatchObject({ rows: afterOne, action: { name: 'two' } })
  answers[2]([...afterOne, { id: 3, revision: 1, data: { by: 'two' } }])
  await second

  const failing = preview.act(tap('three'))
  await waitFor(() => expect(sent).toHaveLength(4))
  const fine = preview.act(tap('four'))
  answers[3]('fail')
  await expect(failing).rejects.toBeTruthy()
  await waitFor(() => expect(sent).toHaveLength(5))
  expect(sent[4]).toMatchObject({
    rows: [...afterOne, { id: 3, revision: 1, data: { by: 'two' } }],
    action: { name: 'four' },
  })
  answers[4]([])
  await fine
})

for (const [name, component] of [
  ['outside the catalog', { id: 'root', component: 'Script', src: 'x' }],
  ['left out of the basic catalog', { id: 'root', component: 'Image', url: 'https://elsewhere.example/p.png' }],
] as const) {
  test(`refuses components ${name}`, () => {
    const processor = strict()
    const errors = processor.processMessagesWithErrors([
      { version: 'v0.9', createSurface: { surfaceId: 's', catalogId: appsCatalog.id } },
      { version: 'v0.9', updateComponents: { surfaceId: 's', components: [component] } },
    ])
    expect(errors.length).toBeGreaterThan(0)
  })
}

test('refuses surfaces that name another catalog', () => {
  const processor = strict()
  const errors = processor.processMessagesWithErrors([
    { version: 'v0.9', createSurface: { surfaceId: 's', catalogId: 'https://evil.example/catalog.json' } },
  ])
  expect(errors.length).toBeGreaterThan(0)
  expect(processor.model.surfacesMap.size).toBe(0)
})
