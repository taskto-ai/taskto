import { useState } from 'react'
import {
  api,
  type CLIWorkerTurns,
  cliWorkerTurnsPath,
  ME_STALE,
  type WorkspaceDirectory,
  type WorkspaceDirectoryEntry,
  workspaceDirectoryPath,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Table } from '../ui/Table'
import { Alert, Loading, SettingsTab } from './parts'
import { WorkerTurns } from './WorkerTurns'
import { CancelWorkspaceDeletionDialog, DeleteWorkspaceDialog, PendingDeletion } from './WorkspaceDeletion'

export function WorkspaceDirectoryTab({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const [asking, setAsking] = useState<{ kind: 'delete' | 'cancel'; entry: WorkspaceDirectoryEntry } | null>(null)
  const directory = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<WorkspaceDirectory>(workspaceDirectoryPath(workspace))
    return mine() ? answer : null
  }, [workspace])
  const turns = useLoad(() => api<CLIWorkerTurns>(cliWorkerTurnsPath(workspace)), [workspace])
  const reload = () => {
    directory.reload()
    turns.reload()
  }
  const done = () => {
    setAsking(null)
    reload()
    window.dispatchEvent(new Event(ME_STALE))
  }
  const rows =
    directory.error || directory.loading
      ? undefined
      : directory.data?.workspaces.map((entry, index) => ({ ...entry, index }))
  return (
    <SettingsTab
      title={t('settings.tabs.workspaceDirectory')}
      help={t('settings.workspaceDirectory.intro')}
      actions={
        <Button disabled={directory.loading} onClick={reload}>
          {t('settings.workspaceDirectory.refresh')}
        </Button>
      }
    >
      <Alert error={directory.error} />
      {!directory.error && <WorkerTurns workspace={workspace} turns={turns} onDone={reload} />}
      {directory.loading && <Loading lines={4} />}
      {rows && rows.length === 0 && <EmptyState title={t('settings.workspaceDirectory.empty')} />}
      {rows && rows.length > 0 && (
        <Table
          caption={t('settings.workspaceDirectory.caption')}
          rows={rows}
          rowKey={(row: WorkspaceDirectoryEntry & { index: number }) => row.index}
          columns={[
            { key: 'name', header: t('settings.workspaceDirectory.name'), rowHeader: true, cell: (row) => row.name },
            {
              key: 'created',
              header: t('settings.workspaceDirectory.created'),
              cell: (row) => f.date(row.created_at),
            },
            {
              key: 'members',
              header: t('settings.workspaceDirectory.members'),
              numeric: true,
              cell: (row) => f.number(row.members),
            },
            {
              key: 'spaces',
              header: t('settings.workspaceDirectory.sharedSpaces'),
              numeric: true,
              cell: (row) => f.number(row.shared_spaces),
            },
            {
              key: 'status',
              header: t('settings.workspaceDirectory.status'),
              cell: (row) =>
                row.deletion ? (
                  <PendingDeletion workspace={row.id} pending={row.deletion} />
                ) : (
                  t('settings.workspaceDirectory.active')
                ),
            },
            {
              key: 'actions',
              header: t('settings.workspaceDirectory.actions'),
              hiddenHeader: true,
              cell: (row) => {
                if (row.is_setup || row.deletion?.state === 'purging') return null
                return row.deletion ? (
                  <Button
                    size="sm"
                    aria-label={t('settings.workspaceDirectory.cancelFor', { name: row.name })}
                    onClick={() => setAsking({ kind: 'cancel', entry: row })}
                  >
                    {t('settings.workspaceDirectory.deletion.cancel')}
                  </Button>
                ) : (
                  <Button
                    size="sm"
                    variant="danger"
                    aria-label={t('settings.workspaceDirectory.deleteFor', { name: row.name })}
                    onClick={() => setAsking({ kind: 'delete', entry: row })}
                  >
                    {t('settings.workspaceDirectory.delete')}
                  </Button>
                )
              },
            },
          ]}
        />
      )}
      {asking?.kind === 'delete' && (
        <DeleteWorkspaceDialog entry={asking.entry} onClose={() => setAsking(null)} onDone={done} />
      )}
      {asking?.kind === 'cancel' && (
        <CancelWorkspaceDeletionDialog entry={asking.entry} onClose={() => setAsking(null)} onDone={done} />
      )}
    </SettingsTab>
  )
}
