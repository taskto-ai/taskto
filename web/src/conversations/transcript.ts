import { type CliName, isCliName } from '../api'
import { t } from '../i18n'
import { type FileRef, parseRefs, typedText } from './attachmentFiles'
import { type Changed, changeOf, checkChanged, isId } from './changes'
import { checkFiles, type FilesSummary } from './cliFiles'
import { type ReplyFailure, replyFailure } from './replyFailure'

export type LastCall = {
  input_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
}

export type TurnMetrics = {
  first_entry: number
  last_entry: number
  started_at?: string
  ended_at?: string
  duration_ms?: number
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  last_call?: LastCall
}

export type ConversationView = {
  entries?: { id: number; kind: string; data?: unknown; model?: unknown[] }[]
  before?: number
  docs?: Record<string, unknown>
  turns?: unknown
}

export type AppRef = { space: number; app: number; createdAt?: string }

export type ToolUse = {
  id: string
  key: string
  name: string
  input?: unknown
  app?: AppRef
  routine?: { id: number }
  memory?: { id: number }
  cli?: CliName
  changed?: Changed
  changes?: Changed[]
  files?: FilesSummary[]
  output?: string
  running?: boolean
  failed?: boolean
  reason?: string
  help?: { reason: string; message: string }
}

export const LIVE_KEY = 'live'

export const NOTE_KIND = 'taskto.note'

export const HELP_TOOL = 'browser_help'

export const CLI_TOOL = 'cli_turn'

export const PRIVATE_STEP = 'private_step'

const PENDING_STEP = 'pending_step'

export const APP_TOOLS = new Set(['create_app', 'update_app'])

export const MEMORY_TOOL = 'propose_memory'

export const ROUTINE_TOOLS = new Set(['propose_routine', 'update_routine'])

export type ChatMessage = {
  key: string
  role: 'user' | 'assistant' | 'note'
  text: string
  tools: ToolUse[]
  author?: number
  suggested?: { by: number; id?: number }
  plain?: boolean
  copied?: boolean
  error?: string
  detail?: string
  failed?: boolean
  stopped?: boolean
  failure?: ReplyFailure
  tries?: number
  earlier?: string[]
  pending?: boolean
  at?: string
  attached?: { conversation: number; title: string }[]
  files?: FileRef[]
}

export type Transcript = {
  messages: ChatMessage[]
  turns: TurnMetrics[]
  lastEntry?: number
  running: boolean
  truncated: boolean
}

type Part = { type?: string; text?: string; id?: string; name?: string; arguments?: unknown }

function textOf(content: unknown): string {
  if (typeof content === 'string') return content
  if (!Array.isArray(content)) return ''
  return (content as Part[])
    .filter((p) => p?.type === 'text' && typeof p.text === 'string')
    .map((p) => p.text)
    .join('')
}

function callsOf(content: unknown, key: string): { part: Part; at: string }[] {
  if (!Array.isArray(content)) return []
  return (content as Part[])
    .map((part, j) => ({ part, at: `${key}.${j}` }))
    .filter(({ part }) => part?.type === 'toolCall' && typeof part.name === 'string' && part.name !== PENDING_STEP)
}

type CliKept = {
  transcript?: string
  help?: ToolUse['help']
  apps?: AppRef[]
  changes?: Changed[]
  files?: FilesSummary[]
  private?: boolean
}

type Kept = {
  saved: Map<string, AppRef>
  routines: Map<string, number>
  notes: Map<string, number>
  done: Map<string, CliKept>
  changed: Map<string, Changed>
  errors: Map<string, string>
}

