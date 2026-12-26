import { spawnSync } from 'node:child_process'
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { afterEach, expect, test } from 'vitest'

const web = resolve(__dirname, '..')
const script = join(web, 'scripts/i18n-check.mjs')

const roots: string[] = []
afterEach(() => {
  for (const d of roots.splice(0)) rmSync(d, { recursive: true, force: true })
})

function copyOfLocales() {
  const root = mkdtempSync(join(tmpdir(), 'i18n-check-'))
  roots.push(root)
  cpSync(join(web, 'src/i18n/locales'), join(root, 'src/i18n/locales'), { recursive: true })
  return root
}

const at = (root: string, tag: string, name: string) => join(root, 'src/i18n/locales', tag, name)

function read(root: string, tag: string, name: string) {
  return JSON.parse(readFileSync(at(root, tag, name), 'utf8'))
}

function write(root: string, tag: string, name: string, value: unknown) {
  mkdirSync(dirname(at(root, tag, name)), { recursive: true })
  writeFileSync(at(root, tag, name), typeof value === 'string' ? value : JSON.stringify(value, null, 2))
}

function run(root?: string, ...more: string[]) {
  const r = spawnSync(process.execPath, [script, ...(root ? ['--root', root] : []), ...more], { encoding: 'utf8' })
  return { code: r.status, err: r.stderr, out: r.stdout }
}

test('the locale files as they are pass', () => {
  expect(run().code).toBe(0)
})

test('the desktop panel has its own messages, checked with --panel', () => {
  const root = copyOfLocales()
  cpSync(join(web, 'src/desktopPanel'), join(root, 'src/desktopPanel'), { recursive: true })
  expect(run(root, '--panel').code).toBe(0)
  const file = join(root, 'src/desktopPanel/locales/en/panel.json')
  const messages = JSON.parse(readFileSync(file, 'utf8'))
  delete messages.panel.quit.quit
  writeFileSync(file, JSON.stringify(messages, null, 2))
  const checked = run(root, '--panel')
  expect(checked.code).toBe(1)
  expect(checked.err).toContain("t('panel.quit.quit') is not a key")
})

test('a feature message moved into common.json fails, in English and in Portuguese', () => {
  for (const tag of ['en', 'pt-BR']) {
    const root = copyOfLocales()
    const feature = read(root, tag, 'settings/cliAccounts.json')
    const moved = feature.settings.cliAccounts.title
    delete feature.settings.cliAccounts.title
    write(root, tag, 'settings/cliAccounts.json', feature)
    const common = read(root, tag, 'settings/common.json')
    common.settings.cliAccounts = { title: moved }
    write(root, tag, 'settings/common.json', common)
    const r = run(root)
    expect(r.code).toBe(1)
    expect(r.err).toContain(`${tag}/settings/common.json: settings.cliAccounts is a group`)
  }
})

test('common.json may hold messages directly under its group', () => {
  const root = copyOfLocales()
  const common = read(root, 'pt-BR', 'settings/common.json')
  expect(Object.values(common.settings).every((v) => typeof v === 'string')).toBe(true)
  expect(run(root).code).toBe(0)
})

test('a group in the top-level common.json is the whole of its group and passes', () => {
  const root = copyOfLocales()
  const common = read(root, 'en', 'common.json')
  expect(Object.keys(common)).toEqual(['common'])
  expect(run(root).code).toBe(0)
})

test('a message in one file and a group in another fails', () => {
  const root = copyOfLocales()
  expect(read(root, 'pt-BR', 'settings/common.json').settings.title).toBeTypeOf('string')
  write(root, 'pt-BR', 'settings/title.json', { settings: { title: {} } })
  const r = run(root)
  expect(r.code).toBe(1)
  const dir = 'src/i18n/locales/pt-BR/settings'
  expect(r.err).toContain(
    `${dir}/title.json: settings.title is a message in ${dir}/common.json and a group in ${dir}/title.json`,
  )
  expect(r.err).toContain('the app would refuse to load these files: i18n: settings.title is a message in one file')
})

test('a group in one file and a message in another fails whichever comes first', () => {
  const root = copyOfLocales()
  write(root, 'pt-BR', 'settings/aaa.json', { settings: { aaa: {} } })
  write(root, 'pt-BR', 'settings/common.json', {
    settings: { ...read(root, 'pt-BR', 'settings/common.json').settings, aaa: 'x' },
  })
  const r = run(root)
  expect(r.code).toBe(1)
  const dir = 'src/i18n/locales/pt-BR/settings'
  expect(r.err).toContain(
    `${dir}/common.json: settings.aaa is a message in ${dir}/common.json and a group in ${dir}/aaa.json`,
  )
  expect(r.err).toContain('the app would refuse to load these files: i18n: settings.aaa is in two files')
})

test('a property repeated inside one file fails, with its path', () => {
  const root = copyOfLocales()
  write(
    root,
    'en',
    'boards.json',
    readFileSync(at(root, 'en', 'boards.json'), 'utf8').replace(
      /^\{\s*"boards":\s*\{/,
      '{ "boards": { "personalHelp": "once", "personalHelp": "twice",',
    ),
  )
  const r = run(root)
  expect(r.code).toBe(1)
  expect(r.err).toContain('en/boards.json: boards.personalHelp is written twice')
})

test('the same name in two different objects of one file is not a repeat', () => {
  const root = copyOfLocales()
  write(root, 'en', 'boards.json', '{"boards":{"a":{"x":"1"},"b":{"x":"2"},"c":["x"]}}')
  expect(run(root).err).not.toContain('is written twice')
})
