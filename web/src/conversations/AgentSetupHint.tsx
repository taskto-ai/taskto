import type { ReactNode } from 'react'
import { useIsAdmin } from '../apps/admin'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import type { ModelProvider } from './ModelPicker'
import { hasReadyModel } from './modelReadiness'

export function AgentSetupHint({ workspace, providers }: { workspace: number; providers: ModelProvider[] }) {
  const t = useT()
  const admin = useIsAdmin()
  if (hasReadyModel(providers)) return null
  if (!admin) return <p>{t('conversations.agentSetup.member')}</p>
  const link = (item: 'providers' | 'cli-accounts') => (text: ReactNode) => (
    <Link key={item} href={routePath({ workspace, section: 'admin', item })}>
      {text}
    </Link>
  )
  return (
    <p>{t.rich('conversations.agentSetup.admin', { services: link('providers'), coding: link('cli-accounts') })}</p>
  )
}
