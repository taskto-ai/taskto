import { type FormEvent, useState } from 'react'
import {
  AGENT_APPROVAL_CLASSES,
  AGENT_TOOL_CLASSES,
  type AgentPolicy,
  type AgentPolicyChanged,
  type AgentPolicySpaces,
  ApiError,
  agentPolicyPath,
  api,
  errorText,
} from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { Textarea } from '../ui/Textarea'
import { toast } from '../ui/Toast'
import './AgentPolicy.css'
import { AgentPolicyGroupsPanel } from './AgentPolicyGroups'
import { Alert, FormActions, Loading, SettingsTab, useAction } from './parts'

type Replacement = { workspace: number; policy: AgentPolicy; notice: string | null }

export function AgentPolicyTab({ workspace }: { workspace: number }) {
  const t = useT()
  const loaded = useLoad(() => api<AgentPolicy>(agentPolicyPath(workspace)), [workspace])
  const [replaced, setReplaced] = useState<Replacement | null>(null)
  const newer = replaced?.workspace === workspace ? replaced : null
  const policy = newer?.policy ?? loaded.data
  return (
    <SettingsTab title={t('settings.tabs.agentPolicy')} help={t('settings.agentPolicy.help')}>
      <Alert error={loaded.error} />
      {newer?.notice && <Notice tone="warning">{newer.notice}</Notice>}
      {policy === undefined && !loaded.error && <Loading lines={4} />}
      {policy && (
        <>
          <PolicyForm
            key={policy.version}
            workspace={workspace}
            policy={policy}
            onReplaced={(next, notice) => setReplaced({ workspace, policy: next, notice })}
          />
          <AgentPolicyGroupsPanel
            key={`groups-${workspace}`}
            workspace={workspace}
            workspaceModels={policy.allowed_models}
          />
        </>
      )}
    </SettingsTab>
  )
}

