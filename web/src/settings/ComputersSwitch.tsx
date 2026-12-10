import { useRef } from 'react'
import { api, forAccount, type NodeList, ws } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { useConfirm } from '../ui/ConfirmDialog'
import { Switch } from '../ui/Switch'
import { toast } from '../ui/Toast'
import { Alert, Loading, Section, useAction } from './parts'

export function ComputersSwitchPanel({ workspace, user }: { workspace: number; user: number }) {
  const t = useT()
  const state = useLoad(() => api<NodeList>('/api/me/nodes', { headers: forAccount(user) }), [workspace, user])
  const action = useAction()
  const shown = useRef(workspace)
  shown.current = workspace
  const [confirmDialog, confirm] = useConfirm()
  const allowed = state.data ? !state.data.workspaces_off.includes(workspace) : false
  const set = async (on: boolean) => {
    const same = sameLogin()
    if (
      !on &&
      !(await confirm({
        title: t('settings.general.computers.offQuestion'),
        body: t('settings.general.computers.offHelp'),
        confirmLabel: t('settings.general.computers.off'),
        tone: 'danger',
      }))
    )
      return
    if (!same() || shown.current !== workspace) return
    const changed = await action.run(() =>
      api(ws(workspace), { method: 'PATCH', body: { nodes: on ? 'allowed' : 'off' }, headers: forAccount(user) }),
    )
    if (changed) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      state.reload()
    }
  }
  return (
    <Section title={t('settings.general.computers.title')} help={t('settings.general.computers.help')}>
      <Alert error={state.error ?? action.error} />
      {!state.data && !state.error && <Loading lines={1} />}
      {state.data && (
        <Switch
          label={t('settings.general.computers.label')}
          checked={allowed}
          disabled={action.busy || state.loading === true}
          onChange={(e) => set(e.target.checked)}
        />
      )}
      {confirmDialog}
    </Section>
  )
}