function toolsOf(content: unknown, key: string, { saved, routines, notes, done, changed, errors }: Kept): ToolUse[] {
  return callsOf(content, key).flatMap(({ part, at }) => {
    const use: ToolUse = { id: String(part.id ?? part.name), key: at, name: part.name as string }
    if (use.name === PRIVATE_STEP) return [use]
    if (part.arguments !== undefined) use.input = part.arguments
    const app = APP_TOOLS.has(use.name) ? saved.get(at) : undefined
    if (app) use.app = app
    const routine = ROUTINE_TOOLS.has(use.name) ? routines.get(at) : undefined
    if (routine !== undefined) use.routine = { id: routine }
    const note = use.name === MEMORY_TOOL ? notes.get(at) : undefined
    if (note !== undefined) use.memory = { id: note }
    const change = changed.get(at)
    if (change) use.changed = change
    const cli = use.name === CLI_TOOL ? (part.arguments as { cli?: unknown } | undefined)?.cli : undefined
    if (isCliName(cli)) use.cli = cli
    if (use.name === HELP_TOOL) {
      const args = part.arguments as { reason?: unknown; message?: unknown } | undefined
      if (typeof args?.message === 'string' && args.message.trim()) {
        use.help = { reason: typeof args.reason === 'string' ? args.reason : 'other', message: args.message.trim() }
      }
    }
    const reason = errors.get(at)
    if (reason !== undefined) {
      use.failed = true
      if (reason) use.reason = reason
    }
    const kept = use.name === CLI_TOOL ? done.get(at) : undefined
    if (kept?.transcript) use.output = kept.transcript
    if (kept?.help) use.help = kept.help
    const apps = kept?.apps
    if (apps?.length) use.app = apps[apps.length - 1]
    if (kept?.changes?.length) use.changes = kept.changes
    if (kept?.files?.length) use.files = kept.files
    return kept?.private ? [use, { id: `${use.id}.private`, key: `${at}.private`, name: PRIVATE_STEP }] : [use]
  })
}

function cliKept(message: unknown): CliKept | undefined {
  const m = message as {
    role?: unknown
    toolName?: unknown
    details?: {
      transcript?: unknown
      help?: unknown
      apps?: unknown
      changes?: unknown
      files?: unknown
      private?: unknown
    }
  }
  if (m?.role !== 'toolResult' || m.toolName !== CLI_TOOL) return undefined
  const kept: CliKept = {}
  if (typeof m.details?.transcript === 'string' && m.details.transcript) kept.transcript = m.details.transcript
  const help = m.details?.help as { reason?: unknown; message?: unknown } | undefined
  if (typeof help?.message === 'string' && help.message.trim()) {
    kept.help = { reason: typeof help.reason === 'string' ? help.reason : 'other', message: help.message.trim() }
  }
  const apps = (Array.isArray(m.details?.apps) ? m.details.apps : []).flatMap(
    (a: { space?: unknown; app?: unknown; created_at?: unknown }) =>
      isId(a?.space) && isId(a.app) ? [appRef(a.space, a.app, a.created_at)] : [],
  )
  if (apps.length > 0) kept.apps = apps
  const changes = (Array.isArray(m.details?.changes) ? m.details.changes : [])
    .flatMap((item) => {
      const change = checkChanged(item)
      return change ? [change] : []
    })
    .slice(-50)
  if (changes.length > 0) kept.changes = changes
  const files = (Array.isArray(m.details?.files) ? m.details.files : []).flatMap((item) => {
    const summary = checkFiles(item)
    return summary ? [summary] : []
  })
  if (files.length > 0) kept.files = files.slice(-10)
  if (m.details?.private === true) kept.private = true
  return Object.keys(kept).length > 0 ? kept : undefined
}

function appRef(space: number, app: number, createdAt: unknown): AppRef {
  return { space, app, ...(typeof createdAt === 'string' && createdAt ? { createdAt } : {}) }
}

function savedApp(message: unknown): [string, AppRef] | null {
  const m = message as { role?: unknown; toolCallId?: unknown; toolName?: unknown; isError?: unknown }
  if (m?.role !== 'toolResult' || m.isError || typeof m.toolCallId !== 'string') return null
  if (typeof m.toolName !== 'string' || !APP_TOOLS.has(m.toolName)) return null
  try {
    const app = JSON.parse(textOf((message as { content?: unknown }).content)) as {
      id?: unknown
      space_id?: unknown
      created_at?: unknown
    }
    return isId(app?.id) && isId(app.space_id) ? [m.toolCallId, appRef(app.space_id, app.id, app.created_at)] : null
  } catch {
    return null
  }
}

function proposedRoutine(message: unknown): [string, number] | null {
  const m = message as { role?: unknown; toolCallId?: unknown; toolName?: unknown; isError?: unknown }
  if (m?.role !== 'toolResult' || m.isError || typeof m.toolCallId !== 'string') return null
  if (typeof m.toolName !== 'string' || !ROUTINE_TOOLS.has(m.toolName)) return null
  try {
    const result = JSON.parse(textOf((message as { content?: unknown }).content)) as { routine?: { id?: unknown } }
    return isId(result?.routine?.id) ? [m.toolCallId, result.routine.id] : null
  } catch {
    return null
  }
}

