import { CLI_PRODUCTS } from '../api'

export const CLI_NOTICE_NAMES = Object.values(CLI_PRODUCTS).join('|')

export type SwitchCause = 'limit' | 'offline' | 'switchedSignIn'

export type CliNotice =
  | { is: 'resumed' | 'waiting' | 'newSession' | 'tooLong' | 'notShown' }
  | { is: 'overBudget' | 'toolsDenied' | 'cannotAsk' | 'reconnecting' | 'asksHere' | 'accountRefused' | 'otherAccount' }
  | { is: 'signIn' | 'signInAndWait' | 'signedIn'; cli: string }
  | { is: 'retrying'; error: string }
  | { is: 'switched'; cause: SwitchCause; from: string; to: string; until?: string }

const FIXED = new Map<string, CliNotice>([
  ['⟲ interrupted by a restart; resuming', { is: 'resumed' }],
  ['⟲ the previous run of this turn was interrupted by a restart; resuming', { is: 'resumed' }],
  ['· waiting for another turn to finish', { is: 'waiting' }],
  ["· the CLI's session for this conversation was gone: starting a new one", { is: 'newSession' }],
  ["· this turn's output is too long to show in full: the rest is in the CLI's own session", { is: 'tooLong' }],
  ['· an event of the CLI could not be shown', { is: 'notShown' }],
  ["· it did not continue on this workspace's account: your monthly spending limit is reached", { is: 'overBudget' }],
  ['· it did not continue on this workspace’s account: your monthly spending limit is reached', { is: 'overBudget' }],
  [
    '· não continuou na conta deste espaço de trabalho: o seu limite mensal de gastos foi atingido',
    { is: 'overBudget' },
  ],
  ["· this workspace's agent policy doesn't allow external tools, which a coding agent is", { is: 'toolsDenied' }],
  ['· this workspace’s agent policy doesn’t allow external tools, which a coding agent is', { is: 'toolsDenied' }],
  [
    '· a política de agentes deste espaço de trabalho não permite ferramentas externas, e um agente de código é uma delas',
    { is: 'toolsDenied' },
  ],
  [
    "· this CLI can't ask before it acts, and this workspace's agent policy doesn't let anyone allow everything",
    { is: 'cannotAsk' },
  ],
  [
    '· Antigravity can’t ask before it acts, and this workspace’s agent policy doesn’t let anyone allow everything',
    { is: 'cannotAsk' },
  ],
  [
    '· o Antigravity não consegue perguntar antes de agir, e a política de agentes deste espaço de trabalho não deixa ninguém permitir tudo',
    { is: 'cannotAsk' },
  ],
  ['· waiting for your Windows computer to reconnect', { is: 'reconnecting' }],
  ['· esperando o seu computador Windows reconectar', { is: 'reconnecting' }],
  [
    "· this computer asks before it acts on the CLI's own tools and commands, whatever the conversation allows, until its owner turns that off here",
    { is: 'asksHere' },
  ],
  ["· the provider refused the workspace's shared account: an admin should check its key", { is: 'accountRefused' }],
  ['· continuing on another account', { is: 'otherAccount' }],
])

const SIGN_IN = new RegExp(`^⚠ (${CLI_NOTICE_NAMES}) needs you to sign in again\\.$`)
const SIGN_IN_AND_WAIT = new RegExp(
  `^⚠ (${CLI_NOTICE_NAMES}) needs you to sign in again: reconnect it \\(Settings → (?:Coding agents|CLI accounts)\\)\\. This conversation goes on by itself once you have\\.$`,
)
const SIGNED_IN = new RegExp(`^✓ (${CLI_NOTICE_NAMES}) is signed in again: continuing\\.$`)
const RETRYING = /^· retrying the request: (.+)$/
const SWITCHED = new RegExp(
  `^· ((?:${CLI_NOTICE_NAMES})(?: \\(.+\\))?) (?:((?:is at|reached) its usage limit)(?: until (\\d{4}-\\d\\d-\\d\\d) (\\d\\d:\\d\\d) UTC)?|(is offline)|needs you to sign in again): (?:this turn runs|continuing) on (.+)$`,
)

function utcMinute(day: string, time: string): string | undefined {
  const written = `${day}T${time}:00.000Z`
  const at = new Date(written)
  return !Number.isNaN(at.getTime()) && at.toISOString() === written ? written : undefined
}

export function cliNotice(line: string): CliNotice | undefined {
  const fixed = FIXED.get(line)
  if (fixed) return fixed
  const waits = SIGN_IN_AND_WAIT.exec(line)
  if (waits) return { is: 'signInAndWait', cli: waits[1] }
  const asks = SIGN_IN.exec(line)
  if (asks) return { is: 'signIn', cli: asks[1] }
  const back = SIGNED_IN.exec(line)
  if (back) return { is: 'signedIn', cli: back[1] }
  const again = RETRYING.exec(line)
  if (again) return { is: 'retrying', error: again[1] }
  const switched = SWITCHED.exec(line)
  if (!switched) return undefined
  const [, from, limit, day, time, offline, to] = switched
  const until = day && utcMinute(day, time)
  if (day && !until) return undefined
  return {
    is: 'switched',
    cause: limit ? 'limit' : offline ? 'offline' : 'switchedSignIn',
    from,
    to,
    ...(until && { until }),
  }
}

export type DenialReason = 'denied' | 'ended' | 'unanswered'

export function denialReason(reason: string): DenialReason | undefined {
  if (reason === 'the user denied it') return 'denied'
  if (reason === 'the turn has ended') return 'ended'
  return /^nobody answered in (?:\d+h)?(?:\d+m)?(?:[\d.]+s)?$/.test(reason) ? 'unanswered' : undefined
}
