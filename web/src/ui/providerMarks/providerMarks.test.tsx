// @vitest-environment jsdom

import { createHash } from 'node:crypto'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, render } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { CLI_PRODUCTS } from '../../api'
import { Icon } from '../Icon'
import { AgentMark, AgentName, ProviderMark } from './ProviderMark'
import { makerOfCli, makerOfEndpoint, markFiles } from './providers'

afterEach(cleanup)

const REVIEWED: Record<string, string> = {
  'claude.svg': 'b150888bc7257af83e3b85d3c2be4294f88986026f8168f6c12fc1fde6697350',
  'grok.svg': '1cba91592be1921bde6c1fd5984e789a6077def2bd23ed5d7b595d15e70f2137',
  'antigravity.svg': '5702c3b196363948b950b853f98d773c6cb37d34bef6dff8e54dd742a5101c1f',
  'openai-dark.svg': '01d158767c4eec0e47bd617e67759c33da0accd1438be1a8d29dfdb99ce87285',
  'openai-light.svg': '75c1e9fffa5e8c437bec1d67197a73992bca45d166c6ff23215185dea8fae92a',
  'opencode-dark.svg': '502ff18efbef0432d8a702481669767c0738d744d18c45d6c3bd3b776d2d6a8e',
  'opencode-light.svg': '8fb1cffb7171c85d4c12a8219250f31a397e316b53e94ca14c171452eb3efed7',
}

test('the files are the reviewed ones, byte for byte, and only draw shapes', () => {
  const files = readdirSync(import.meta.dirname).filter((name) => name.endsWith('.svg'))
  expect(files.sort()).toEqual(Object.keys(REVIEWED).sort())
  for (const name of files) {
    const svg = readFileSync(join(import.meta.dirname, name))
    expect(createHash('sha256').update(svg).digest('hex'), name).toBe(REVIEWED[name])
    const text = svg.toString('utf8').replace('xmlns="http://www.w3.org/2000/svg"', '')
    expect(text, name).not.toMatch(/<(script|foreignObject|image|use|style|a)\b|\bon\w+=|href|https?:/i)
  }
})

test('a coding agent gets its maker’s logo, and one without a logo gets none', () => {
  const makers = Object.fromEntries(Object.keys(CLI_PRODUCTS).map((cli) => [cli, makerOfCli(cli)]))
  expect(makers).toEqual({
    claude: 'claude',
    codex: 'openai',
    opencode: 'opencode',
    grok: 'grok',
    antigravity: 'antigravity',
  })
  for (const name of ['', null, undefined, 'Claude', 'openai', 'gpt-5', 'constructor'])
    expect(makerOfCli(name)).toBeNull()
})

test('a model service gets a logo only at its maker’s own address', () => {
  expect(makerOfEndpoint('https://api.openai.com/v1')).toBe('openai')
  expect(makerOfEndpoint('https://api.anthropic.com/v1')).toBe('claude')
  for (const address of [
    'http://api.openai.com/v1',
    'https://api.openai.com:8443/v1',
    'https://api.openai.com.example/v1',
    'https://openai.example/api.openai.com/v1',
    'https://gateway.example/v1/claude-opus',
    'https://my-openai.example/v1',
    'http://127.0.0.1:11434/v1',
    'not an address',
    '',
  ])
    expect(makerOfEndpoint(address), address).toBeNull()
})

test('a logo is decoration, in its light and dark versions where its owner has both', () => {
  const { container } = render(<AgentMark cli="codex" />)
  const mark = container.querySelector('.ui-provider-mark')
  expect(mark?.getAttribute('aria-hidden')).toBe('true')
  const images = [...container.querySelectorAll('img')]
  expect(images.map((img) => [img.alt, img.dataset.scheme])).toEqual([
    ['', 'light'],
    ['', 'dark'],
  ])
  expect(images.map((img) => /openai-(light|dark)\.svg/.exec(img.src)?.[1])).toEqual(['light', 'dark'])
  cleanup()
  expect(render(<AgentMark cli="claude" />).container.querySelectorAll('img')).toHaveLength(1)
})

test('without a logo the icon of today stays', () => {
  const terminal = render(<Icon name="terminal" />).container.innerHTML
  expect(render(<AgentMark cli="" />).container.innerHTML).toBe(terminal)
  expect(render(<AgentMark cli="something-new" />).container.innerHTML).toBe(terminal)
  const { container } = render(<ProviderMark maker={null} fallback={<Icon name="server" />} />)
  expect(container.querySelector('img')).toBeNull()
  expect(container.querySelector('svg')).toBeTruthy()
})

test('deleting a logo’s file is enough to go back to the icon', () => {
  expect(markFiles('claude', {})).toBeNull()
  expect(markFiles('openai', { './openai-light.svg': 'a' })).toBeNull()
  expect(markFiles('openai', { './openai-light.svg': 'a', './openai-dark.svg': 'b' })).toEqual({
    light: 'a',
    dark: 'b',
  })
  expect(markFiles('claude', { './claude.svg': 'c' })).toEqual({ light: 'c', dark: 'c' })
})

test('the name beside a logo is what is read', () => {
  const { container } = render(<AgentName cli="opencode">OpenCode</AgentName>)
  expect(container.textContent).toBe('OpenCode')
  expect(container.querySelector('.ui-provider-mark[aria-hidden="true"]')).toBeTruthy()
})

test('a name with a logo stands on the baseline of its line, whatever the logo’s size', () => {
  const css = readFileSync(join(import.meta.dirname, 'ProviderMark.css'), 'utf8')
  expect(css).toMatch(/\.ui-agent-name \{[^}]*align-items: baseline;/)
  expect(css).toMatch(/\.ui-agent-name > :is\(\.ui-icon, \.ui-provider-mark\) \{[^}]*align-self: center;/)
})

test('each coding agent has a colour of its own, never the green of what is selected', () => {
  const css = readFileSync(join(import.meta.dirname, 'ProviderMark.css'), 'utf8')
  const colours = new Map(
    [...css.matchAll(/\[data-provider="(\w+)"\] \{\s*--provider-color: var\(--color-([\w-]+)\);\s*\}/g)].map((m) => [
      m[1],
      m[2],
    ]),
  )
  expect([...colours.keys()].sort()).toEqual(Object.keys(CLI_PRODUCTS).sort())
  expect(new Set(colours.values()).size).toBe(colours.size)
  for (const role of colours.values()) expect(role).not.toMatch(/green|teal|accent|success/)
})