function proposedNote(message: unknown): [string, number] | null {
  const m = message as { role?: unknown; toolCallId?: unknown; toolName?: unknown; isError?: unknown }
  if (m?.role !== 'toolResult' || m.isError || typeof m.toolCallId !== 'string' || m.toolName !== MEMORY_TOOL)
    return null
  try {
    const result = JSON.parse(textOf((message as { content?: unknown }).content)) as { proposal?: unknown }
    return isId(result?.proposal) ? [m.toolCallId, result.proposal] : null
  } catch {
    return null
  }
}

function timeOf(value: unknown): string | undefined {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0) return undefined
  const at = new Date(value)
  return Number.isNaN(at.getTime()) ? undefined : at.toISOString()
}

function toMessage(key: string, message: unknown, kept: Kept, pending = false): ChatMessage | null {
  if (!message || typeof message !== 'object') return null
  const m = message as {
    role?: unknown
    content?: unknown
    stopReason?: unknown
    errorMessage?: unknown
    failureReason?: unknown
    timestamp?: unknown
  }
  if (m.role !== 'user' && m.role !== 'assistant') return null
  const ended = m.role === 'assistant' && (m.stopReason === 'error' || m.stopReason === 'aborted')
  const said = typeof m.errorMessage === 'string' ? m.errorMessage.trim() : ''
  const stopped = ended && m.stopReason === 'aborted'
  const failure = ended && !stopped ? replyFailure(said, m.failureReason) : undefined
  const out: ChatMessage = { key, role: m.role, text: textOf(m.content), tools: toolsOf(m.content, key, kept) }
  if (failure) {
    out.failure = failure
    out.error = t(`conversations.failed.${failure}`)
    out.failed = true
    if (said) out.detail = said
  }
  if (stopped) out.stopped = true
  const at = timeOf(m.timestamp)
  if (at) out.at = at
  if (pending) out.pending = true
  if (!out.text && out.tools.length === 0 && !failure && !stopped && !pending) return null
  return out
}

function inputData(value: unknown): {
  author?: number
  suggested?: ChatMessage['suggested']
  plain?: boolean
  text?: string
  attached?: { conversation: number; title: string }[]
  files?: FileRef[]
} {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return {}
  const data = value as Record<string, unknown>
  const parsed: {
    author?: number
    suggested?: ChatMessage['suggested']
    plain?: boolean
    text?: string
    attached?: { conversation: number; title: string }[]
    files?: FileRef[]
  } = {}
  if (isId(data.author)) parsed.author = data.author
  if (isId(data.suggested_by)) {
    parsed.suggested = { by: data.suggested_by, ...(isId(data.suggestion) ? { id: data.suggestion } : {}) }
  }
  if (parsed.suggested || data.plain === true) parsed.plain = true
  if (typeof data.text === 'string') parsed.text = data.text
  if (Array.isArray(data.attached)) {
    const attached = data.attached.flatMap((item) => {
      if (typeof item !== 'object' || item === null || Array.isArray(item)) return []
      const ref = item as Record<string, unknown>
      return isId(ref.conversation) && typeof ref.title === 'string'
        ? [{ conversation: ref.conversation, title: ref.title }]
        : []
    })
    if (attached.length) parsed.attached = attached
  }
  if (Array.isArray(data.files)) {
    const files = parseRefs(JSON.stringify(data.files))
    if (files.length) parsed.files = files
  }
  return parsed
}

function toNote(entry: { id: number; kind: string; data?: unknown }): ChatMessage | null {
  if (entry.kind !== NOTE_KIND) return null
  const data = entry.data as { text?: unknown; author?: unknown } | undefined
  if (typeof data?.text !== 'string' || !data.text.trim()) return null
  const note: ChatMessage = { key: `${entry.id}`, role: 'note', text: data.text, tools: [] }
  if (isId(data.author)) note.author = data.author
  return note
}

type Slot = { callId?: unknown; name?: unknown; status?: unknown; output?: unknown }

type Call = { at: string; name: string; args: unknown }

function changeOfResult(call: Call | undefined, message: unknown): Changed | undefined {
  const m = message as { isError?: unknown; content?: unknown }
  return call && !m.isError ? changeOf(call.name, call.args, textOf(m.content)) : undefined
}

