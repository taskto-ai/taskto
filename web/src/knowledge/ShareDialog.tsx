import { useState } from 'react'
import { api, type Space, type SpaceMember } from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { PublishDialog } from '../publish/PublishDialog'
import { documentItem, routePath } from '../router'
import { Alert } from '../settings/parts'
import { Button, ButtonLink } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { GroupLabel } from '../ui/GroupLabel'
import { Icon } from '../ui/Icon'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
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
  if (publishing) return <PublishDialog base={base} path={path} admin={admin} onClose={() => setPublishing(false)} />
  return (
    <Dialog
      open
      title={t('knowledge.share.title')}
      onClose={onClose}
      focusFirstField={false}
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
        {(onCopyToShared || canPublish) && (
          <Panel className="share-ways">
            <Rows>
              {onCopyToShared && (
                <Row
                  title={t('knowledge.copy.title')}
                  detail={t('knowledge.share.copyHelp')}
                  onOpen={onCopyToShared}
                  actions={<Icon name="chevron-end" size={16} />}
                />
              )}
              {canPublish && (
                <Row
                  title={t('knowledge.share.publishTitle')}
                  detail={t('knowledge.share.publishHelp')}
                  onOpen={() => setPublishing(true)}
                  actions={<Icon name="chevron-end" size={16} />}
                />
              )}
            </Rows>
          </Panel>
        )}
        {space.kind === 'shared' && (
          <>
            <GroupLabel as="h2">{t('knowledge.share.members')}</GroupLabel>
            <Alert error={members.error} />
            {members.data &&
              (members.data.length ? (
                <Panel>
                  <Rows label={t('knowledge.share.members')}>
                    {members.data.map((member) => (
                      <Row
                        key={member.id}
                        title={t('knowledge.share.memberRole', {
                          name: member.name,
                          role: t(`settings.spaces.roles.${member.role}`),
                        })}
                      />
                    ))}
                  </Rows>
                </Panel>
              ) : (
                <p>{t('settings.spaces.nobody')}</p>
              ))}
            {admin && (
              <ButtonLink variant="ghost" href={routePath({ workspace, section: 'admin', item: 'spaces' })}>
                {t('knowledge.share.manage')}
              </ButtonLink>
            )}
          </>
        )}
      </div>
    </Dialog>
  )
}
