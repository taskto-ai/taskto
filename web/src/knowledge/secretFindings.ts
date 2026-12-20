import { has, type Key, t } from '../i18n'
import { toast } from '../ui/Toast'

type Finding = { kind: string; line: number }

export function announceSecretFindings(data: unknown): void {
  if (!data || typeof data !== 'object') return
  const { secret_findings: found, doc } = data as {
    secret_findings?: Finding[]
    doc?: { path?: string }
  }
  const first = Array.isArray(found) ? found[0] : undefined
  if (!first) return
  const kindKey = `errors.upload_secret_kind.${first.kind}`
  toast({
    message: t('errors.upload_secret_warned', {
      path: doc?.path ?? '',
      line: first.line,
      kind: has(kindKey) ? t(kindKey as Key) : first.kind,
    }),
    tone: 'danger',
  })
}
