import type { CliName } from '../../api'

export type Maker = 'claude' | 'openai' | 'opencode' | 'grok' | 'antigravity'
export type MarkFiles = { light: string; dark: string }

const FILES = import.meta.glob<string>('./*.svg', { eager: true, query: '?no-inline', import: 'default' })

const CLI_MAKERS = new Map<string | null | undefined, Maker>([
  ['claude', 'claude'],
  ['codex', 'openai'],
  ['opencode', 'opencode'],
  ['antigravity', 'antigravity'],
  ['grok', 'grok'],
] satisfies [CliName, Maker][])

const HOST_MAKERS = new Map<string, Maker>([
  ['api.anthropic.com', 'claude'],
  ['api.openai.com', 'openai'],
])

export function markFiles(maker: Maker, files: Record<string, string> = FILES): MarkFiles | null {
  const light = files[`./${maker}-light.svg`] ?? files[`./${maker}.svg`]
  const dark = files[`./${maker}-dark.svg`] ?? files[`./${maker}.svg`]
  return light && dark ? { light, dark } : null
}

export const makerOfCli = (cli: string | null | undefined): Maker | null => CLI_MAKERS.get(cli) ?? null

export function makerOfEndpoint(address: string): Maker | null {
  if (!URL.canParse(address)) return null
  const { protocol, host } = new URL(address)
  return (protocol === 'https:' && HOST_MAKERS.get(host)) || null
}
