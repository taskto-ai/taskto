import { type FormEvent, useState } from 'react'
import { api, type DirectoryStarted, type DirectoryStatus, ws } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { toast } from '../ui/Toast'
import { Alert, CopyField, FormActions, Loading, Section, useAction } from './parts'

const FAILURES: Record<string, Key> = {
  consent_revoked: 'settings.members.directory.errors.consent_revoked',
  directory_refused: 'settings.members.directory.errors.directory_refused',
  unreachable: 'settings.members.directory.errors.unreachable',
  empty_directory: 'settings.members.directory.errors.empty_directory',
  removals_held: 'settings.members.directory.errors.removals_held',
  incomplete: 'settings.members.directory.errors.incomplete',
  timed_out: 'settings.members.directory.errors.timed_out',
  unexpected: 'settings.members.directory.errors.unexpected',
}

export function DirectoryPanel({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const path = `${ws(workspace)}/directory`
  const state = useLoad(() => api<DirectoryStatus>(path), [path])
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const [clientId, setClientId] = useState('')
  const [clientSecret, setClientSecret] = useState('')
  const status = state.data
  const connected = status?.connection === 'set'
  const current = status?.id ?? ''

  const connect = async (e: FormEvent) => {
    e.preventDefault()
    let started: DirectoryStarted | undefined
    const ok = await action.run(async () => {
      started = await api<DirectoryStarted>(`${path}/google/start`, {
        method: 'POST',
        body: { client_id: clientId.trim(), client_secret: clientSecret, current },
      })
    })
    if (ok && started) {
      setClientSecret('')
      window.location.assign(started.url)
    }
  }

  const disconnect = async () => {
    const yes = await confirm({
      title: t('settings.members.directory.disconnectQuestion'),
      body: t('settings.members.directory.disconnectHelp'),
      confirmLabel: t('settings.members.directory.disconnectConfirm'),
      tone: 'danger',
    })
    if (!yes) return
    const ok = await action.run(() => api(path, { method: 'DELETE', body: { current } }))
    if (ok) toast({ message: t('settings.members.directory.disconnected'), tone: 'success' })
    state.reload()
  }

  return (
    <Section title={t('settings.members.directory.title')} help={t('settings.members.directory.help')}>
      <Alert error={state.error ?? action.error} />
      {!status && !state.error && <Loading lines={1} />}
      {status && (
        <Panel padded className="settings-panel-body">
          <p className="settings-text">
            <Badge tone={connected ? 'success' : 'neutral'} dot>
              {t(connected ? 'settings.members.directory.statusSet' : 'settings.members.directory.statusNotSet')}
            </Badge>{' '}
            {t(connected ? 'settings.members.directory.isSet' : 'settings.members.directory.notSet')}
          </p>
          {connected && (
            <p className="settings-text">
              {status.last_run_at
                ? t('settings.members.directory.lastRun', {
                    when: f.dateTime(status.last_run_at),
                    outcome: t(
                      status.last_outcome === 'ok'
                        ? 'settings.members.directory.outcomeOk'
                        : 'settings.members.directory.outcomeFailed',
                    ),
                    counts: t('settings.members.directory.counts', {
                      created: f.number(status.created),
                      updated: f.number(status.updated),
                      deactivated: f.number(status.deactivated),
                      removed: f.number(status.removed),
                      skipped: f.number(status.skipped),
                    }),
                  })
                : t('settings.members.directory.never')}
            </p>
          )}
          {status.last_error && FAILURES[status.last_error] && (
            <Notice tone="warning">{t(FAILURES[status.last_error] as Key)}</Notice>
          )}
          {status.redirect_uri ? (
            <>
              <p className="settings-text">{t('settings.members.directory.setupHelp')}</p>
              <CopyField
                value={status.redirect_uri}
                label={t('settings.members.directory.redirectUri')}
                name={t('settings.members.directory.redirectUri')}
              />
              <form className="settings-form" onSubmit={connect}>
                <Field label={t('settings.members.directory.clientId')}>
                  <Input value={clientId} onChange={(e) => setClientId(e.target.value)} autoComplete="off" required />
                </Field>
                <Field
                  label={t('settings.members.directory.clientSecret')}
                  hint={t('settings.members.directory.secretNote')}
                >
                  <Input
                    type="password"
                    value={clientSecret}
                    onChange={(e) => setClientSecret(e.target.value)}
                    autoComplete="off"
                    required
                  />
                </Field>
                <FormActions>
                  <Button type="submit" variant={connected ? 'secondary' : 'primary'} loading={action.busy}>
                    {t(connected ? 'settings.members.directory.reconnect' : 'settings.members.directory.connect')}
                  </Button>
                  {connected && (
                    <Button variant="ghost" disabled={action.busy} onClick={disconnect}>
                      {t('settings.members.directory.disconnect')}
                    </Button>
                  )}
                </FormActions>
              </form>
            </>
          ) : (
            <>
              <Notice tone="warning">{t('settings.members.directory.needsPublicUrl')}</Notice>
              {connected && (
                <FormActions>
                  <Button variant="ghost" disabled={action.busy} onClick={disconnect}>
                    {t('settings.members.directory.disconnect')}
                  </Button>
                </FormActions>
              )}
            </>
          )}
        </Panel>
      )}
      {confirmDialog}
    </Section>
  )
}
