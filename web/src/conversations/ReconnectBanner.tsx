import { type CliAccount, type CliAccounts, cliAccountFor, cliAccountTitle, cliOfProvider } from '../api'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { CliLoginFlow } from '../settings/CliAccountsTab'
import { accountPlace } from '../settings/CliPlace'
import { Notice } from '../ui/Notice'
import type { ModelRef } from './ModelPicker'

export function reconnectAccount(
  model: ModelRef | null | undefined,
  cli: CliAccounts | null | undefined,
): CliAccount | null {
  const name = cliOfProvider(model?.provider)
  if (!name || !cli?.enabled) return null
  const account = cliAccountFor(cli.accounts, name)
  return account?.state === 'reconnect' ? account : null
}

export function ReconnectBanner({
  workspace,
  account,
  onConnected,
}: {
  workspace: number
  account: CliAccount
  onConnected: () => void
}) {
  const t = useT()
  return (
    <section className="ui-chat-reconnect" aria-label={t('conversations.reconnect.label', { name: account.name })}>
      <Notice tone="warning" live={false}>
        <p role="status">{t('conversations.reconnect.text', { account: cliAccountTitle(account) })}</p>
        {account.cli === 'opencode' ? (
          <Link href={routePath({ workspace, section: 'settings', item: 'cli-accounts' })}>
            {t('conversations.reconnect.settings')}
          </Link>
        ) : (
          <CliLoginFlow
            account={account.id}
            name={account.name}
            label={t('conversations.reconnect.button')}
            place={account.node_name ? accountPlace(account) : undefined}
            workspace={workspace}
            onConnected={onConnected}
          />
        )}
      </Notice>
    </section>
  )
}
