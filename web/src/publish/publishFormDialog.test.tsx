// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import type { App, Publication } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession, sessionUser } from '../session'
import { fakeFetch } from '../test/fakes'
import { PublishFormDialog } from './PublishFormDialog'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const SPACE = '/api/workspaces/1/spaces/3'
const BASE = `${SPACE}/apps/12`
const LINK = 'https://forms.example.test/p/link-value'
const app = { id: 12, name: 'Leads' } as App
const pub = (over: Partial<Publication> = {}): Publication => ({
  id: 7,
  space_id: 3,
  kind: 'app_form',
  subject: '12:form',
  title: 'Contact us',
  access: 'team',
  token_hint: 'abcd',
  created_by: 1,
  created_by_name: 'Ana',
  created_at: '2026-11-29T10:00:00Z',
  updated_at: '2026-11-29T10:00:00Z',
  views: 4,
  ...over,
})

function server(state: { live: Publication[] }, extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    [`GET ${BASE}/public-forms`]: {
      body: { screens: ['form'], problems: { other: 'no_input', odd: 'something_new' } },
    },
    [`GET ${SPACE}/publications`]: () => ({ body: { enabled: true, available: true, publications: state.live } }),
    [`GET ${SPACE}/publications/7`]: () => ({ body: { publication: pub(), url: LINK } }),
    [`POST ${SPACE}/publications`]: (call) => {
      const { subject, title, access } = call.body as { subject: string; title: string; access: string }
      state.live = [pub({ subject, title, access })]
      return { status: 201, body: { publication: state.live[0], url: LINK } }
    },
    [`DELETE ${SPACE}/publications/7`]: () => {
      state.live = []
      return { status: 204 }
    },
    ...extra,
  })
}

const open = (onClose = () => {}) => {
  if (sessionUser() === null) beginSession(1)
  return render(<PublishFormDialog base={BASE} spaceBase={SPACE} app={app} onClose={onClose} />)
}
const posts = (calls: { method: string; body?: unknown }[]) => calls.filter((c) => c.method === 'POST')

test('only the screens the server lists can be published, the others are listed with their reason in words', async () => {
  server({ live: [] })
  open()
  await screen.findByRole('region', { name: 'form' })
  expect(screen.queryByRole('region', { name: 'other' })).toBeNull()
  expect(screen.getByText('other can’t be a form: it has no input')).toBeTruthy()
  expect(screen.getByText('odd can’t be a form: it doesn’t meet the rules for a public form')).toBeTruthy()
})

test('a form is published with an explicit audience, workspace members by default, once', async () => {
  const calls = server({ live: [] })
  open()
  const title = (await screen.findByLabelText('Title shown above the form')) as HTMLInputElement
  expect(title.value).toBe('Leads')
  expect(screen.getByText(/including people who can’t use this app/)).toBeTruthy()
  const publish = screen.getByRole('button', { name: 'Publish' })
  fireEvent.click(publish)
  fireEvent.click(publish)
  expect((await screen.findByLabelText('Link to the published page')) as HTMLInputElement).toBeTruthy()
  expect(posts(calls)).toHaveLength(1)
  expect(posts(calls)[0]).toMatchObject({
    body: { kind: 'app_form', subject: '12:form', title: 'Leads', access: 'team' },
  })
})

