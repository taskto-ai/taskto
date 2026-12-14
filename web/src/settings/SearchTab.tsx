import { type FormEvent, type ReactNode, useId, useState } from 'react'
import {
  api,
  type Consent,
  type ConsentEndpoint,
  type Member,
  type ProviderAccount,
  type SearchSettings,
  type Space,
  ws,
} from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession } from '../session'
import { spaceLabel } from '../spaces'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { toast } from '../ui/Toast'
import type { Scope } from './areas'
import { Alert, day, Facts, FormActions, Loading, Section, SettingsTab, useAction } from './parts'

export function SearchTab({ workspace, scope }: { workspace: number; scope: Scope }) {
  const admin = scope === 'workspace'
  const base = ws(workspace)
  const settings = useLoad(() => api<SearchSettings>(`${base}/search/settings`), [base])
  const accounts = useLoad(
    () => api<{ providers: ProviderAccount[] }>(`${base}/providers`).then((r) => r.providers),
    [base],
  )
  const spaces = useLoad(
    () => (admin ? Promise.resolve([]) : api<{ spaces: Space[] }>(`${base}/spaces`).then((r) => r.spaces)),
    [base, admin],
  )
  const members = useLoad(
    () => (admin ? Promise.resolve([]) : api<{ members: Member[] }>(`${base}/members`).then((r) => r.members)),
    [base, admin],
  )
  const [round, setRound] = useState(0)
  const t = useT()

  return (
    <SettingsTab title={t('settings.tabs.search')} help={t('settings.help.search')}>
      <Section
        title={t('settings.search.title')}
        help={t('settings.search.intro')}
        actions={
          settings.data &&
          (settings.data.embeddings ? (
            <Badge tone="success" dot>
              {t('settings.search.onBadge')}
            </Badge>
          ) : (
            <Badge tone="neutral">{t('settings.search.offBadge')}</Badge>
          ))
        }
      >
        <Alert error={settings.error ?? accounts.error} />
        {!settings.data && !settings.error && <Loading lines={2} />}
        {settings.data && !(admin && accounts.data?.length === 0 && !settings.data.embeddings) && (
          <Status settings={settings.data} accounts={accounts.data} />
        )}
        {admin && settings.data && accounts.data && (
          <EmbeddingsForm
            key={
              settings.data.embeddings ? `${settings.data.embeddings.account}/${settings.data.embeddings.model}` : 'off'
            }
            base={base}
            workspace={workspace}
            settings={settings.data}
            accounts={accounts.data}
            onSaved={() => {
              settings.reload()
              setRound((r) => r + 1)
            }}
          />
        )}
        {admin && <p className="settings-muted">{t('settings.search.sends')}</p>}
      </Section>

      {!admin && (
        <Section title={t('settings.search.yourSpaces')} help={t('settings.search.spacesIntro')}>
          <Alert error={spaces.error} />
          {!spaces.data && !spaces.error && <Loading />}
          {spaces.data?.map((s) => (
            <SpaceConsent
              key={`${s.id}/${round}`}
              url={`${base}/spaces/${s.id}/search/embedding`}
              space={s}
              accounts={accounts.data}
              members={members.data}
            />
          ))}
        </Section>
      )}
    </SettingsTab>
  )
}

function accountName(accounts: ProviderAccount[] | undefined, id: number): string | undefined {
  return accounts?.find((a) => a.id === id)?.display_name
}

function Status({ settings, accounts }: { settings: SearchSettings; accounts: ProviderAccount[] | undefined }) {
  const t = useT()
  const e = settings.embeddings
  if (!e) return <Notice tone="neutral">{t('settings.search.noModel')}</Notice>
  return (
    <p className="settings-text">
      {t.rich('settings.search.status', {
        model: <code>{e.model}</code>,
        account: accountName(accounts, e.account) ?? t('settings.search.anAccount'),
        provider: <code>{e.provider}</code>,
      })}{' '}
      {settings.pending > 0
        ? t('settings.search.documentsPending', { count: settings.documents, pending: settings.pending })
        : t('settings.search.documents', { count: settings.documents })}
    </p>
  )
}

