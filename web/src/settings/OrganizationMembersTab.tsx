import { type FormEvent, useState } from 'react'
import {
  api,
  type Invite,
  type InviteCreated,
  type Member,
  type OrganizationMembers,
  type OrganizationView,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { Avatar } from '../ui/Avatar'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Email } from '../ui/Email'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { Table } from '../ui/Table'
import { inviteLink } from './MembersTab'
import { Alert, CopyField, day, Loading, Section, SettingsTab, useAction } from './parts'

type Role = Member['role']

export function OrganizationMembersTab({ me }: { me: number }) {
  const t = useT()
  const view = useLoad(() => api<OrganizationView>('/api/organization'), [])
  const [picked, setPicked] = useState<number | null>(null)
  const workspaces = view.error ? [] : (view.data?.workspaces ?? [])
  const current = workspaces.find((w) => w.id === picked) ?? workspaces[0]
  return (
    <SettingsTab title={t('settings.tabs.organization')} help={t('settings.organization.membersIntro')}>
      <Alert error={view.error} />
      {view.loading && !view.data && !view.error && <Loading lines={3} />}
      {view.data && !view.error && workspaces.length === 0 && (
        <EmptyState title={t('settings.organization.noWorkspaces')} />
      )}
      {current && (
        <>
          <Field label={t('settings.organization.pickWorkspace')}>
            <Select value={current.id} onChange={(e) => setPicked(Number(e.target.value))}>
              {workspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name}
                </option>
              ))}
            </Select>
          </Field>
          <WorkspaceMembers key={current.id} workspace={current.id} name={current.name} me={me} />
        </>
      )}
    </SettingsTab>
  )
}