test('the public option sends public only when the person picks it, and a password link needs a password', async () => {
  const calls = server({ live: [] })
  open()
  fireEvent.click(await screen.findByRole('radio', { name: 'Password' }))
  expect((screen.getByRole('button', { name: 'Publish' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('Password (8–128 characters)'), { target: { value: 'correct horse' } })
  fireEvent.click(screen.getByRole('button', { name: 'Publish' }))
  await waitFor(() => expect(posts(calls)[0]?.body).toMatchObject({ access: 'password', password: 'correct horse' }))
})

test('Close sends nothing', async () => {
  const onClose = vi.fn()
  const calls = server({ live: [] })
  open(onClose)
  await screen.findByRole('region', { name: 'form' })
  fireEvent.click(screen.getAllByRole('button', { name: 'Close' }).at(-1) as HTMLElement)
  expect(onClose).toHaveBeenCalled()
  expect(posts(calls)).toHaveLength(0)
})

test('a live form shows its link and, after the question, is withdrawn once', async () => {
  const calls = server({ live: [pub()] })
  open()
  expect(((await screen.findByLabelText('Link to the published page')) as HTMLInputElement).value).toBe(LINK)
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  const ask = await screen.findByRole('alertdialog')
  fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Withdraw' }))
  await screen.findByLabelText('Title shown above the form')
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('a link whose read failed says so and is read again by Try again', async () => {
  let failing = true
  server(
    { live: [pub()] },
    {
      [`GET ${SPACE}/publications/7`]: () =>
        failing ? { status: 500, body: { error: 'x', code: 'internal' } } : { body: { publication: pub(), url: LINK } },
    },
  )
  open()
  await screen.findByText(/Contact us/)
  const retry = await screen.findByRole('button', { name: 'Try again' })
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
  failing = false
  fireEvent.click(retry)
  expect(((await screen.findByLabelText('Link to the published page')) as HTMLInputElement).value).toBe(LINK)
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
})

test('the live line of a form is inside a status region, which the dialog had before the publish', async () => {
  server({ live: [] })
  open()
  await screen.findByLabelText('Title shown above the form')
  const region = screen.getAllByRole('status').find((el) => el.textContent === '') as HTMLElement
  expect(region).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Publish' }))
  const line = await screen.findByText(/^Leads: /)
  expect(region.contains(line)).toBe(true)
})

test('a link the person may not read is shown without one and without an error', async () => {
  server(
    { live: [pub()] },
    { [`GET ${SPACE}/publications/7`]: { status: 404, body: { error: 'x', code: 'publication_not_found' } } },
  )
  open()
  await screen.findByText(/Contact us/)
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('an answer that arrives after the session ended starts nothing', async () => {
  let release: () => void = () => {}
  const calls = server(
    { live: [] },
    {
      [`POST ${SPACE}/publications`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ status: 201, body: { publication: pub(), url: LINK } })
        }),
    },
  )
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  const reads = calls.filter((c) => c.path === `${SPACE}/publications`).length
  endSession()
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.filter((c) => c.path === `${SPACE}/publications`).length).toBe(reads)
})

test('a list answer that arrives after another tab renewed the login is not shown', async () => {
  const held: (() => void)[] = []
  server(
    { live: [pub({ title: 'Alice only' })] },
    {
      [`GET ${SPACE}/publications`]: () =>
        new Promise((resolve) => {
          held.push(() =>
            resolve({ body: { enabled: true, available: true, publications: [pub({ title: 'Alice only' })] } }),
          )
        }),
    },
  )
  rememberLogin(1, 'first', 1000)
  open()
  await waitFor(() => expect(held).toHaveLength(1))
  rememberLogin(1, 'second', 2000)
  for (const release of held) release()
  await new Promise((r) => setTimeout(r, 30))
  expect(document.body.textContent).not.toContain('Alice only')
  expect(screen.queryByRole('region', { name: 'form' })).toBeNull()
  expect(await screen.findByText(/signed in as another account/)).toBeTruthy()
  expect(document.body.textContent).not.toContain('the session ended')
})

test('two submits of the form while the first is pending send one request', async () => {
  const calls = server({ live: [] }, { [`POST ${SPACE}/publications`]: () => new Promise(() => {}) })
  open()
  const form = (await screen.findByLabelText('Title shown above the form')).closest('form') as HTMLFormElement
  fireEvent.submit(form)
  fireEvent.submit(form)
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  await new Promise((r) => setTimeout(r, 30))
  expect(posts(calls)).toHaveLength(1)
})

test('a publish answer that arrives after another tab renewed the login reads nothing again', async () => {
  let release: () => void = () => {}
  const calls = server(
    { live: [] },
    {
      [`POST ${SPACE}/publications`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ status: 201, body: { publication: pub(), url: LINK } })
        }),
    },
  )
  rememberLogin(1, 'first', 1000)
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  const reads = calls.filter((c) => c.path === `${SPACE}/publications` && c.method === 'GET').length
  rememberLogin(1, 'second', 2000)
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.filter((c) => c.path === `${SPACE}/publications` && c.method === 'GET').length).toBe(reads)
})

test('a withdrawal confirmed after another tab renewed the login sends nothing', async () => {
  const calls = server({ live: [pub()] })
  rememberLogin(1, 'first', 1000)
  open()
  await screen.findByLabelText('Link to the published page')
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  const ask = await screen.findByRole('alertdialog')
  rememberLogin(1, 'second', 2000)
  fireEvent.click(within(ask).getByRole('button', { name: 'Withdraw' }))
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
})