function EmbeddingsForm({
  base,
  workspace,
  settings,
  accounts,
  onSaved,
}: {
  base: string
  workspace: number
  settings: SearchSettings
  accounts: ProviderAccount[]
  onSaved: () => void
}) {
  const [account, setAccount] = useState(String(settings.embeddings?.account ?? accounts[0]?.id ?? ''))
  const [model, setModel] = useState(settings.embeddings?.model ?? '')
  const action = useAction()
  const t = useT()
  const [confirmDialog, confirm] = useConfirm()
  const put = (embeddings: object | null) =>
    action
      .run(() => api(`${base}/search/settings`, { method: 'PUT', body: { embeddings } }))
      .then((ok) => {
        if (ok) {
          toast({ message: t('settings.general.saved'), tone: 'success' })
          onSaved()
        }
      })
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const same = sameSession()
    if (
      settings.embeddings &&
      (Number(account) !== settings.embeddings.account || model.trim() !== settings.embeddings.model)
    ) {
      if (
        !(await confirm({
          title: t('settings.search.changeTitle'),
          body: t('settings.search.changeConfirm'),
          confirmLabel: t('settings.actions.save'),
        }))
      )
        return
    }
    if (same()) put({ account: Number(account), model: model.trim() })
  }
  const turnOff = async () => {
    const same = sameSession()
    const accepted = await confirm({
      title: t('settings.search.turnOffTitle'),
      body: t('settings.search.turnOffConfirm'),
      confirmLabel: t('settings.search.turnOff'),
      tone: 'danger',
    })
    if (accepted && same()) put(null)
  }
  const chosen = accounts.find((a) => String(a.id) === account)
  const listId = useId()
  const servedId = useId()

  if (accounts.length === 0) {
    return (
      <Notice tone="neutral">
        {t.rich('settings.search.accountsFirst', {
          link: (text) => <a href={`/w/${workspace}/admin/providers`}>{text}</a>,
        })}
      </Notice>
    )
  }
  return (
    <Panel padded>
      {confirmDialog}
      <form className="settings-form" onSubmit={submit} aria-label={t('settings.search.form')}>
        <div className="settings-form-row">
          <Field label={t('settings.search.account')}>
            <Select value={account} onChange={(e) => setAccount(e.target.value)}>
              {accounts.map((a) => (
                <option key={a.id} value={a.id}>
                  {a.display_name}
                </option>
              ))}
            </Select>
          </Field>
          <Field label={t('settings.actions.model')} required>
            <Input
              aria-describedby={chosen ? servedId : undefined}
              value={model}
              onChange={(e) => setModel(e.target.value)}
              maxLength={256}
              list={listId}
              placeholder="nomic-embed-text"
              spellCheck={false}
            />
          </Field>
          <datalist id={listId}>
            {chosen?.models.map((m) => (
              <option key={m.id} value={m.id} />
            ))}
          </datalist>
        </div>
        {chosen && (
          <p className="settings-muted" id={servedId}>
            {t.rich('settings.search.servedAt', { url: <code>{chosen.base_url}</code> })}
          </p>
        )}
        <Notice tone="warning">{t('settings.search.changeWarning')}</Notice>
        <Alert error={action.error} />
        <FormActions>
          <Button type="submit" variant="primary" loading={action.busy}>
            {t('settings.actions.save')}
          </Button>
          {settings.embeddings && (
            <Button variant="ghost" disabled={action.busy} onClick={turnOff}>
              {t('settings.search.turnOff')}
            </Button>
          )}
        </FormActions>
      </form>
    </Panel>
  )
}

function Endpoint({ endpoint, accounts }: { endpoint: ConsentEndpoint; accounts: ProviderAccount[] | undefined }) {
  const t = useT()
  const name = accountName(accounts, endpoint.account)
  return (
    <Facts
      items={[
        { term: t('settings.search.account'), value: name ?? t('settings.search.anAccount') },
        { term: t('settings.actions.model'), value: endpoint.model },
        { term: t('settings.actions.baseUrl'), value: endpoint.base_url },
      ]}
    />
  )
}

