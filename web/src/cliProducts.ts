export const CLI_PRODUCTS = {
  claude: 'Claude Code',
  codex: 'Codex',
  grok: 'Grok Build',
  opencode: 'OpenCode',
  antigravity: 'Antigravity',
} as const

export type CliName = keyof typeof CLI_PRODUCTS

export const isCliName = (v: unknown): v is CliName => typeof v === 'string' && Object.hasOwn(CLI_PRODUCTS, v)
