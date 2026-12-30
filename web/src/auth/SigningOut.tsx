import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Icon } from '../ui/Icon'
import { PaperPlane } from '../ui/PaperPlane'
import { AuthLayout } from './AuthLayout'

export function SigningOut({
  failed,
  busy = false,
  onRetry,
  onBack,
}: {
  failed?: string
  busy?: boolean
  onRetry: () => void
  onBack: () => void
}) {
  const t = useT()
  if (failed === undefined) {
    return (
      <AuthLayout busy>
        <div role="status" className="ui-auth-signing-out">
          <PaperPlane />
          <p>{t('app.signingOut')}</p>
        </div>
      </AuthLayout>
    )
  }
  return (
    <AuthLayout>
      <div role="alert">
        <EmptyState
          icon={<Icon name="alert" size={24} />}
          level={1}
          title={t('app.signOutFailedTitle')}
          actions={
            <>
              <Button variant="primary" onClick={onRetry} disabled={busy}>
                {t('app.tryAgain')}
              </Button>
              <Button onClick={onBack} loading={busy}>
                {t('app.backToApp')}
              </Button>
            </>
          }
        >
          <p>{t('app.signOutFailedHelp')}</p>
          <p className="ui-auth-note">{t('app.unreachableDetail', { error: failed })}</p>
        </EmptyState>
      </div>
    </AuthLayout>
  )
}
