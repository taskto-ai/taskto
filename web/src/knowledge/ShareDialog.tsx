import { useState } from 'react'
import { api, type Space, type SpaceMember } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { PublishDialog } from '../publish/PublishDialog'
import { documentItem, routePath } from '../router'
import { Alert } from '../settings/parts'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Input } from '../ui/Input'
import '../publish/publish.css'

export function ShareDialog({
  workspace,
  space,
  base,
  path,
  canPublish,
  onCopyToShared,
  admin,
  onClose,
}: {
  workspace: number
  space: Space
  base: string
  path: string
  canPublish: boolean
  onCopyToShared?: () => void
  admin: boolean
  onClose: () => void
}) {
  const t = useT()
  const [publishing, setPublishing] = useState(false)
  const [copied, setCopied] = useState(false)
  const [copyFailed, setCopyFailed] = useState(false)
  const members = useLoad(
    () =>
      space.kind === 'shared'
        ? api<{ members: SpaceMember[] | null }>(`${base}/members`).then((r) => r.members ?? [])
        : Promise.resolve([]),
    [base, space.kind],
  )
  const link = new URL(
    routePath({ workspace, section: 'knowledge', item: documentItem(space.id, path) }),
    window.location.origin,
  ).href
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(link)
      setCopied(true)
      setCopyFailed(false)
    } catch {
      setCopyFailed(true)
    }
  }
  if (publishing) return <PublishDialog base={base} path={path} onClose={() => setPublishing(false)} />
  return (
    <Dialog
      open
      title={t('knowledge.share.title')}
      onClose={onClose}
      actions={
        <>
          <Button onClick={onClose}>{t('common.close')}</Button>
          <Button variant="primary" icon={copied ? 'check' : 'copy'} onClick={() => void copy()}>
            {t(copied ? 'common.copied' : 'knowledge.share.copy')}
          </Button>
        </>
      }
    >
      <div className="pub-dialog">
        <p>{t(space.kind === 'private' ? 'knowledge.share.private' : 'knowledge.share.shared')}</p>
        <Input readOnly value={link} aria-label={t('knowledge.share.link')} onFocus={(e) => e.target.select()} />
        {copyFailed && <p role="alert">{t('knowledge.share.copyFailed')}</p>}
        {onCopyToShared && (
          <>
            <h3>{t('knowledge.share.copyTitle')}</h3>
            <p>{t('knowledge.share.copyHelp')}</p>
            <Button onClick={onCopyToShared}>{t('knowledge.copy.title')}</Button>
          </>
        )}
        {space.kind === 'shared' && (
          <>
            <h3>{t('knowledge.share.members')}</h3>
            <Alert error={members.error} />
            {members.data &&
              (members.data.length ? (
                <ul>
                  {members.data.map((member) => (
                    <li key={member.id}>
                      {t('knowledge.share.memberRole', {
                        name: member.name,
                        role: t(`settings.spaces.roles.${member.role}`),
                      })}
                    </li>
                  ))}
                </ul>
              ) : (
                <p>{t('settings.spaces.nobody')}</p>
              ))}
            {admin && (
              <ButtonLink href={routePath({ workspace, section: 'admin', item: 'spaces' })}>
                {t('knowledge.share.manage')}
              </ButtonLink>
            )}
          </>
        )}
        {canPublish && (
          <>
            <h3>{t('knowledge.share.publishTitle')}</h3>
            <p>{t('knowledge.share.publishHelp')}</p>
            <Button onClick={() => setPublishing(true)}>{t('knowledge.share.publishAction')}</Button>
          </>
        )}
      </div>
    </Dialog>
  )
}
