import type { ReactNode } from 'react'
import { ws } from '../api'
import { WorkspaceAdmin } from '../apps/admin'
import { FirstMessage } from '../conversations/FirstMessage'
import { useT } from '../i18n'
import { Icon } from '../ui/Icon'
import { Row, Rows } from '../ui/Rows'
import { HomeCard } from './HomeCard'

export function HomeComposer({
  workspace,
  admin = false,
  setupExpected = false,
  suggestions,
}: {
  workspace: number
  admin?: boolean
  setupExpected?: boolean
  suggestions?: (fill: (text: string) => void, ready: boolean | undefined) => ReactNode
}) {
  const t = useT()
  return (
    <WorkspaceAdmin value={admin}>
      <FirstMessage
        workspace={workspace}
        base={`${ws(workspace)}/home`}
        className="ui-home-composer"
        heading={t('home.startChat')}
        setupHint="below"
        setupExpected={setupExpected}
        suggestions={suggestions}
      />
    </WorkspaceAdmin>
  )
}

export function Starters({ fill, pinned }: { fill: (text: string) => void; pinned: boolean }) {
  const t = useT()
  const tasks = [
    ['boards', 'plan'],
    ['apps', 'build'],
    ['file', 'draft'],
  ] as const
  return (
    <HomeCard title={t(pinned ? 'home.task' : 'home.examples')}>
      <Rows>
        {tasks.slice(0, pinned ? 2 : tasks.length).map(([icon, task]) => (
          <Row
            key={task}
            title={t(`home.${task}.title`)}
            leading={<Icon name={icon} size={18} />}
            onOpen={() => fill(t(`home.${task}.prompt`))}
          />
        ))}
      </Rows>
    </HomeCard>
  )
}
