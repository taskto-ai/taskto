import { useState } from 'react'
import type { Workspace } from '../api'
import { appPath } from '../apps/route'
import { useFormat, useT } from '../i18n'
import { Link } from '../router'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { useOfflineData, useRuntime } from './hooks'
import type { Runtime } from './runtime'

export function ShellOutbox({
  user,
  workspaces,
  phone = false,
}: {
  user: number
  workspaces: Workspace[]
  phone?: boolean
}) {
  const { runtime } = useRuntime()
  if (!runtime || runtime.user !== user) return null
  return <Outbox key={runtime.user} runtime={runtime} workspaces={workspaces} phone={phone} />
}

function Outbox({ runtime, workspaces, phone }: { runtime: Runtime; workspaces: Workspace[]; phone: boolean }) {
  const t = useT()
  const f = useFormat()
  const [open, setOpen] = useState(false)
  const data = useOfflineData(runtime)
  const pending = data.items.filter((item) => item.state !== 'synced')
  const groups = new Map<string, typeof pending>()
  for (const item of pending) groups.set(item.scopeKey, [...(groups.get(item.scopeKey) ?? []), item])
  if (!pending.length) return null
  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        onClick={() => setOpen(true)}
        aria-label={t('offline.shellOutbox.open', { count: pending.length })}
      >
        {phone ? f.number(pending.length) : t('offline.shellOutbox.button', { count: pending.length })}
      </Button>
      <Dialog
        open={open}
        onClose={() => setOpen(false)}
        title={t('offline.shellOutbox.title')}
        description={t('offline.shellOutbox.description')}
      >
        <ul>
          {[...groups.entries()].map(([key, items]) => {
            const item = items[0]
            const workspace = workspaces.find((w) => w.id === item.workspace)
            const app = data.downloads.find((d) => d.key === key)
            const attention = items.filter((i) => i.state === 'attention').length
            return (
              <li key={key}>
                <Details
                  items={[
                    workspace ? (
                      <Link
                        key="app"
                        href={appPath(item.workspace, item.space, item.app)}
                        onClick={() => setOpen(false)}
                      >
                        {app?.name ?? t('offline.shellOutbox.unknownApp')}
                      </Link>
                    ) : (
                      t('offline.shellOutbox.unavailableApp')
                    ),
                    workspace?.name ?? t('offline.shellOutbox.unavailableWorkspace'),
                    t('offline.shellOutbox.waiting', { count: items.length }),
                    attention > 0 && t('offline.shellOutbox.attention', { count: attention }),
                  ]}
                />
              </li>
            )
          })}
        </ul>
      </Dialog>
    </>
  )
}
