// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { readLocale } from '../test/locales'
import { ServerTab } from './ServerTab'
import { SETTING_GROUPS } from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting>): ServerSetting => ({
  name: 'max_concurrent_turns',
  group: 'agents',
  value: 'off',
  source: 'default',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
  ...over,
})

const rowOf = (name: string) => {
  const row = screen.getByText(name, { selector: 'code' }).closest('li')
  if (!row) throw new Error(`no row for ${name}`)
  return row as HTMLElement
}

test('the three instance limits read as no limit when off and as a number when set', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'max_concurrent_turns', value: 'off' }),
          setting({ name: 'max_open_streams', value: '2500', source: 'screen' }),
          setting({ name: 'search_max_documents', group: 'retention', value: 'off' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Agent turns at once')
  expect(rowOf('max_concurrent_turns').textContent).toContain('No limit')
  expect(rowOf('max_open_streams').textContent).toContain('2,500')
  await screen.findByText('Documents in the search index')
  expect(rowOf('search_max_documents').textContent).toContain('No limit')
})

test('saving an instance limit sends it as it is and needs no preview', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'max_open_streams', value: 'off' })] } },
    [patch]: { body: { settings: [setting({ name: 'max_open_streams', value: '40', source: 'screen' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Open live streams at once')
  const row = rowOf('max_open_streams')
  fireEvent.click(within(row).getByRole('button', { name: /^Edit / }))
  expect(row.textContent).toContain('never stops work that is already running')
  fireEvent.change(within(row).getByLabelText('Open live streams at once'), { target: { value: '40' } })
  fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(calls.filter((c) => c.path.endsWith('/impact'))).toEqual([])
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([
    { changes: [{ name: 'max_open_streams', value: '40', expected: 'off' }] },
  ])
})

test('every instance limit and its refusals are translated in both languages', () => {
  for (const tag of ['en', 'pt-BR']) {
    const catalog = readLocale(tag)
    for (const name of ['max_concurrent_turns', 'max_open_streams', 'search_max_documents']) {
      expect(catalog.settings.server.names[name]).toBeTruthy()
      expect(catalog.settings.server.help[name]).toBeTruthy()
    }
    expect(catalog.errors.instance_turns_busy).toContain('{max}')
    expect(catalog.errors.instance_streams_full).toContain('{max}')
    expect(catalog.search.notice.corpus_full).toBeTruthy()
    expect(catalog.settings.server.value.noLimit).toBeTruthy()
    expect(catalog.settings.server.countHint).toBeTruthy()
  }
})
