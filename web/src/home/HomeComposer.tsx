import { type ReactNode, useEffect, useId, useState } from 'react'
import { ws } from '../api'
import { WorkspaceAdmin } from '../apps/admin'
import { FirstMessage } from '../conversations/FirstMessage'
import { useFormat, useT } from '../i18n'
import { Heading } from '../ui/Heading'
import { Icon } from '../ui/Icon'
import { Row, Rows } from '../ui/Rows'

export function HomeComposer({
  workspace,
  admin = false,
  suggestions,
}: {
  workspace: number
  admin?: boolean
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
        intro={<HomeDate />}
        setupHint
        suggestions={suggestions}
      />
    </WorkspaceAdmin>
  )
}

function HomeDate() {
  const f = useFormat()
  const [today, setToday] = useState(() => new Date())
  useEffect(() => {
    const next = new Date(today)
    next.setHours(24, 0, 0, 0)
    const timer = setTimeout(() => setToday(new Date()), Math.max(0, next.getTime() - Date.now()))
    return () => clearTimeout(timer)
  }, [today])
  return (
    <>
      <time className="ui-home-date" dateTime={today.toISOString()}>
        {new Intl.DateTimeFormat(f.locale, { weekday: 'long', month: 'long', day: 'numeric' }).format(today)}
      </time>
      <svg
        className="ui-home-plane"
        viewBox="0 0 345 130"
        fill="none"
        aria-hidden="true"
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeWidth="2"
      >
        <path
          d="M9 112C55 117 125 94 113 64C106 45 71 62 93 81S157 109 212 59"
          stroke="var(--color-text-muted)"
          strokeDasharray="4 7"
        />
        <circle cx="7" cy="112" r="5" fill="var(--color-node-edge)" />
        <g stroke="var(--color-on-accent)" strokeWidth="2.5">
          <path d="M191 44 324 11 282 107 248 78 225 93 226 65Z" fill="var(--color-accent)" />
          <path d="M225 93 226 65 324 11 239 72Z" fill="var(--color-node-edge)" />
          <path d="m225 93 14-21 9 6Z" fill="var(--color-on-accent)" />
          <path d="m239 72 85-61-42 96Z" fill="var(--color-accent)" />
          <path d="M191 44 324 11 226 65Z" fill="color-mix(in srgb, var(--color-accent) 40%, var(--color-paper))" />
        </g>
        <path d="m252 75 27 22 6-15m-79-35 21 11 25-14" stroke="var(--color-paper)" />
        <path d="m172 41-17-3m33-10-12-13m17 73-17 12m43 7-6 13M313 82l14-2m-18 12 11 5" stroke="var(--color-link)" />
      </svg>
    </>
  )
}

export function Starters({ fill, pinned }: { fill: (text: string) => void; pinned: boolean }) {
  const t = useT()
  const id = useId()
  const tasks = [
    ['boards', 'plan'],
    ['apps', 'build'],
    ['file', 'draft'],
  ] as const
  return (
    <section className="ui-home-section ui-home-starters" aria-labelledby={id}>
      <Heading level={2} id={id}>
        {t(pinned ? 'home.task' : 'home.examples')}
      </Heading>
      <Rows>
        {tasks.slice(0, pinned ? 2 : tasks.length).map(([icon, task]) => (
          <Row
            key={task}
            title={t(`home.${task}.title`)}
            leading={<Icon name={icon} />}
            onOpen={() => fill(t(`home.${task}.prompt`))}
            status={<Icon name="move" size={16} />}
          />
        ))}
      </Rows>
    </section>
  )
}
