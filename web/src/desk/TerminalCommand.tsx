import type { ComputerNode } from '../api'
import { useT } from '../i18n'
import { nodeCommand } from '../nodeCommand'
import { CopyButton } from '../settings/parts'
import './terminal.css'

export function TerminalCommand({ node, turn }: { node: ComputerNode; turn: 'on' | 'off' }) {
  const t = useT()
  const args = `terminal ${turn}`
  const full = nodeCommand(node, args)
  const text = full ?? `taskto node ${args}`
  return (
    <>
      <div className="desk-terminal-command">
        <code translate="no">{text}</code>
        <CopyButton size="sm" text={text} name={t(`desk.computerTerminal.command.${turn}`)} />
      </div>
      {full && node.os === 'windows' && <p>{t('desk.computerTerminal.command.powershell')}</p>}
      {!full && <p>{t('desk.computerTerminal.command.program', { computer: node.name })}</p>}
    </>
  )
}
