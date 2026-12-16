// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { KeysTab } from './KeysTab'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('personal settings show only the key name and access, and delete by ID after confirmation', async () => {
  const path = '/api/me/workspaces/1/keys'
  let removed = false
  const calls = fakeFetch({
    [`GET ${path}`]: () => ({
      body: { keys: removed ? [] : [{ id: 12, name: 'SERVICE', value: 'never render this' }] },
    }),
    [`DELETE ${path}/12`]: () => {
      removed = true
      return { status: 204 }
    },
  })
  render(<KeysTab workspace={1} user={4} />)
  await screen.findByText('SERVICE')
  expect(screen.getByText('Only you can manage this key')).toBeTruthy()
  expect(document.body.textContent).not.toContain('never render this')
  fireEvent.click(screen.getByRole('button', { name: 'Remove SERVICE' }))
  expect(removed).toBe(false)
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
  await screen.findByText(/No keys saved/)
  expect(calls.map((c) => c.method)).toEqual(['GET', 'DELETE', 'GET'])
  expect(calls.every((c) => c.headers['x-taskto-expected-user'] === '4')).toBe(true)
})
