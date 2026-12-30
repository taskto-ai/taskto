import type { RoutineFix } from '../api'
import { codeText } from '../api'
import type { Key, T } from '../i18n'

const fenceFor = (text: string): string => {
  const longest = Math.max(0, ...(text.match(/`+/g) ?? []).map((run) => run.length))
  return '`'.repeat(Math.max(3, longest + 1))
}

export function fixMessage(t: T, fix: RoutineFix): string {
  const parts = [
    t('routines.fix.intro'),
    t('routines.fix.routine', { title: fix.title }),
    t('routines.fix.prompt', { prompt: fix.prompt }),
  ]
  if (fix.precheck) parts.push(t('routines.fix.command', { command: fix.precheck }))
  if (fix.paused) {
    const reason = t(`routines.fix.pausedBy.${fix.paused_reason || (fix.ended ? 'ended' : 'owner')}` as Key)
    parts.push(t('routines.fix.paused', { reason }))
  }
  if (fix.last_run) {
    const code = fix.last_run.error_code
    const state = t(`routines.runs.state.${fix.last_run.state}` as Key)
    const detail = code ? `${codeText(code, undefined, '')} (${code})` : ''
    parts.push(t('routines.fix.lastRun', { state, detail }).trim())
  }
  const check = fix.last_check
  if (check) {
    const state = t(`routines.check.state.${check.state}` as Key)
    parts.push(
      t('routines.fix.lastCheck', {
        state,
        exit: check.exit === null ? '' : t('routines.check.exit', { code: check.exit }),
      }).trim(),
    )
    if (check.log) {
      const fence = fenceFor(check.log)
      parts.push(`${t('routines.fix.log')}\n${fence}\n${check.log}\n${fence}`)
    }
  }
  return parts.join('\n\n')
}
