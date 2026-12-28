import type { ComputerNode } from '../api'
import { useT } from '../i18n'
import { nodeCommand } from '../nodeCommand'
import { CopyButton } from '../settings/parts'
import './terminal.css'

export function NodeCommand({
  node,
  args,
  name,
  explain = true,
}: {
  node: ComputerNode
  args: string
  name: string
  explain?: boolean
}) {
  const t = useT()
  const full = nodeCommand(node, args)
  const text = full ?? `taskto node ${args}`
  return (
    <>
      <div className="desk-terminal-command">
        <code translate="no">{text}</code>
        <CopyButton size="sm" text={text} name={name} />
      </div>
      {explain && full && node.os === 'windows' && <p>{t('desk.computerTerminal.command.powershell')}</p>}
      {explain && !full && <p>{t('desk.computerTerminal.command.program', { computer: node.name })}</p>}
    </>
  )
}

export function TerminalCommand({ node, turn }: { node: ComputerNode; turn: 'on' | 'off' }) {
  const t = useT()
  return <NodeCommand node={node} args={`terminal ${turn}`} name={t(`desk.computerTerminal.command.${turn}`)} />
}
