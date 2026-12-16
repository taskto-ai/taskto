// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import JSZip from 'jszip'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { diagnosticZip } from './diagnostics'
import { ProblemReport } from './ProblemReport'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

test('a ZIP only contains allowlisted values even with secrets in the browser, version and server reply', async () => {
  const secret = 'fake-token-and-password'
  vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(`Firefox/1 ${secret}`)
  window.history.replaceState(null, '', `/w/1/settings/${secret}?key=${secret}`)
  document.title = secret
  const readStorage = vi.fn(() => {
    throw new Error('diagnostics must not read browser storage')
  })
  vi.spyOn(window, 'localStorage', 'get').mockImplementation(readStorage)
  vi.spyOn(window, 'sessionStorage', 'get').mockImplementation(readStorage)
  const server = { database_reachable: true, agent: secret, backup: secret, api_key: secret, logs: [secret] }
  const archive = await JSZip.loadAsync(await diagnosticZip('settings', `v1.2.3+${secret}`, server))
  expect(Object.keys(archive.files)).toEqual(['diagnostics.json'])
  const text = await archive.file('diagnostics.json')?.async('string')
  expect(readStorage).not.toHaveBeenCalled()
  expect(text).not.toContain(secret)
  expect(JSON.parse(text ?? '')).toEqual({
    format: 1,
    created: expect.any(String),
    section: 'settings',
    version: 'unknown',
    browser: {
      family: 'firefox',
      online: true,
      secureContext: expect.any(Boolean),
      serviceWorker: false,
      viewport: expect.any(String),
    },
    server: { database_reachable: true, agent: 'unknown', backup: 'unknown' },
  })
})

test.each([
  ['v1.2.3', 'v1.2.3'],
  ['a'.repeat(40), 'aaaaaaaa'],
  ['dev', 'dev'],
])('the member ZIP names build %s and omits server data', async (version, label) => {
  const archive = await JSZip.loadAsync(await diagnosticZip('apps', version))
  const text = await archive.file('diagnostics.json')?.async('string')
  expect(JSON.parse(text ?? '').version).toBe(label)
  expect(JSON.parse(text ?? '').server).toBeUndefined()
})

test('members cannot request server diagnostics and cancellation collects nothing', () => {
  const calls = fakeFetch({})
  const close = vi.fn()
  render(<ProblemReport user={2} workspace={1} section="home" operator={false} close={close} />)
  expect(screen.queryByRole('checkbox')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(close).toHaveBeenCalledOnce()
  expect(calls).toEqual([])
})

test('an operator request that loses access does not create a file', async () => {
  const calls = fakeFetch({ 'GET /api/workspaces/1/diagnostics': { status: 403, body: { code: 'operator_only' } } })
  const close = vi.fn()
  render(<ProblemReport user={1} workspace={1} section="home" operator close={close} />)
  fireEvent.click(screen.getByRole('checkbox'))
  expect(calls).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Download ZIP' }))
  await screen.findByRole('alert')
  expect(close).not.toHaveBeenCalled()
  expect(calls).toHaveLength(1)
  expect(calls[0].referrerPolicy).toBe('no-referrer')
})
