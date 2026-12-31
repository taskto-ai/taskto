// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { App } from './App'
import { AuthLayout } from './auth/AuthLayout'
import { BrandProvider, defaultBrand } from './BrandLogo'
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
  expect(link.href).toContain(`${custom.icon_url}?size=32`)
  fireEvent.click(section.getByRole('button', { name: 'Restore taskto.ai' }))
  expect((await screen.findByRole('img', { name: 'taskto.ai' })).tagName).toBe('svg')
  expect(document.title).toBe('taskto.ai')
  expect(link.href).toContain('/icons/icon.svg')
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
