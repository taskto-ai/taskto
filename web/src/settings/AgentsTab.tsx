import { useState } from 'react'
import { agentIcon, agentScope } from '../agentProfiles'
import { api, type SkillScope, type Space, ws } from '../api'
import type { AgentProfile, AgentProfileList } from '../api.gen'
import { startAgentDraft } from '../conversations/agentDraft'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useNavigate } from '../router'
import { matchesSkill } from '../skillSearch'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import { AgentDialog } from './AgentDialog'
import type { Scope } from './areas'
import { Alert, Loading, Section, SettingsTab, useAction } from './parts'

export function AgentsTab({ workspace, scope }: { workspace: number; scope: Scope }) {
  const t = useT()
  const [query, setQuery] = useState('')
  const admin = scope === 'workspace'
  const spaces = useLoad(
    async () => (admin ? [] : (await api<{ spaces: Space[] }>(`${ws(workspace)}/spaces`)).spaces),
    [workspace, admin],
  )
  const props = { workspace, query }
  return (
    <SettingsTab title={t('settings.agents.title')} help={t('settings.agents.help')}>
      <div className="settings-form" key={workspace}>
        <Field label={t('settings.agents.search')}>
          <Input type="search" value={query} onChange={(e) => setQuery(e.target.value)} />
        </Field>
        {!admin && (
          <>
            <Group {...props} scope="user" manage />
            <Alert error={spaces.error} />
            {spaces.loading && <Loading />}
            {spaces.data
              ?.filter((s) => s.kind === 'shared' && s.access !== 'none')
              .map((space) => (
                <Group
                  key={space.id}
                  {...props}
                  scope="space"
                  space={space}
                  manage={space.access === 'write' && !space.archived_at}
                />
              ))}
          </>
        )}
        <Group {...props} scope="workspace" manage={admin} />
      </div>
    </SettingsTab>
  )
}

function Group({
  workspace,
  query,
  scope,
  space,
  manage,
}: {
  workspace: number
  query: string
  scope: SkillScope
  space?: Space
  manage: boolean
}) {
  const t = useT()
  const go = useNavigate()
  const base =
    scope === 'user'
      ? `/api/me/workspaces/${workspace}/agents`
      : space
        ? `${ws(workspace)}/spaces/${space.id}/agents`
        : `${ws(workspace)}/agents`
  const name = agentScope(t, scope, space?.name)
  const audience = t(`settings.agents.${scope}Audience`)
  const list = useLoad(async () => (await api<AgentProfileList>(base)).agents, [base])
  const [open, setOpen] = useState<AgentProfile | 'new' | null>(null)
  const action = useAction()
  const [dialog, confirm] = useConfirm()
  const busy = action.busy || list.loading || !!list.error
  const change = async (profile: AgentProfile, enabled?: boolean) => {
    if (
      enabled === undefined &&
      !(await confirm({
        title: t('settings.agents.confirm', { name: profile.title }),
        body: t('settings.agents.consequence'),
        confirmLabel: t('settings.agents.remove'),
        tone: 'danger',
      }))
    )
      return
    await action.run(() =>
      api(
        `${base}/${profile.id}`,
        enabled === undefined ? { method: 'DELETE' } : { method: 'PATCH', body: { enabled } },
      ),
    )
    list.reload()
  }
  const matches = list.data?.filter((a) => matchesSkill(query, name, a.title, a.name, a.description))
  return (
    <Section
      title={name}
      help={audience}
      actions={
        manage && (
          <Button icon="plus" size="sm" disabled={busy} onClick={() => setOpen('new')}>
            {t('settings.agents.add')}
          </Button>
        )
      }
    >
      <Alert error={list.error ?? action.error} />
      {list.error ? (
        <Button onClick={list.reload}>{t('app.tryAgain')}</Button>
      ) : !matches ? (
        <Loading lines={2} />
      ) : !matches.length ? (
        <p className="settings-muted">{t(list.data?.length ? 'settings.agents.noMatches' : 'settings.agents.empty')}</p>
      ) : (
        <Panel>
          <Rows label={name}>
            {matches.map((agent) => {
              const label = (text: string) => t('common.labelFor', { label: text, name: agent.title })
              return (
                <Row
                  key={agent.id}
                  leading={<Icon name={agentIcon(agent.icon)} />}
                  title={agent.title}
                  detail={<Details items={[agent.name, agent.description]} />}
                  status={!agent.enabled && <Badge tone="neutral">{t('settings.agents.disabled')}</Badge>}
                  actions={
                    <>
                      {agent.enabled && (
                        <Button
                          size="sm"
                          disabled={busy}
                          aria-label={label(t('conversations.profile.new'))}
                          onClick={() => go(startAgentDraft(workspace, agent.id))}
                        >
                          {t('conversations.profile.new')}
                        </Button>
                      )}
                      {manage && (
                        <Switch
                          label={t('settings.agents.enabled')}
                          aria-label={label(t('settings.agents.enabled'))}
                          checked={agent.enabled}
                          disabled={busy}
                          onChange={(e) => change(agent, e.target.checked)}
                        />
                      )}
                      <Button
                        size="sm"
                        aria-label={label(t(manage ? 'settings.skills.edit' : 'settings.skills.view'))}
                        disabled={busy}
                        onClick={() => setOpen(agent)}
                      >
                        {t(manage ? 'settings.skills.edit' : 'settings.skills.view')}
                      </Button>
                      {manage && (
                        <Button
                          variant="ghost"
                          size="sm"
                          aria-label={label(t('settings.agents.remove'))}
                          disabled={busy}
                          onClick={() => change(agent)}
                        >
                          {t('settings.agents.remove')}
                        </Button>
                      )}
                    </>
                  }
                />
              )
            })}
          </Rows>
        </Panel>
      )}
      {open && (manage || open !== 'new') && (
        <AgentDialog
          key={String(manage)}
          workspace={workspace}
          base={base}
          scope={scope}
          spaceId={space?.id}
          audience={`${name} — ${audience}`}
          profile={open === 'new' ? undefined : open}
          manage={manage}
          close={() => setOpen(null)}
          saved={() => {
            setOpen(null)
            list.reload()
          }}
        />
      )}
      {dialog}
    </Section>
  )
}
