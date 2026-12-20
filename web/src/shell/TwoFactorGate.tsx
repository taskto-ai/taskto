import type { Me, Workspace } from '../api'
import { AuthLayout } from '../auth/AuthLayout'
import { useT } from '../i18n'
import { Link, navigateWholeApp, routePath } from '../router'
import { TwoFactorPanel } from '../settings/TwoFactorPanel'
import { Button } from '../ui/Button'

export function TwoFactorGate({ me, workspace, onLogout }: { me: Me; workspace: Workspace; onLogout: () => void }) {
  const t = useT()
  const others = me.workspaces.filter((w) => w.id !== workspace.id && !w.two_factor_enrolment_required)
  return (
    <AuthLayout
      title={t('shell.twoFactorGate.title')}
      help={<p>{t('shell.twoFactorGate.help', { workspace: workspace.name })}</p>}
    >
      <div className="ui-auth-stack">
        <TwoFactorPanel
          onEnabled={() => navigateWholeApp(routePath({ workspace: workspace.id, section: 'conversations' }))}
        />
        {others.length > 0 && (
          <>
            <p>{t('shell.twoFactorGate.otherWorkspaces')}</p>
            {others.map((w) => (
              <Link key={w.id} href={routePath({ workspace: w.id, section: 'conversations' })}>
                {w.name}
              </Link>
            ))}
          </>
        )}
        <Button onClick={onLogout}>{t('shell.signOut')}</Button>
      </div>
    </AuthLayout>
  )
}
