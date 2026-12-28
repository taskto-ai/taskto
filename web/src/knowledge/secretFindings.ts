import { has, type Key, type Params, t } from '../i18n'
import { toast } from '../ui/Toast'

export type SecretFinding = { kind: string; line: number }

export function secretText(
  say: (key: Key, params?: Params) => string,
  message: 'errors.upload_secret_warned' | 'errors.upload_secret_found' | 'conversations.files.alsoSecret',
  path: string,
  found: SecretFinding,
): string {
  const kindKey = `errors.upload_secret_kind.${found.kind}`
  const kind = say(has(kindKey) ? (kindKey as Key) : 'errors.upload_secret_kind.unknown')
  return say(message, { path, line: found.line, kind })
}

export function announceSecretFindings(data: unknown): void {
  if (!data || typeof data !== 'object') return
  const { secret_findings: found, doc } = data as {
    secret_findings?: SecretFinding[]
    doc?: { path?: string }
  }
  const first = Array.isArray(found) ? found[0] : undefined
  if (!first) return
  toast({
    message: secretText(t, 'errors.upload_secret_warned', doc?.path ?? '', first),
    tone: 'danger',
  })
}
