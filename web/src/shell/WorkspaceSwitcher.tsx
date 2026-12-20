import { useState } from 'react'
import type { Me, Workspace } from '../api'
import type { T } from '../i18n'
import { navigateWholeApp, routePath, type Section } from '../router'
import { Avatar } from '../ui/Avatar'
import { Menu, MenuButton, MenuGroup, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { Tooltip } from '../ui/Tooltip'
import { NewWorkspaceDialog, type StartWorkspace } from './NewWorkspace'

export interface WorkspaceSwitcherProps {
  me: Me
  workspace: Workspace
  section: Section
  onMe?: StartWorkspace
  t: T
}

export function WorkspaceSwitcher({ me, workspace, section, onMe, t }: WorkspaceSwitcherProps) {
  const [creating, setCreating] = useState(false)
  const canCreate = Boolean(me.can_create_workspace && onMe)
  return (
    <div className="ui-shell-switcher">
      <Menu align="start">
        <Tooltip content={workspace.name} describes={false} side="inline-end">
          <MenuButton label={t('shell.workspace')} indicator="chevron-updown" className="ui-shell-switcher-button">
            <Avatar name={workspace.name} shape="square" size="sm" decorative />
            <span className="ui-shell-switcher-name" dir="auto">
              {workspace.name}
            </span>
          </MenuButton>
        </Tooltip>
        <MenuList>
          <MenuGroup label={t('shell.workspaces')}>
            {me.workspaces.map((w) => (
              <MenuItem
                key={w.id}
                checked={w.id === workspace.id}
                description={w.suspended ? t('shell.suspended') : undefined}
                onSelect={() => {
                  if (w.id !== workspace.id) navigateWholeApp(routePath({ workspace: w.id, section }))
                }}
              >
                <span dir="auto">{w.name}</span>
              </MenuItem>
            ))}
          </MenuGroup>
          {canCreate && <MenuSeparator />}
          {canCreate && (
            <MenuItem icon="plus" onSelect={() => setCreating(true)}>
              {t('shell.newWorkspace')}
            </MenuItem>
          )}
        </MenuList>
      </Menu>
      {canCreate && onMe && (
        <NewWorkspaceDialog open={creating} onClose={() => setCreating(false)} user={me.user.id} onMe={onMe} />
      )}
    </div>
  )
}
