// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { CLI_PRODUCTS } from '../api'
import { fakeFetch } from '../test/fakes'
import { ModelPicker, type ModelProvider } from './ModelPicker'

const agents: ModelProvider[] = Object.entries(CLI_PRODUCTS).map(([cli, name]) => ({
  provider: `cli-${cli}`,
  name,
  scope: 'cli',
  models: [
    { id: 'default', name: 'default' },
    { id: `${cli}-big`, name: `${cli}-big` },
  ],
}))
const gateway: ModelProvider = {
  provider: 'ws1-openai',
  name: 'OpenAI gateway',
  scope: 'workspace',
  models: [{ id: 'gpt-5', name: 'GPT-5' }],
}

beforeEach(() => {
  fakeFetch({ 'GET /api/me/cli-switching': { body: { available: [], queue: [] } } })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const CODING = 'Coding agents work with files and commands using an account. Permissions depend on your settings.'
const SERVICE = 'AI services respond using taskto.ai’s tools.'
const laptop: ModelProvider = {
  provider: 'u1-_computer3',
  name: 'Laptop',
  scope: 'computer',
  program: 'lmstudio',
  models: [{ id: 'qwen', name: 'Qwen' }],
}
const describedBy = (row: HTMLElement) =>
  document.getElementById(row.getAttribute('aria-describedby') ?? '')?.textContent

function open(providers = [...agents, gateway]) {
  render(
    <ModelPicker
      workspace={1}
      providers={providers}
      current={{ provider: 'cli-codex', model_id: 'default' }}
      disabled={false}
      onPick={() => {}}
    />,
  )
  fireEvent.click(screen.getByRole('button', { name: /^Model:/ }))
  return screen.getByRole('menu')
}
const sections = (menu: HTMLElement) => within(menu).getAllByRole('group')

test('every provider is a section named by its heading, with its logo or today’s icon beside the name', () => {
  const menu = open()
  const seen = sections(menu).map((section) => {
    const head = section.querySelector('.ui-menu-section-head') as HTMLElement
    return [
      head.textContent,
      section.dataset.provider,
      head.querySelector<HTMLElement>('.ui-provider-mark')?.dataset.maker ??
        (head.querySelector('svg') ? 'icon' : 'none'),
    ]
  })
  expect(seen).toEqual([
    ['Claude Code', 'claude', 'claude'],
    ['Codex', 'codex', 'openai'],
    ['Grok Build', 'grok', 'grok'],
    ['OpenCode', 'opencode', 'opencode'],
    ['Antigravity', 'antigravity', 'antigravity'],
    ['OpenAI gateway', undefined, 'icon'],
  ])
  for (const [name] of seen) expect(within(menu).getByRole('group', { name: name as string })).toBeTruthy()
})

test('a row is described by the sentence its kind shares, and the selected one is still checked', () => {
  const codex = within(open()).getByRole('group', { name: 'Codex' })
  const row = within(codex).getAllByRole('menuitemradio')[0]
  expect(row.getAttribute('aria-checked')).toBe('true')
  expect(describedBy(row)).toBe(CODING)
})

test('a search leaves only the sections with a match, as neighbours', () => {
  const menu = open()
  fireEvent.change(within(menu).getByLabelText('Search models'), { target: { value: 'grok-big' } })
  expect(sections(menu).map((s) => s.dataset.provider)).toEqual(['grok'])
})

test('what every coding agent does is said once, before the first one, and describes each of their models', () => {
  const menu = open([...agents, gateway, laptop])
  const coding = within(menu).getAllByText(CODING)
  expect(coding).toHaveLength(1)
  expect(coding[0].nextElementSibling).toBe(within(menu).getByRole('group', { name: 'Claude Code' }))
  expect(within(menu).getByText(SERVICE).nextElementSibling).toBe(
    within(menu).getByRole('group', { name: 'OpenAI gateway' }),
  )
  for (const section of sections(menu)) {
    const said = section.dataset.provider ? CODING : section.textContent?.includes('GPT-5') ? SERVICE : 'Runs on Laptop'
    for (const row of within(section).getAllByRole('menuitemradio')) expect(describedBy(row)).toContain(said)
  }
})

test('the sentence is not there without a coding agent, in the list or among a search’s matches', () => {
  const menu = open()
  fireEvent.change(within(menu).getByLabelText('Search models'), { target: { value: 'gpt-5' } })
  expect(within(menu).queryByText(CODING)).toBeNull()
  expect(within(menu).getByText(SERVICE)).toBeTruthy()
  cleanup()
  expect(within(open([gateway, laptop])).queryByText(CODING)).toBeNull()
})

test('services on both sides of the coding agents come together, so each sentence covers only its own', () => {
  const other = { ...gateway, provider: 'operator', name: 'Operator' }
  const names = sections(open([other, ...agents.slice(0, 2), gateway])).map(
    (s) => s.querySelector('.ui-menu-section-head')?.textContent,
  )
  expect(names).toEqual(['Operator', 'OpenAI gateway', 'Claude Code', 'Codex'])
})

test('a divider stands only between two sections, and a provider without a colour is neutral', () => {
  const css = readFileSync(join(import.meta.dirname, '../ui/Menu.css'), 'utf8')
  const rule = (selector: string) => css.slice(css.indexOf(`  ${selector} {`)).split('}')[0]
  expect(rule('.ui-menu-section')).not.toContain('border')
  expect(rule('.ui-menu-section ~ :is(.ui-menu-section, .ui-menu-section-intro)')).toContain(
    'border-block-start: var(--line-thin)',
  )
  expect(rule('.ui-menu-section::before')).toContain('var(--provider-color, var(--color-border-strong))')
  expect(rule('.ui-menu-section-name')).toContain('var(--provider-color, var(--color-text))')
  expect(rule('.ui-menu-section-name')).toContain('var(--type-ui-strong)')
})