test('a refused publish whose answer arrives after another tab renewed the login shows nothing of that login', async () => {
  let release: () => void = () => {}
  const calls = server(
    { live: [] },
    {
      [`POST ${SPACE}/publications`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ status: 409, body: { error: 'x', code: 'publication_exists' } })
        }),
    },
  )
  rememberLogin(1, 'first', 1000)
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  rememberLogin(1, 'second', 2000)
  release()
  expect(await screen.findByText(/signed in as another account/)).toBeTruthy()
  expect(document.body.textContent).not.toContain('already published')
})

test('a publish that succeeded closes the dialog even if the same account signed in again before the answer', async () => {
  let release: () => void = () => {}
  const state = { live: [] as Publication[] }
  const calls = server(state, {
    [`POST ${SPACE}/publications`]: () =>
      new Promise((resolve) => {
        release = () => {
          state.live = [pub({ access: 'public' })]
          resolve({ status: 201, body: { publication: state.live[0], url: LINK } })
        }
      }),
  })
  const onClose = vi.fn()
  rememberLogin(1, 'first', 1000)
  open(onClose)
  fireEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  rememberLogin(1, 'second', 2000)
  release()
  await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(document.body.textContent).not.toContain('signed in as another account')
  expect(document.body.textContent).not.toContain('nothing was done')
})

test('a withdrawal that succeeded closes the dialog even if the same account signed in again before the answer', async () => {
  let release: () => void = () => {}
  const state = { live: [pub({ access: 'public' })] }
  const calls = server(state, {
    [`DELETE ${SPACE}/publications/7`]: () =>
      new Promise((resolve) => {
        release = () => {
          state.live = []
          resolve({ status: 204 })
        }
      }),
  })
  const onClose = vi.fn()
  rememberLogin(1, 'first', 1000)
  open(onClose)
  fireEvent.click(await screen.findByRole('button', { name: 'Withdraw' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Withdraw' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1))
  rememberLogin(1, 'second', 2000)
  release()
  await waitFor(() => expect(onClose).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('alert')).toBeNull()
  expect(document.body.textContent).not.toContain('signed in as another account')
})

function Parent() {
  const [shown, setShown] = useState(true)
  return (
    <>
      <button type="button" onClick={() => setShown(true)}>
        Reopen
      </button>
      {shown && <PublishFormDialog base={BASE} spaceBase={SPACE} app={app} onClose={() => setShown(false)} />}
    </>
  )
}

async function reopened(release: () => void) {
  fireEvent.click(screen.getAllByRole('button', { name: 'Close' }).at(-1) as HTMLElement)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'form' })).toBeNull())
  rememberLogin(1, 'second', 2000)
  fireEvent.click(screen.getByRole('button', { name: 'Reopen' }))
  const title = (await screen.findByLabelText('Title shown above the form')) as HTMLInputElement
  fireEvent.change(title, { target: { value: 'Typed after reopening' } })
  release()
  await new Promise((resolve) => setTimeout(resolve, 20))
  return title
}

test('a publish answered after the dialog was closed and opened again leaves the new dialog and its draft alone', async () => {
  let release: () => void = () => {}
  const state = { live: [] as Publication[] }
  const calls = server(state, {
    [`POST ${SPACE}/publications`]: () =>
      new Promise((resolve) => {
        release = () => resolve({ status: 201, body: { publication: pub(), url: LINK } })
      }),
  })
  rememberLogin(1, 'first', 1000)
  beginSession(1)
  render(<Parent />)
  fireEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  await waitFor(() => expect(posts(calls)).toHaveLength(1))
  state.live = []
  const title = await reopened(() => release())
  expect(screen.getByLabelText('Title shown above the form')).toBe(title)
  expect(title.value).toBe('Typed after reopening')
})

test('a withdrawal answered after the dialog was closed and opened again leaves the new dialog and its draft alone', async () => {
  let release: () => void = () => {}
  const state = { live: [pub({ access: 'public' })] }
  const calls = server(state, {
    [`DELETE ${SPACE}/publications/7`]: () =>
      new Promise((resolve) => {
        release = () => resolve({ status: 204 })
      }),
  })
  rememberLogin(1, 'first', 1000)
  beginSession(1)
  render(<Parent />)
  fireEvent.click(await screen.findByRole('button', { name: 'Withdraw' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Withdraw' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1))
  state.live = []
  const title = await reopened(() => release())
  expect(screen.getByLabelText('Title shown above the form')).toBe(title)
  expect(title.value).toBe('Typed after reopening')
})
