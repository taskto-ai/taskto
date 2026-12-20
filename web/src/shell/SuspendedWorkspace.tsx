import { useT } from '../i18n'
import { EmptyState } from '../ui/EmptyState'
import { Page } from '../ui/Page'

export function SuspendedWorkspace({ name }: { name: string }) {
  const t = useT()
  return (
    <Page layout="form">
      <EmptyState level={1} title={t('shell.suspendedTitle', { name })}>
        <p>{t('shell.suspendedBody')}</p>
      </EmptyState>
    </Page>
  )
}
