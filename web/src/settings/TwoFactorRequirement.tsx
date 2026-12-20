import { useRef, useState } from 'react'
import { api, type Workspace } from '../api'
import { useT } from '../i18n'
import { sameSession } from '../session'
import { Switch } from '../ui/Switch'
import { toast } from '../ui/Toast'
import { Alert, Section, useAction } from './parts'

export function TwoFactorRequirementPanel({ workspace }: { workspace: Workspace }) {
  const t = useT()
  const action = useAction()
  const [required, setRequired] = useState(workspace.require_two_factor === true)
  const shown = useRef(workspace.id)
  shown.current = workspace.id
  const set = async (on: boolean) => {
    const same = sameSession()
    const id = workspace.id
    let saved: Workspace | undefined
    const ok = await action.run(async () => {
      saved = await api<Workspace>(`/api/workspaces/${id}/two-factor-requirement`, {
        method: 'PUT',
        body: { required: on },
      })
    })
    if (!ok || !same() || shown.current !== id || !saved) return
    setRequired(saved.require_two_factor === true)
    toast({
      message: t(
        on ? 'settings.general.twoFactorRequirement.turnedOn' : 'settings.general.twoFactorRequirement.turnedOff',
      ),
      tone: 'success',
    })
  }
  return (
    <Section
      title={t('settings.general.twoFactorRequirement.title')}
      help={t('settings.general.twoFactorRequirement.help')}
    >
      <Alert error={action.error} />
      <Switch
        label={t('settings.general.twoFactorRequirement.label')}
        checked={required}
        disabled={action.busy}
        onChange={(e) => set(e.target.checked)}
      />
    </Section>
  )
}
