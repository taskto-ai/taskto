import { type FormEvent, useId, useRef, useState } from 'react'
import { ApiError, api, type ComputerNode, forAccount, type NodeFolder, type NodeFolders } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Row, Rows } from '../ui/Rows'
import { Alert, FormError, Loading, useAction } from './parts'
import { useReauth } from './useReauth'

const ADD_COMMAND = 'taskto node folder add <path> [--write]'

function StateBadge({ folder }: { folder: NodeFolder }) {
  const t = useT()
  if (folder.state === 'shared') return <Badge tone="success">{t('settings.computers.sharedFolders.shared')}</Badge>
  if (folder.state === 'missing') return <Badge tone="warning">{t('settings.computers.sharedFolders.missing')}</Badge>
  return <Badge tone="neutral">{t('settings.computers.sharedFolders.offered')}</Badge>
}

export function ComputerFolders({ node, user, onClose }: { node: ComputerNode; user: number; onClose: () => void }) {
  const t = useT()
  const path = `/api/me/nodes/${node.id}/folders`
  const folders = useLoad(() => api<NodeFolders>(path, { headers: forAccount(user) }), [path, user])
  const [sharing, setSharing] = useState<NodeFolder | null>(null)
  const reauth = useReauth()
  const action = useAction()
  const inflight = useRef(false)
  const formId = useId()
  const rows = folders.data?.folders

  const run = async (change: () => Promise<unknown>) => {
    const mine = sameLogin()
    if (inflight.current) return false
    inflight.current = true
    try {
      const ok = await action.run(change)
      if (ok && mine()) folders.reload()
      return ok && mine()
    } finally {
      inflight.current = false
    }
  }
  const share = async (folder: NodeFolder) => {
    const body = { folder: folder.id, write: folder.write, ...reauth.take() }
    let changed = false
    const shared = await run(async () => {
      try {
        await api(path, { method: 'POST', body, headers: forAccount(user) })
      } catch (e) {
        changed = e instanceof ApiError && e.code === 'node_folder_changed'
        throw e
      }
    })
    if (shared) setSharing(null)
    else if (changed) {
      setSharing(null)
      folders.reload()
    }
  }
  const unshare = (folder: NodeFolder) =>
    run(() => api(`${path}/${folder.id}`, { method: 'DELETE', headers: forAccount(user) }))
  const stopSharing = () => {
    reauth.clear()
    setSharing(null)
  }

  if (sharing) {
    return (
      <Dialog
        open
        onClose={action.busy ? () => {} : stopSharing}
        title={t('settings.computers.sharedFolders.shareTitle', { label: sharing.label })}
        actions={
          <>
            <Button onClick={stopSharing} disabled={action.busy}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" form={formId} variant="primary" loading={action.busy} disabled={!reauth.ready}>
              {t('settings.computers.sharedFolders.share')}
            </Button>
          </>
        }
      >
        <form
          id={formId}
          className="settings-form"
          onSubmit={(e: FormEvent) => {
            e.preventDefault()
            share(sharing)
          }}
        >
          <Notice tone="warning">
            {t(
              sharing.write
                ? 'settings.computers.sharedFolders.shareWrite'
                : 'settings.computers.sharedFolders.shareRead',
              {
                name: node.name,
              },
            )}
          </Notice>
          <p className="settings-text">{t('settings.computers.sharedFolders.askAgain')}</p>
          {reauth.fields}
          <FormError error={action.error} />
        </form>
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={t('settings.computers.sharedFolders.title', { name: node.name })}
      actions={<Button onClick={onClose}>{t('settings.computers.done')}</Button>}
    >
      <div className="settings-form">
        <p className="settings-text">{t('settings.computers.sharedFolders.help')}</p>
        <pre className="computers-commands">
          <code>{ADD_COMMAND}</code>
        </pre>
        <Alert error={folders.error ?? action.error} />
        {!folders.data && !folders.error && <Loading />}
        {folders.data && !folders.data.online && (
          <Notice tone="warning">{t('settings.computers.sharedFolders.offline')}</Notice>
        )}
        {rows?.length === 0 && <p className="settings-muted">{t('settings.computers.sharedFolders.none')}</p>}
        {rows && rows.length > 0 && (
          <Rows label={t('settings.computers.sharedFolders.list')}>
            {rows.map((folder) => (
              <Row
                key={folder.id}
                actionsBelow
                title={<span className="computers-name">{folder.label}</span>}
                detail={
                  <Details
                    items={[
                      t(
                        folder.write
                          ? 'settings.computers.sharedFolders.readWrite'
                          : 'settings.computers.sharedFolders.readOnly',
                      ),
                      folder.state === 'missing' && t('settings.computers.sharedFolders.missingHelp'),
                    ]}
                  />
                }
                status={<StateBadge folder={folder} />}
                actions={
                  folder.state === 'offered' ? (
                    <Button
                      size="sm"
                      variant="primary"
                      aria-label={t('common.labelFor', {
                        label: t('settings.computers.sharedFolders.share'),
                        name: folder.label,
                      })}
                      disabled={action.busy}
                      onClick={() => setSharing(folder)}
                    >
                      {t('settings.computers.sharedFolders.share')}
                    </Button>
                  ) : (
                    <Button
                      size="sm"
                      variant="ghost"
                      aria-label={t('common.labelFor', {
                        label: t('settings.computers.sharedFolders.unshare'),
                        name: folder.label,
                      })}
                      disabled={action.busy}
                      onClick={() => unshare(folder)}
                    >
                      {t('settings.computers.sharedFolders.unshare')}
                    </Button>
                  )
                }
              />
            ))}
          </Rows>
        )}
      </div>
    </Dialog>
  )
}
