// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { PublicPageScreen } from './PublicPage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const PATH = '/api/public/p/token-one'
const SUBMIT = `POST ${PATH}/submit`

const form = (revision = 3) => ({
  body: {
    kind: 'app_form',
    title: 'Contact us',
    content: '',
    updated_at: '',
    form: {
      root: 'layout',
      revision,
      fields: [{ name: 'name', type: 'string', required: true }],
      components: [
        { id: 'layout', component: 'Column', children: ['name', 'submit'] },
        { id: 'name', component: 'TextField', label: 'Your name', value: { path: '/draft/name' } },
        { id: 'label', component: 'Text', text: 'Send' },
        {
          id: 'submit',
          component: 'Button',
          child: 'label',
          action: { event: { name: 'save', context: { name: { path: '/draft/name' } } } },
        },
      ],
    },
  },
})

const posts = () => vi.mocked(fetch).mock.calls.filter(([, init]) => init?.method === 'POST')
const sentBody = (n = 0) => JSON.parse(String(posts()[n]?.[1]?.body))

async function fill(answer: string) {
  fireEvent.input(await screen.findByLabelText('Your name'), { target: { value: answer } })
}
const send = async () => fireEvent.click(await screen.findByRole('button', { name: 'Send' }))

test('the page is the title and the form the server sent, and it asks for nothing else', async () => {
  fakeFetch({ [`GET ${PATH}`]: form() })
  render(<PublicPageScreen token="token-one" />)
  expect(await screen.findByRole('heading', { level: 1, name: 'Contact us' })).toBeTruthy()
  await screen.findByLabelText('Your name')
  expect(vi.mocked(fetch).mock.calls.map(([url]) => String(url))).toEqual([PATH])
})