const bareFailure = (m: ChatMessage) => m.role === 'assistant' && m.failed && !m.text && m.tools.length === 0

const succeeded = (m: ChatMessage) => m.role === 'assistant' && !m.failed && !m.stopped && !m.pending

function oneNotice(streak: ChatMessage[]): ChatMessage[] {
  const last = streak.at(-1)
  if (!last || streak.length === 1) return streak
  const earlier = streak.slice(0, -1).flatMap((m) => (m.detail ? [m.detail] : []))
  return [{ ...last, tries: streak.length, earlier }]
}

function collapseRetries(messages: ChatMessage[]): ChatMessage[] {
  const out: ChatMessage[] = []
  let streak: ChatMessage[] = []
  for (const m of messages) {
    if (bareFailure(m)) {
      streak.push(m)
      continue
    }
    if (!succeeded(m)) out.push(...oneNotice(streak))
    streak = []
    out.push(m)
  }
  out.push(...oneNotice(streak))
  return out
}

const isPrivate = (tool?: ToolUse) => tool?.name === PRIVATE_STEP

function joinPrivateSteps(messages: ChatMessage[]): ChatMessage[] {
  let before: ToolUse | undefined
  return messages.flatMap((m) => {
    if (m.role !== 'assistant' || m.text) before = undefined
    const tools = m.tools.filter((tool) => {
      const repeated = isPrivate(tool) && isPrivate(before)
      before = tool
      return !repeated
    })
    if (m.error || m.stopped) before = undefined
    if (tools.length === m.tools.length) return [m]
    const empty = !m.text && tools.length === 0 && !m.error && !m.stopped && !m.pending
    return empty ? [] : [{ ...m, tools }]
  })
}

function liveOutput(messages: ChatMessage[], slots: unknown) {
  if (!Array.isArray(slots)) return
  for (const slot of slots as Slot[]) {
    if (typeof slot?.callId !== 'string' || slot.name === PRIVATE_STEP) continue
    const use = messages.flatMap((m) => m.tools).findLast((t) => t.id === slot.callId && t.name === slot.name)
    if (!use) continue
    if (slot.name !== CLI_TOOL) {
      if (slot.status === 'running') use.running = true
      continue
    }
    use.running = slot.status !== 'done'
    if (typeof slot.output === 'string' && slot.output) use.output = slot.output
  }
}

export function transcript(view: ConversationView | null | undefined): Transcript {
  const messages: ChatMessage[] = []
  const entries = (view?.entries ?? []).filter((e) => Array.isArray(e?.model) || e?.kind === NOTE_KIND)
  const saved = new Map<string, AppRef>()
  const proposed = new Map<string, number>()
  const notes = new Map<string, number>()
  const done = new Map<string, CliKept>()
  const changed = new Map<string, Changed>()
  const errors = new Map<string, string>()
  const open = new Map<string, Call>()
  for (const entry of entries) {
    entry.model?.forEach((message, i) => {
      for (const { part, at } of callsOf((message as { content?: unknown })?.content, `${entry.id}.${i}`)) {
        open.set(String(part.id ?? part.name), { at, name: part.name as string, args: part.arguments })
      }
      const id =
        (message as { role?: unknown; toolCallId?: unknown })?.role === 'toolResult'
          ? (message as { toolCallId?: unknown }).toolCallId
          : undefined
      if (typeof id !== 'string') return
      const call = open.get(id)
      const at = call?.at
      open.delete(id)
      const app = savedApp(message)
      if (at && app) saved.set(at, app[1])
      const routine = proposedRoutine(message)
      if (at && routine) proposed.set(at, routine[1])
      const note = proposedNote(message)
      if (at && note) notes.set(at, note[1])
      const kept = cliKept(message)
      if (at && kept) done.set(at, kept)
      const change = changeOfResult(call, message)
      if (at && change) changed.set(at, change)
      if (at && (message as { isError?: unknown }).isError === true) {
        errors.set(at, textOf((message as { content?: unknown }).content).trim())
      }
    })
  }
  const results: Kept = { saved, routines: proposed, notes, done, changed, errors }
  for (const entry of entries) {
    const note = toNote(entry)
    if (note) messages.push(note)
    entry.model?.forEach((message, i) => {
      const m = toMessage(`${entry.id}.${i}`, message, results)
      if (m && entry.kind === 'taskto.copy') {
        m.copied = true
        delete m.at
      }
      if (m?.role === 'user' && entry.kind === 'taskto.input') {
        const data = inputData(entry.data)
        if (data.text !== undefined) m.text = data.text
        if (data.author !== undefined) m.author = data.author
        if (data.suggested !== undefined) m.suggested = data.suggested
        if (data.plain) m.plain = true
        if (data.attached !== undefined) m.attached = data.attached
        if (data.files !== undefined) {
          m.files = data.files
          if (data.text === undefined) m.text = typedText(m.text)
        }
      }
      if (m) messages.push(m)
    })
  }
  const live = view?.docs?.['pi.live'] as
    | { run?: unknown; runFailure?: { reason?: unknown }; generation?: { message?: unknown }; tools?: unknown }
    | undefined
  const partial = live?.generation?.message
  if (partial) {
    const m = toMessage(LIVE_KEY, partial, results, true)
    if (m) messages.push(m)
  }
  if (!live?.run && !partial && live?.runFailure?.reason === 'no_model') {
    messages.push({
      key: 'missing-model',
      role: 'assistant',
      text: '',
      tools: [],
      failed: true,
      error: t('conversations.failed.missingModel'),
    })
  }
  const shown = joinPrivateSteps(collapseRetries(messages))
  liveOutput(shown, live?.tools)
  const lastEntry = view?.entries?.findLast((e) => e?.kind !== NOTE_KIND)?.id
  return {
    messages: shown,
    turns: parseTurns(view?.turns),
    ...(lastEntry === undefined ? {} : { lastEntry }),
    running: Boolean(live?.run),
    truncated: view?.before !== undefined,
  }
}

