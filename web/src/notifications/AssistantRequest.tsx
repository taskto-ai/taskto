import { useState } from 'react'
import { api, CLI_PRODUCTS, cliOfProvider, errorText, ws } from '../api'
import { isCliDefault } from '../conversations/modelNames'
import { useFormat, useT } from '../i18n'
import { routineWhen } from '../routines/fields'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { INBOX_CHANGED, type NotificationItem } from './api'

export function AssistantRequest({ item, done }: { item: NotificationItem; done: () => void }) {
  const t = useT()
  const f = useFormat()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const p = item.params ?? {}
  const switches = p.action === 'switch_cli_account'
  const routine = !!p.action && !switches
  const name = routine ? null : cliOfProvider(p.provider)
  const cli = name ? CLI_PRODUCTS[name] : undefined
  const decision =
    p.action === 'run_routine'
      ? 'notifications.runRoutine'
      : p.action === 'activate_routine'
        ? 'notifications.activateRoutine'
        : p.action === 'delete_routine'
          ? 'notifications.deleteRoutine'
          : switches
            ? 'notifications.switchAccount'
            : p.batch
              ? 'notifications.startBatch'
              : cli
                ? 'notifications.startCli'
                : 'notifications.start'
  const before = cliOfProvider(p.from_provider)
  const modelOf = (provider?: string, model?: string) =>
    isCliDefault(provider, model) ? t('conversations.model.default') : model
  const from = [before ? CLI_PRODUCTS[before] : p.from_provider, modelOf(p.from_provider, p.from_model)]
  const account = p.account_label
    ? t('notifications.account', { name: p.account_label })
    : p.account_number
      ? t('notifications.accountNumber', { number: p.account_number })
      : t('notifications.accountGone')
  const decide = async (accept: boolean) => {
    if (busy) return
    setBusy(true)
    try {
      await api(`${ws(item.workspace_id)}/${routine ? 'assistant-routines' : 'assistant-requests'}/${p.request}`, {
        method: 'POST',
        body: { accept },
      })
      window.dispatchEvent(new Event(INBOX_CHANGED))
      done()
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }
  return (
    <div className="ui-assistant-request">
      <p>{t('notifications.requestFrom', { client: p.client, host: p.host || t('settings.tokens.local') })}</p>
      <p>{[p.title, cli ?? p.provider, modelOf(p.provider, p.model), p.effort].filter(Boolean).join(', ')}</p>
      {switches && <p>{t('notifications.switchFrom', { from: from.filter(Boolean).join(', ') })}</p>}
      {p.account && <p dir="auto">{account}</p>}
      {p.calendar && (
        <p>{routineWhen({ calendar: JSON.parse(p.calendar), once_on: p.once_on, end_date: p.end_date }, f)}</p>
      )}
      {!switches && <blockquote dir="auto">{p.prompt}</blockquote>}
      {p.files && (
        <>
          <p id="request-files">{t('notifications.requestFiles')}</p>
          <ul aria-labelledby="request-files">
            {p.files.split('\n').map((file) => (
              <li key={file}>
                <bdi>{file}</bdi>
              </li>
            ))}
          </ul>
        </>
      )}
      <p>
        {t(
          p.action === 'delete_routine'
            ? 'notifications.deleteHint'
            : switches
              ? 'notifications.switchHint'
              : p.action
                ? 'notifications.routineHint'
                : p.batch
                  ? 'notifications.batchHint'
                  : cli
                    ? 'notifications.cliHint'
                    : 'notifications.requestHint',
          { cli: cli ?? '' },
        )}
      </p>
      {switches && p.from_provider !== p.provider && <p>{t('notifications.cliHint', { cli: cli ?? '' })}</p>}
      {error && <Notice tone="danger">{error}</Notice>}
      <Button variant="primary" disabled={busy} onClick={() => void decide(true)}>
        {t(decision, { cli: cli ?? '' })}
      </Button>
      <Button disabled={busy} onClick={() => void decide(false)}>
        {t('notifications.decline')}
      </Button>
    </div>
  )
}
