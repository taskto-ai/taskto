import { CLI_PRODUCTS, codeText, isCliName } from '../api'
import { has, type Key, type T } from '../i18n'
import type { ToolUse } from './transcript'

const MARK = /\[(routine_coding_unavailable|routine_chat_model):(?:([a-z]+):)?([a-z_]+)\]\s*$/

export function refusedRoutine(t: T, tool: Pick<ToolUse, 'name' | 'reason'>): string | null {
  const [, code, cli, why] = (tool.name === 'propose_routine' && tool.reason?.match(MARK)) || []
  if (!code) return null
  const key = `errors.${code}_reason.${why}`
  const reason = t((has(key) ? key : `errors.${code}_reason.other`) as Key)
  return codeText(code, { reason, cli: isCliName(cli) ? CLI_PRODUCTS[cli] : t('routines.coding.agent') }, '')
}