test('an answer is one POST with the release shown, the typed values and the empty trap, then a thank-you', async () => {
  fakeFetch({ [`GET ${PATH}`]: form(), [SUBMIT]: { status: 201, body: {} } })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  expect(await screen.findByText('Thank you')).toBeTruthy()
  expect(posts()).toHaveLength(1)
  expect(sentBody()).toEqual({ revision: 3, values: { name: 'Ann' }, website: '' })
  expect(screen.queryByLabelText('Your name')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Send another answer' }))
  expect(((await screen.findByLabelText('Your name')) as HTMLInputElement).value).toBe('')
})

test('the thank-you appears inside a status region that was already on the page', async () => {
  fakeFetch({ [`GET ${PATH}`]: form(), [SUBMIT]: { status: 201, body: {} } })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  const region = screen.getAllByRole('status').find((el) => el.textContent === '') as HTMLElement
  expect(region).toBeTruthy()
  await send()
  const thanks = await screen.findByText('Thank you')
  expect(region.contains(thanks)).toBe(true)
})

test('pressing Send again, even after changing the answer, while the first is pending sends one request', async () => {
  let answer: (v: { status: number; body: object }) => void = () => {}
  fakeFetch({
    [`GET ${PATH}`]: form(),
    [SUBMIT]: () => new Promise((resolve) => (answer = resolve)),
  })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  await waitFor(() => expect(posts()).toHaveLength(1))
  await fill('Anna')
  await send()
  await send()
  expect(posts()).toHaveLength(1)
  await act(async () => answer({ status: 201, body: {} }))
  expect(await screen.findByText('Thank you')).toBeTruthy()
  expect(posts()).toHaveLength(1)
})

test('the trap is hidden from people and assistive technology, never focusable, and its value goes as the top-level website', async () => {
  fakeFetch({ [`GET ${PATH}`]: form(), [SUBMIT]: { status: 201, body: {} } })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await fill('Bot')
  const trap = container.querySelector('.pub-trap') as HTMLElement
  const input = trap.querySelector('input') as HTMLInputElement
  expect(trap.getAttribute('aria-hidden')).toBe('true')
  expect(input.tabIndex).toBe(-1)
  expect(input.autocomplete).toBe('off')
  expect(input.name).not.toMatch(/website|url/i)
  input.value = 'https://spam.example'
  await send()
  await screen.findByText('Thank you')
  expect(sentBody()).toEqual({ revision: 3, values: { name: 'Bot' }, website: 'https://spam.example' })
})

test('an answer the server refuses keeps what was typed and says why, and the next press tries again', async () => {
  let accept = false
  fakeFetch({
    [`GET ${PATH}`]: form(),
    [SUBMIT]: () =>
      accept ? { status: 201, body: {} } : { status: 400, body: { error: 'x', code: 'publication_form_invalid' } },
  })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  expect((await screen.findByRole('alert')).textContent).toContain('weren’t accepted')
  expect((screen.getByLabelText('Your name') as HTMLInputElement).value).toBe('Ann')
  accept = true
  await send()
  expect(await screen.findByText('Thank you')).toBeTruthy()
  expect(posts()).toHaveLength(2)
})

test('a lost answer says it may have been sent, keeps the typed text and does not show a thank-you', async () => {
  fakeFetch({
    [`GET ${PATH}`]: form(),
    [SUBMIT]: () => {
      throw new TypeError('network down')
    },
  })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  expect((await screen.findByRole('alert')).textContent).toContain('may have been sent')
  expect((screen.getByLabelText('Your name') as HTMLInputElement).value).toBe('Ann')
  expect(screen.queryByText('Thank you')).toBeNull()
})

test('a form changed since it was shown is read again, keeps the answers and needs a new press with the new release', async () => {
  let release = 3
  let changed = true
  fakeFetch({
    [`GET ${PATH}`]: () => form(release),
    [SUBMIT]: () => {
      if (!changed) return { status: 201, body: {} }
      changed = false
      release = 4
      return { status: 409, body: { error: 'x', code: 'publication_form_changed' } }
    },
  })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  expect(await screen.findByText(/form changed while you were filling it in/)).toBeTruthy()
  expect(((await screen.findByLabelText('Your name')) as HTMLInputElement).value).toBe('Ann')
  expect(posts()).toHaveLength(1)
  await send()
  await screen.findByText('Thank you')
  expect(posts()).toHaveLength(2)
  expect(sentBody(1)).toEqual({ revision: 4, values: { name: 'Ann' }, website: '' })
})

test('a locked link asks for the password, and after the unlock the answers are back but nothing is sent by itself', async () => {
  let unlocked = false
  fakeFetch({
    [`GET ${PATH}`]: form(),
    [SUBMIT]: () =>
      unlocked
        ? { status: 201, body: {} }
        : { status: 401, body: { error: 'x', code: 'publication_password_required' } },
    [`POST ${PATH}/unlock`]: () => {
      unlocked = true
      return { status: 204 }
    },
  })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  const password = await screen.findByLabelText(/Password/)
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.change(password, { target: { value: 'correct horse' } })
  fireEvent.click(screen.getByRole('button', { name: 'Unlock' }))
  expect(((await screen.findByLabelText('Your name')) as HTMLInputElement).value).toBe('Ann')
  expect(posts().filter(([url]) => String(url).endsWith('/submit'))).toHaveLength(1)
  await send()
  await screen.findByText('Thank you')
})

test('a link withdrawn while the form is open shows the unavailable page and nothing of the form', async () => {
  fakeFetch({
    [`GET ${PATH}`]: form(),
    [SUBMIT]: { status: 404, body: { error: 'x', code: 'publication_not_found' } },
  })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  expect(await screen.findByRole('heading', { level: 1, name: 'This page isn’t available' })).toBeTruthy()
  expect(container.querySelector('input')).toBeNull()
  expect(screen.queryByText('Contact us')).toBeNull()
})

test('an answer that arrives after the page was left changes nothing', async () => {
  let answer: (v: { status: number; body: object }) => void = () => {}
  fakeFetch({ [`GET ${PATH}`]: form(), [SUBMIT]: () => new Promise((resolve) => (answer = resolve)) })
  const { unmount } = render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  await waitFor(() => expect(posts()).toHaveLength(1))
  unmount()
  await act(async () => answer({ status: 201, body: {} }))
  expect(screen.queryByText('Thank you')).toBeNull()
})

test('an answer that arrives after the page was read again does not change the new page', async () => {
  let answer: (v: { status: number; body: object }) => void = () => {}
  fakeFetch({ [`GET ${PATH}`]: form(), [SUBMIT]: () => new Promise((resolve) => (answer = resolve)) })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  await waitFor(() => expect(posts()).toHaveLength(1))
  act(() => {
    window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: true }))
  })
  await screen.findByLabelText('Your name')
  await act(async () => answer({ status: 404, body: { code: 'publication_not_found' } }))
  expect(screen.queryByRole('heading', { name: 'This page isn’t available' })).toBeNull()
  expect(screen.getByLabelText('Your name')).toBeTruthy()
})

