import { useState } from 'react'
import { agentIcon, agentScope, availableSkills } from '../agentProfiles'
import type { Conversation } from '../api'
import type { ConversationsConversationAgent } from '../api.gen'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { Markdown } from '../markdown'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'

export function ownerAgent(conversation?: Conversation) {
  return conversation?.role === 'owner' ? conversation.agent : undefined
}

export function AgentBadge({ conversation }: { conversation: Conversation }) {
  const agent = ownerAgent(conversation)
  return agent ? (
    <Badge icon={agentIcon(agent.icon)}>
      <bdi className="ui-chat-row-model">{agent.title}</bdi>
    </Badge>
  ) : null
}

export function SavedAgent({ agent, workspace }: { agent: ConversationsConversationAgent; workspace: number }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button
        size="sm"
        className="ui-chat-snapshot"
        icon={agentIcon(agent.icon)}
        aria-label={t('conversations.profile.details', { title: agent.title })}
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        {agent.title}
      </Button>
      {open && (
        <Dialog
          open
          title={agent.title}
          description={agentScope(t, agent.scope)}
          onClose={() => setOpen(false)}
          size="lg"
        >
          <div className="ui-chat-profile-body">
            <Notice tone="info">{t('conversations.profile.privacy')}</Notice>
            {agent.instructions && (
              <Panel plain>
                <Markdown text={agent.instructions} />
              </Panel>
            )}
            {agent.skills_mode === 'all' && <p>{t('settings.agents.all')}</p>}
            {agent.skills_mode === 'selected' && (
              <>
                <strong>{t('settings.agents.selected')}</strong>
                {agent.skill_ids?.length ? (
                  <SelectedSkills workspace={workspace} ids={agent.skill_ids} />
                ) : (
                  <p>{t('settings.agents.noSkills')}</p>
                )}
              </>
            )}
          </div>
        </Dialog>
      )}
    </>
  )
}
function SelectedSkills({ workspace, ids }: { workspace: number; ids: number[] }) {
  const t = useT()
  const list = useLoad(() => availableSkills(workspace), [workspace])
  const selected = list.data?.filter((skill) => ids.includes(skill.id))
  return (
    <>
      {list.loading && <p role="status">{t('app.loading')}</p>}
      {list.error ? (
        <Notice tone="danger">{list.error}</Notice>
      ) : selected?.length === 0 ? (
        <p>{t('settings.agents.noSkills')}</p>
      ) : (
        selected?.map((skill) => <p key={skill.id}>{`${skill.title} (/${skill.name})`}</p>)
      )}
    </>
  )
}
