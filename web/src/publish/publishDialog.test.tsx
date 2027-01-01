// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Publication } from '../api'
import { setPreferences } from '../i18n'
import { beginSession, endSession, sessionUser } from '../session'
import { fakeFetch } from '../test/fakes'
import { PublishDialog } from './PublishDialog'

afterEach(() => {
  cleanup()
  void setPreferences({ user: 'en' })
  endSession()
  vi.unstubAllGlobals()
})

const BASE = '/api/workspaces/1/spaces/3'
const LINK = 'https://docs.example.test/p/link-value'
const pub = (over: Partial<Publication> = {}): Publication => ({
  id: 7,
  space_id: 3,
  kind: 'document',
  subject: 'notes/plan.md',
  title: 'Plan',
  access: 'public',
  token_hint: 'abcd',
  created_by: 1,
  created_by_name: 'Ana',
  created_at: '2026-11-29T10:00:00Z',
  updated_at: '2026-11-29T10:00:00Z',
  views: 4,
  ended: false,
  ...over,
})

function server(
  state: { live: Publication[]; enabled?: boolean; available?: boolean },
  extra: Parameters<typeof fakeFetch>[0] = {},
) {
  return fakeFetch({
    [`GET ${BASE}/publications`]: () => ({
      body: { enabled: state.enabled ?? true, available: state.available ?? true, publications: state.live },
    }),
    [`GET ${BASE}/publications/assets`]: { body: { assets: [] } },
    [`GET ${BASE}/publications/7`]: () => ({ body: { publication: pub(), url: LINK } }),
    [`POST ${BASE}/publications`]: (call) => {
      const { subject, title } = call.body as { subject: string; title: string }
      state.live = [pub({ subject, title })]
      return { status: 201, body: { publication: state.live[0], url: LINK } }
    },
    [`POST ${BASE}/publications/7/update`]: () => ({ status: 204 }),
    [`DELETE ${BASE}/publications/7`]: () => {
      state.live = []
      return { status: 204 }
    },
    ...extra,
  })
}

const open = () => {
  if (sessionUser() === null) beginSession(1)
  return render(<PublishDialog base={BASE} path="notes/plan.md" onClose={() => {}} />)
}
const listReads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path === `${BASE}/publications`).length

const readyToPublish = () =>
  waitFor(() => {
    const button = screen.getByRole('button', { name: 'Publish' }) as HTMLButtonElement
    expect(button.disabled).toBe(false)
    return button
  })

test('a form submission waits for asset discovery before sending a publication', async () => {
  let release: (() => void) | undefined
  const calls = server(
    { live: [] },
    {
      [`GET ${BASE}/publications/assets`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ body: { assets: ['photo.png'] } })
        }),
    },
  )
  open()
  await waitFor(() => expect(release).toBeDefined())
  const button = screen.getByRole('button', { name: 'Publish' }) as HTMLButtonElement
  expect(button.disabled).toBe(true)
  fireEvent.submit(button.form as HTMLFormElement)
  release?.()
  fireEvent.click(await screen.findByRole('checkbox', { name: 'photo.png' }))
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
  fireEvent.click(await readyToPublish())
  await screen.findByLabelText('Link to the published page')
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    expect.objectContaining({ assets: ['photo.png'] }),
  ])
})

test('an unpublished document is published under the typed title, and the link the server made is shown', async () => {
  const calls = server({ live: [] })
  open()
  const title = (await screen.findByLabelText('Title of the page')) as HTMLInputElement
  expect(title.value).toBe('plan')
  fireEvent.change(title, { target: { value: ' The plan ' } })
  fireEvent.click(await readyToPublish())
  const link = (await screen.findByLabelText('Link to the published page')) as HTMLInputElement
  expect(link.value).toBe(LINK)
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
    kind: 'document',
    subject: 'notes/plan.md',
    title: 'The plan',
    access: 'team',
  })
})

test("another document's publication in the same space is not this document's link", async () => {
  server({
    live: [
      pub({ id: 8, subject: 'notes/other.md', title: 'Other' }),
      pub({ id: 9, kind: 'app_form', subject: 'notes/plan.md' }),
    ],
  })
  open()
  expect(await screen.findByLabelText('Title of the page')).toBeTruthy()
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
})

