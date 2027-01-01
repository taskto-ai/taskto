import type { CliQuestion } from '../api'
import { type ChatMessage, CLI_TOOL, HELP_TOOL, type ToolUse } from './transcript'

const HASH_SHOWN = /args sha256: ([0-9a-f]{8})$/
const HIDDEN = /[\p{Cf}\u2028\u2029]/gu
const LINE_ENDS = /[\u2028\u2029]/g

export function runningCalls(messages: ChatMessage[]): ToolUse[] {
  return messages.flatMap((m) => m.tools.filter((tool) => tool.running && tool.input !== undefined))
}

export function waitingSteps(calls: ToolUse[], questions: CliQuestion[]): ReadonlySet<string> {
  const asked = new Set(questions.map((q) => q.tool))
  const named = calls.filter((call) => asked.has(call.name))
  const turn = named.length === 0 && questions.length > 0 ? calls.filter((call) => call.name === CLI_TOOL) : []
  const keys = [named, turn].flatMap((found) => (found.length === 1 ? [found[0].key] : []))
  return new Set([...keys, ...calls.filter((call) => call.name === HELP_TOOL).map((call) => call.key)])
}

function sorted(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(sorted)
  if (value === null || typeof value !== 'object') return value
  return Object.fromEntries(
    Object.entries(value)
      .sort(([a], [b]) => (a < b ? -1 : 1))
      .map(([key, part]) => [key, sorted(part)]),
  )
}

function escaped(text: string): string {
  return Array.from({ length: text.length }, (_, i) => `\\u${text.charCodeAt(i).toString(16).padStart(4, '0')}`).join(
    '',
  )
}

async function hashOf(tool: string, input: unknown): Promise<string> {
  const canonical = JSON.stringify(sorted(input)).replace(LINE_ENDS, escaped)
  const bytes = new TextEncoder().encode(`${tool.length}|${tool}|${canonical}`)
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
  return Array.from(digest, (b) => b.toString(16).padStart(2, '0')).join('')
}

export async function wholeRequest(question: CliQuestion, calls: ToolUse[]): Promise<string | null> {
  const shown = HASH_SHOWN.exec(question.input ?? '')?.[1]
  if (!shown || !globalThis.crypto?.subtle) return null
  for (const call of calls) {
    if (call.name !== question.tool) continue
    const hash = await hashOf(call.name, call.input)
    if (hash.startsWith(shown)) return JSON.stringify(call.input, null, 2).replace(HIDDEN, escaped)
  }
  return null
}
