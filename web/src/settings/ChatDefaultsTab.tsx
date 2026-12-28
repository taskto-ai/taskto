import { type ReactNode, useId } from 'react'
import { type ActivityDisplay, api, type ChatPreferences, type CliPermission, type Effort, ws } from '../api'
import type { AvailableAgents } from '../api.gen'
import { type ChatPreferencesChange, saveChatPreferences, useChatPreferences } from '../chatPreferences'
import { EFFORTS } from '../conversations/EffortChip'
import type { ModelEntry, ModelProvider } from '../conversations/ModelPicker'
import { stateOf, withoutComputers } from '../conversations/modelReadiness'
import { DefaultNotes, useAllowAllQuestion } from '../conversations/NewChatDefaults'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import { AboutTip, Alert, Loading, Section, SettingsTab, useAction } from './parts'
import './ChatDefaults.css'

const ACTIVITIES: readonly ActivityDisplay[] = ['collapsed', 'while_working', 'hidden']

export function ChatDefaultsTab({ workspace }: { workspace: number }) {
  const t = useT()
  const preferences = useChatPreferences(workspace)
  const saved = preferences.data
  return (
    <SettingsTab title={t('settings.chatDefaults.title')} help={t('settings.chatDefaults.help')}>
      {!saved && !preferences.error && <Loading />}
      {preferences.error && (
        <Notice
          tone="danger"
          action={
            <Button size="sm" onClick={preferences.reload}>
              {t('app.tryAgain')}
            </Button>
          }
        >
          {preferences.error}
        </Notice>
      )}
      {saved && <Choices workspace={workspace} saved={saved} />}
    </SettingsTab>
  )
}

function Choices({ workspace, saved }: { workspace: number; saved: ChatPreferences }) {
  const t = useT()
  const action = useAction()
  const question = useAllowAllQuestion()
  const [dialog, confirm] = useConfirm()
  const agents = useLoad(
    () => api<AvailableAgents>(`${ws(workspace)}/agents/available`).then((r) => r.agents),
    [workspace],
  )
  const providers = useLoad(
    () => api<{ providers: ModelProvider[] }>(`${ws(workspace)}/models`).then((r) => r.providers),
    [workspace],
  )
  const save = async (change: ChatPreferencesChange) => {
    if (await action.run(() => saveChatPreferences(workspace, change)))
      toast({ message: t('settings.chatDefaults.saved'), tone: 'success' })
  }
  const savePermission = async (permission: CliPermission) => {
    if (permission === 'allow_all' && !(await confirm(question))) return
    await save({ cli_permissions: permission })
  }
  const agentListed = saved.agent_id === null || agents.data?.some((agent) => agent.id === saved.agent_id)
  return (
    <>
      <Alert error={action.error ?? agents.error ?? providers.error} />
      <DefaultNotes notes={saved.effective.notes} workspace={workspace} linked={false} />
      <Section title={t('settings.chatDefaults.newChats')}>
        <Panel plain className="settings-panel-body chat-defaults">
          <Choice label={t('settings.chatDefaults.agent.label')} about={t('settings.chatDefaults.agent.about')}>
            {(id) => (
              <Select
                id={id}
                disabled={action.busy}
                value={saved.agent_id ?? ''}
                onChange={(e) => void save({ agent_id: Number(e.target.value) || null })}
              >
                <option value="">{t('conversations.profile.standard')}</option>
                {!agentListed && (
                  <option value={saved.agent_id ?? ''}>
                    {agents.loading ? t('app.loading') : t('settings.chatDefaults.agent.unavailable')}
                  </option>
                )}
                {agents.data?.map((agent) => (
                  <option key={agent.id} value={agent.id}>
                    {agent.title}
                  </option>
                ))}
              </Select>
            )}
          </Choice>
          <Choice label={t('settings.chatDefaults.model.label')} about={t('settings.chatDefaults.model.about')}>
            {(id) => (
              <ModelSelect
                id={id}
                saved={saved}
                providers={providers.data}
                disabled={action.busy}
                onChange={(model) => void save({ model })}
              />
            )}
          </Choice>
          <Choice label={t('settings.chatDefaults.effort.label')} about={t('settings.chatDefaults.effort.about')}>
            {(id) => (
              <Select
                id={id}
                disabled={action.busy}
                value={saved.effort ?? ''}
                onChange={(e) => void save({ effort: (e.target.value || null) as Effort | null })}
              >
                <option value="">{t('conversations.effort.optionDefault')}</option>
                {EFFORTS.map((effort) => (
                  <option key={effort} value={effort}>
                    {effort === 'low'
                      ? t('conversations.effort.optionLow')
                      : effort === 'medium'
                        ? t('conversations.effort.optionMedium')
                        : t('conversations.effort.optionHigh')}
                  </option>
                ))}
              </Select>
            )}
          </Choice>
          <Choice
            label={t('settings.chatDefaults.permissions.label')}
            about={t('settings.chatDefaults.permissions.about')}
            note={
              saved.effective.cli_permissions === 'allow_all' && (
                <Notice tone="warning">{t('settings.chatDefaults.permissions.on')}</Notice>
              )
            }
          >
            {(id) => (
              <Select
                id={id}
                disabled={action.busy}
                value={saved.cli_permissions}
                onChange={(e) => void savePermission(e.target.value as CliPermission)}
              >
                <option value="ask">{t('settings.chatDefaults.permissions.ask')}</option>
                <option value="allow_all">
                  {t(
                    saved.cli_permissions === 'allow_all' && saved.effective.cli_permissions === 'ask'
                      ? 'settings.chatDefaults.permissions.allowAllNotInForce'
                      : 'settings.chatDefaults.permissions.allowAll',
                  )}
                </option>
              </Select>
            )}
          </Choice>
        </Panel>
      </Section>
      <Section title={t('settings.chatDefaults.everyChat')}>
        <Panel plain className="settings-panel-body chat-defaults">
          <Choice label={t('settings.chatDefaults.activity.label')} about={t('settings.chatDefaults.activity.about')}>
            {(id) => (
              <Select
                id={id}
                disabled={action.busy}
                value={saved.agent_activity}
                onChange={(e) => void save({ agent_activity: e.target.value as ActivityDisplay })}
              >
                {ACTIVITIES.map((activity) => (
                  <option key={activity} value={activity}>
                    {t(`settings.chatDefaults.activity.${activity}`)}
                  </option>
                ))}
              </Select>
            )}
          </Choice>
        </Panel>
      </Section>
      {dialog}
    </>
  )
}