test('Enter pressed twice with the first answer on its way sends one publication', async () => {
  let release: () => void = () => {}
  const state = { live: [] as Publication[] }
  const calls = server(state, {
    [`POST ${BASE}/publications`]: () =>
      new Promise((resolve) => {
        release = () => {
          state.live = [pub()]
          resolve({ status: 201, body: { publication: pub(), url: LINK } })
        }
      }),
  })
  open()
  const form = (await screen.findByLabelText('Title of the page')).closest('form') as HTMLFormElement
  await readyToPublish()
  fireEvent.submit(form)
  fireEvent.submit(form)
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
  release()
  await screen.findByLabelText('Link to the published page')
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('with public links off workspace links can be published while public links cannot be updated', async () => {
  server({ live: [], enabled: false })
  const { unmount } = open()
  await screen.findByText(/Public links are off/)
  await readyToPublish()
  expect((screen.getByRole('radio', { name: 'Anyone' }) as HTMLInputElement).disabled).toBe(true)
  unmount()
  server({ live: [pub()], enabled: false })
  open()
  await screen.findByLabelText('Link to the published page')
  expect(screen.getByRole('button', { name: 'Update to the current text' }).hasAttribute('disabled')).toBe(true)
  expect(screen.getByRole('button', { name: 'Withdraw' }).hasAttribute('disabled')).toBe(false)
})

test('update asks the server for a new copy and shows the time it answers', async () => {
  const state = { live: [pub()] }
  const calls = server(state)
  open()
  await screen.findByLabelText('Link to the published page')
  state.live = [pub({ updated_at: '2026-11-30T12:00:00Z' })]
  const update = screen.getByRole('button', { name: 'Update to the current text' })
  const footer = update.closest('footer')
  expect([...(footer?.querySelectorAll('button') ?? [])].at(-1)).toBe(update)
  expect(footer && within(footer).getByRole('button', { name: 'Close' })).toBeTruthy()
  fireEvent.click(update)
  await waitFor(() => expect(screen.getByText(/Nov 30, 2026/)).toBeTruthy())
  expect(calls.some((c) => c.method === 'POST' && c.path === `${BASE}/publications/7/update`)).toBe(true)
})

test('withdrawing asks first; Cancel sends nothing, Withdraw deletes and the dialog shows what the server holds', async () => {
  const calls = server({ live: [pub()] })
  open()
  await screen.findByLabelText('Link to the published page')
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  const ask = await screen.findByRole('alertdialog')
  fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Withdraw' }))
  await screen.findByLabelText('Title of the page')
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('a refusal is shown in words and the dialog reads the server again', async () => {
  const calls = server(
    { live: [] },
    {
      [`POST ${BASE}/publications`]: () => ({
        status: 409,
        body: { error: 'x', code: 'publication_exists' },
      }),
    },
  )
  open()
  fireEvent.click(await readyToPublish())
  expect(await screen.findByText('This document is already published.')).toBeTruthy()
  await waitFor(() => expect(listReads(calls)).toBe(2))
  expect(screen.getByText('This document is already published.')).toBeTruthy()
})

test('an answer that arrives after the dialog was closed starts nothing', async () => {
  let release: () => void = () => {}
  const calls = server(
    { live: [] },
    {
      [`POST ${BASE}/publications`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ status: 201, body: { publication: pub(), url: LINK } })
        }),
    },
  )
  const { unmount } = open()
  fireEvent.click(await readyToPublish())
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  unmount()
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(listReads(calls)).toBe(1)
})

test('an answer that arrives after the session ended starts nothing', async () => {
  let release: () => void = () => {}
  const calls = server(
    { live: [] },
    {
      [`POST ${BASE}/publications`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ status: 201, body: { publication: pub(), url: LINK } })
        }),
    },
  )
  open()
  fireEvent.click(await readyToPublish())
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  endSession()
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(listReads(calls)).toBe(1)
})

