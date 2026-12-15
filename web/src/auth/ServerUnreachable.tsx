import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { PageHeader } from '../ui/PageHeader'
import { AuthLayout } from './AuthLayout'

export function ServerUnreachable({
  error,
  kind,
  onRetry,
}: {
  error: string
  kind: 'network' | 'response' | 'unexpected'
  onRetry: () => void
}) {
  const t = useT()
  return (
    <AuthLayout>
      <div role="alert" className="ui-auth-head">
        <PageHeader
          title={
            kind === 'network'
              ? t('app.unreachableTitle')
              : kind === 'response'
                ? t('app.serverProblemTitle')
                : t('app.unexpectedTitle')
          }
        />
        <div className="ui-auth-help">
          <p>{kind === 'network' ? t('app.unreachableHelp') : t('app.serverProblemHelp')}</p>
          <p className="ui-auth-note">{t('app.unreachableDetail', { error })}</p>
        </div>
      </div>
      <div className="ui-auth-stack">
        <Button variant="primary" onClick={onRetry}>
          {t('app.tryAgain')}
        </Button>
      </div>
    </AuthLayout>
  )
}
