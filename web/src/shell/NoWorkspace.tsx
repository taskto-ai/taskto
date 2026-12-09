import { useState } from 'react'
import type { Me } from '../api'
import { AuthLayout } from '../auth/AuthLayout'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { NewWorkspaceDialog, type StartWorkspace } from './NewWorkspace'

export function NoWorkspace({ me, onLogout, onMe }: { me: Me; onLogout: () => void; onMe?: StartWorkspace }) {
  const t = useT()
  const [creating, setCreating] = useState(false)
  const canCreate = Boolean(me.can_create_workspace && onMe)
  return (
    <AuthLayout
      title={t('shell.noWorkspaceTitle')}
      help={<p>{t(canCreate ? 'shell.noWorkspaceCanCreate' : 'shell.noWorkspace', { email: me.user.email })}</p>}
    >
      <div className="ui-auth-stack">
        {canCreate && (
          <Button variant="primary" icon="plus" onClick={() => setCreating(true)}>
            {t('shell.createWorkspace')}
          </Button>
        )}
        <Button onClick={onLogout}>{t('shell.signOut')}</Button>
      </div>
      {canCreate && onMe && (
        <NewWorkspaceDialog open={creating} onClose={() => setCreating(false)} user={me.user.id} onMe={onMe} />
      )}
    </AuthLayout>
  )
}