test('a withdrawal asked in one session is not sent by the next person who signs in while the question is open', async () => {
  const calls = server({ live: [pub()] })
  open()
  await screen.findByLabelText('Link to the published page')
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  const ask = await screen.findByRole('alertdialog')
  endSession()
  beginSession(2)
  fireEvent.click(within(ask).getByRole('button', { name: 'Withdraw' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
})

test("another person's link is shown as theirs, with no link and no update, and can be withdrawn", async () => {
  const calls = server({ live: [pub({ created_by: 2, created_by_name: 'Dana' })] })
  open()
  expect(await screen.findByText(/published by Dana/)).toBeTruthy()
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Update to the current text' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Withdraw' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Withdraw' }))
  await screen.findByLabelText('Title of the page')
  expect(calls.some((c) => c.method === 'GET' && c.path === `${BASE}/publications/7`)).toBe(false)
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('the publisher can choose a public link', async () => {
  const calls = server({ live: [] })
  open()
  fireEvent.click(await screen.findByRole('radio', { name: 'Anyone' }))
  fireEvent.click(await readyToPublish())
  await waitFor(() => expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ access: 'public' }))
})

test.each([
  [
    'en',
    'Signed-in members',
    'Anyone',
    'With password',
    'Public links are off',
    'This server has no public web address',
  ],
  [
    'pt-BR',
    'Membros que entraram',
    'Qualquer pessoa',
    'Com senha',
    'Links públicos estão desativados',
    'Este servidor não tem endereço público',
  ],
])('audiences and unavailable states are explained in %s', async (locale, members, anyone, password, off, address) => {
  await setPreferences({ user: locale })
  server({ live: [], enabled: false })
  const { unmount } = open()
  await screen.findByText(new RegExp(off))
  expect((screen.getByRole('radio', { name: members }) as HTMLInputElement).checked).toBe(true)
  expect((screen.getByRole('radio', { name: anyone }) as HTMLInputElement).disabled).toBe(true)
  expect((screen.getByRole('radio', { name: password }) as HTMLInputElement).disabled).toBe(true)
  unmount()
  server({ live: [], enabled: false, available: false })
  open()
  await screen.findByText(new RegExp(address))
  expect(
    (screen.getByRole('button', { name: locale === 'en' ? 'Publish' : 'Publicar' }) as HTMLButtonElement).disabled,
  ).toBe(true)
})

const SENTENCES = {
  team: 'Signed-in members of this workspace with the link can read it, even if they cannot access this space.',
  public: 'Anyone with the link can open it without signing in.',
  password: 'Anyone with the link and password can open it.',
}
const SNAPSHOT =
  'This link opens a read-only copy taken when you publish. Later edits appear only when you update the copy.'

test.each(['team', 'public', 'password'] as const)(
  'a live %s link says who can open it once, the copy note once and the date once',
  async (access) => {
    server({ live: [pub({ access })] })
    open()
    await screen.findByLabelText('Link to the published page')
    for (const [mode, sentence] of Object.entries(SENTENCES)) {
      expect(screen.queryAllByText(sentence)).toHaveLength(mode === access ? 1 : 0)
    }
    expect(screen.getAllByText(SNAPSHOT)).toHaveLength(1)
    expect(screen.getAllByText(/^Published\. The copy was taken/)).toHaveLength(1)
    expect(screen.getAllByText('Views: 4')).toHaveLength(1)
  },
)

test("another person's live link says who can open it once", async () => {
  server({ live: [pub({ access: 'password', created_by: 2, created_by_name: 'Dana' })] })
  open()
  await screen.findByText(/published by Dana/)
  expect(screen.getAllByText(SENTENCES.password)).toHaveLength(1)
  expect(screen.queryByRole('radio')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save access' })).toBeNull()
})

test('Save access waits for a change: another mode, or a password of eight characters', async () => {
  const calls = server(
    { live: [pub({ access: 'public' })] },
    { [`PATCH ${BASE}/publications/7`]: () => ({ status: 204 }) },
  )
  open()
  await screen.findByLabelText('Link to the published page')
  const save = () => screen.getByRole('button', { name: 'Save access' }) as HTMLButtonElement
  expect(save().disabled).toBe(true)
  fireEvent.click(screen.getByRole('radio', { name: 'Signed-in members' }))
  expect(save().disabled).toBe(false)
  fireEvent.click(screen.getByRole('radio', { name: 'Anyone' }))
  expect(save().disabled).toBe(true)
  fireEvent.click(screen.getByRole('radio', { name: 'With password' }))
  expect(save().disabled).toBe(true)
  const password = screen.getByLabelText('Password (8–128 characters)')
  fireEvent.change(password, { target: { value: 'short' } })
  expect(save().disabled).toBe(true)
  fireEvent.change(password, { target: { value: 'correct horse' } })
  expect(save().disabled).toBe(false)
  fireEvent.click(save())
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ access: 'password', password: 'correct horse' }),
  )
})

test('a link that is already password protected is saved again only with a new password', async () => {
  server({ live: [pub({ access: 'password' })] })
  open()
  await screen.findByLabelText('Link to the published page')
  const save = () => screen.getByRole('button', { name: 'Save access' }) as HTMLButtonElement
  expect(save().disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('Password (8–128 characters)'), { target: { value: 'another horse' } })
  expect(save().disabled).toBe(false)
})

test('after publishing with a password, Save access stays disabled until something changes', async () => {
  const state = { live: [] as Publication[] }
  server(state, {
    [`POST ${BASE}/publications`]: () => {
      state.live = [pub({ access: 'password' })]
      return { status: 201, body: { publication: state.live[0], url: LINK } }
    },
  })
  open()
  fireEvent.click(await screen.findByRole('radio', { name: 'With password' }))
  fireEvent.change(screen.getByLabelText('Password (8–128 characters)'), { target: { value: 'correct horse' } })
  fireEvent.click(await readyToPublish())
  await screen.findByLabelText('Link to the published page')
  expect((screen.getByRole('button', { name: 'Save access' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByLabelText('Password (8–128 characters)') as HTMLInputElement).value).toBe('')
})

const warning = /The saved document differs from the published copy/

test('the publisher sees the saved change and the actual copy date until Update reads back a matching snapshot', async () => {
  const live = pub({ updated_at: '2026-12-04T10:00:00Z' })
  let changed = true
  const calls = server(
    { live: [live] },
    {
      [`GET ${BASE}/publications/7`]: () => ({
        body: {
          publication: live,
          url: LINK,
          source_changed: changed,
          snapshot_at: changed ? '2026-11-29T10:00:00Z' : '2026-12-05T10:00:00Z',
        },
      }),
      [`POST ${BASE}/publications/7/update`]: () => {
        changed = false
        return { status: 204 }
      },
    },
  )
  open()
  await screen.findByText(warning)
  expect(screen.getByText(/Nov 29, 2026/)).toBeTruthy()
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Update to the current text' }))
  await screen.findByText(/Dec 5, 2026/)
  expect(screen.queryByText(warning)).toBeNull()
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  expect(calls.filter((c) => c.method === 'GET' && c.path.endsWith('/7'))).toHaveLength(2)
})

test('an admin can update a team link while public links are off and a failed update keeps the warning', async () => {
  const live = pub({ access: 'team', created_by: 2 })
  const calls = server(
    { live: [live], enabled: false },
    {
      [`GET ${BASE}/publications/7`]: { body: { publication: live, url: LINK, source_changed: true } },
      [`POST ${BASE}/publications/7/update`]: { status: 403, body: { code: 'publication_not_publisher', error: 'x' } },
    },
  )
  beginSession(1)
  render(<PublishDialog base={BASE} path="notes/plan.md" admin onClose={() => {}} />)
  await screen.findByText(warning)
  fireEvent.click(screen.getByRole('button', { name: 'Update to the current text' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path.endsWith('/7'))).toHaveLength(2))
  expect(await screen.findByText(warning)).toBeTruthy()
  expect(screen.getByRole('alert')).toBeTruthy()
})

test('an ended link offers withdrawal without looking up its old URL or checking a replacement document', async () => {
  const calls = server({ live: [pub({ ended: true })] })
  open()
  await screen.findByText(/This link ended/)
  expect(screen.getByRole('button', { name: 'Withdraw' })).toBeTruthy()
  expect(screen.queryByText(warning)).toBeNull()
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Update to the current text' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save access' })).toBeNull()
  expect(calls.map((c) => c.path)).toEqual([`${BASE}/publications`])
})

