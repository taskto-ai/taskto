import type { ReactNode } from 'react'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import type { ModelProvider } from './ModelPicker'
import { hasModelChoices, hasReadyModel } from './modelReadiness'

export function ModelSetupNotice({
  workspace,
  providers,
  error,
  onRetry,
  onCheckAgain,
}: {
  workspace: number
  providers: ModelProvider[] | undefined
  error: string | null | undefined
  onRetry: () => void
  onCheckAgain: () => void
}) {
  const t = useT()
  const link = (item: 'providers' | 'cli-accounts') => (text: ReactNode) => (
    <Link key={item} href={routePath({ workspace, section: 'settings', item })}>
      {text}
    </Link>
  )
  if (!providers) {
    if (!error) return null
    return (
      <Notice
        tone="danger"
        action={
          <Button size="sm" onClick={onRetry}>
            {t('app.tryAgain')}
          </Button>
        }
      >
        {error}
      </Notice>
    )
  }
  if (hasReadyModel(providers)) return <Notice>{t('conversations.model.chooseNotice')}</Notice>
  const action = (
    <Button size="sm" onClick={onCheckAgain}>
      {t('conversations.model.checkAgain')}
    </Button>
  )
  if (hasModelChoices(providers)) {
    return (
      <Notice tone="warning" action={action}>
        {t.rich('conversations.model.noneReady', { coding: link('cli-accounts'), services: link('providers') })}
      </Notice>
    )
  }
  return (
    <Notice tone="warning" action={action}>
      {t.rich('conversations.model.noneSetup', { link: link('providers') })}
    </Notice>
  )
}
