import { CLI_PRODUCTS } from '../api'
import { has, type Key, type T } from '../i18n'
import type { IconName } from '../ui/Icon'
import { CLI_TOOL, HELP_TOOL, type ToolUse } from './transcript'

export type StepState = 'running' | 'waiting' | 'done' | 'failed' | 'refused'

const REFUSED = [
  /\bthe owner did not approve this \w+ tool call\b/,
  /\bthis workspace's agent policy doesn't allow\b/,
  /\bthe owner's approval is required for \w+ tools here, which this way of calling them can't ask for\b/,
]

export function stepState(tool: ToolUse, showToolInput: boolean, waiting = false): StepState {
  if (tool.running) return waiting ? 'waiting' : 'running'
  if (!tool.failed) return 'done'
  return showToolInput && REFUSED.some((said) => said.test(tool.reason ?? '')) ? 'refused' : 'failed'
}

const ICONS: readonly [RegExp, IconName][] = [
  [/^cli_turn$/, 'terminal'],
  [/^browser_/, 'browser'],
  [/^(write|restore)_doc$|^write_computer_file$/, 'edit'],
  [/^delete_/, 'trash'],
  [/^move_doc$/, 'move'],
  [/^doc_history$|routine|^remind_me$|calendar/, 'clock'],
  [/^search_/, 'search'],
  [/mail/, 'mail'],
  [/_(cards?|boards?)$|^set_blocked$/, 'boards'],
  [/^list_(docs|spaces|file_sources|computer_folders)$/, 'folder'],
  [/_docs?$|_files?$|skills?$|^app_guide$/, 'file'],
  [/settings$/, 'settings'],
  [/^(open_in_app|run_app_command|list_app_screens)$/, 'browser'],
  [/app|record|integrations/, 'apps'],
  [/jobs?$/, 'terminal'],
  [/conversations?$|_question$/, 'conversations'],
  [/^request_secret$/, 'lock'],
  [/^propose_memory$/, 'sticky'],
  [/^list_members$/, 'at'],
]

export const stepIcon = (name: string): IconName => ICONS.find(([names]) => names.test(name))?.[1] ?? 'agent'

export type StepText = { action: string; target?: string; file?: boolean }

function webAddress(value: string): string | undefined {
  try {
    const { host, pathname } = new URL(value)
    return host ? host + (pathname === '/' ? '' : pathname) : undefined
  } catch {
    return undefined
  }
}

const oneLine = (value: unknown) => (typeof value === 'string' ? value.replace(/\s+/g, ' ').trim() : '')

function targetOf(tool: ToolUse): Omit<StepText, 'action'> {
  const { input } = tool
  if (!input || typeof input !== 'object' || Array.isArray(input)) return {}
  const args = input as Record<string, unknown>
  if (tool.name.startsWith('search_')) return oneLine(args.query) ? { target: oneLine(args.query) } : {}
  const path = oneLine(args.path) || oneLine(args.from)
  if (path) return { target: path, file: true }
  const named = oneLine(args.title) || oneLine(args.name) || webAddress(oneLine(args.url))
  return named ? { target: named } : {}
}

export function stepText(t: T, tool: ToolUse, showToolInput: boolean, waiting = false): StepText {
  if (tool.name === HELP_TOOL) return { action: t('conversations.tool.help') }
  if (tool.name === CLI_TOOL) {
    if (!tool.cli)
      return { action: t(tool.running ? 'conversations.tool.someCliWorking' : 'conversations.tool.someCliWorked') }
    const cli = CLI_PRODUCTS[tool.cli]
    if (waiting && tool.running) return { action: cli }
    return { action: t(tool.running ? 'conversations.tool.cliWorking' : 'conversations.tool.cliWorked', { cli }) }
  }
  const key = `conversations.tool.labels.${tool.name}`
  if (!has(key)) return { action: t('conversations.tool.unknown') }
  return { action: t(key as Key), ...(showToolInput ? targetOf(tool) : {}) }
}

export function stepSentence(t: T, tool: ToolUse, showToolInput: boolean): string {
  const { action, target } = stepText(t, tool, showToolInput)
  if (!target) return action
  return tool.name === 'search_docs'
    ? t('conversations.tool.searchQuery', { query: target })
    : t('conversations.tool.filePath', { action, path: target })
}
