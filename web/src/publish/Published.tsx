import { useState } from 'react'
import { api, forAccount, type Publication, type PublicationList, ws } from '../api'
import { createConversation } from '../conversations/startConversation'
import { type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { routePath, useNavigate } from '../router'
import { sameLogin, sessionUser } from '../session'
import { Alert, Loading, useAction } from '../settings/parts'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { MenuItem, MoreMenu } from '../ui/Menu'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { draftKey, writeDraft } from '../uiState'
import { PublishDialog } from './PublishDialog'

export function publicationType(t: T, p: Publication) {
  if (p.kind === 'app_form') return t('settings.spaces.form')
  switch (p.format) {
    case 'pdf':
      return t('publish.list.pdf')
    case 'html':
      return t('publish.list.html')
    case 'image':
      return t('publish.list.image')
    case 'site':
      return t('publish.list.site')
    default:
      return t('settings.spaces.document')
  }
}

export function Published({ workspace, admin, onClose }: { workspace: number; admin: boolean; onClose: () => void }) {
  const t = useT()
  const f = useFormat()
  const go = useNavigate()
  const mounted = useMounted()
  const [same] = useState(sameLogin)
  const [user] = useState(sessionUser)
  const [selected, setSelected] = useState<Publication>()
  const action = useAction()
  const list = useLoad(
    () => api<PublicationList>(`${ws(workspace)}/published`, { headers: user === null ? undefined : forAccount(user) }),
    [workspace, user],
  )
  const ask = async (p: Publication, prompt: string) => {
    if (action.busy || !same()) return
    await action.run(async () => {
      const conversation = await createConversation(workspace, { defaults: 'all' })
      if (!same() || !mounted.current) return
      const base = `${ws(workspace)}/conversations/${conversation.id}`
      writeDraft(
        draftKey('message', base),
        t('publish.list.request', { prompt, item: String(p.id), space: String(p.space_id) }),
      )
      onClose()
      go(routePath({ workspace, section: 'conversations', item: String(conversation.id) }))
    })
  }
  if (selected)
    return (
      <PublishDialog
        base={`${ws(workspace)}/spaces/${selected.space_id}`}
        path={selected.subject}
        existing={selected}
        admin={admin}
        onClose={() => {
          setSelected(undefined)
          list.reload()
        }}
      />
    )
  const items = list.data?.publications
  return (
    <Dialog open size="lg" title={t('publish.list.title')} description={t('publish.list.help')} onClose={onClose}>
      <Alert error={action.error ?? list.error} />
      {list.loading && <Loading lines={3} />}
      {!list.loading &&
        !list.error &&
        same() &&
        items &&
        (items.length === 0 ? (
          <p>{t('publish.list.empty')}</p>
        ) : (
          <Panel>
            <Rows label={t('publish.list.title')}>
              {items.map((p) => {
                const paused = p.archived || (!list.data?.enabled && p.access !== 'team')
                const name = p.title || p.subject
                const requests = [
                  [t('publish.list.link'), t('publish.list.linkRequest')],
                  [t('publish.list.audience'), t('publish.list.audienceRequest')],
                  ...(p.kind === 'document' ? [[t('publish.domain.title'), t('publish.list.domainRequest')]] : []),
                  [t('publish.list.delete'), t('publish.list.deleteRequest')],
                ]
                return (
                  <Row
                    key={p.id}
                    title={name}
                    detail={
                      <Details
                        items={[
                          publicationType(t, p),
                          p.space_name,
                          p.subject !== name && p.subject,
                          t(
                            p.access === 'team'
                              ? 'publish.teamOption'
                              : p.access === 'password'
                                ? p.member_access
                                  ? 'publish.list.passwordMembers'
                                  : 'publish.passwordOption'
                                : 'publish.publicOption',
                          ),
                          p.automatic && t('publish.automatic'),
                          p.indexable && t('publish.list.indexed'),
                          p.created_by_name
                            ? t('settings.spaces.publishedBy', { name: p.created_by_name })
                            : t('publish.list.unknown'),
                          p.last_opened_at
                            ? t('settings.spaces.lastOpened', { date: f.dateTime(p.last_opened_at) })
                            : t('publish.list.noOpen'),
                          t('settings.spaces.publicationViews', { views: f.number(p.views) }),
                        ]}
                      />
                    }
                    status={
                      p.ended ? (
                        <Badge tone="warning">{t('settings.spaces.linkEnded')}</Badge>
                      ) : paused ? (
                        <Badge>{t('settings.spaces.linkPaused')}</Badge>
                      ) : (
                        <Badge tone="success">{t('publish.list.live')}</Badge>
                      )
                    }
                    actions={
                      <>
                        {p.can_write && (
                          <Button
                            size="sm"
                            aria-label={t('common.labelFor', { label: t('publish.list.manage'), name })}
                            onClick={() => setSelected(p)}
                          >
                            {t('publish.list.manage')}
                          </Button>
                        )}
                        <MoreMenu label={t('publish.list.ask', { name })}>
                          {requests.map(([label, prompt]) => (
                            <MenuItem key={label} disabled={action.busy} onSelect={() => void ask(p, prompt)}>
                              {label}
                            </MenuItem>
                          ))}
                        </MoreMenu>
                      </>
                    }
                  />
                )
              })}
            </Rows>
          </Panel>
        ))}
    </Dialog>
  )
}
