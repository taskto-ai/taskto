import { type FormEvent, useEffect, useRef, useState } from 'react'
import { api, PUBLIC_FORM_DAILY_CAP, type Publication, publicationsPath, type WorkspacePublications, ws } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { publicationType } from '../publish/Published'
import { Link, routePath } from '../router'
import { sameLogin, sameSession } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Switch } from '../ui/Switch'
import { toast } from '../ui/Toast'
import { Alert, FormActions, Loading, Section, useAction } from './parts'

export function PublicLinksPanel({ workspace, operator = false }: { workspace: number; operator?: boolean }) {
  const t = useT()
  const state = useLoad(() => api<WorkspacePublications>(publicationsPath(workspace)), [workspace])
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const shown = useRef(workspace)
  shown.current = workspace
  const set = async (on: boolean) => {
    const same = sameSession()
    if (
      !on &&
      !(await confirm({
        title: t('settings.general.publicLinks.offQuestion'),
        body: t('settings.general.publicLinks.offHelp'),
        confirmLabel: t('settings.general.publicLinks.off'),
        tone: 'danger',
      }))
    )
      return
    if (!same() || shown.current !== workspace) return
    const ok = await action.run(() =>
      api(ws(workspace), { method: 'PATCH', body: { public_links: on ? 'on' : 'off' } }),
    )
    if (same()) {
      if (ok)
        toast({
          message: t(on ? 'settings.general.publicLinks.turnedOn' : 'settings.general.publicLinks.turnedOff'),
          tone: 'success',
        })
      state.reload()
    }
  }
  return (
    <Section title={t('settings.general.publicLinks.title')} help={t('settings.general.publicLinks.help')}>
      <Alert error={state.error ?? action.error} />
      {!state.data && !state.error && <Loading lines={1} />}
      {state.data && !state.data.available && (
        <p className="settings-muted">
          {t('settings.general.publicLinks.noAddress')}{' '}
          {operator ? (
            <Link href={routePath({ workspace, section: 'server', item: 'email' })}>
              {t('settings.general.publicLinks.addressLink')}
            </Link>
          ) : (
            t('settings.general.publicLinks.askOperator')
          )}
        </p>
      )}
      {state.data && (
        <Switch
          label={t('settings.general.publicLinks.label')}
          checked={state.data.public_links === 'on'}
          disabled={action.busy || state.loading === true}
          onChange={(e) => set(e.target.checked)}
        />
      )}
      {state.data && (
        <FormCap
          workspace={workspace}
          saved={state.data.public_form_daily_cap}
          reload={state.reload}
          refreshing={state.loading === true}
        />
      )}
      {confirmDialog}
    </Section>
  )
}

function FormCap({
  workspace,
  saved,
  reload,
  refreshing,
}: {
  workspace: number
  saved: number
  reload: () => void
  refreshing: boolean
}) {
  const t = useT()
  const action = useAction()
  const [draft, setDraft] = useState(String(saved))
  useEffect(() => setDraft(String(saved)), [saved])
  const shut = action.busy || refreshing
  const value = Number(draft)
  const valid =
    draft.trim() !== '' &&
    Number.isInteger(value) &&
    value >= PUBLIC_FORM_DAILY_CAP.min &&
    value <= PUBLIC_FORM_DAILY_CAP.max
  const save = async (e: FormEvent) => {
    e.preventDefault()
    if (!valid || shut) return
    const same = sameLogin()
    const ok = await action.run(() => api(ws(workspace), { method: 'PATCH', body: { public_form_daily_cap: value } }))
    if (ok && same()) {
      toast({ message: t('settings.general.saved'), tone: 'success' })
      reload()
    }
  }
  return (
    <form className="settings-form" onSubmit={save} noValidate>
      <Alert error={action.error} />
      <Field
        label={t('settings.general.publicLinks.formCap')}
        hint={t('settings.general.publicLinks.formCapHint', PUBLIC_FORM_DAILY_CAP)}
      >
        <Input
          type="number"
          inputMode="numeric"
          min={PUBLIC_FORM_DAILY_CAP.min}
          max={PUBLIC_FORM_DAILY_CAP.max}
          step={1}
          value={draft}
          disabled={shut}
          onChange={(e) => setDraft(e.target.value)}
        />
      </Field>
      <FormActions>
        <Button
          type="submit"
          disabled={!valid || shut || value === saved}
          title={value === saved ? t('settings.general.noChanges') : undefined}
        >
          {t('settings.general.publicLinks.formCapSave')}
        </Button>
        {value === saved && <span className="settings-muted">{t('settings.general.noChanges')}</span>}
      </FormActions>
    </form>
  )
}

export function SpacePublications({ workspace, space }: { workspace: number; space: number }) {
  const t = useT()
  const f = useFormat()
  const list = useLoad(
    () =>
      api<WorkspacePublications>(publicationsPath(workspace)).then((r) => ({
        items: r.publications.filter((p) => p.space_id === space),
        paused: r.public_links === 'off',
      })),
    [workspace, space],
  )
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const withdraw = async (p: Publication) => {
    const same = sameSession()
    const yes = await confirm({
      title: t('publish.withdrawQuestion'),
      body: t('publish.withdrawHelp'),
      confirmLabel: t('publish.withdraw'),
      tone: 'danger',
    })
    if (!yes || !same()) return
    await action.run(() => api(`${publicationsPath(workspace)}/${p.id}`, { method: 'DELETE' }))
    if (same()) list.reload()
  }
  return (
    <Section title={t('settings.spaces.publications')} help={t('settings.spaces.publicationsHelp')} level={3}>
      <Alert error={list.error ?? action.error} />
      {!list.data && !list.error && <Loading lines={2} />}
      {list.data?.items.length === 0 && <p className="settings-muted">{t('settings.spaces.noPublications')}</p>}
      {list.data && list.data.items.length > 0 && (
        <Panel>
          <Rows label={t('settings.spaces.publications')}>
            {list.data.items.map((p) => (
              <Row
                key={p.id}
                title={p.title || t('publish.form.hidden')}
                detail={
                  <Details
                    items={[
                      publicationType(t, p),
                      p.subject,
                      t(
                        p.access === 'team'
                          ? 'publish.teamOption'
                          : p.access === 'password'
                            ? 'publish.passwordOption'
                            : 'publish.publicOption',
                      ),
                      p.created_by_name && t('settings.spaces.publishedBy', { name: p.created_by_name }),
                      t('settings.spaces.publicationViews', { views: f.number(p.views) }),
                      p.last_opened_at && t('settings.spaces.lastOpened', { date: f.dateTime(p.last_opened_at) }),
                      t('settings.spaces.publicationUpdated', { date: f.date(p.updated_at) }),
                    ]}
                  />
                }
                status={
                  p.ended ? (
                    <Badge tone="warning">{t('settings.spaces.linkEnded')}</Badge>
                  ) : list.data?.paused && p.access !== 'team' ? (
                    <Badge>{t('settings.spaces.linkPaused')}</Badge>
                  ) : undefined
                }
                actions={
                  <Button
                    variant="ghost"
                    size="sm"
                    aria-label={t('common.labelFor', {
                      label: t('publish.withdraw'),
                      name: p.title || t('publish.form.hidden'),
                    })}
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
