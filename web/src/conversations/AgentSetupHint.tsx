import { type ReactNode, useEffect } from 'react'
import { useIsAdmin } from '../apps/admin'
import { useComputers } from '../browser/computers'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { onSessionChange } from '../session'
import { inDesktopApp } from '../settings/desktopApp'
import type { ModelProvider } from './ModelPicker'
import { hasReadyModel } from './modelReadiness'
import './AgentSetupHint.css'

const lacking = new Map<number, boolean>()
onSessionChange(() => lacking.clear())

export function AgentSetupHint({
  workspace,
  providers,
  policy = false,
  expected = false,
}: {
  workspace: number
  providers: ModelProvider[] | undefined
  policy?: boolean
  expected?: boolean
}) {
  const t = useT()
  const admin = useIsAdmin()
  const here = useComputers() && inDesktopApp() ? ` ${t('conversations.agentSetup.here')}` : ''
  const lacks = providers && !hasReadyModel(providers)
  useEffect(() => {
    if (lacks !== undefined) lacking.set(workspace, lacks)
  }, [workspace, lacks])
  if (!(lacks ?? lacking.get(workspace) ?? expected)) return null
  const held = lacks ? {} : { className: 'agent-setup-held', 'aria-hidden': true }
  if (!admin)
    return (
      <p {...held}>
        {t(policy ? 'conversations.agentSetup.policyMember' : 'conversations.agentSetup.member')}
        {here}
      </p>
    )
  const link = (item: 'providers' | 'cli-accounts' | 'agent-policy') => (text: ReactNode) => (
    <Link key={item} href={routePath({ workspace, section: 'admin', item })}>
      {text}
    </Link>
  )
  return (
    <p {...held}>
      {policy
        ? t.rich('conversations.agentSetup.policyAdmin', {
            services: link('providers'),
            policy: link('agent-policy'),
          })
        : t.rich('conversations.agentSetup.admin', { services: link('providers'), coding: link('cli-accounts') })}
      {here}
    </p>
  )
}
