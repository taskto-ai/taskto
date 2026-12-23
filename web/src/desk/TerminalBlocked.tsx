import type { ComputerNode } from '../api'
import { useT } from '../i18n'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import type { Blocked } from './computerTerminals'
import { TerminalCommand } from './TerminalCommand'

export function TerminalBlocked({
  why,
  node,
  settings,
  busy,
  onAgain,
}: {
  why: Blocked
  node: ComputerNode
  settings?: { workspace: number; onOpen: () => void }
  busy: boolean
  onAgain: () => void
}) {
  const t = useT()
  return (
    <Notice
      tone={why === 'computer' || why === 'settings' ? 'info' : 'warning'}
      action={
        why !== 'server' && (
          <Button size="sm" loading={busy} onClick={onAgain}>
            {t('desk.computerTerminal.checkAgain')}
          </Button>
        )
      }
    >
      {t(`desk.computerTerminal.blocked.${why}`, { computer: node.name })}
      {why === 'computer' && <TerminalCommand node={node} turn="on" />}
      {why === 'settings' && settings && (
        <p>
          <Link
            href={routePath({ workspace: settings.workspace, section: 'settings', item: 'computers' })}
            onClick={settings.onOpen}
          >
            {t('desk.computerTerminal.openSettings')}
          </Link>
        </p>
      )}
    </Notice>
  )
}
