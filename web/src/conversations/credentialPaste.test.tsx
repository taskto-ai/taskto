// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { HomeComposer } from '../home/HomeComposer'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { claimDrafts, draftKey, forgetDrafts, readDraft, writeDraft } from '../uiState'
import { Composer } from './Composer'
import { likelyCredential } from './credentialPaste'

const base = '/api/workspaces/1/conversations/6'
const vault = '/api/me/workspaces/1/keys'
const probe = ['sk', 'test', 'synthetic'.repeat(3)].join('-')
const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement
const click = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
const paste = (text = probe) =>
  fireEvent.paste(box(), {
    clipboardData: { files: [], getData: (type: string) => (type === 'text/plain' ? text : '') },
  })
const nameKey = (value: string) => fireEvent.change(screen.getByLabelText('Key name'), { target: { value } })
const editor = (workspace = 1) => <Composer base={base} workspace={workspace} onSent={() => {}} />

beforeEach(() => {
  beginSession(5)
  claimDrafts(5)
})
afterEach(() => {
  cleanup()
  forgetDrafts()
  resetSession()
  localStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('known prefixes, labels, private keys, signed and opaque tokens trigger the guard, including inside other text', () => {
  const tail = 'example'.repeat(4)
  for (const prefix of [
    'ghp_',
    'github_pat_',
    'glpat-',
    'sk-ant-',
    'sk-proj-',
    'sk_live_',
    'xoxb-',
    'AKIA',
    'AIza',
    'ttp_',
    'op_service_account_',
    'ops_',
  ]) {
    expect(likelyCredential(`see ${prefix}${tail} here`)).toBe(true)
  }
  for (const text of [
    `Authorization: Bearer ${tail}`,
    `API_KEY=${tail}`,
    `{"access_token":"${tail}"}`,
    `password: ${tail}`,
    ['-----BEGIN', 'OPENSSH', 'PRIVATE KEY-----'].join(' '),
    ['eyJ', 'other', 'more'].map((x) => x + tail).join('.'),
    'Word1'.repeat(9),
    'ab12'.repeat(8),
  ]) {
    expect(likelyCredential(text)).toBe(true)
  }
  for (const text of [
    '',
    'paste some normal text',
    'Please rotate the API key',
    'task-management-examples',
    'https://example.com/news',
    'a'.repeat(20000),
    '@[agent](agent:example/v1) hello',
  ])
    expect(likelyCredential(text)).toBe(false)
})

test('Home keeps a detected paste out of the field, drafts, pending send, and model calls, including during a failed save', async () => {
  const writes = vi.spyOn(Storage.prototype, 'setItem')
  let first = true
  const calls = fakeFetch({
    'GET /api/workspaces/1/models': { body: { providers: [] } },
    [`POST ${vault}`]: () => {
      if (first) {
        first = false
        return { status: 500, body: { error: probe } }
      }
      return { status: 201, body: { name: 'MY_KEY' } }
    },
  })
  render(<HomeComposer workspace={1} />)
  const home = '/api/workspaces/1/home'
  fireEvent.change(box(), { target: { value: 'existing' } })
  expect(readDraft(draftKey('message', home))).toBe('existing')
  expect(paste()).toBe(false)
  expect(box().value).toBe('existing')
  expect(document.body.innerHTML).not.toContain(probe)
  fireEvent.keyDown(box(), { key: 'Enter' })
  const form = box().form
  if (!form) throw new Error('missing composer form')
  fireEvent.submit(form)
  expect(calls.some((c) => c.method !== 'GET')).toBe(false)
  expect(readDraft(draftKey('message', home, 'pending'))).toBeNull()
  nameKey(`ghp_${'synthetic'.repeat(3)}`)
  expect(screen.getByRole('button', { name: 'Save privately' }).hasAttribute('disabled')).toBe(true)
  nameKey('MY_KEY')
  click('Save privately')
  await screen.findByText(/Couldn’t save this key/)
  expect(document.body.innerHTML).not.toContain(probe)
  expect(box().value).toBe('existing')
  click('Save privately')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  const saves = calls.filter((c) => c.path === vault)
  expect(saves).toHaveLength(2)
  for (const save of saves) {
    expect(save.method).toBe('POST')
    expect(save.body).toEqual({ name: 'MY_KEY', value: probe })
    expect(save.headers['x-taskto-expected-user']).toBe('5')
  }
  expect(
    calls.filter((c) => c.path !== vault).every((c) => c.method === 'GET' && !JSON.stringify(c).includes(probe)),
  ).toBe(true)
  expect(readDraft(draftKey('message', home, 'pending'))).toBeNull()
  expect(readDraft(draftKey('message', home))).toBe('existing')
  expect(writes.mock.calls.some((args) => args.some((arg) => arg.includes(probe)))).toBe(false)
  expect(box().value).toBe('existing')
})

test('saving a paste during a running conversation leaves the draft and turn untouched', async () => {
  const calls = fakeFetch({ [`POST ${vault}`]: { status: 201, body: { name: 'SERVICE' } } })
  render(<Composer workspace={1} base={base} running onSent={() => {}} />)
  fireEvent.change(box(), { target: { value: 'prior draft' } })
  const value = `Authorization: Bearer ${probe}`
  expect(paste(value)).toBe(false)
  fireEvent.keyDown(box(), { key: 'Enter' })
  nameKey('SERVICE')
  click('Save privately')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(readDraft(draftKey('message', base))).toBe('prior draft')
  expect(box().value).toBe('prior draft')
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([
    { method: 'POST', path: vault, body: { name: 'SERVICE', value } },
  ])
})

test('normal text uses native paste and cancelling in note mode leaves both drafts untouched', () => {
  const calls = fakeFetch({})
  render(editor())
  expect(paste('some ordinary text')).toBe(true)
  fireEvent.change(box(), { target: { value: 'message' } })
  click('Add a note (the agent won’t see it)')
  fireEvent.change(box(), { target: { value: 'note' } })
  expect(paste(`please use ${probe} later`)).toBe(false)
  fireEvent.keyDown(box(), { key: 'Enter' })
  click('Cancel')
  expect(box().value).toBe('note')
  expect(readDraft(draftKey('note', base))).toBe('note')
  expect(readDraft(draftKey('message', base))).toBe('message')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(calls.every((c) => c.method === 'GET' && /^\/api\/workspaces\/[12]\/dictation$/.test(c.path))).toBe(true)
})

test('only an explicit override inserts the whole paste at the selection after the agent chip, without sending', async () => {
  const calls = fakeFetch({ [`POST ${base}/messages`]: { status: 202, body: { submission_id: 1 } } })
  const head = '@[Example](agent:script/s) '
  writeDraft(draftKey('message', base), `${head}left old right`)
  render(editor())
  box().setSelectionRange(5, 8)
  const value = `example ${probe}`
  expect(paste(value)).toBe(false)
  expect(box().value).toBe('left old right')
  click('Paste as text')
  const text = `left ${value} right`
  expect(box().value).toBe(text)
  expect(readDraft(draftKey('message', base))).toBe(head + text)
  await waitFor(() => expect(box().selectionStart).toBe(5 + value.length))
  expect(calls.every((c) => c.method === 'GET' && /^\/api\/workspaces\/[12]\/dictation$/.test(c.path))).toBe(true)
  click('Send')
  await waitFor(() => expect(box().value).toBe(''))
  expect(calls.find((c) => c.path === `${base}/messages`)?.body).toMatchObject({ content: head + text })
})

test('leaving the workspace or changing the login discards the held paste', () => {
  const calls = fakeFetch({})
  const view = render(editor())
  expect(paste()).toBe(false)
  view.rerender(editor(2))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(paste()).toBe(false)
  act(() => beginSession(8))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(box().value).toBe('')
  expect(calls.every((c) => c.method === 'GET' && /^\/api\/workspaces\/[12]\/dictation$/.test(c.path))).toBe(true)
})
