import { useState } from 'react'
import { api, exportPath, type Workspace, workspaceExportPath } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { AllWorkspacesButton, AllWorkspacesContents } from './AllWorkspacesExport'
import { DeleteAccount } from './DeleteAccount'
import { Alert, FormActions, MoreAbout, Section, SettingsTab, useAction } from './parts'

export function DataTab({ workspace, workspaces, user }: { workspace: number; workspaces: Workspace[]; user: number }) {
  const t = useT()
  const action = useAction()
  const allAction = useAction()
  const [deleteBusy, setDeleteBusy] = useState(false)
  const current = workspaces.find((w) => w.id === workspace)
  const start = startAt(exportPath(workspace), action.run)
  const several = workspaces.length > 1
  const here = action.busy || allAction.busy
  return (
    <SettingsTab title={t('settings.tabs.data')} help={t('settings.help.data')}>
      {several && (
        <Section title={t('settings.data.all.title')} help={t('settings.data.all.intro')}>
          <Panel plain className="settings-panel-body">
            <AllWorkspacesContents />
            <Alert error={allAction.error} />
            {allAction.error && <p className="settings-muted">{t('settings.data.limit')}</p>}
            <FormActions>
              <AllWorkspacesButton action={allAction} primary disabled={action.busy || deleteBusy} />
            </FormActions>
          </Panel>
        </Section>
      )}
      <Section
        title={t('settings.data.title')}
        help={t(several ? 'settings.data.introOne' : 'settings.data.intro', { workspace: current?.name ?? '' })}
      >
        <Panel plain className="settings-panel-body">
          <ul className="settings-list">
            <li>{t('settings.data.documents')}</li>
            <li>{t('settings.data.boards')}</li>
            <li>{t('settings.data.conversations')}</li>
            <li>{t('settings.data.apps')}</li>
          </ul>
          <MoreAbout label={t('settings.data.notIncluded')}>
            <p>{t('settings.data.never')}</p>
            <p>{t('settings.data.scope')}</p>
          </MoreAbout>
          <Alert error={action.error} />
          {action.error && <p className="settings-muted">{t('settings.data.limit')}</p>}
          <FormActions>
            <Button
              variant={several ? 'secondary' : 'primary'}
              icon="download"
              onClick={start}
              loading={action.busy}
              disabled={allAction.busy || deleteBusy}
            >
              {t('settings.data.download')}
            </Button>
          </FormActions>
        </Panel>
      </Section>
      <DeleteAccount
        workspace={workspace}
        workspaces={workspaces}
        user={user}
        otherExportBusy={here}
        onExportBusy={setDeleteBusy}
      />
    </SettingsTab>
  )
}

export function WorkspaceExportTab({ workspace }: { workspace: number }) {
  const t = useT()
  const wsAction = useAction()
  const startWorkspace = startAt(workspaceExportPath(workspace), wsAction.run)
  return (
    <SettingsTab title={t('settings.data.workspace.title')} help={t('settings.data.workspace.intro')}>
      <Panel plain className="settings-panel-body">
        <p className="settings-text">{t('settings.data.workspace.contents')}</p>
        <Notice tone="info">{t('settings.data.workspace.scope')}</Notice>
        <Alert error={wsAction.error} />
        <FormActions>
          <Button icon="download" onClick={startWorkspace} loading={wsAction.busy}>
            {t('settings.data.workspace.download')}
          </Button>
        </FormActions>
        <p className="settings-muted">{t('settings.data.workspace.limit')}</p>
      </Panel>
    </SettingsTab>
  )
}

function startAt(path: string, run: ReturnType<typeof useAction>['run']) {
  return async () => {
    let download = ''
    const ok = await run(async () => {
      download = (await api<{ download: string }>(path, { method: 'POST', body: {} })).download
    })
    if (ok && download) window.location.assign(download)
  }
}
