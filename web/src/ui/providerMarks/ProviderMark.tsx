import type { ReactNode } from 'react'
import { Icon } from '../Icon'
import { type Maker, makerOfCli, markFiles } from './providers'
import './ProviderMark.css'

export type MarkSize = 16 | 20

export function ProviderMark({
  maker,
  size = 20,
  fallback = null,
}: {
  maker: Maker | null
  size?: MarkSize
  fallback?: ReactNode
}) {
  const files = maker && markFiles(maker)
  if (!files) return fallback
  return (
    <span className="ui-provider-mark" data-maker={maker} data-size={size} aria-hidden="true">
      {files.light === files.dark ? (
        <img src={files.light} alt="" draggable={false} />
      ) : (
        <>
          <img src={files.light} alt="" draggable={false} data-scheme="light" loading="lazy" />
          <img src={files.dark} alt="" draggable={false} data-scheme="dark" loading="lazy" />
        </>
      )}
    </span>
  )
}

export function AgentMark({ cli, size = 20 }: { cli: string | null | undefined; size?: MarkSize }) {
  return <ProviderMark maker={makerOfCli(cli)} size={size} fallback={<Icon name="terminal" size={size} />} />
}

export function AgentName({ cli, className, children }: { cli: string; className?: string; children: ReactNode }) {
  return (
    <span className={className ? `ui-agent-name ${className}` : 'ui-agent-name'}>
      <AgentMark cli={cli} size={16} />
      <bdi>{children}</bdi>
    </span>
  )
}