function Choice({
  label,
  about,
  note,
  children,
}: {
  label: string
  about: string
  note?: ReactNode
  children: (id: string) => ReactNode
}) {
  const id = useId()
  return (
    <div className="chat-default">
      <span className="chat-default-name">
        <label htmlFor={id}>{label}</label>
        <AboutTip name={label}>
          <p>{about}</p>
        </AboutTip>
      </span>
      {children(id)}
      {note && <div className="chat-default-note">{note}</div>}
    </div>
  )
}

const keyOf = (provider: string, model: string) => JSON.stringify([provider, model])

function ModelSelect({
  id,
  saved,
  providers,
  disabled,
  onChange,
}: {
  id: string
  saved: ChatPreferences
  providers: ModelProvider[] | undefined
  disabled: boolean
  onChange: (model: ChatPreferences['model']) => void
}) {
  const t = useT()
  const current = saved.model && keyOf(saved.model.provider, saved.model.model_id)
  const groups = withoutComputers(providers ?? []).map((provider) => {
    const offered = new Set(provider.models.map((m) => m.id))
    const listed = (provider.listed ?? []).filter((m) => !offered.has(m.id))
    return { provider, models: [...provider.models, ...listed] }
  })
  const nameOf = (provider: ModelProvider, model: ModelEntry) =>
    provider.scope === 'cli'
      ? t('conversations.model.cliOption', { provider: provider.name, model: model.name })
      : model.name
  const find = (model: ChatPreferences['model']) => {
    const group = groups.find((g) => g.provider.provider === model?.provider)
    const entry = group?.models.find((m) => m.id === model?.model_id)
    return group && entry && nameOf(group.provider, entry)
  }
  const automatic = saved.model === null ? find(saved.effective.model) : undefined
  return (
    <Select
      id={id}
      disabled={disabled}
      value={current ?? ''}
      onChange={(e) => {
        if (!e.target.value) return onChange(null)
        const [provider, model_id] = JSON.parse(e.target.value) as [string, string]
        onChange({ provider, model_id })
      }}
    >
      <option value="">
        {automatic
          ? t('settings.chatDefaults.model.automaticNow', { model: automatic })
          : t('settings.chatDefaults.model.automatic')}
      </option>
      {saved.model && !find(saved.model) && (
        <option value={current ?? ''}>
          {providers
            ? t('conversations.model.unavailable', { model: saved.model.model_id, provider: saved.model.provider })
            : saved.model.model_id}
        </option>
      )}
      {groups
        .filter((g) => g.models.length > 0)
        .map(({ provider, models }) => (
          <optgroup key={provider.provider} label={provider.name}>
            {models.map((model) => (
              <option
                key={model.id}
                value={keyOf(provider.provider, model.id)}
                disabled={stateOf(provider, model) !== 'ready'}
              >
                {nameOf(provider, model)}
              </option>
            ))}
          </optgroup>
        ))}
    </Select>
  )
}
