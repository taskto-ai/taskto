import { useState } from 'react'
import { type AssistantConsent, api, errorText, forAccount, type Me, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { AssistantGrant, restricted } from '../settings/AssistantGrant'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Page } from '../ui/Page'
import { PageHeader } from '../ui/PageHeader'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'
import '../settings/Settings.css'

export function AssistantConsentPage({ me }: { me: Me }) {
  const t = useT()
  const [query] = useState(() => window.location.search.slice(1))
  const [workspace, setWorkspace] = useState(me.workspaces[0]?.id)
  const [grant, setGrant] = useState(restricted)
  const [read, setRead] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const preview = useLoad(
    () =>
      api<AssistantConsent>('/api/me/assistant-consent', {
        method: 'POST',
        headers: forAccount(me.user.id),
        body: { query },
      }),
    [query, me.user.id],
  )
  const selected = me.workspaces.find((w) => w.id === workspace)
  const decide = async (allow: boolean) => {
    if (busy || !selected || !preview.data) return
    setBusy(true)
    try {
      const result = await api<AssistantConsent>(`${ws(selected.id)}/assistant-consent`, {
        method: 'POST',
        headers: forAccount(me.user.id),
        body: { query, allow, assistant: grant, read_conversations: read },
      })
      if (
        !result.redirect ||
        result.host !== preview.data.host ||
        result.name !== preview.data.name ||
        new URL(result.redirect).host !== result.host
      ) {
        setError(t('settings.tokens.invalidRequest'))
        setBusy(false)
        return
      }
      window.location.replace(result.redirect)
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }
  return (
    <Page layout="form">
      <PageHeader title={t('settings.tokens.connectAssistant')} help={me.user.email} />
      {preview.loading && <p>{t('app.loading')}</p>}
      {(preview.error || !selected) && (
        <Notice tone="danger">{preview.error || t('settings.tokens.invalidRequest')}</Notice>
      )}
      {preview.data && selected && (
        <Panel padded className="settings-panel-body">
          <div className="settings-form">
            <Notice tone="warning" title={preview.data.name}>
              <strong dir="ltr">{preview.data.host}</strong>
              <p>{t('settings.tokens.oauthWarning')}</p>
            </Notice>
            <Field label={t('settings.tokens.workspace')}>
              <Select
                value={selected.id}
                disabled={busy}
                onChange={(e) => {
                  setWorkspace(Number(e.target.value))
                  setGrant(restricted)
                  setRead(false)
                }}
              >
                {me.workspaces.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name}
                  </option>
                ))}
              </Select>
            </Field>
            <Switch
              label={t('settings.tokens.readConversations')}
              disabled={busy}
              checked={read}
              onChange={(e) => setRead(e.target.checked)}
            />
            <p className="settings-muted">{t('settings.tokens.readConversationsHint')}</p>
            <AssistantGrant
              value={grant}
              admin={selected.role === 'admin'}
              onChange={setGrant}
              disabled={busy}
              fixedHost
            />
            {error && <Notice tone="danger">{error}</Notice>}
            <div className="settings-actions">
              <Button variant="primary" disabled={busy} onClick={() => void decide(true)}>
                {t('settings.tokens.allowReads')}
              </Button>
              <Button disabled={busy} onClick={() => void decide(false)}>
                {t('common.cancel')}
              </Button>
            </div>
          </div>
        </Panel>
      )}
    </Page>
  )
}
