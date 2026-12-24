import { useState } from 'react'
import { api, type ScimMappings, type Space, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { Alert, Loading, Section, useAction } from './parts'

type GroupMapping = ScimMappings['groups'][number]

export function ScimGroupsPanel({ workspace }: { workspace: number }) {
  const t = useT()
  const base = `${ws(workspace)}/scim/mappings`
  const mappings = useLoad(() => api<ScimMappings>(base), [base])
  const spaces = useLoad(
    () => api<{ spaces: Space[] }>(`${ws(workspace)}/spaces?all=true`).then((r) => r.spaces.filter(liveShared)),
    [workspace],
  )
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()

  const change = async (request: () => Promise<unknown>) => {
    const ok = await action.run(request)
    if (ok) toast({ message: t('settings.members.groups.saved'), tone: 'success' })
    mappings.reload()
  }

  const setRole = async (group: GroupMapping, role: string) => {
    if (role === '') return change(() => api(`${base}/${group.id}/role`, { method: 'DELETE' }))
    if (role === 'admin') {
      const yes = await confirm({
        title: t('settings.members.groups.adminQuestion', { name: group.name }),
        body: t('settings.members.groups.adminHelp'),
        confirmLabel: t('settings.members.groups.adminConfirm'),
        tone: 'danger',
      })
      if (!yes) return
    }
    return change(() => api(`${base}/${group.id}/role`, { method: 'PUT', body: { role } }))
  }

  const setSpace = (group: GroupMapping, space: number, role: string) =>
    change(() => api(`${base}/${group.id}/spaces/${space}`, { method: 'PUT', body: { role } }))

  const clearSpace = (group: GroupMapping, space: number) =>
    change(() => api(`${base}/${group.id}/spaces/${space}`, { method: 'DELETE' }))

  return (
    <Section title={t('settings.members.groups.title')} help={t('settings.members.groups.help')}>
      <Alert error={mappings.error ?? spaces.error ?? action.error} />
      {!mappings.data && !mappings.error && <Loading lines={2} />}
      {mappings.data?.groups.length === 0 && (
        <EmptyState title={t('settings.members.groups.none')}>{t('settings.members.groups.noneHelp')}</EmptyState>
      )}
      {mappings.data?.groups.map((group) => (
        <GroupCard
          key={group.id}
          group={group}
          spaces={spaces.data ?? []}
          busy={action.busy}
          onRole={(role) => setRole(group, role)}
          onSpace={(space, role) => setSpace(group, space, role)}
          onClear={(space) => clearSpace(group, space)}
        />
      ))}
      {confirmDialog}
    </Section>
  )
}

function liveShared(space: Space): boolean {
  return space.kind === 'shared' && !space.archived_at
}

function GroupCard({
  group,
  spaces,
  busy,
  onRole,
  onSpace,
  onClear,
}: {
  group: GroupMapping
  spaces: Space[]
  busy: boolean
  onRole: (role: string) => void
  onSpace: (space: number, role: string) => void
  onClear: (space: number) => void
}) {
  const t = useT()
  const free = spaces.filter((s) => !group.spaces.some((m) => m.space_id === s.id))
  const [space, setSpace] = useState('')
  const [role, setRole] = useState('viewer')
  const chosen = free.some((s) => String(s.id) === space) ? space : ''

  return (
    <Section
      title={group.name}
      level={3}
      actions={<Badge>{t('settings.members.groups.people', { count: group.members })}</Badge>}
    >
      <Panel padded className="settings-panel-body">
        <Field
          label={t('settings.members.groups.roleOf', { name: group.name })}
          hint={t('settings.members.groups.roleHelp')}
        >
          <Select
            size="sm"
            className="settings-role"
            value={group.role ?? ''}
            aria-busy={busy || undefined}
            onChange={(e) => onRole(e.target.value)}
          >
            <option value="">{t('settings.members.groups.noRole')}</option>
            <option value="member">{t('settings.members.roles.member')}</option>
            <option value="admin">{t('settings.members.roles.admin')}</option>
          </Select>
        </Field>
        {group.spaces.length > 0 && (
          <Rows label={t('settings.members.groups.spacesOf', { name: group.name })}>
            {group.spaces.map((m) => (
              <Row
                key={m.space_id}
                title={m.name}
                detail={m.archived ? t('settings.members.groups.archived') : undefined}
                actions={
                  <>
                    <Select
                      size="sm"
                      className="settings-role"
                      aria-label={t('settings.members.groups.spaceRole', { space: m.name, name: group.name })}
                      value={m.role}
                      aria-busy={busy || undefined}
                      onChange={(e) => onSpace(m.space_id, e.target.value)}
                    >
                      <option value="viewer">{t('settings.spaces.roles.viewer')}</option>
                      <option value="editor">{t('settings.spaces.roles.editor')}</option>
                    </Select>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      aria-label={t('settings.members.groups.removeSpace', { space: m.name, name: group.name })}
                      onClick={() => onClear(m.space_id)}
                    >
                      {t('settings.members.groups.remove')}
                    </Button>
                  </>
                }
              />
            ))}
          </Rows>
        )}
        {free.length > 0 && (
          <div className="settings-actions">
            <Select
              size="sm"
              aria-label={t('settings.members.groups.addSpaceTo', { name: group.name })}
              value={chosen}
              onChange={(e) => setSpace(e.target.value)}
            >
              <option value="">{t('settings.members.groups.chooseSpace')}</option>
              {free.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>
            <Select
              size="sm"
              aria-label={t('settings.members.groups.newSpaceRole', { name: group.name })}
              value={role}
              onChange={(e) => setRole(e.target.value)}
            >
              <option value="viewer">{t('settings.spaces.roles.viewer')}</option>
              <option value="editor">{t('settings.spaces.roles.editor')}</option>
            </Select>
            <Button
              size="sm"
              disabled={busy || chosen === ''}
              aria-label={t('settings.members.groups.addSpaceButton', { name: group.name })}
              onClick={() => {
                onSpace(Number(chosen), role)
                setSpace('')
              }}
            >
              {t('settings.members.groups.addSpace')}
            </Button>
          </div>
        )}
      </Panel>
    </Section>
  )
}
