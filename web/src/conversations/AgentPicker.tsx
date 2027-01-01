import { useState } from 'react'
import { agentIcon, agentScope } from '../agentProfiles'
import { api, DisplayError, ws } from '../api'
import type { AvailableAgent, AvailableAgents } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useNavigate } from '../router'
import { matchesSkill } from '../skillSearch'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Tooltip } from '../ui/Tooltip'
import { readDraftAgent, STANDARD_AGENT, saveDraftAgent, startAgentDraft } from './agentDraft'
import { DefaultAgent } from './NewChatDefaults'
import type { ConversationStartRequest } from './startConversation'

async function choices(workspace: number) {
  return (await api<AvailableAgents>(`${ws(workspace)}/agents/available`)).agents
}

export function useDraftAgent(workspace: number, base: string | null, preferred: number | null | undefined) {
  const t = useT()
  const [saved] = useState(() => (base === null ? null : readDraftAgent(base)))
  const [selection, setSelection] = useState<AvailableAgent | null>()
  const [refused, setRefused] = useState(false)
  const picked = selection !== undefined || Boolean(saved)
  const wanted = saved === STANDARD_AGENT ? null : (saved ?? preferred ?? null)
  const restored = useLoad(
    async () => ({ wanted, agent: wanted ? (await choices(workspace)).find((a) => a.id === wanted) : undefined }),
    [workspace, wanted],
  )
  const agent = selection === undefined ? (wanted ? restored.data?.agent : undefined) : selection
  const reading = restored.loading || (restored.data !== undefined && restored.data.wanted !== wanted)
  const waiting = selection === undefined && (wanted ? reading : !saved && preferred === undefined)
  const missing = Boolean(wanted && selection === undefined && !waiting && !agent)
  const stale = refused || (picked && missing)
  const unresolved = !picked && missing
  const choose = (next?: AvailableAgent) => {
    setSelection(next ?? null)
    setRefused(false)
    if (base !== null) saveDraftAgent(base, next?.id ?? STANDARD_AGENT)
  }
  return {
    agent,
    choose,
    picked,
    waiting,
    stale,
    unresolved,
    start: (): Pick<ConversationStartRequest, 'agent_id' | 'standard_agent'> => {
      if (!picked) return {}
      if (waiting) throw new DisplayError(t('app.loading'))
      if (stale) throw new DisplayError(restored.error ?? t('conversations.profile.stale'))
      return agent ? { agent_id: agent.id } : { standard_agent: true }
    },
    refuse: () => {
      setRefused(true)
      return new DisplayError(t('conversations.profile.stale'))
    },
    clear: () => {
      if (base !== null) saveDraftAgent(base)
    },
  }
}

export function AgentPicker({
  workspace,
  draft,
  disabled,
  current,
  retry,
}: {
  workspace: number
  draft?: ReturnType<typeof useDraftAgent>
  disabled?: boolean
  current?: { id?: number; title: string; icon: string }
  retry?: boolean
}) {
  const t = useT()
  const go = useNavigate()
  const [open, setOpen] = useState(false)
  const agent = draft ? draft.agent : current
  const title = draft?.waiting
    ? t('app.loading')
    : draft?.stale
      ? t('conversations.profile.unavailable')
      : draft?.unresolved
        ? t('conversations.profile.default')
        : (agent?.title ?? t('conversations.profile.standard'))
  const standard = !agent && !draft?.waiting && !draft?.stale && !draft?.unresolved
  const choose = (next?: AvailableAgent) => {
    setOpen(false)
    if (draft) draft.choose(next)
    else go(startAgentDraft(workspace, next?.id ?? STANDARD_AGENT))
  }
  return (
    <>
      <Tooltip content={title} describes={false}>
        <Button
          className="ui-chat-toolbar-chip ui-chat-profile"
          variant="ghost"
          size="sm"
          data-standard={standard || undefined}
          aria-haspopup="dialog"
          aria-label={draft ? t('conversations.profile.with', { title }) : t('conversations.profile.switch')}
          disabled={disabled}
          onClick={() => setOpen(true)}
        >
          <span className="ui-menu-button-text">
            <Icon name={agentIcon(agent?.icon ?? '')} size={16} />
            <span className="ui-menu-button-value">
              {retry ? t('conversations.profile.new') : standard ? t('conversations.profile.standardShort') : title}
            </span>
            <Icon name="chevron-down" size={16} />
          </span>
        </Button>
      </Tooltip>
      {open && (
        <Choices
          workspace={workspace}
          draft={draft}
          shown={
            retry || draft?.waiting || draft?.stale || draft?.unresolved || (agent && agent.id === undefined)
              ? undefined
              : { id: agent?.id ?? null, title }
          }
          choose={choose}
          close={() => setOpen(false)}
        />
      )}
    </>
  )
}

function Choices({
  workspace,
  draft,
  shown,
  choose,
  close,
}: {
  workspace: number
  draft?: ReturnType<typeof useDraftAgent>
  shown?: { id: number | null; title: string }
  choose: (next?: AvailableAgent) => void
  close: () => void
}) {
  const t = useT()
  const list = useLoad(() => choices(workspace), [workspace])
  const [query, setQuery] = useState('')
  const matches = list.data?.filter((agent) =>
    matchesSkill(query, agent.name, agent.title, agent.description, agentScope(t, agent.scope, agent.space_name)),
  )
  return (
    <Dialog
      open
      title={t(draft ? 'conversations.profile.pick' : 'conversations.profile.switch')}
      description={draft ? undefined : t('conversations.profile.switchHelp')}
      onClose={close}
    >
      <div className="ui-chat-profile-body">
        {draft?.stale && <Notice tone="warning">{t('conversations.profile.stale')}</Notice>}
        {shown && <DefaultAgent workspace={workspace} agent={shown} />}
        <Field label={t('conversations.profile.search')}>
          <Input
            type="search"
            onKeyDown={(e) => {
              if (e.key === 'Enter') e.preventDefault()
            }}
            data-autofocus
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        </Field>
        <Panel>
          <Rows label={t('settings.agents.title')}>
            <Row
              leading={<Icon name="agent" />}
              title={t('conversations.profile.standard')}
              current={!!draft && !draft.agent && !draft.stale && !draft.unresolved && !draft.waiting}
              onOpen={() => choose()}
            />
            {matches?.map((agent) => (
              <Row
                key={agent.id}
                leading={<Icon name={agentIcon(agent.icon)} />}
                title={agent.title}
                detail={<Details items={[agentScope(t, agent.scope, agent.space_name), agent.description]} />}
                current={draft?.agent?.id === agent.id}
                onOpen={() => choose(agent)}
              />
            ))}
          </Rows>
        </Panel>
        {list.loading && <p role="status">{t('app.loading')}</p>}
        {list.error ? (
          <Notice tone="danger" action={<Button onClick={list.reload}>{t('app.tryAgain')}</Button>}>
            {list.error}
          </Notice>
        ) : (
          matches?.length === 0 && (
            <p role="status">{t(query ? 'settings.agents.noMatches' : 'settings.agents.empty')}</p>
          )
        )}
      </div>
    </Dialog>
  )
}