test('only a 201 is a thank-you: a 200 answer keeps the form and the typed text and says it was not sent', async () => {
  fakeFetch({ [`GET ${PATH}`]: form(), [SUBMIT]: { status: 200, body: {} } })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  expect((await screen.findByRole('alert')).textContent).toContain('wasn’t sent')
  expect(screen.queryByText('Thank you')).toBeNull()
  expect((screen.getByLabelText('Your name') as HTMLInputElement).value).toBe('Ann')
})

test('the form cannot be edited while an answer is pending, so a refusal gives back exactly what is on screen', async () => {
  let answer: (v: { status: number; body: object }) => void = () => {}
  fakeFetch({
    [`GET ${PATH}`]: form(),
    [SUBMIT]: () => new Promise((resolve) => (answer = resolve)),
  })
  render(<PublicPageScreen token="token-one" />)
  await fill('Ann')
  await send()
  await waitFor(() => expect(posts()).toHaveLength(1))
  expect(screen.getByLabelText('Your name').closest('[inert]')).not.toBeNull()
  await act(async () => answer({ status: 400, body: { error: 'x', code: 'publication_form_invalid' } }))
  await screen.findByRole('alert')
  expect(screen.getByLabelText('Your name').closest('[inert]')).toBeNull()
})

test('the trap is inert, so no keyboard, pointer or screen reader user can land on it', async () => {
  fakeFetch({ [`GET ${PATH}`]: form() })
  const { container } = render(<PublicPageScreen token="token-one" />)
  await screen.findByLabelText('Your name')
  expect((container.querySelector('.pub-trap input') as HTMLInputElement).closest('[inert]')).not.toBeNull()
})

test('a calculated field follows the answers, can’t be typed in, and its value is not sent', async () => {
  const number = (name: string) => ({ name, type: 'number', required: false })
  const input = (name: string, label: string) => ({
    id: name,
    component: 'TextField',
    variant: 'number',
    label,
    value: { path: `/draft/${name}` },
  })
  const page = form()
  page.body.form.fields = [
    number('price'),
    number('quantity'),
    { ...number('total'), calculation: { op: 'multiply', fields: ['quantity', 'price'], decimals: 2 } },
  ] as never
  const context = Object.fromEntries(['price', 'quantity', 'total'].map((n) => [n, { path: `/draft/${n}` }]))
  page.body.form.components = [
    { id: 'layout', component: 'Column', children: ['quantity', 'price', 'total', 'submit'] },
    input('quantity', 'Quantity'),
    input('price', 'Price'),
    input('total', 'Total'),
    { id: 'label', component: 'Text', text: 'Send' },
    { id: 'submit', component: 'Button', child: 'label', action: { event: { name: 'save', context } } },
  ] as never
  fakeFetch({ [`GET ${PATH}`]: page, [SUBMIT]: { status: 201, body: {} } })
  render(<PublicPageScreen token="token-one" />)
  const total = (await screen.findByLabelText('Total')) as HTMLInputElement
  expect(total.readOnly).toBe(true)
  fireEvent.input(screen.getByLabelText('Quantity'), { target: { value: '3' } })
  fireEvent.input(screen.getByLabelText('Price'), { target: { value: '2.5' } })
  await waitFor(() => expect(total.value).toBe('7.50'))
  await send()
  await screen.findByText('Thank you')
  expect(Object.keys(sentBody().values).sort()).toEqual(['price', 'quantity'])
})
