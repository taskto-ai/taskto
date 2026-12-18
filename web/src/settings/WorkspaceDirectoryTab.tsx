import { api, type WorkspaceDirectory, type WorkspaceDirectoryEntry, workspaceDirectoryPath } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Table } from '../ui/Table'
import { Alert, Loading, SettingsTab } from './parts'

export function WorkspaceDirectoryTab({ workspace }: { workspace: number }) {
  const t = useT()
  const f = useFormat()
  const directory = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<WorkspaceDirectory>(workspaceDirectoryPath(workspace))
    return mine() ? answer : null
  }, [workspace])
  const rows =
    directory.error || directory.loading
      ? undefined
      : directory.data?.workspaces.map((entry, index) => ({ ...entry, index }))
  return (
    <SettingsTab
      title={t('settings.tabs.workspaceDirectory')}
      help={t('settings.workspaceDirectory.intro')}
      actions={
        <Button disabled={directory.loading} onClick={directory.reload}>
          {t('settings.workspaceDirectory.refresh')}
        </Button>
      }
    >
      <Alert error={directory.error} />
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
          ]}
        />
      )}
    </SettingsTab>
  )
}
