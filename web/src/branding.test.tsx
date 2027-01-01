// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { App } from './App'
import { AuthLayout } from './auth/AuthLayout'
import { BrandLogo, BrandProvider, defaultBrand } from './BrandLogo'
import mark from './brandMark.json'
import { OfflineShell } from './offline/OfflineShell'
import { ServerTab } from './settings/ServerTab'
import { fakeFetch } from './test/fakes'

afterEach(() => {
  cleanup()
  document.querySelector('link[rel="icon"]')?.remove()
  window.localStorage.clear()
  window.history.replaceState(null, '', '/')
  vi.unstubAllGlobals()
})

const custom = { name: '<em>Oak & Pine</em>', icon_url: '/api/branding/icon/one' }

test('the sign-in page, sidebar and tab titles show a server name as text, and About gives credit', async () => {
  window.history.replaceState(null, '', '/w/1/settings/about')
  const me = {
    user: { id: 1, name: 'Owner', email: 'owner@example.com' },
    workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  }
  fakeFetch({
    'GET /api/branding': { body: custom },
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { status: 401 },
    'POST /api/login': { body: me },
    'POST /api/logout': { status: 204 },
  })
  const { container } = render(
    <BrandProvider>
      <App />
    </BrandProvider>,
  )
  await screen.findByRole('heading', { name: 'Sign in' })
  const logo = await screen.findByRole('img', { name: custom.name })
  expect(fetch).toHaveBeenCalledWith('/api/branding', expect.objectContaining({ credentials: 'omit' }))
  expect(logo.textContent).toBe(custom.name)
  expect(logo.querySelector('em')).toBeNull()
  expect(logo.querySelector('img')?.getAttribute('src')).toBe(custom.icon_url)
  expect(document.title).toBe(custom.name)
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: me.user.email } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'correct password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  await screen.findByText('Powered by taskto.ai')
  await waitFor(() => expect(document.title).toContain(`Home – ${custom.name}`))
  const sidebar = container.querySelector('.ui-shell-logo')
  expect(sidebar?.textContent).toBe(custom.name)
  expect(sidebar?.querySelector('em')).toBeNull()
  expect(sidebar?.querySelector('img')?.getAttribute('src')).toBe(custom.icon_url)
  fireEvent.click(screen.getByRole('button', { name: 'Account: Owner owner@example.com' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Sign out' }))
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(document.title).toBe(custom.name)
})

test('an operator can change both fields together and restore the built-in logo and favicon in one click', async () => {
  const link = document.createElement('link')
  link.rel = 'icon'
  link.type = 'image/svg+xml'
  link.href = '/icons/icon.svg'
  document.head.append(link)
  const path = '/api/workspaces/1/server-settings'
  const calls = fakeFetch({
    'GET /api/branding': { body: defaultBrand },
    [`GET ${path}`]: { body: { settings: [] } },
    [`PATCH ${path}/branding`]: { body: custom },
    [`DELETE ${path}/branding`]: { body: defaultBrand },
  })
  const { container } = render(
    <BrandProvider>
      <AuthLayout />
      <ServerTab workspace={1} groups={['signin']} />
    </BrandProvider>,
  )
  const section = within(await screen.findByRole('region', { name: 'Name and icon' }))
  fireEvent.change(section.getByLabelText('Display name'), { target: { value: custom.name } })
  const file = new File(['pixels'], 'icon.png', { type: 'image/png' })
  fireEvent.change(container.querySelector('input[type="file"]') as HTMLInputElement, { target: { files: [file] } })
  fireEvent.click(section.getByRole('button', { name: 'Save' }))
  await screen.findByRole('img', { name: custom.name })
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ name: custom.name, icon: btoa('pixels') })
  await waitFor(() => expect(link.href).toContain(`${custom.icon_url}?size=32`))
  fireEvent.click(section.getByRole('button', { name: 'Restore taskto.ai' }))
  expect((await screen.findByRole('img', { name: 'taskto.ai' })).tagName).toBe('svg')
  await waitFor(() => expect(link.href).toContain('/icons/icon.svg'))
  expect(document.title).toBe('taskto.ai')
  expect(link.type).toBe('image/svg+xml')
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('a name alone replaces the fixed shapes, and a failed public read leaves the default sign-in page usable', async () => {
  fakeFetch({ 'GET /api/branding': { body: { name: custom.name, icon_url: '' } } })
  const { unmount } = render(
    <BrandProvider>
      <AuthLayout />
    </BrandProvider>,
  )
  const logo = await screen.findByRole('img', { name: custom.name })
  expect(logo.textContent).toBe(custom.name)
  expect(logo.querySelector('img,svg')).toBeNull()
  unmount()
  const calls = fakeFetch({ 'GET /api/branding': { status: 503 } })
  render(
    <BrandProvider>
      <AuthLayout />
    </BrandProvider>,
  )
  await waitFor(() => expect(calls).toHaveLength(1))
  expect(screen.getByRole('img', { name: 'taskto.ai' }).tagName).toBe('svg')
})

test('with no connection the page keeps the name and icon the server wrote into it, and a reset clears its tags', async () => {
  const head = document.head.innerHTML
  document.head.innerHTML = `<meta name="application-name" content="&lt;em&gt;Oak &amp; Pine&lt;/em&gt;">
    <meta name="apple-mobile-web-app-title" content="Oak">
    <link rel="icon" type="image/png" href="/api/branding/icon/one?size=32">
    <link rel="apple-touch-icon" href="/api/branding/icon/one?size=180">`
  const tag = (selector: string, name: string) => document.querySelector(selector)?.getAttribute(name)
  try {
    fakeFetch({ 'GET /api/branding': { status: 503 } })
    const { unmount } = render(
      <BrandProvider>
        <AuthLayout />
      </BrandProvider>,
    )
    expect(screen.getByRole('img', { name: custom.name }).querySelector('img')?.getAttribute('src')).toBe(
      custom.icon_url,
    )
    unmount()
    const postMessage = vi.fn()
    vi.stubGlobal(
      'navigator',
      Object.create(navigator, {
        serviceWorker: { value: { getRegistration: async () => ({ active: { postMessage } }) } },
      }),
    )
    fakeFetch({ 'GET /api/branding': { body: defaultBrand } })
    render(
      <BrandProvider>
        <AuthLayout />
      </BrandProvider>,
    )
    await screen.findByRole('img', { name: 'taskto.ai' })
    await waitFor(() => expect(postMessage).toHaveBeenCalledWith({ type: 'BRAND' }))
    expect(tag('link[rel="icon"]', 'href')).toBe('/icons/icon.svg')
    expect(tag('link[rel="apple-touch-icon"]', 'href')).toBe('/icons/apple-touch-icon.png')
    expect(tag('meta[name="application-name"]', 'content')).toBe('taskto.ai')
    expect(tag('meta[name="apple-mobile-web-app-title"]', 'content')).toBe('taskto')
  } finally {
    document.head.innerHTML = head
  }
})

test('the offline page introduces itself with the server name', async () => {
  fakeFetch({ 'GET /api/branding': { body: custom } })
  render(
    <BrandProvider>
      <OfflineShell user="Ana" onReconnect={() => {}} />
    </BrandProvider>,
  )
  expect(await screen.findByText(/^<em>Oak & Pine<\/em> can’t reach the server\. /)).toBeTruthy()
})

test.each([
  ['full', false],
  ['compact', true],
])('the %s logo draws the paper plane, with its keel in the green', (_, compact) => {
  render(<BrandLogo compact={compact} />)
  const logo = screen.getByRole('img', { name: 'taskto.ai' })
  const drawn = (selector: string) => Array.from(logo.querySelectorAll(selector), (path) => path.getAttribute('d'))
  expect(drawn('path').slice(0, 3)).toEqual([mark.rearFold, mark.keel, mark.wings])
  expect(drawn('.tt-logo-fold')).toEqual([mark.rearFold, mark.keel])
  expect(drawn('[fill="currentColor"]')).toContain(mark.wings)
})

test('the favicon draws the same paper plane as the logo', () => {
  const source = readFileSync(resolve(__dirname, '../public/icons/icon.svg'), 'utf8')
  const icon = new DOMParser().parseFromString(source, 'image/svg+xml')
  const paths = Array.from(icon.querySelectorAll('path'), (path) => path.getAttribute('d'))
  expect(paths).toEqual([mark.rearFold, mark.keel, mark.wings])
})