test('an unavailable comparison does not imply that the copy is current or that the source changed', async () => {
  server(
    { live: [pub()] },
    {
      [`GET ${BASE}/publications/7`]: { body: { publication: pub(), url: LINK, snapshot_at: pub().created_at } },
    },
  )
  open()
  await screen.findByText(/couldn’t check whether the saved document matches/)
  expect(screen.queryByText(warning)).toBeNull()
  expect(screen.getByRole('button', { name: 'Withdraw' })).toBeTruthy()
})

test('a detail response for a previous login exposes neither the link nor the warning', async () => {
  let release: (() => void) | undefined
  server(
    { live: [pub()] },
    {
      [`GET ${BASE}/publications/7`]: () =>
        new Promise((resolve) => {
          release = () => resolve({ body: { publication: pub(), url: LINK, source_changed: true } })
        }),
    },
  )
  open()
  await waitFor(() => expect(release).toBeDefined())
  endSession()
  beginSession(1)
  release?.()
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Withdraw' })).toBeNull())
  expect(screen.queryByLabelText('Link to the published page')).toBeNull()
  expect(screen.queryByText(warning)).toBeNull()
})

test('a publication includes only explicitly selected assets', async () => {
  const calls = server(
    { live: [] },
    { [`GET ${BASE}/publications/assets`]: { body: { assets: ['photo.png', 'private.jpg'] } } },
  )
  open()
  const privateAsset = (await screen.findByLabelText('private.jpg')) as HTMLInputElement
  expect(privateAsset.checked).toBe(false)
  fireEvent.click(screen.getByLabelText('photo.png'))
  fireEvent.click(await readyToPublish())
  await screen.findByLabelText('Link to the published page')
  expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ assets: ['photo.png'] })
})

