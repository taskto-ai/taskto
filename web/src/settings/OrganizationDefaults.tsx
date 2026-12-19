import { type FormEvent, useState } from 'react'
import { api, type OrganizationDefaultValues, organizationPath, type ServerSettings, serverSettingsPath } from '../api'
import { type Key, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import {
  bytesOfDraft,
  CREATION_MODES,
  type InForce,
  modeInForce,
  quotaInForce,
  serverQuota,
  sizeDraft,
} from './defaultsInForce'
import { Alert, FormActions, Loading, Section, useAction } from './parts'
import { useSizeText } from './ServerValue'
import './OrganizationDefaults.css'

type Draft = { workspace: string; user: string; mode: string }

export function OrganizationDefaults({
  workspace,
  defaults,
  onSaved,
}: {
  workspace: number
  defaults: OrganizationDefaultValues
  onSaved: () => void
}) {
  const t = useT()
  const sizeText = useSizeText()
  const action = useAction()
  const server = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<ServerSettings>(serverSettingsPath(workspace))
    return mine() ? answer : null
  }, [workspace])
  const [draft, setDraft] = useState<Draft>({
    workspace: sizeDraft(defaults.storage_quota_workspace),
    user: sizeDraft(defaults.storage_quota_user),
    mode: defaults.workspace_creation,
  })

  const settings = server.error ? undefined : (server.data ?? undefined)
  const serverValue = (name: string) => settings?.settings.find((s) => s.name === name)?.value
  const serverWorkspace = serverQuota(serverValue('storage_quota_workspace'))
  const serverUser = serverQuota(serverValue('storage_quota_user'))
  const serverMode = serverValue('workspace_creation')
  const known = serverMode !== undefined && (CREATION_MODES as readonly string[]).includes(serverMode)

  const workspaceBytes = bytesOfDraft(draft.workspace)
  const userBytes = bytesOfDraft(draft.user)
  const valid = workspaceBytes !== null && userBytes !== null
  const changed =
    workspaceBytes !== defaults.storage_quota_workspace ||
    userBytes !== defaults.storage_quota_user ||
    draft.mode !== defaults.workspace_creation

  const quotaWords = (bytes: number) => (bytes === 0 ? t('settings.server.words.unlimited') : sizeText(bytes))
  const quotaHint = (bytes: number | null) =>
    bytes === null
      ? t('settings.server.sizeHint')
      : bytes === 0
        ? t('settings.organization.defaults.noDefault')
        : sizeText(bytes)
  const modeWords = (mode: string) => t(`settings.server.choice.${mode}` as Key)
  const sourceBadge = (force: InForce<unknown>) => (
    <Badge tone={force.source === 'organization' ? 'info' : 'neutral'} dot>
      {t(
        force.source === 'organization'
          ? 'settings.organization.defaults.fromOrganization'
          : 'settings.organization.defaults.fromServer',
      )}
    </Badge>
  )

  const save = (e: FormEvent) => {
    e.preventDefault()
    if (!valid || !changed) return
    const body: Partial<OrganizationDefaultValues> = {}
    if (workspaceBytes !== defaults.storage_quota_workspace) body.storage_quota_workspace = workspaceBytes
    if (userBytes !== defaults.storage_quota_user) body.storage_quota_user = userBytes
    if (draft.mode !== defaults.workspace_creation) body.workspace_creation = draft.mode
    void action
      .run(() => api(`${organizationPath(workspace)}/defaults`, { method: 'PATCH', body }))
      .then((ok) => {
        if (ok) onSaved()
      })
  }

  const quotaRow = (
    key: 'workspace' | 'user',
    label: string,
    help: string,
    serverBytes: number | null,
    draftBytes: number | null,
  ) => {
    const force = serverBytes !== null && draftBytes !== null ? quotaInForce(serverBytes, draftBytes) : undefined
    return (
      <li className="organization-defaults-row" key={key}>
        <Field
          label={label}
          hint={[help, quotaHint(draftBytes)].join(' ')}
          error={draftBytes === null ? t('settings.organization.defaults.sizeInvalid') : undefined}
        >
          <Input
            value={draft[key]}
            onChange={(e) => setDraft({ ...draft, [key]: e.target.value })}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            inputMode="text"
          />
        </Field>
        <dl className="organization-defaults-facts">
          <div>
            <dt>{t('settings.organization.defaults.server')}</dt>
            <dd>{serverBytes === null ? t('settings.organization.defaults.unknown') : quotaWords(serverBytes)}</dd>
          </div>
          <div>
            <dt>{t('settings.organization.defaults.inForce')}</dt>
            <dd>
              {force ? (
                <>
                  {quotaWords(force.value)} {sourceBadge(force)}
                </>
              ) : (
                t('settings.organization.defaults.unknown')
              )}
            </dd>
          </div>
        </dl>
      </li>
    )
  }

  const modeForce = known ? modeInForce(serverMode, draft.mode) : undefined

  return (
    <Section title={t('settings.organization.defaults.title')} help={t('settings.organization.defaults.help')}>
      <Alert error={server.error} />
      <Alert error={action.error} code={action.code} />
      {server.loading && !settings && !server.error && <Loading lines={3} />}
      {settings && (
        <Panel>
          <form className="organization-defaults" onSubmit={save}>
            <ul className="organization-defaults-rows">
              {quotaRow(
                'workspace',
                t('settings.organization.defaults.workspaceQuota'),
                t('settings.organization.defaults.workspaceQuotaHelp'),
                serverWorkspace,
                workspaceBytes,
              )}
              {quotaRow(
                'user',
                t('settings.organization.defaults.userQuota'),
                t('settings.organization.defaults.userQuotaHelp'),
                serverUser,
                userBytes,
              )}
              <li className="organization-defaults-row">
                <Field
                  label={t('settings.organization.defaults.creation')}
                  hint={t('settings.organization.defaults.creationHelp')}
                >
                  <Select value={draft.mode} onChange={(e) => setDraft({ ...draft, mode: e.target.value })}>
                    {CREATION_MODES.map((m) => (
                      <option key={m} value={m}>
                        {modeWords(m)}
                      </option>
                    ))}
                  </Select>
                </Field>
                <dl className="organization-defaults-facts">
                  <div>
                    <dt>{t('settings.organization.defaults.server')}</dt>
                    <dd>{known ? modeWords(serverMode) : t('settings.organization.defaults.unknown')}</dd>
                  </div>
                  <div>
                    <dt>{t('settings.organization.defaults.inForce')}</dt>
                    <dd>
                      {modeForce ? (
                        <>
                          {modeWords(modeForce.value)} {sourceBadge(modeForce)}
                        </>
                      ) : (
                        t('settings.organization.defaults.unknown')
                      )}
                    </dd>
                  </div>
                </dl>
              </li>
            </ul>
            <FormActions>
              <Button type="submit" variant="primary" loading={action.busy} disabled={!valid || !changed}>
                {t('settings.organization.defaults.save')}
              </Button>
            </FormActions>
          </form>
        </Panel>
      )}
    </Section>
  )
}
