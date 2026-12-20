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
import { readDraftAgent, saveDraftAgent, startAgentDraft } from './agentDraft'

async function choices(workspace: number) {
  return (await api<AvailableAgents>(`${ws(workspace)}/agents/available`)).agents
}

export function useDraftAgent(workspace: number, base: string | null) {
  const t = useT()
  const [saved] = useState(() => (base === null ? null : readDraftAgent(base)))
  const [selection, setSelection] = useState<AvailableAgent | null>()
  const [refused, setRefused] = useState(false)
  const restored = useLoad(
    async () => (saved ? (await choices(workspace)).find((agent) => agent.id === saved) : undefined),
    [workspace, saved],
  )
  const agent = selection === undefined ? restored.data : selection
  const waiting = Boolean(saved && selection === undefined && restored.loading)
  const stale = refused || Boolean(saved && selection === undefined && !waiting && !agent)
  const choose = (next?: AvailableAgent) => {
    setSelection(next ?? null)
    setRefused(false)
    if (base !== null) saveDraftAgent(base, next?.id)
  }
  return {
    agent,
    choose,
    waiting,
    stale,
    id: () => {
      if (waiting) throw new DisplayError(t('app.loading'))
      if (stale) throw new DisplayError(restored.error ?? t('conversations.profile.stale'))
      return agent?.id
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
  current?: { title: string; icon: string }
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
      : (agent?.title ?? t('conversations.profile.standard'))
  const choose = (next?: AvailableAgent) => {
    setOpen(false)
    if (draft) draft.choose(next)
    else go(startAgentDraft(workspace, next?.id))
  }
  return (
    <>
      <Button
        className="ui-chat-toolbar-chip ui-chat-profile"
        icon={agentIcon(agent?.icon ?? '')}
        variant="ghost"
        size="sm"
        aria-haspopup="dialog"
        aria-label={draft ? t('conversations.profile.with', { title }) : t('conversations.profile.switch')}
        disabled={disabled}
        onClick={() => setOpen(true)}
      >
        {retry ? t('conversations.profile.new') : title}
      </Button>
      {open && <Choices workspace={workspace} draft={draft} choose={choose} close={() => setOpen(false)} />}
    </>
  )
}

function Choices({
  workspace,
  draft,
  choose,
  close,
}: {
  workspace: number
  draft?: ReturnType<typeof useDraftAgent>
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
              leading={<Icon name="conversations" />}
              title={t('conversations.profile.standard')}
              current={!!draft && !draft.agent && !draft.stale && !draft.waiting}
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
