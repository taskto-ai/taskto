import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Heading } from '../ui/Heading'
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
        <Heading level={1} size="display">
          {kind === 'network'
            ? t('app.unreachableTitle')
            : kind === 'response'
              ? t('app.serverProblemTitle')
              : t('app.unexpectedTitle')}
        </Heading>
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
