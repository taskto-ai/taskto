import { useState } from 'react'
import type { ServerSetting } from '../api'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { CopyButton } from './parts'
import { INSTALL_COMMANDS } from './serverSettings'

const GUIDES: Readonly<Record<string, string>> = {
  agent: 'https://github.com/taskto-ai/taskto/blob/main/docs/configuration.md#the-agent-runtime',
  cli_workers: 'https://github.com/taskto-ai/taskto/blob/main/docs/server-settings.md#coding-agents-and-terminals',
  terminals: 'https://github.com/taskto-ai/taskto/blob/main/docs/server-settings.md#coding-agents-and-terminals',
}

export const notInstalled = (s: ServerSetting): boolean => s.install !== undefined && s.install !== 'ready'

export const isTurnedOn = (s: ServerSetting): boolean => s.value !== 'off' && s.value !== 'false'

export function InstallNote({
  setting: s,
  workspace,
  locked,
  onRecheck,
}: {
  setting: ServerSetting
  workspace: number
  locked: boolean
  onRecheck: () => Promise<void>
}) {
  const t = useT()
  const [checking, setChecking] = useState(false)
  const [checked, setChecked] = useState(false)
  const needsWorker = s.name === 'agent' || s.value === 'container' || s.value === 'true' || !isTurnedOn(s)
  if (!notInstalled(s) || !needsWorker) return null
  const absent = s.install === 'missing'
  const commands = absent ? (INSTALL_COMMANDS[s.name] ?? []) : []
  const comesWithUpdates = absent && s.name === 'terminals'
  const recheck = async () => {
    setChecking(true)
    await onRecheck()
    setChecking(false)
    setChecked(true)
  }
  const missing = comesWithUpdates ? 'terminals' : isTurnedOn(s) ? 'stopped' : 'missing'
  const reasons = { missing, proxy_blocked: 'proxyBlocked' } as const
  const words = s.name === 'agent' ? 'agent' : (reasons[s.install as keyof typeof reasons] ?? 'unsupported')
  return (
    <div className="server-setting-install">
      <p>{t(`settings.server.install.${words}`)}</p>
      {commands.map((command) => (
        <div key={command} className="server-setting-command">
          <code>{command}</code>
          <CopyButton size="sm" text={command} name={command} />
        </div>
      ))}
      <div className="server-setting-install-actions">
        {comesWithUpdates && (
          <Link href={routePath({ workspace, section: 'server', item: 'status' })}>
            {t('settings.server.install.updates')}
          </Link>
        )}
        {absent && (
          <Button size="sm" disabled={locked} loading={checking} onClick={() => void recheck()}>
            {t('settings.server.install.check')}
          </Button>
        )}
        {GUIDES[s.name] && (
          <a href={GUIDES[s.name]} target="_blank" rel="noopener noreferrer">
            {t('settings.server.install.guide')}
          </a>
        )}
      </div>
      {checked && !checking && absent && <p role="status">{t('settings.server.install.notFound')}</p>}
    </div>
  )
}
