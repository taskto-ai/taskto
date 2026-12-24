import { useState } from 'react'
import { api, type ScimTokenIssued, type ScimTokenStatus, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { toast } from '../ui/Toast'
import { Alert, CopyField, Loading, Section, useAction } from './parts'

export function scimBaseUrl(workspace: number): string {
  return `${window.location.origin}/scim/v2/workspaces/${workspace}`
}

export function ScimTokenPanel({ workspace }: { workspace: number }) {
  const t = useT()
  const path = `${ws(workspace)}/scim/token`
  const state = useLoad(() => api<ScimTokenStatus>(path), [path])
  const action = useAction()
  const waiting = action.busy || state.loading
  const [confirmDialog, confirm] = useConfirm()
  const [made, setMade] = useState<string | null>(null)
  const isSet = state.data?.token === 'set'
  const current = state.data?.id ?? ''

  const issue = async () => {
    if (isSet) {
      const yes = await confirm({
        title: t('settings.members.scim.replaceQuestion'),
        body: t('settings.members.scim.replaceHelp'),
        confirmLabel: t('settings.members.scim.replaceConfirm'),
        tone: 'danger',
      })
      if (!yes) return
    }
    let issued: ScimTokenIssued | undefined
    const ok = await action.run(async () => {
      issued = await api<ScimTokenIssued>(path, { method: 'POST', body: { current } })
    })
    if (ok && issued) {
      setMade(issued.value)
      toast({ message: t(isSet ? 'settings.members.scim.replaced' : 'settings.members.scim.created'), tone: 'success' })
    }
    state.reload()
  }

  const revoke = async () => {
    const yes = await confirm({
      title: t('settings.members.scim.revokeQuestion'),
      body: t('settings.members.scim.revokeHelp'),
      confirmLabel: t('settings.members.scim.revokeConfirm'),
      tone: 'danger',
    })
    if (!yes) return
    const ok = await action.run(() => api(path, { method: 'DELETE', body: { current } }))
    if (ok) {
      setMade(null)
      toast({ message: t('settings.members.scim.revoked'), tone: 'success' })
    }
    state.reload()
  }

  return (
    <Section title={t('settings.members.scim.title')} help={t('settings.members.scim.help')}>
      <Alert error={state.error ?? action.error} />
      {!state.data && !state.error && <Loading lines={1} />}
      {state.data && (
        <Panel padded className="settings-panel-body">
          <p className="settings-text">
            <Badge tone={isSet ? 'success' : 'neutral'} dot>
              {t(isSet ? 'settings.members.scim.statusSet' : 'settings.members.scim.statusNotSet')}
            </Badge>{' '}
            {t(isSet ? 'settings.members.scim.isSet' : 'settings.members.scim.notSet')}
          </p>
          <CopyField
            value={scimBaseUrl(workspace)}
            label={t('settings.members.scim.baseUrl')}
            name={t('settings.members.scim.baseUrl')}
          />
          <div className="settings-actions">
            <Button variant={isSet ? 'secondary' : 'primary'} loading={waiting} onClick={issue}>
              {t(isSet ? 'settings.members.scim.replace' : 'settings.members.scim.create')}
            </Button>
            {isSet && (
              <Button variant="ghost" disabled={waiting} onClick={revoke}>
                {t('settings.members.scim.revoke')}
              </Button>
            )}
          </div>
        </Panel>
      )}
      {made && (
        <Notice
          tone="warning"
          title={t('settings.members.scim.newTitle')}
          action={<Button onClick={() => setMade(null)}>{t('settings.members.scim.done')}</Button>}
        >
          <div className="settings-panel-body">
            <p className="settings-text">{t('settings.members.scim.newHelp')}</p>
            <CopyField
              value={made}
              label={t('settings.members.scim.tokenField')}
              name={t('settings.members.scim.tokenField')}
            />
          </div>
        </Notice>
      )}
      {confirmDialog}
    </Section>
  )
}
