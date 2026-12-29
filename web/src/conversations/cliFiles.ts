import type { SecretFinding } from '../knowledge/secretFindings'
import { documentUrl } from './attachmentFiles'
import { isId } from './changes'
import type { ChatMessage } from './transcript'

export type FileOutcome = 'saved' | 'deleted' | 'moved' | 'copied' | 'kept' | 'restored' | 'refused'

export type FilesChange = {
  space?: number
  path: string
  outcome: FileOutcome
  to?: string
  code?: string
  commit?: string
  version?: string
  secretFindings?: SecretFinding[]
}

export type FilesSkip = { space?: number; path: string; reason: string }

export type FilesSummary = {
  unavailable?: string
  changes: FilesChange[]
  skipped: FilesSkip[]
  leftOut: FilesSkip[]
  more: number
}

export type TurnFiles = {
  unavailable: string[]
  changes: FilesChange[]
  skipped: FilesSkip[]
  leftOut: FilesSkip[]
  more: number
}

const OUTCOMES: readonly string[] = ['saved', 'deleted', 'moved', 'copied', 'kept', 'restored', 'refused']

const MAX_PATH = 1024

const MAX_ENTRIES = 200

export const MAX_SECRET_FINDINGS = 5

const CODE = /^[a-z0-9_]{1,64}$/

const GIT_ID = /^[0-9a-f]{40}$/

const WRITTEN: ReadonlySet<FileOutcome> = new Set(['saved', 'moved', 'copied', 'restored'])

const RENAMED: ReadonlySet<FileOutcome> = new Set(['moved', 'copied'])

const fields = (v: unknown): Record<string, unknown> | undefined =>
  v !== null && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : undefined

const pathBytes = (s: string) => new TextEncoder().encode(s).length

const path = (v: unknown): string | undefined =>
  typeof v === 'string' && v !== '' && pathBytes(v) <= MAX_PATH ? v : undefined

const code = (v: unknown): string | undefined => (typeof v === 'string' && CODE.test(v) ? v : undefined)

const gitId = (v: unknown): string | undefined => (typeof v === 'string' && GIT_ID.test(v) ? v : undefined)

const isOutcome = (v: unknown): v is FileOutcome => typeof v === 'string' && OUTCOMES.includes(v)

function findingOf(value: unknown): SecretFinding | undefined {
  const v = fields(value)
  const kind = code(v?.kind)
  return v && kind && isId(v.line) ? { kind, line: v.line } : undefined
}

function changeOf(value: unknown): FilesChange | undefined {
  const v = fields(value)
  const p = path(v?.path)
  if (!v || !p || !isOutcome(v.outcome)) return undefined
  const out: FilesChange = { path: p, outcome: v.outcome }
  if (isId(v.space)) out.space = v.space
  else if (v.outcome !== 'refused' || (v.space !== undefined && v.space !== 0)) return undefined
  const to = path(v.to)
  if (to) out.to = to
  const c = code(v.code)
  if (c) out.code = c
  const findings = listOf(v.secret_findings, findingOf).slice(0, MAX_SECRET_FINDINGS)
  if (findings.length > 0 && (WRITTEN.has(v.outcome) || v.outcome === 'refused')) out.secretFindings = findings
  const commit = gitId(v.commit)
  const version = gitId(v.version)
  const named = to || (v.to === undefined && !RENAMED.has(v.outcome))
  if (commit && version && named && WRITTEN.has(v.outcome)) {
    out.commit = commit
    out.version = version
  }
  return out
}

export function savedVersionUrl(workspaceBase: string, c: FilesChange): string | undefined {
  if (!c.space || !c.commit || !c.version) return undefined
  const saved = documentUrl(`${workspaceBase}/spaces/${c.space}`, c.to ?? c.path)
  return `${saved}?raw=true&at=${c.commit}&version=${c.version}`
}

function skipOf(value: unknown): FilesSkip | undefined {
  const v = fields(value)
  const p = path(v?.path)
  const reason = code(v?.reason)
  if (!v || !p || !reason) return undefined
  return isId(v.space) ? { space: v.space, path: p, reason } : { path: p, reason }
}

function listOf<T>(value: unknown, keep: (item: unknown) => T | undefined): T[] {
  if (!Array.isArray(value)) return []
  const out: T[] = []
  for (const item of value) {
    const kept = keep(item)
    if (kept) out.push(kept)
    if (out.length === MAX_ENTRIES) break
  }
  return out
}

export function checkFiles(value: unknown): FilesSummary | null {
  const v = fields(value)
  if (!v) return null
  const out: FilesSummary = {
    changes: listOf(v.changes, changeOf),
    skipped: listOf(v.skipped, skipOf),
    leftOut: listOf(v.left_out, skipOf),
    more: typeof v.more === 'number' && Number.isSafeInteger(v.more) && v.more > 0 ? v.more : 0,
  }
  const unavailable = code(v.unavailable)
  if (unavailable) out.unavailable = unavailable
  return filesEmpty(out) ? null : out
}

type Parts = {
  unavailable?: string | string[]
  changes: unknown[]
  skipped: unknown[]
  leftOut: unknown[]
  more: number
}

export function filesEmpty(s: Parts): boolean {
  const unavailable = Array.isArray(s.unavailable) ? s.unavailable.length : s.unavailable ? 1 : 0
  return unavailable + s.changes.length + s.skipped.length + s.leftOut.length + s.more === 0
}

const place = (space: number | undefined, p: string) => `${space ?? ''}\0${p}`

function latest<T>(list: T[], next: T[], key: (item: T) => string) {
  for (const item of next) {
    const at = list.findIndex((x) => key(x) === key(item))
    if (at >= 0) list.splice(at, 1)
    list.push(item)
  }
}

const savedAt = (c: FilesChange) => c.to ?? c.path

function replaces(next: FilesChange, earlier: FilesChange): boolean {
  if (next.space !== earlier.space) return false
  if (savedAt(next) === savedAt(earlier)) return true
  if (earlier.outcome === 'refused') return next.path === earlier.path
  return next.outcome !== 'copied' && next.path === savedAt(earlier)
}

function latestChanges(list: FilesChange[], next: FilesChange[]): FilesChange[] {
  return [...list.filter((earlier) => !next.some((change) => replaces(change, earlier))), ...next]
}

export function mergeFiles(summaries: FilesSummary[]): TurnFiles {
  const out: TurnFiles = { unavailable: [], changes: [], skipped: [], leftOut: [], more: 0 }
  for (const s of summaries) {
    if (s.unavailable && !out.unavailable.includes(s.unavailable)) out.unavailable.push(s.unavailable)
    out.changes = latestChanges(out.changes, s.changes)
    latest(out.skipped, s.skipped, (c) => place(c.space, c.path))
    latest(out.leftOut, s.leftOut, (c) => place(c.space, c.path))
    out.more += s.more
  }
  return out
}

export function turnFiles(messages: ChatMessage[]): Map<string, TurnFiles> {
  const out = new Map<string, TurnFiles>()
  let list: FilesSummary[] = []
  let last: string | undefined
  const finish = () => {
    const merged = mergeFiles(list)
    if (last && !filesEmpty(merged)) out.set(last, merged)
    list = []
    last = undefined
  }
  for (const m of messages) {
    if (m.role === 'user') {
      finish()
      continue
    }
    last = m.key
    for (const tool of m.tools) list.push(...(tool.files ?? []))
  }
  finish()
  return out
}