function PolicyForm({
  workspace,
  policy,
  onReplaced,
}: {
  workspace: number
  policy: AgentPolicy
  onReplaced: (policy: AgentPolicy, notice: string | null) => void
}) {
  const t = useT()
  const f = useFormat()
  const { busy, error, code, run } = useAction()
  const [classes, setClasses] = useState(() => new Set(policy.denied_classes))
  const [asked, setAsked] = useState(() => new Set(policy.approval_classes))
  const [models, setModels] = useState(() => policy.allowed_models.join('\n'))
  const [personalServices, setPersonalServices] = useState(policy.deny_personal_providers)
  const [personalLogins, setPersonalLogins] = useState(policy.deny_personal_cli_logins)
  const [allowAll, setAllowAll] = useState(policy.allow_all)
  const [deniedSpaces, setDeniedSpaces] = useState(() => new Set(policy.denied_spaces.map((space) => space.id)))
  const spaces = useLoad(() => api<AgentPolicySpaces>(`${agentPolicyPath(workspace)}/spaces`), [workspace])

  const toggleSpace = (id: number, on: boolean) =>
    setDeniedSpaces((current) => {
      const next = new Set(current)
      if (on) next.add(id)
      else next.delete(id)
      return next
    })

  const toggleIn = (setter: typeof setClasses) => (name: string, on: boolean) =>
    setter((current) => {
      const next = new Set(current)
      if (on) next.add(name)
      else next.delete(name)
      return next
    })
  const toggle = toggleIn(setClasses)
  const toggleAsked = toggleIn(setAsked)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body = {
      version: policy.version,
      denied_classes: AGENT_TOOL_CLASSES.filter((name) => classes.has(name)),
      approval_classes: AGENT_APPROVAL_CLASSES.filter((name) => asked.has(name)),
      allowed_models: models
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean),
      deny_personal_providers: personalServices,
      deny_personal_cli_logins: personalLogins,
      allow_all: allowAll,
      denied_spaces: deniedSpacesFor(policy, spaces.data, deniedSpaces),
    }
    const result: { saved: AgentPolicy | null } = { saved: null }
    const ok = await run(async () => {
      try {
        result.saved = await api<AgentPolicy>(agentPolicyPath(workspace), { method: 'PUT', body })
      } catch (err) {
        if (err instanceof ApiError && err.code === 'agent_policy_changed') {
          onReplaced((err.body as AgentPolicyChanged).current, errorText(err))
          return
        }
        throw err
      }
    })
    if (ok && result.saved) {
      onReplaced(result.saved, null)
      toast({ message: t('settings.agentPolicy.saved'), tone: 'success' })
    }
  }

  return (
    <Panel plain>
      <form className="settings-form agent-policy-form" onSubmit={submit}>
        <p className="settings-muted">{t('settings.agentPolicy.applies')}</p>
        <p className="settings-muted">
          {policy.updated_at
            ? t('settings.agentPolicy.updated', { when: f.dateTime(policy.updated_at) })
            : t('settings.agentPolicy.neverSaved')}
        </p>
        <fieldset className="settings-fieldset agent-policy-group">
          <legend>{t('settings.agentPolicy.tools.legend')}</legend>
          <p className="settings-muted">{t('settings.agentPolicy.tools.hint')}</p>
          {AGENT_TOOL_CLASSES.map((name) => (
            <Checkbox
              key={name}
              disabled={busy}
              checked={classes.has(name)}
              onChange={(e) => toggle(name, e.target.checked)}
              label={t(`settings.agentPolicy.classes.${name}` as Key)}
            />
          ))}
        </fieldset>
        <fieldset className="settings-fieldset agent-policy-group">
          <legend>{t('settings.agentPolicy.approvals.legend')}</legend>
          <p className="settings-muted">{t('settings.agentPolicy.approvals.hint')}</p>
          {AGENT_APPROVAL_CLASSES.map((name) => (
            <Checkbox
              key={name}
              disabled={busy}
              checked={asked.has(name)}
              onChange={(e) => toggleAsked(name, e.target.checked)}
              label={t(`settings.agentPolicy.approvals.classes.${name}` as Key)}
            />
          ))}
        </fieldset>
        <Field label={t('settings.agentPolicy.models.label')} hint={t('settings.agentPolicy.models.hint')}>
          <Textarea
            disabled={busy}
            rows={5}
            value={models}
            onChange={(e) => setModels(e.target.value)}
            spellCheck={false}
            autoCapitalize="off"
            dir="ltr"
          />
        </Field>
        <fieldset className="settings-fieldset agent-policy-group">
          <legend>{t('settings.agentPolicy.own.legend')}</legend>
          <Checkbox
            disabled={busy}
            checked={personalServices}
            onChange={(e) => setPersonalServices(e.target.checked)}
            label={t('settings.agentPolicy.own.services')}
          />
          <Checkbox
            disabled={busy}
            checked={personalLogins}
            onChange={(e) => setPersonalLogins(e.target.checked)}
            label={t('settings.agentPolicy.own.logins')}
          />
        </fieldset>
        <Field label={t('settings.agentPolicy.allowAll.label')} hint={t('settings.agentPolicy.allowAll.hint')}>
          <Select disabled={busy} value={allowAll} onChange={(e) => setAllowAll(e.target.value)}>
            <option value="owner_may">{t('settings.agentPolicy.allowAll.owner_may')}</option>
            <option value="never">{t('settings.agentPolicy.allowAll.never')}</option>
          </Select>
        </Field>
        <fieldset className="settings-fieldset agent-policy-group">
          <legend>{t('settings.agentPolicy.spaces.legend')}</legend>
          <p className="settings-muted">{t('settings.agentPolicy.spaces.hint')}</p>
          <Alert error={spaces.error} />
          {spaces.data === undefined && !spaces.error && <Loading lines={2} />}
          {spaces.data?.spaces.length === 0 && (
            <p className="settings-muted">{t('settings.agentPolicy.spaces.none')}</p>
          )}
          {spaces.data?.spaces.map((space) => (
            <Checkbox
              key={space.id}
              disabled={busy}
              checked={deniedSpaces.has(space.id)}
              onChange={(e) => toggleSpace(space.id, e.target.checked)}
              label={space.name}
            />
          ))}
        </fieldset>
        <Alert error={error} code={code} />
        <FormActions>
          <Button type="submit" variant="primary" loading={busy}>
            {t('settings.agentPolicy.save')}
          </Button>
        </FormActions>
      </form>
    </Panel>
  )
}

function deniedSpacesFor(
  policy: AgentPolicy,
  choices: AgentPolicySpaces | undefined,
  chosen: Set<number>,
): AgentPolicy['denied_spaces'] {
  const kept = policy.denied_spaces.filter((space) => chosen.has(space.id))
  const added = (choices?.spaces ?? [])
    .filter((space) => chosen.has(space.id) && !kept.some((k) => k.id === space.id))
    .map((space) => ({ id: space.id, generation: space.generation }))
  return [...kept, ...added]
}
