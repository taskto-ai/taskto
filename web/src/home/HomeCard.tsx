import { type ReactNode, type Ref, useId } from 'react'
import { ButtonLink } from '../ui/Button'
import { Heading } from '../ui/Heading'
import { Panel } from '../ui/Panel'
import { Skeleton } from '../ui/Skeleton'

export function HomeCard({
  title,
  titleRef,
  action,
  className,
  busy,
  children,
}: {
  title: ReactNode
  titleRef?: Ref<HTMLHeadingElement>
  action?: ReactNode
  className?: string
  busy?: boolean
  children: ReactNode
}) {
  const id = useId()
  return (
    <Panel
      as="section"
      className={['ui-home-card', className].filter(Boolean).join(' ')}
      aria-labelledby={id}
      aria-busy={busy || undefined}
    >
      <div className="ui-home-card-head">
        <Heading level={2} size="subsection" id={id} ref={titleRef} tabIndex={titleRef ? -1 : undefined}>
          {title}
        </Heading>
        {action}
      </div>
      {children}
    </Panel>
  )
}

export function HomeCardLink({ href, label, children }: { href: string; label?: string; children: ReactNode }) {
  return (
    <ButtonLink size="sm" variant="ghost" edge="end" className="ui-home-card-link" href={href} aria-label={label}>
      {children}
    </ButtonLink>
  )
}

export function RowsSkeleton({ widths }: { widths: string[] }) {
  return (
    <div className="ui-home-rows-skeleton" aria-hidden="true">
      {widths.map((width) => (
        <Skeleton key={width} width={width} />
      ))}
    </div>
  )
}
