import { type FormEvent, useState } from 'react'
import {
  api,
  type OrganizationAdmin,
  type OrganizationState,
  type OrganizationWorkspace,
  organizationPath,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Avatar } from '../ui/Avatar'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Table } from '../ui/Table'
import { OrganizationDefaults } from './OrganizationDefaults'
import { Alert, Loading, Section, SettingsTab, useAction } from './parts'

export function OrganizationTab({ workspace, email }: { workspace: number; email: string }) {
  const t = useT()
  const f = useFormat()
  const base = organizationPath(workspace)
  const state = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<OrganizationState>(base)
    return mine() ? answer : null
  }, [base])
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const [name, setName] = useState('')
  const [admin, setAdmin] = useState('')

  const run = (change: () => Promise<unknown>) => action.run(change).then((ok) => ok && state.reload())

  const create = (e: FormEvent) => {
    e.preventDefault()
    void run(async () => {
      await api(base, { method: 'POST', body: { name } })
      setName('')
    })
  }
  const grant = (address: string) =>
    run(async () => {
      await api(`${base}/admins`, { method: 'POST', body: { email: address } })
      setAdmin('')
    })
  const join = (w: OrganizationWorkspace) => run(() => api(`${base}/workspaces/${w.id}`, { method: 'PUT' }))
  const leave = async (w: OrganizationWorkspace) => {
    const yes = await confirm({
      title: t('settings.organization.removeWorkspaceQuestion', { name: w.name }),
      body: t('settings.organization.removeWorkspaceHelp'),
      confirmLabel: t('settings.organization.removeWorkspaceConfirm'),
      tone: 'danger',
    })
    if (yes) void run(() => api(`${base}/workspaces/${w.id}`, { method: 'DELETE' }))
  }
  const withdraw = async (a: OrganizationAdmin) => {
    const yes = await confirm({
      title: t('settings.organization.removeAdminQuestion', { name: a.name }),
      body: t('settings.organization.removeAdminHelp'),
      confirmLabel: t('settings.organization.removeAdminConfirm'),
      tone: 'danger',
    })
    if (yes) void run(() => api(`${base}/admins/${a.user_id}`, { method: 'DELETE' }))
  }

  const data = state.error ? undefined : (state.data ?? undefined)
  const organization = data?.organization ?? null
  const mineIsAdmin = data?.admins.some((a) => a.email.toLowerCase() === email.toLowerCase()) === true

  return (
    <SettingsTab
      title={t('settings.tabs.organization')}
      help={t('settings.organization.intro')}
      actions={
        <Button disabled={state.loading} onClick={state.reload}>
          {t('settings.organization.refresh')}
        </Button>
      }
    >
      <Alert error={state.error} />
      <Alert error={action.error} code={action.code} />
      {state.loading && !data && !state.error && <Loading lines={4} />}
      {data && !organization && (
        <Section title={t('settings.organization.createTitle')} help={t('settings.organization.createHelp')}>
          <form className="settings-form" onSubmit={create}>
            <div className="settings-form-row">
              <Field label={t('settings.organization.name')} required>
                <Input value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
              </Field>
              <Button type="submit" variant="primary" loading={action.busy}>
                {t('settings.organization.create')}
              </Button>
            </div>
          </form>
        </Section>
      )}
      {data && organization && (
        <>
          <Section title={t('settings.organization.workspacesTitle')} help={t('settings.organization.workspacesHelp')}>
            <Panel>
              <Table
                caption={t('settings.organization.workspacesCaption')}
                rows={data.workspaces}
                rowKey={(w: OrganizationWorkspace) => w.id}
                columns={[
                  {
                    key: 'name',
                    header: t('settings.organization.workspace'),
                    rowHeader: true,
                    cell: (w) => w.name,
                  },
                  {
                    key: 'state',
                    header: t('settings.organization.state'),
                    cell: (w) => (
                      <Badge tone={w.in_organization ? 'success' : 'neutral'} dot>
                        {t(w.in_organization ? 'settings.organization.member' : 'settings.organization.notMember')}
                      </Badge>
                    ),
                  },
                  {
                    key: 'action',
                    header: '',
                    cell: (w) => (
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={t('common.labelFor', {
                          label: t(w.in_organization ? 'settings.organization.remove' : 'settings.organization.add'),
                          name: w.name,
                        })}
                        disabled={action.busy}
                        onClick={() => (w.in_organization ? leave(w) : join(w))}
                      >
                        {t(w.in_organization ? 'settings.organization.remove' : 'settings.organization.add')}
                      </Button>
                    ),
                  },
                ]}
              />
            </Panel>
          </Section>
          {data.defaults && (
            <OrganizationDefaults
              key={`${data.defaults.storage_quota_workspace}/${data.defaults.storage_quota_user}/${data.defaults.workspace_creation}`}
              workspace={workspace}
              defaults={data.defaults}
              onSaved={state.reload}
            />
          )}
          <Section title={t('settings.organization.adminsTitle')} help={t('settings.organization.adminsHelp')}>
            <div className="settings-panel-body">
              <form
                className="settings-form"
                onSubmit={(e) => {
                  e.preventDefault()
                  void grant(admin)
                }}
              >
                <div className="settings-form-row">
                  <Field label={t('settings.organization.adminEmail')} required>
                    <Input
                      type="email"
                      value={admin}
                      onChange={(e) => setAdmin(e.target.value)}
                      autoComplete="off"
                      placeholder={t('settings.organization.adminEmailPlaceholder')}
                    />
                  </Field>
                  <Button type="submit" variant="primary" loading={action.busy}>
                    {t('settings.organization.grant')}
                  </Button>
                </div>
              </form>
              {!mineIsAdmin && (
                <div className="settings-actions">
                  <Button disabled={action.busy} onClick={() => grant(email)}>
                    {t('settings.organization.grantMe')}
                  </Button>
                </div>
              )}
              {data.admins.length === 0 && <p className="settings-muted">{t('settings.organization.noAdmins')}</p>}
              {data.admins.length > 0 && (
                <Panel>
                  <Rows label={t('settings.organization.adminsList')}>
                    {data.admins.map((a) => (
                      <Row
                        key={a.user_id}
                        leading={<Avatar name={a.name} size="sm" decorative />}
                        title={a.name}
                        detail={
                          <Details
                            items={[a.email, t('settings.organization.granted', { date: f.date(a.granted_at) })]}
                          />
                        }
                        actions={
                          <Button
                            variant="ghost"
                            size="sm"
                            aria-label={t('common.labelFor', {
                              label: t('settings.organization.removeAdmin'),
                              name: a.name,
                            })}
                            disabled={action.busy}
                            onClick={() => withdraw(a)}
                          >
                            {t('settings.organization.removeAdmin')}
                          </Button>
                        }
                      />
                    ))}
                  </Rows>
                </Panel>
              )}
            </div>
          </Section>
        </>
      )}
      {confirmDialog}
    </SettingsTab>
  )
}