function WorkspaceMembers({ workspace, name, me }: { workspace: number; name: string; me: number }) {
  const t = useT()
  const f = useFormat()
  const base = `/api/organization/workspaces/${workspace}`
  const members = useLoad(() => api<OrganizationMembers>(`${base}/members`).then((r) => r.members), [base])
  const invites = useLoad(() => api<{ invites: Invite[] }>(`${base}/invites`).then((r) => r.invites), [base])
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const [email, setEmail] = useState('')
  const [role, setRole] = useState<Role>('member')
  const [made, setMade] = useState<{ email: string; link: string; expires: string } | null>(null)

  const reload = () => {
    members.reload()
    invites.reload()
  }
  const change = (m: Member, to: Role) =>
    action
      .run(() => api(`${base}/members/${m.id}`, { method: 'PATCH', body: { role: to } }))
      .then((ok) => ok && reload())
  const askRole = async (m: Member, to: Role) => {
    if (to === m.role || action.busy) return
    const same = sameSession()
    const promoting = to === 'admin'
    const yes = await confirm({
      title: t(promoting ? 'settings.members.promoteQuestion' : 'settings.members.demoteQuestion', { name: m.name }),
      body: promoting ? t('settings.members.promoteBody') : t('settings.members.demoteBody', { name: m.name }),
      confirmLabel: t(promoting ? 'settings.members.promoteConfirm' : 'settings.members.demoteConfirm'),
      tone: promoting ? 'primary' : 'danger',
    })
    if (yes && same()) void change(m, to)
  }
  const askRemove = async (m: Member) => {
    const yes = await confirm({
      title: t('settings.members.removeQuestion', { name: m.name }),
      body: t('settings.members.removeHelp', { name: m.name }),
      confirmLabel: t('settings.members.removeConfirm'),
      tone: 'danger',
    })
    if (yes) void action.run(() => api(`${base}/members/${m.id}`, { method: 'DELETE' })).then((ok) => ok && reload())
  }
  const askWithdraw = async (i: Invite) => {
    const yes = await confirm({
      title: t('settings.members.withdrawQuestion', { email: i.email }),
      body: t('settings.members.withdrawHelp'),
      confirmLabel: t('settings.members.withdrawConfirm'),
      tone: 'danger',
    })
    if (yes) void action.run(() => api(`${base}/invites/${i.id}`, { method: 'DELETE' })).then((ok) => ok && reload())
  }
  const invite = async (e: FormEvent) => {
    e.preventDefault()
    let made: InviteCreated | undefined
    const ok = await action.run(async () => {
      made = await api<InviteCreated>(`${base}/invites`, { method: 'POST', body: { email, role } })
    })
    if (ok && made) {
      setMade({ email: made.email, link: inviteLink(made.token), expires: made.expires_at })
      setEmail('')
      reload()
    }
  }

  return (
    <>
      <Alert error={action.error} code={action.code} />
      <Section title={t('settings.members.invites')} help={t('settings.members.invitesHelp')}>
        <div className="settings-panel-body">
          <form className="settings-form" onSubmit={invite}>
            <div className="settings-form-row">
              <Field label={t('auth.email')} required>
                <Input
                  type="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  autoComplete="off"
                  placeholder={t('settings.members.emailPlaceholder')}
                />
              </Field>
              <Field label={t('settings.members.role')} className="settings-field-narrow">
                <Select value={role} onChange={(e) => setRole(e.target.value as Role)}>
                  <option value="member">{t('settings.members.roles.member')}</option>
                  <option value="admin">{t('settings.members.roles.admin')}</option>
                </Select>
              </Field>
              <Button type="submit" variant="primary" loading={action.busy}>
                {t('settings.members.invite')}
              </Button>
            </div>
          </form>
          {made && (
            <Notice tone="success" title={t('settings.members.inviteLink')}>
              <div className="settings-panel-body">
                <p className="settings-text">
                  {t.rich('settings.members.inviteMade', {
                    email: <strong>{made.email}</strong>,
                    date: day(made.expires),
                  })}
                </p>
                <CopyField value={made.link} label={t('settings.members.inviteLink')} />
              </div>
            </Notice>
          )}
          <Alert error={invites.error} />
          {invites.data?.length === 0 && <p className="settings-muted">{t('settings.members.noInvites')}</p>}
          {invites.data && invites.data.length > 0 && (
            <Panel>
              <Rows label={t('settings.members.pendingInvites')}>
                {invites.data.map((i) => (
                  <Row
                    key={i.id}
                    leading={<Avatar name={i.email} size="sm" decorative />}
                    title={i.email}
                    detail={
                      <Details
                        items={[
                          t(i.role === 'admin' ? 'settings.members.roles.admin' : 'settings.members.roles.member'),
                          t('settings.members.inviteExpires', { date: day(i.expires_at) }),
                        ]}
                      />
                    }
                    status={
                      <Badge tone="warning" dot>
                        {t('settings.members.pending')}
                      </Badge>
                    }
                    actions={
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={t('common.labelFor', {
                          label: t('settings.members.withdraw'),
                          name: t('settings.members.inviteFor', { email: i.email }),
                        })}
                        disabled={action.busy}
                        onClick={() => askWithdraw(i)}
                      >
                        {t('settings.members.withdraw')}
                      </Button>
                    }
                  />
                ))}
              </Rows>
            </Panel>
          )}
        </div>
      </Section>
      <Section label={t('settings.members.title')}>
        <Alert error={members.error} />
        {!members.data && !members.error && <Loading />}
        {members.data && !members.error && (
          <Panel>
            <Table
              caption={t('settings.organization.membersCaption', { name })}
              rows={members.data}
              rowKey={(m: Member) => m.id}
              columns={[
                {
                  key: 'person',
                  header: t('settings.members.person'),
                  cell: (m) => (
                    <span className="settings-person">
                      <Avatar name={m.name} size="sm" decorative />
                      <span className="settings-person-text">
                        <span className="settings-person-name">
                          {m.name}
                          {m.id === me && <Badge>{t('settings.members.youBadge')}</Badge>}
                          {m.disabled && <Badge tone="warning">{t('settings.members.disabled')}</Badge>}
                        </span>
                        <span className="settings-muted">
                          <Email address={m.email} />
                        </span>
                        <span className="settings-muted">{f.date(m.joined_at)}</span>
                      </span>
                    </span>
                  ),
                },
                {
                  key: 'role',
                  header: t('settings.members.role'),
                  cell: (m) => (
                    <Select
                      size="sm"
                      className="settings-role"
                      aria-label={t('settings.members.roleOf', { name: m.name })}
                      value={m.role}
                      disabled={m.id === me}
                      aria-busy={action.busy || undefined}
                      onChange={(e) => askRole(m, e.target.value as Role)}
                    >
                      <option value="member">{t('settings.members.roles.member')}</option>
                      <option value="admin">{t('settings.members.roles.admin')}</option>
                    </Select>
                  ),
                },
                {
                  key: 'actions',
                  header: t('settings.actionsColumn'),
                  hiddenHeader: true,
                  cell: (m) => (
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label={t('common.labelFor', { label: t('settings.members.removeConfirm'), name: m.name })}
                      disabled={action.busy}
                      onClick={() => askRemove(m)}
                    >
                      {t('settings.members.removeConfirm')}
                    </Button>
                  ),
                },
              ]}
            />
          </Panel>
        )}
      </Section>
      {confirmDialog}
    </>
  )
}