function SpaceConsent({
  url,
  space,
  accounts,
  members,
}: {
  url: string
  space: Space
  accounts: ProviderAccount[] | undefined
  members: Member[] | undefined
}) {
  const consent = useLoad(() => api<Consent>(url), [url])
  const [shown, setShown] = useState<Consent | null>(null)
  const [asking, setAsking] = useState(false)
  const [confirmDialog, confirm] = useConfirm()
  const action = useAction()
  const t = useT()
  const c = shown ?? consent.data
  const canDecide = space.role === 'owner' || space.role === 'editor'
  const label = space.kind === 'private' ? t('settings.search.myFiles') : spaceLabel(space)
  const by =
    c?.given_by != null ? (members?.find((m) => m.id === c.given_by)?.name ?? t('settings.search.formerMember')) : null
  const strong = (text: ReactNode) => <strong>{text}</strong>

  const put = async (body: object) => {
    const ok = await action.run(async () => setShown(await api<Consent>(url, { method: 'PUT', body })))
    setAsking(false)
    if (!ok) {
      setShown(null)
      consent.reload()
    }
  }

  return (
    <Panel as="section" padded className="settings-panel-body" aria-label={label}>
      {confirmDialog}
      <header className="settings-section-head">
        <div className="settings-section-titles">
          <Heading level={3}>{label}</Heading>
        </div>
        {c?.endpoint &&
          (c.enabled ? (
            <Badge tone="success" dot>
              {t('settings.search.consentOn')}
            </Badge>
          ) : c.given_at ? (
            <Badge tone="warning">{t('settings.search.consentPaused')}</Badge>
          ) : (
            <Badge tone="neutral">{t('settings.search.consentOff')}</Badge>
          ))}
      </header>
      <Alert error={consent.error} />
      {!c && !consent.error && <Loading lines={2} />}
      {c && !c.endpoint && <p className="settings-muted">{t('settings.search.fullTextOnly')}</p>}
      {c?.endpoint && (
        <>
          <p className="settings-text">
            {c.enabled
              ? by && c.given_at
                ? t.rich('settings.search.onBy', { name: by, date: day(c.given_at), strong })
                : t.rich('settings.search.on', { strong })
              : c.given_at
                ? t.rich('settings.search.paused', { strong })
                : t.rich('settings.search.offState', { strong })}
          </p>
          <Endpoint endpoint={c.endpoint} accounts={accounts} />
          {!canDecide && (
            <p className="settings-muted">
              {space.kind === 'private' ? t('settings.search.onlyOwner') : t('settings.search.onlyEditors')}
            </p>
          )}
          {canDecide && c.enabled && (
            <FormActions>
              <Button
                disabled={action.busy}
                onClick={async () => {
                  const same = sameSession()
                  const accepted = await confirm({
                    title: t('settings.search.withdrawTitle', { name: label }),
                    body: t('settings.search.withdrawConfirm'),
                    confirmLabel: t('settings.search.withdraw'),
                    tone: 'danger',
                  })
                  if (accepted && same()) put({ enabled: false })
                }}
              >
                {t('settings.search.withdraw')}
              </Button>
              <span className="settings-muted">{t('settings.search.withdrawNote')}</span>
            </FormActions>
          )}
          {canDecide && !c.enabled && !asking && (
            <FormActions>
              <Button disabled={action.busy} onClick={() => setAsking(true)}>
                {t('settings.search.consent')}
              </Button>
            </FormActions>
          )}
          {canDecide && !c.enabled && asking && (
            <fieldset className="settings-fieldset" aria-label={t('settings.search.consentFor', { name: label })}>
              <Notice tone="warning" title={t('settings.search.consentFor', { name: label })}>
                {t.rich(space.kind === 'private' ? 'settings.search.askPrivate' : 'settings.search.askShared', {
                  name: label,
                  url: <code>{c.endpoint.base_url}</code>,
                  model: <code>{c.endpoint.model}</code>,
                })}
              </Notice>
              <FormActions>
                <Button disabled={action.busy} onClick={() => put({ enabled: true, endpoint: c.endpoint })}>
                  {t('settings.search.yes')}
                </Button>
                <Button variant="ghost" onClick={() => setAsking(false)}>
                  {t('common.cancel')}
                </Button>
              </FormActions>
            </fieldset>
          )}
        </>
      )}
      <Alert error={action.error} />
    </Panel>
  )
}