const isCount = (v: unknown): v is number => typeof v === 'number' && Number.isSafeInteger(v) && v >= 0

const isTime = (v: unknown): v is string => typeof v === 'string' && !Number.isNaN(Date.parse(v))

export function parseTurns(value: unknown): TurnMetrics[] {
  if (!Array.isArray(value)) return []
  return value.flatMap((item: unknown) => {
    const v = (typeof item === 'object' && item !== null ? item : {}) as Record<string, unknown>
    if (!isId(v.first_entry) || !isId(v.last_entry) || v.last_entry < v.first_entry) return []
    if (![v.input_tokens, v.output_tokens, v.cache_read_tokens, v.cache_write_tokens].every(isCount)) return []
    const turn: TurnMetrics = {
      first_entry: v.first_entry,
      last_entry: v.last_entry,
      input_tokens: v.input_tokens as number,
      output_tokens: v.output_tokens as number,
      cache_read_tokens: v.cache_read_tokens as number,
      cache_write_tokens: v.cache_write_tokens as number,
    }
    const call = (typeof v.last_call === 'object' && v.last_call !== null ? v.last_call : {}) as Record<string, unknown>
    if ([call.input_tokens, call.cache_read_tokens, call.cache_write_tokens].every(isCount)) {
      turn.last_call = {
        input_tokens: call.input_tokens as number,
        cache_read_tokens: call.cache_read_tokens as number,
        cache_write_tokens: call.cache_write_tokens as number,
      }
    }
    if (isTime(v.started_at)) turn.started_at = v.started_at
    if (isTime(v.ended_at)) turn.ended_at = v.ended_at
    if (isCount(v.duration_ms)) turn.duration_ms = v.duration_ms
    return [turn]
  })
}

export function mergeTurns(kept: TurnMetrics[], more: TurnMetrics[]): TurnMetrics[] {
  const byFirst = new Map<number, TurnMetrics>()
  for (const turn of [...kept, ...more]) {
    const have = byFirst.get(turn.first_entry)
    if (!have || turn.last_entry >= have.last_entry) byFirst.set(turn.first_entry, turn)
  }
  return [...byFirst.values()].sort((a, b) => a.first_entry - b.first_entry)
}

export function pendingHelp(messages: ChatMessage[]): ToolUse['help'] | null {
  let help: ToolUse['help'] | null = null
  for (const m of messages) {
    if (m.role === 'note') continue
    if (m.role === 'user') help = null
    else for (const t of m.tools) if (t.help) help = t.help
  }
  return help
}
