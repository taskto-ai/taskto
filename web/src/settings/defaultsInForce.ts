import { parseSize } from './serverSettings'

export const MAX_DEFAULT_QUOTA = 2 ** 53 - 1

export type DefaultSource = 'server' | 'organization'
export type InForce<T> = { value: T; source: DefaultSource }

export const CREATION_MODES = ['anyone', 'admins', 'off'] as const

const RANK: Readonly<Record<string, number>> = { anyone: 0, admins: 1, off: 2 }

const UNITS: readonly (readonly [string, number])[] = [
  ['GiB', 1024 ** 3],
  ['MiB', 1024 ** 2],
  ['KiB', 1024],
]

export function sizeDraft(bytes: number): string {
  if (bytes === 0) return ''
  const unit = UNITS.find(([, size]) => bytes % size === 0)
  return unit ? `${bytes / unit[1]} ${unit[0]}` : String(bytes)
}

export function bytesOfDraft(draft: string): number | null {
  const text = draft.trim()
  if (text === '') return 0
  const bytes = parseSize(text)
  return bytes !== null && bytes <= MAX_DEFAULT_QUOTA ? bytes : null
}

export function serverQuota(value: string | undefined): number | null {
  if (value === undefined) return null
  if (value === '') return 0
  return parseSize(value)
}

export function quotaInForce(server: number, organization: number): InForce<number> {
  if (organization === 0) return { value: server, source: 'server' }
  if (server === 0 || organization < server) return { value: organization, source: 'organization' }
  return { value: server, source: 'server' }
}

export function modeInForce(server: string, organization: string): InForce<string> {
  const stricter = (RANK[organization] ?? 0) > (RANK[server] ?? 0)
  return stricter ? { value: organization, source: 'organization' } : { value: server, source: 'server' }
}
