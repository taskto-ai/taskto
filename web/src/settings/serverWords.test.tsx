// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting } from '../api'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { ServerTab } from './ServerTab'
import { binarySize, CHOICES, egressWords, SETTING_GROUPS, SIZE_UNIT_NAMES, WORDED } from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'smtp_host',
  group: 'email',
  value: '',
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
  const row = screen.getByText(name, { selector: 'code.server-setting-key' }).closest('li')
  if (!row) throw new Error(`no row for ${name}`)
  return row as HTMLElement
}
const shown = (name: string) => rowOf(name).querySelector('.server-setting-value')?.textContent
const savedAs = (name: string) => {
  const terms = [...rowOf(name).querySelectorAll('dt')].filter((dt) => dt.textContent === 'Saved as')
  return terms.map((dt) => dt.nextElementSibling?.querySelector('code')?.textContent)
}

const locale = (tag: string) => JSON.parse(readFileSync(resolve(__dirname, `../i18n/locales/${tag}.json`), 'utf8'))

const renderSettings = async (settings: ServerSetting[], waitFor: string) => {
  fakeFetch({ [get]: { body: { settings } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText(waitFor)
}

test('a size is in one binary unit, and the raw text is in Details only', async () => {
  await renderSettings(
    [
      setting({ name: 'kb_max_file_size', group: 'limits', value: '2GiB' }),
      setting({ name: 'kb_large_file_size', group: 'limits', value: '50MiB' }),
      setting({ name: 'kb_max_repo_size', group: 'limits', value: '1073741824' }),
      setting({ name: 'kb_max_unversioned_size', group: 'limits', value: '20GiB' }),
      setting({ name: 'search_vector_cache', group: 'limits', value: '1536KiB' }),
      setting({ name: 'storage_quota_user', group: 'limits', value: '1500' }),
    ],
    'Largest Library file',
  )
  expect(shown('kb_max_file_size')).toBe('2 GiB')
  expect(shown('kb_large_file_size')).toBe('50 MiB')
  expect(shown('kb_max_repo_size')).toBe('1 GiB')
  expect(shown('kb_max_unversioned_size')).toBe('20 GiB')
  expect(shown('search_vector_cache')).toBe('1.5 MiB')
  expect(shown('storage_quota_user')).toBe('1.46 KiB')
  expect(savedAs('kb_max_file_size')).toEqual(['2GiB'])
  expect(savedAs('kb_max_repo_size')).toEqual(['1073741824'])
  expect(document.body.textContent).not.toMatch(/\d ?[kMG]B\b/)
})

test('a size that is not a number is shown as it is and has no second copy in Details', async () => {
  await renderSettings([setting({ name: 'kb_max_file_size', group: 'limits', value: 'a lot' })], 'Largest Library file')
  expect(shown('kb_max_file_size')).toBe('a lot')
  expect(savedAs('kb_max_file_size')).toEqual([])
})

test('sizes are written in the reader language', async () => {
  await setPreferences({ user: 'pt-BR' })
  await renderSettings(
    [setting({ name: 'search_vector_cache', group: 'limits', value: '1536KiB' })],
    'Cache de vetores da busca',
  )
  expect(shown('search_vector_cache')).toBe('1,5 MiB')
})

test('the editor hint reads a typed size in the same unit as the row', async () => {
  await renderSettings([setting({ name: 'kb_max_file_size', group: 'limits', value: '2GiB' })], 'Largest Library file')
  const row = rowOf('kb_max_file_size')
  fireEvent.click(within(row).getByRole('button', { name: /^Edit / }))
  const input = within(row).getByLabelText('Largest Library file')
  fireEvent.change(input, { target: { value: '1536MiB' } })
  expect(row.textContent).toContain('1.5 GiB')
  fireEvent.change(input, { target: { value: '50MiB' } })
  expect(row.textContent).toContain('50 MiB')
  expect(row.textContent).not.toMatch(/\d ?MB\b/)
})

test('binarySize picks the largest unit that keeps the number under 1024', () => {
  expect(binarySize(0)).toEqual({ amount: 0, unit: 'B' })
  expect(binarySize(1023)).toEqual({ amount: 1023, unit: 'B' })
  expect(binarySize(1024)).toEqual({ amount: 1, unit: 'KiB' })
  expect(binarySize(50 * 1024 ** 2)).toEqual({ amount: 50, unit: 'MiB' })
  expect(binarySize(1024 ** 3 - 1).unit).toBe('GiB')
  expect(binarySize(1024 ** 4 * 4096)).toEqual({ amount: 4096, unit: 'TiB' })
})

test('every network value is said in words and keeps its raw value in Details', async () => {
  await renderSettings(
    [
      setting({ name: 'provider_egress_workspace', group: 'network', value: 'any' }),
      setting({ name: 'provider_egress_personal', group: 'network', value: 'public' }),
      setting({ name: 'integration_egress', group: 'network', value: 'public,10.0.0.0/8,mail.example.com' }),
      setting({ name: 'smtp_egress', group: 'network', value: '10.0.0.5,mail.example.com' }),
      setting({ name: 'app_gallery_egress', group: 'network', value: 'public' }),
      setting({ name: 'trusted_proxies', group: 'network', value: '' }),
    ],
    'Trusted proxies',
  )
  expect(shown('provider_egress_workspace')).toBe('Anywhere, including your private network')
  expect(shown('provider_egress_personal')).toBe('Public internet only')
  expect(shown('integration_egress')).toBe('Public internet and: 10.0.0.0/8 and mail.example.com')
  expect(shown('smtp_egress')).toBe('Only these hosts and addresses: 10.0.0.5 and mail.example.com')
  expect(shown('trusted_proxies')).toBe('None (the server trusts no proxy)')
  expect(shown('app_gallery_egress')).toBe('Public internet only')
  expect(savedAs('app_gallery_egress')).toEqual(['public'])
  expect(savedAs('provider_egress_workspace')).toEqual(['any'])
  expect(savedAs('integration_egress')).toEqual(['public,10.0.0.0/8,mail.example.com'])
  expect(savedAs('trusted_proxies')).toEqual([])
})

test('a trusted proxy list with no entries says none, and keeps its raw text in Details', async () => {
  await renderSettings([setting({ name: 'trusted_proxies', group: 'network', value: ',' })], 'Trusted proxies')
  expect(shown('trusted_proxies')).toBe('None (the server trusts no proxy)')
  expect(savedAs('trusted_proxies')).toEqual([','])
})

test('a trusted proxy list with an entry is shown as it is', async () => {
  await renderSettings([setting({ name: 'trusted_proxies', group: 'network', value: ',10.0.0.1' })], 'Trusted proxies')
  expect(shown('trusted_proxies')).toBe(',10.0.0.1')
})

test('a local model said in words keeps its raw value in Details', async () => {
  await renderSettings(
    [setting({ name: 'dictation_local', group: 'host', source: 'screen', value: 'off' })],
    'Local dictation model',
  )
  expect(savedAs('dictation_local')).toEqual(['off'])
})

test('a network value that mixes any with other entries is shown as it is, and a lone unknown entry as a host', async () => {
  await renderSettings(
    [
      setting({ name: 'provider_egress_workspace', group: 'network', value: 'any,public' }),
      setting({ name: 'integration_egress', group: 'network', value: 'a-policy-of-a-later-release' }),
    ],
    'Where integrations may connect',
  )
  expect(shown('provider_egress_workspace')).toBe('any,public')
  expect(shown('integration_egress')).toBe('Only these hosts and addresses: a-policy-of-a-later-release')
})

test('egressWords reads the server policy text', () => {
  expect(egressWords('any')).toEqual({ kind: 'any' })
  expect(egressWords('ANY')).toEqual({ kind: 'any' })
  expect(egressWords('public')).toEqual({ kind: 'public' })
  expect(egressWords('public, 10.0.0.0/8')).toEqual({ kind: 'publicAnd', others: ['10.0.0.0/8'] })
  expect(egressWords('10.0.0.1')).toEqual({ kind: 'only', entries: ['10.0.0.1'] })
  expect(egressWords('any,public')).toBeNull()
  expect(egressWords('')).toBeNull()
})

test('the CLI workers mode is said in words', async () => {
  await renderSettings(
    [setting({ name: 'cli_workers', group: 'host', value: 'container', editable: false })],
    'CLI workers',
  )
  expect(shown('cli_workers')).toBe('In a worker container of its own')
  expect(savedAs('cli_workers')).toEqual(['container'])
})

test('every value of every closed list has a label in English and Portuguese', () => {
  const en = locale('en').settings.server
  const pt = locale('pt-BR').settings.server
  const missing: string[] = []
  const need = (path: string) => {
    for (const [tag, root] of [
      ['en', en],
      ['pt-BR', pt],
    ] as const) {
      const text = path.split('.').reduce<unknown>((o, k) => (o as Record<string, unknown> | undefined)?.[k], root)
      if (typeof text !== 'string' || text === '') missing.push(`${tag}: ${path}`)
    }
  }
  for (const values of Object.values(CHOICES)) for (const v of values) need(`choice.${v}`)
  for (const [name, values] of Object.entries(WORDED)) for (const v of values) need(`worded.${name}.${v}`)
  for (const unit of SIZE_UNIT_NAMES) need(`size.${unit}`)
  for (const word of ['unlimited', 'detected', 'off', 'none', 'noProxies', 'notSet']) need(`words.${word}`)
  for (const word of ['any', 'public', 'publicAnd', 'only']) need(`egress.${word}`)
  expect(missing).toEqual([])
})

test('the CLI workers words are exactly the modes of the web app list in both languages', () => {
  const modes = [...(WORDED.cli_workers ?? [])].sort()
  for (const tag of ['en', 'pt-BR']) {
    const words = Object.keys(locale(tag).settings.server.worded.cli_workers).sort()
    expect(words).toEqual(modes)
  }
})
