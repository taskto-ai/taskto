import { type FormEvent, useState } from 'react'
import { type AgentPolicyGroup, type AgentPolicyGroups, ApiError, agentPolicyPath, api, errorText } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Link, routePath } from '../router'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import { Alert, FormActions, Loading, Section, useAction } from './parts'

export function AgentPolicyGroupsPanel({
  workspace,
  workspaceModels,
}: {
  workspace: number
  workspaceModels: string[]
}) {
  const t = useT()
  const path = `${agentPolicyPath(workspace)}/groups`
  const groups = useLoad(() => api<AgentPolicyGroups>(path), [path])
  const [gone, setGone] = useState<string | null>(null)
  const vanished = (message: string) => {
    setGone(message)
    groups.reload()
  }
  return (
    <Section title={t('settings.agentPolicy.groups.title')} help={t('settings.agentPolicy.groups.help')}>
      <Alert error={groups.error} />
      {gone && <Notice tone="warning">{gone}</Notice>}
      {groups.data === undefined && !groups.error && <Loading lines={3} />}
      {groups.data?.groups.length === 0 && (
        <EmptyState title={t('settings.agentPolicy.groups.none')}>
          {t('settings.agentPolicy.groups.noneHelp')}{' '}
          <Link href={routePath({ workspace, section: 'admin', item: 'members' })}>
            {t('settings.agentPolicy.groups.goToMembers')}
          </Link>
        </EmptyState>
      )}
      {groups.data?.groups.map((group) => (
        <GroupModels
          key={`${group.id}-${group.updated_at ?? ''}`}
          path={path}
          group={group}
          workspaceModels={workspaceModels}
          onGone={vanished}
          onSaved={() => {
            setGone(null)
            groups.reload()
          }}
        />
      ))}
    </Section>
  )
}

function GroupModels({
  path,
  group,
  workspaceModels,
  onGone,
  onSaved,
}: {
  path: string
  group: AgentPolicyGroup
  workspaceModels: string[]
  onGone: (message: string) => void
  onSaved: () => void
}) {
  const t = useT()
  const [text, setText] = useState(group.models.join('\n'))
  const { busy, error, code, run } = useAction()
  const send = (request: () => Promise<unknown>, saved: string) =>
    run(async () => {
      try {
        await request()
      } catch (err) {
        if (err instanceof ApiError && err.code === 'scim_group_not_found') {
          onGone(errorText(err))
          return
        }
        throw err
      }
      toast({ message: saved, tone: 'success' })
      onSaved()
    })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const models = text
      .split('\n')
      .map((line) => line.trim())
      .filter(Boolean)
    return send(
      () => api(`${path}/${group.id}`, { method: 'PUT', body: { models } }),
      models.length === 0
        ? t('settings.agentPolicy.groups.cleared', { name: group.name })
        : t('settings.agentPolicy.groups.saved', { name: group.name }),
    )
  }
  const clear = () =>
    send(
      () => api(`${path}/${group.id}`, { method: 'DELETE' }),
      t('settings.agentPolicy.groups.cleared', { name: group.name }),
    )
  const restricted = workspaceModels.length > 0
  return (
    <Panel plain>
      <form
        className="settings-form agent-policy-form"
        onSubmit={submit}
        aria-label={t('settings.agentPolicy.groups.formFor', { name: group.name })}
      >
        <h3 className="agent-policy-group-name">{group.name}</h3>
        <p className="settings-muted">{t('settings.agentPolicy.groups.people', { count: group.members })}</p>
        <Field
          label={t('settings.agentPolicy.groups.label', { name: group.name })}
          hint={t('settings.agentPolicy.groups.hint')}
        >
          <Textarea
            disabled={busy}
            rows={4}
            value={text}
            onChange={(e) => setText(e.target.value)}
            spellCheck={false}
            autoCapitalize="off"
            dir="ltr"
          />
        </Field>
        {group.models.length > 0 && (
          <ul className="agent-policy-group-models" aria-label={t('settings.agentPolicy.groups.listLabel')}>
            {group.models.map((model) => (
              <li key={model}>
                <code dir="ltr">{model}</code>
                {restricted && !workspaceModels.includes(model) && (
                  <Badge tone="warning" icon="alert">
                    {t('settings.agentPolicy.groups.noEffect')}
                  </Badge>
                )}
              </li>
            ))}
          </ul>
        )}
        <Alert error={error} code={code} />
        <FormActions>
          <Button type="submit" variant="primary" loading={busy}>
            {t('settings.agentPolicy.groups.save')}
          </Button>
          {group.models.length > 0 && (
            <Button disabled={busy} onClick={clear}>
              {t('settings.agentPolicy.groups.clear')}
            </Button>
          )}
        </FormActions>
      </form>
    </Panel>
  )
}
