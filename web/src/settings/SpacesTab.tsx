import { type FormEvent, useState } from 'react'
import { type AgentPolicy, agentPolicyPath, api, type Member, type Space, type SpaceMember, ws } from '../api'
import type { SpaceAccessRequest, SpaceAccessRequestList } from '../api.gen'
import { type T, useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { sameSession } from '../session'
import { Avatar } from '../ui/Avatar'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'
import { toast } from '../ui/Toast'
import { SpacePublications } from './PublicLinks'
import { Alert, Loading, Section, SettingsTab, useAction } from './parts'
import { holdsSpace, SpaceDeletion, useSpaceDeletion } from './SpaceDeletion'
import { SpaceHoldNote } from './SpaceHoldNote'
import { SpaceRetention } from './SpaceRetention'

type SpaceRole = SpaceMember['role']

function yourRole(t: T, role: string): string {
  if (role === 'owner') return t('settings.spaces.you.owner')
  if (role === 'viewer') return t('settings.spaces.you.viewer')
  return t('settings.spaces.you.editor')
}

export function SpacesTab({ workspace }: { workspace: number }) {
  const base = `${ws(workspace)}/spaces`
  const spaces = useLoad(
    () => api<{ spaces: Space[] }>(`${base}?all=true`).then((r) => r.spaces.filter((s) => s.kind === 'shared')),
    [base],
  )
  const requests = useLoad(
    () => api<SpaceAccessRequestList>(`${ws(workspace)}/space-access-requests`).then((r) => r.requests),
    [workspace],
  )
  const policy = useLoad(() => api<AgentPolicy>(agentPolicyPath(workspace)), [workspace])
  const [open, setOpen] = useState<number | null>(null)
  const space = spaces.data?.find((s) => s.id === open)
  const t = useT()

  return (
    <SettingsTab title={t('settings.spaces.title')} help={t('settings.help.spaces')}>
      <Panel plain>
        <CreateSpace
          base={base}
          onCreated={(id) => {
            setOpen(id)
            spaces.reload()
          }}
        />
      </Panel>
      <Alert error={spaces.error ?? requests.error} />
      {!spaces.data && !spaces.error && <Loading />}
      {spaces.data?.length === 0 && (
        <EmptyState title={t('settings.spaces.none')}>{t('settings.spaces.noneHelp')}</EmptyState>
      )}
      {spaces.data && spaces.data.length > 0 && (
        <Panel>
          <Rows label={t('settings.spaces.title')}>
            {spaces.data.map((s) => (
              <Row
                key={s.id}
                leading={<Avatar name={s.name} size="sm" shape="square" decorative />}
                title={s.name}
                detail={s.role ? yourRole(t, s.role) : t('settings.spaces.notMember')}
                status={
                  s.archived_at ? (
                    <Badge>{t('settings.spaces.archived')}</Badge>
                  ) : (
                    !!requests.data?.some((r) => r.space_id === s.id) && <Badge>{t('settings.spaces.requests')}</Badge>
                  )
                }
                actions={
                  <Button
                    size="sm"
                    aria-label={t('common.labelFor', { label: t('settings.spaces.manage'), name: s.name })}
                    onClick={() => setOpen(s.id)}
                  >
                    {t('settings.spaces.manage')}
                  </Button>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {spaces.data && <p className="settings-muted">{t('settings.spaces.privateNote')}</p>}
      {space && (
        <Dialog open onClose={() => setOpen(null)} title={space.name} size="lg">
          <SpaceSettings
            key={space.id}
            base={base}
            workspace={workspace}
            space={space}
            agentsDenied={policy.data?.denied_spaces.some((denied) => denied.id === space.id) === true}
            requests={requests.data?.filter((r) => r.space_id === space.id) ?? []}
            onChange={() => {
              spaces.reload()
              requests.reload()
            }}
          />
        </Dialog>
      )}
    </SettingsTab>
  )
}

function CreateSpace({ base, onCreated }: { base: string; onCreated: (id: number) => void }) {
  const t = useT()
  const [name, setName] = useState('')
  const action = useAction()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    let made: Space | undefined
    if (await action.run(async () => (made = await api<Space>(base, { method: 'POST', body: { name } })))) {
      setName('')
      if (made) onCreated(made.id)
    }
  }
  return (
    <form className="settings-form" onSubmit={submit}>
      <div className="settings-form-row">
        <Field label={t('settings.spaces.new')} required>
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={100}
            placeholder={t('settings.spaces.newPlaceholder')}
          />
        </Field>
        <Button type="submit" variant="primary" icon="plus" loading={action.busy}>
          {t('settings.spaces.create')}
        </Button>
      </div>
      <Alert error={action.error} />
    </form>
  )
}

function SpaceSettings({
  base,
  workspace,
  space,
  agentsDenied,
  requests,
  onChange,
}: {
  base: string
  workspace: number
  space: Space
  agentsDenied: boolean
  requests: SpaceAccessRequest[]
  onChange: () => void
}) {
  const url = `${base}/${space.id}`
  const t = useT()
  const [name, setName] = useState(space.name)
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const deletion = useSpaceDeletion(workspace, space.id)
  const locked = holdsSpace(deletion.data)
  const patch = async (body: object) => {
    if (await action.run(() => api(url, { method: 'PATCH', body }))) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      onChange()
    }
  }
  const rename = (e: FormEvent) => {
    e.preventDefault()
    patch({ name })
  }
  const archive = async () => {
    const yes = await confirm({
      title: t('settings.spaces.archiveQuestion', { name: space.name }),
      description: t('settings.spaces.archiveBody'),
      confirmLabel: t('settings.spaces.archiveConfirm'),
      tone: 'danger',
    })
    if (yes) patch({ archived: true })
  }

  return (
    <div className="settings-panel-body">
      <p className="settings-muted">{t('settings.spaces.manageHelp')}</p>
      {space.archived_at && <Notice tone="neutral">{t('settings.spaces.archivedHelp')}</Notice>}
      <SpaceHoldNote workspace={workspace} space={space.id} />
      {agentsDenied && (
        <p className="settings-muted">
          {t('settings.spaces.agentsDenied')}{' '}
          <Link href={routePath({ workspace, section: 'admin', item: 'agent-policy' })}>
            {t('settings.spaces.agentsDeniedLink')}
          </Link>
        </p>
      )}
      <form className="settings-form" onSubmit={rename}>
        <div className="settings-form-row">
          <Field label={t('settings.spaces.name')} required>
            <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} />
          </Field>
          <Button type="submit" disabled={action.busy || name.trim() === space.name}>
            {t('settings.spaces.rename')}
          </Button>
        </div>
      </form>
      <div className="settings-switch-row">
        <Switch
          label={t('settings.spaces.offlineDownloads')}
          checked={space.offline_downloads !== false}
          disabled={action.busy}
          onChange={async (e) => {
            const enabled = e.target.checked
            const same = sameSession()
            if (
              !enabled &&
              !(await confirm({
                title: t('settings.spaces.offlineOffQuestion'),
                body: t('settings.spaces.offlineOffBody'),
                confirmLabel: t('settings.spaces.offlineOffConfirm'),
                tone: 'danger',
              }))
            )
              return
            if (same()) patch({ offline_downloads: enabled })
          }}
        />
        <p className="settings-muted">{t('settings.spaces.offlineHelp')}</p>
      </div>
      <div className="settings-actions">
        {space.archived_at && !locked && (
          <Button icon="archive" disabled={action.busy} onClick={() => patch({ archived: false })}>
            {t('settings.spaces.unarchive')}
          </Button>
        )}
        {!space.archived_at && (
          <Button variant="danger" icon="archive" disabled={action.busy} onClick={archive}>
            {t('settings.spaces.archive')}
          </Button>
        )}
      </div>
      <Alert error={action.error} />
      <SpaceRetention workspace={workspace} space={space.id} name={space.name} />
      <SpaceDeletion
        workspace={workspace}
        space={space}
        deletion={deletion.data}
        error={deletion.error}
        onChange={() => {
          deletion.reload()
          onChange()
        }}
      />
      <SpaceMembers
        workspace={workspace}
        url={`${url}/members`}
        archived={space.archived_at !== null}
        requests={requests}
        onChange={onChange}
      />
      <SpacePublications workspace={workspace} space={space.id} />
      {confirmDialog}
    </div>
  )
}

function roleBody(role: SpaceRole, archived: boolean) {
  if (role === 'viewer') return 'settings.spaces.viewerBody'
  return archived ? 'settings.spaces.editorArchivedBody' : 'settings.spaces.editorBody'
}

function SpaceMembers({
  workspace,
  url,
  archived,
  requests,
  onChange,
}: {
  workspace: number
  url: string
  archived: boolean
  requests: SpaceAccessRequest[]
  onChange: () => void
}) {
  const members = useLoad(() => api<{ members: SpaceMember[] }>(url).then((r) => r.members), [url])
  const everyone = useLoad(
    () => api<{ members: Member[] }>(`${ws(workspace)}/members`).then((r) => r.members),
    [workspace],
  )
  const [adding, setAdding] = useState<{ user: string; role: SpaceRole }>({ user: '', role: 'editor' })
  const t = useT()
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const done = () => {
    members.reload()
    onChange()
  }

  const setRole = async (m: SpaceMember, role: SpaceRole) => {
    const same = sameSession()
    if (
      !(await confirm({
        title: t('settings.spaces.roleQuestion', { name: m.name }),
        body: t(roleBody(role, archived)),
        confirmLabel: t('settings.spaces.roleConfirm'),
      }))
    )
      return
    if (!same()) return
    if (await action.run(() => api(`${url}/${m.id}`, { method: 'PATCH', body: { role } }))) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      done()
    }
  }
  const remove = async (m: SpaceMember) => {
    const yes = await confirm({
      title: t('settings.spaces.removeQuestion', { name: m.name }),
      body: t('settings.spaces.removeBody', { name: m.name }),
      confirmLabel: t('settings.members.removeConfirm'),
      tone: 'danger',
    })
    if (yes && (await action.run(() => api(`${url}/${m.id}`, { method: 'DELETE' })))) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      done()
    }
  }
  const add = async (e: FormEvent) => {
    e.preventDefault()
    const ok = await action.run(() =>
      api(url, { method: 'POST', body: { user_id: Number(adding.user), role: adding.role } }),
    )
    if (ok) {
      setAdding((a) => ({ ...a, user: '' }))
      toast({ message: t('settings.general.saved'), tone: 'success' })
      done()
    }
  }
  const outside = everyone.data?.filter((p) => !members.data?.some((m) => m.id === p.id)) ?? []

  return (
    <Section title={t('settings.spaces.members')} help={t('settings.spaces.rolesHelp')} level={3}>
      <Alert error={members.error ?? everyone.error ?? action.error} />
      {!members.data && !members.error && <Loading lines={2} />}
      {members.data?.length === 0 && <p className="settings-muted">{t('settings.spaces.nobody')}</p>}
      {members.data && members.data.length > 0 && (
        <Panel>
          <Rows label={t('settings.spaces.spaceMembers')}>
            {members.data.map((m) => (
              <Row
                key={m.id}
                leading={<Avatar name={m.name} size="sm" decorative />}
                title={m.name}
                detail={m.email}
                actions={
                  <>
                    <Select
                      size="sm"
                      className="settings-role"
                      aria-label={t('settings.spaces.roleOf', { name: m.name })}
                      value={m.role}
                      disabled={action.busy}
                      onChange={(e) => setRole(m, e.target.value as SpaceRole)}
                    >
                      <option value="editor">{t('settings.spaces.roles.editor')}</option>
                      <option value="viewer">{t('settings.spaces.roles.viewer')}</option>
                    </Select>
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label={t('common.labelFor', { label: t('settings.spaces.removeMember'), name: m.name })}
                      disabled={action.busy}
                      onClick={() => remove(m)}
                    >
                      {t('settings.spaces.removeMember')}
                    </Button>
                  </>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {requests.length > 0 && (
        <Panel>
          <Rows label={t('settings.spaces.requests')}>
            {requests.map((request) => (
              <Row
                key={request.user_id}
                title={request.name}
                detail={request.email}
                actions={
                  <>
                    <Button size="sm" onClick={() => setAdding({ user: String(request.user_id), role: 'viewer' })}>
                      {t('settings.spaces.reviewRequest')}
                    </Button>
                    <Button
                      size="sm"
                      disabled={action.busy}
                      onClick={() =>
                        action
                          .run(() =>
                            api(`${url.replace(/\/members$/, '')}/access-requests/${request.user_id}`, {
                              method: 'DELETE',
                            }),
                          )
                          .then(done)
                      }
                    >
                      {t('settings.spaces.dismissRequest')}
                    </Button>
                  </>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {members.data && outside.length > 0 && (
        <form className="settings-form" onSubmit={add}>
          <div className="settings-form-row">
            <Field label={t('settings.spaces.addMember')} required>
              <Select value={adding.user} onChange={(e) => setAdding((a) => ({ ...a, user: e.target.value }))}>
                <option value="">{t('settings.spaces.choose')}</option>
                {outside.map((p) => (
                  <option key={p.id} value={p.id}>
                    {t('settings.spaces.person', { name: p.name, email: p.email })}
                  </option>
                ))}
              </Select>
            </Field>
            <Field label={t('settings.spaces.as')} className="settings-field-narrow">
              <Select
                value={adding.role}
                onChange={(e) => setAdding((a) => ({ ...a, role: e.target.value as SpaceRole }))}
              >
                <option value="editor">{t('settings.spaces.roles.editor')}</option>
                <option value="viewer">{t('settings.spaces.roles.viewer')}</option>
              </Select>
            </Field>
            <Button type="submit" icon="plus" loading={action.busy}>
              {t('settings.spaces.add')}
            </Button>
          </div>
        </form>
      )}
      {confirmDialog}
    </Section>
  )
}
