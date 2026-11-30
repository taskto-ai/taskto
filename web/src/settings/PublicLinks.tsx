import { api, type Publication, publicationsPath, type WorkspacePublications, ws } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import { Alert, Loading, Section, useAction } from './parts'

export function PublicLinksPanel({ workspace }: { workspace: number }) {
  const t = useT()
  const state = useLoad(() => api<WorkspacePublications>(publicationsPath(workspace)), [workspace])
  const action = useAction()
  const mounted = useMounted()
  const set = async (on: boolean) => {
    const same = sameSession()
    await action.run(() => api(ws(workspace), { method: 'PATCH', body: { public_links: on ? 'on' : 'off' } }))
    if (mounted.current && same()) state.reload()
  }
  return (
    <Section title={t('settings.general.publicLinks.title')} help={t('settings.general.publicLinks.help')}>
      <Alert error={state.error ?? action.error} />
      {!state.data && !state.error && <Loading lines={1} />}
      {state.data && (
        <Switch
          label={t('settings.general.publicLinks.label')}
          checked={state.data.public_links === 'on'}
          disabled={action.busy || state.loading}
          onChange={(e) => set(e.target.checked)}
        />
      )}
    </Section>
  )
}

export function SpacePublications({ workspace, space }: { workspace: number; space: number }) {
  const t = useT()
  const f = useFormat()
  const list = useLoad(
    () =>
      api<WorkspacePublications>(publicationsPath(workspace)).then((r) =>
        r.publications.filter((p) => p.space_id === space),
      ),
    [workspace, space],
  )
  const action = useAction()
  const mounted = useMounted()
  const [confirmDialog, confirm] = useConfirm()
  const withdraw = async (p: Publication) => {
    const yes = await confirm({
      title: t('publish.withdrawQuestion'),
      body: t('publish.withdrawHelp'),
      confirmLabel: t('publish.withdraw'),
      tone: 'danger',
    })
    if (!yes) return
    const same = sameSession()
    await action.run(() => api(`${publicationsPath(workspace)}/${p.id}`, { method: 'DELETE' }))
    if (mounted.current && same()) list.reload()
  }
  return (
    <Section title={t('settings.spaces.publications')} help={t('settings.spaces.publicationsHelp')} level={3}>
      <Alert error={list.error ?? action.error} />
      {!list.data && !list.error && <Loading lines={2} />}
      {list.data?.length === 0 && <p className="settings-muted">{t('settings.spaces.noPublications')}</p>}
      {list.data && list.data.length > 0 && (
        <Panel>
          <Rows label={t('settings.spaces.publications')}>
            {list.data.map((p) => (
              <Row
                key={p.id}
                title={p.title}
                detail={t('settings.spaces.publicationDetail', {
                  path: p.subject,
                  views: f.number(p.views),
                  date: f.date(p.updated_at),
                })}
                actions={
                  <Button
                    variant="ghost"
                    size="sm"
                    aria-label={t('common.labelFor', { label: t('publish.withdraw'), name: p.title })}
                    disabled={action.busy}
                    onClick={() => withdraw(p)}
                  >
                    {t('publish.withdraw')}
                  </Button>
                }
              />
            ))}
          </Rows>
        </Panel>
      )}
      {confirmDialog}
    </Section>
  )
}
