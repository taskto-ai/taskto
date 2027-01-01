import { useState } from 'react'
import { api, forAccount, type VaultEntry, type VaultList } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Alert, Empty, Loading, SettingsTab, useAction } from './parts'
import { KeyEditor } from './SharedKeys'

export function KeysTab({ workspace, user }: { workspace: number; user: number }) {
  const t = useT()
  const path = `/api/me/workspaces/${workspace}/keys`
  const keys = useLoad(() => api<VaultList>(path, { headers: forAccount(user) }).then((r) => r.keys), [path, user])
  const action = useAction()
  const [add, setAdd] = useState(false)
  const [dialog, confirm] = useConfirm()
  const remove = async (entry: VaultEntry) => {
    const same = sameLogin()
    const yes = await confirm({
      title: t('settings.keys.confirm', { name: entry.name }),
      body: t('settings.keys.warning'),
      tone: 'danger',
      confirmLabel: t('settings.keys.remove'),
    })
    if (!yes || !same()) return
    const removed = await action.run(() => api(`${path}/${entry.id}`, { method: 'DELETE', headers: forAccount(user) }))
    if (removed) keys.reload()
  }
  return (
    <SettingsTab title={t('settings.keys.title')} help={t('settings.keys.intro')}>
      <Button onClick={() => setAdd(true)}>{t('settings.keys.addPrivate')}</Button>
      {add && <KeyEditor path={path} user={user} close={() => setAdd(false)} reload={keys.reload} />}
      <Alert error={keys.error ?? action.error} />
      {!keys.data && !keys.error && <Loading />}
      {keys.data?.length === 0 && <Empty title={t('settings.keys.empty')} />}
      {keys.data && keys.data.length > 0 && (
        <Panel>
          <Rows label={t('settings.keys.title')}>
            {keys.data.map((entry) => (
              <Row
                key={entry.id}
                title={entry.name}
                detail={t('settings.keys.access')}
                actions={
                  <Button
                    size="sm"
                    disabled={action.busy}
                    onClick={() => remove(entry)}
                    aria-label={t('settings.keys.removeNamed', { name: entry.name })}
                  >
                    {t('settings.keys.remove')}
                  </Button>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {dialog}
    </SettingsTab>
  )
}
