import type { Integration } from '../api'
import type { Key, useT } from '../i18n'
import { kindName } from './DataSourceSummary'

type Translate = ReturnType<typeof useT>
type Request = { kind: string; slot: string }

export function serviceName(t: Translate, kind: string): string {
  return t(`settings.integrations.kind.${kind}` as Key)
}

export function integrationName(t: Translate, i: Integration): string {
  if (i.kind !== 'payments') return i.display_name
  return t('apps.integrations.approve.option', {
    name: i.display_name,
    mode: t(`settings.integrations.mode.${i.mode}` as Key),
  })
}

export function requestName(t: Translate, request: Request, all: Request[], source: boolean): string {
  const name = source ? kindName(t, request.kind) : serviceName(t, request.kind)
  const same = all.filter((item) => item.kind === request.kind)
  return same.length > 1
    ? t('settings.approvals.numberedKind', {
        kind: name,
        number: same.findIndex((item) => item.slot === request.slot) + 1,
        total: same.length,
      })
    : name
}