test('password bypass and automatic refresh are separate opt-ins without rotating the password', async () => {
  const calls = server({ live: [pub({ access: 'password' })] }, { [`PATCH ${BASE}/publications/7`]: { status: 204 } })
  open()
  const bypass = await screen.findByLabelText('Let signed-in workspace members skip the password')
  const auto = screen.getByLabelText('Update automatically')
  expect((bypass as HTMLInputElement).checked).toBe(false)
  expect((auto as HTMLInputElement).checked).toBe(false)
  fireEvent.click(auto)
  fireEvent.click(bypass)
  fireEvent.click(screen.getByRole('button', { name: 'Save access' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({
      access: 'password',
      member_access: true,
      automatic: true,
    }),
  )
})

test('the custom domain flow previews the DNS proof before explicit verification', async () => {
  const url = `${BASE}/publications/7/domain`
  const host = 'proposal.example.com'
  const d = { host, target: 'pages.example.org', value: 'proof', verified: false }
  let verified = false
  const calls = server(
    { live: [pub()] },
    {
      [`GET ${url}`]: () => ({ body: verified ? { ...d, verified } : { host: '' } }),
      [`GET ${url}?host=${host}`]: { body: d },
      [`POST ${url}?host=${host}`]: () => {
        verified = true
        return { status: 204 }
      },
    },
  )
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Custom domain' }))
  const field = await screen.findByLabelText('Subdomain')
  await waitFor(() => expect(field.hasAttribute('disabled')).toBe(false))
  fireEvent.change(field, { target: { value: host } })
  fireEvent.click(screen.getByRole('button', { name: 'Show DNS instructions' }))
  await screen.findByDisplayValue('proof')
  expect(screen.getByText('TXT record name', { selector: 'label' })).toBeTruthy()
  expect((screen.getByLabelText('TXT record name') as HTMLInputElement).value).toBe(`_taskto.${host}`)
  expect((screen.getByLabelText('TXT record value') as HTMLInputElement).value).toBe('proof')
  expect(
    screen.getByText(`Create a TXT record named _taskto.${host} with the value below. Keep both records in place.`),
  ).toBeTruthy()
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Verify and connect' }))
  await screen.findByDisplayValue(`https://${host}/`)
})
