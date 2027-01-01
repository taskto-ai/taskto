import { type FormEvent, useState } from 'react'
import { api, CLI_ACCOUNTS, type CliAccount, cliAccountTitle } from '../api'
import { useT } from '../i18n'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { AgentMark } from '../ui/providerMarks/ProviderMark'
import { AvailabilityHelp } from './CliAccountsTab'
import { Alert, FormActions, useAction } from './parts'

const STATE_TONE = { connected: 'success', reconnect: 'warning', disconnected: 'neutral' } as const

function useOpenCodeActions(account: string, name: string, onDone: () => void) {
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const t = useT()
  const check = () => {
    const mine = sameLogin()
    return action
      .run(() => api(`${CLI_ACCOUNTS}/${account}/check`, { method: 'POST', body: {} }))
      .then((ok) => ok && mine() && onDone())
  }
  const disconnect = async () => {
    const mine = sameLogin()
    const yes = await confirm({
      title: t('settings.cliAccounts.opencode.disconnectQuestion', { name }),
      confirmLabel: t('settings.cliAccounts.disconnectConfirm'),
      tone: 'danger',
    })
    if (yes && mine()) {
      action.run(() => api(`${CLI_ACCOUNTS}/${account}`, { method: 'DELETE' })).then((ok) => ok && mine() && onDone())
    }
  }
  return { action, confirmDialog, check, disconnect }
}

export function OpenCodeCard({
  account: a,
  operator,
  onChanged,
}: {
  account: CliAccount
  operator: boolean
  onChanged: () => void
}) {
  const t = useT()
  const title = cliAccountTitle(a)
  const { action, confirmDialog, check, disconnect } = useOpenCodeActions(a.id, title, onChanged)
  return (
    <Panel as="section" plain className="settings-panel-body" aria-label={title}>
      <header className="settings-section-head">
        <div className="settings-section-titles">
          <Heading level={3} className="settings-person-name">
            <AgentMark cli={a.cli} />
            {title}
            <Badge tone={STATE_TONE[a.state]}>{t(`settings.cliAccounts.state.${a.state}`)}</Badge>
          </Heading>
          {a.auth_method === 'free' || (a.id === 'opencode' && a.state === 'disconnected') ? (
            <p className="settings-section-help">{t('settings.cliAccounts.opencode.free')}</p>
          ) : (
            a.auth_method && <p className="settings-section-help">{t('settings.cliAccounts.opencode.keyImported')}</p>
          )}
        </div>
        {a.available && (
          <div className="settings-section-actions">
            <Button
              size="sm"
              aria-label={t('settings.cliAccounts.checkNamed', { name: title })}
              loading={action.busy}
              onClick={check}
            >
              {t('settings.cliAccounts.check')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              aria-label={t('common.labelFor', { label: t('settings.cliAccounts.disconnect'), name: title })}
              disabled={action.busy}
              onClick={disconnect}
            >
              {t('settings.cliAccounts.disconnect')}
            </Button>
          </div>
        )}
      </header>
      {!a.available && (
        <Notice tone="neutral">
          <AvailabilityHelp operator={operator} name={a.name} />
        </Notice>
      )}
      <Alert error={action.error} />
      {a.available && (
        <OpenCodeKeyForm
          key={a.state}
          account={a.id}
          name={title}
          connected={a.state === 'connected'}
          onDone={onChanged}
        />
      )}
      <p className="settings-muted">{t('settings.cliAccounts.opencode.turnsOn')}</p>
      {confirmDialog}
    </Panel>
  )
}

export function OpenCodeKeyForm({
  account,
  name,
  connected = false,
  recover = false,
  onDone,
}: {
  account: string
  name: string
  connected?: boolean
  recover?: boolean
  onDone: () => void
}) {
  const [key, setKey] = useState('')
  const { action, confirmDialog, check, disconnect } = useOpenCodeActions(account, name, onDone)
  const t = useT()
  const label = connected ? t('settings.cliAccounts.opencode.replace') : t('settings.cliAccounts.opencode.import')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const value = key.trim()
    if (!value) return
    setKey('')
    const mine = sameLogin()
    action
      .run(() => api(`${CLI_ACCOUNTS}/${account}/key`, { method: 'POST', body: { key: value } }))
      .then((ok) => ok && mine() && onDone())
  }
  return (
    <form className="settings-form" onSubmit={submit} aria-label={t('settings.cliAccounts.opencode.keyOf', { name })}>
      <Field label={t('settings.cliAccounts.opencode.keyLabel')} hint={t('settings.cliAccounts.opencode.keyHelp')}>
        <Input
          type="password"
          value={key}
          onChange={(e) => setKey(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          maxLength={4096}
        />
      </Field>
      <Alert error={action.error} />
      <FormActions>
        <Button
          type="submit"
          loading={action.busy}
          disabled={!key.trim()}
          aria-label={t('common.labelFor', { label, name })}
        >
          {label}
        </Button>
        {recover && (
          <Button
            type="button"
            variant="ghost"
            disabled={action.busy}
            aria-label={t('settings.cliAccounts.checkNamed', { name })}
            onClick={check}
          >
            {t('settings.cliAccounts.check')}
          </Button>
        )}
        {recover && action.error && (
          <Button
            type="button"
            variant="ghost"
            disabled={action.busy}
            aria-label={t('common.labelFor', { label: t('settings.cliAccounts.disconnect'), name })}
            onClick={disconnect}
          >
            {t('settings.cliAccounts.disconnect')}
          </Button>
        )}
      </FormActions>
      {confirmDialog}
    </form>
  )
}
