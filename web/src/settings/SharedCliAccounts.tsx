import { type FormEvent, useId, useState } from 'react'
import {
  api,
  CLI_PRODUCTS,
  type CliAccountMode,
  type CliMemberModes,
  codeText,
  type SharedCliAccount,
  type SharedCliAccounts,
  type SharedCliName,
  ws,
} from '../api'
import { type Key, type Params, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { type ConfirmOptions, useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { Email } from '../ui/Email'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { MenuItem, MenuSeparator, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { AvailabilityHelp, CliLimits } from './CliAccountsTab'
import { Alert, Loading, Section, useAction } from './parts'

export const SHARED_TERMS: Record<SharedCliName, { label: Key; href: string }[]> = {
  claude: [
    { label: 'settings.sharedCli.terms.anthropicCommercial', href: 'https://www.anthropic.com/legal/commercial-terms' },
    { label: 'settings.sharedCli.terms.claudeCodeLegal', href: 'https://code.claude.com/docs/en/legal-and-compliance' },
  ],
  codex: [
    { label: 'settings.sharedCli.terms.openaiServices', href: 'https://openai.com/policies/services-agreement/' },
  ],
  grok: [{ label: 'settings.sharedCli.terms.xaiEnterprise', href: 'https://x.ai/legal/terms-of-service-enterprise' }],
}

export const MODE_LABEL: Record<CliAccountMode, Key> = {
  own_else_shared: 'settings.sharedCli.modes.own_else_shared',
  own: 'settings.sharedCli.modes.own',
  shared: 'settings.sharedCli.modes.shared',
}

const YOURS: Record<CliAccountMode, Key> = {
  own_else_shared: 'settings.sharedCli.yours.own_else_shared',
  own: 'settings.sharedCli.yours.own',
  shared: 'settings.sharedCli.yours.shared',
}

const DEFAULT_URL: Record<SharedCliName, string> = {
  claude: 'https://api.anthropic.com',
  codex: 'https://api.openai.com',
  grok: 'https://api.x.ai',
}

type Test = { ok: boolean; message: string; code?: string; params?: Params }

export function SharedCliAccountsPanel({
  workspace,
  admin,
  operator = false,
  runtimeOff = false,
}: {
  workspace: number
  admin: boolean
  operator?: boolean
  runtimeOff?: boolean
}) {
  const base = `${ws(workspace)}/cli-accounts`
  const list = useLoad(() => api<SharedCliAccounts>(base), [base])
  const [editing, setEditing] = useState<number | 'new' | null>(null)
  const [confirmDialog, confirm] = useConfirm()
  const t = useT()
  const done = () => {
    setEditing(null)
    list.reload()
  }
  const add = (
    <Button icon="plus" onClick={() => setEditing('new')}>
      {t('settings.sharedCli.add')}
    </Button>
  )
  const empty = list.data?.accounts.length === 0
  const canAdd = admin && list.data?.reason_code !== 'shared_accounts_off'
  const notRunning = canAdd && list.data?.enabled === false
  const account = typeof editing === 'number' ? list.data?.accounts.find((a) => a.id === editing) : undefined
  return (
    <Section
      title={t('settings.sharedCli.title')}
      help={t('settings.sharedCli.intro')}
      actions={canAdd && !empty && add}
    >
      <Alert error={list.error} />
      {list.data &&
        !list.data.enabled &&
        list.data.reason &&
        !(runtimeOff && list.data.reason_code === 'cli_workers_off') && (
          <Notice tone="neutral">
            {list.data.reason_code === 'cli_workers_off' ? (
              <AvailabilityHelp operator={operator} />
            ) : (
              codeText(list.data.reason_code, undefined, list.data.reason)
            )}
          </Notice>
        )}
      {notRunning && <Notice tone="neutral">{t('settings.sharedCli.notRunning')}</Notice>}
      {!admin && list.data && !runtimeOff && <Notice tone="info">{t(YOURS[list.data.mode])}</Notice>}
      {!list.data && !list.error && <Loading lines={2} />}
      {empty && (
        <Panel>
          <EmptyState title={t('settings.sharedCli.none')} actions={canAdd && add}>
            {canAdd && t('settings.sharedCli.noneHelp')}
          </EmptyState>
        </Panel>
      )}
      {list.data && list.data.accounts.length > 0 && (
        <Panel>
          <Rows label={t('settings.sharedCli.title')}>
            {list.data.accounts.map((a) => (
              <SharedRow
                key={a.id}
                base={base}
                account={a}
                admin={admin}
                onEdit={() => setEditing(a.id)}
                onRemoved={done}
                confirm={confirm}
              />
            ))}
          </Rows>
        </Panel>
      )}
      <ul className="settings-terms" aria-label={t('settings.sharedCli.termsLabel')}>
        {(Object.keys(SHARED_TERMS) as SharedCliName[]).map((cli) => (
          <li key={cli}>
            {t('settings.sharedCli.termsOf', { name: CLI_PRODUCTS[cli] })}{' '}
            <Details
              items={SHARED_TERMS[cli].map((term) => (
                <a key={term.href} href={term.href} target="_blank" rel="noopener noreferrer">
                  {t(term.label)}
                </a>
              ))}
            />
          </li>
        ))}
      </ul>
      {(editing === 'new' || account) && (
        <SharedForm
          key={account?.id ?? 'new'}
          base={base}
          account={account}
          onDone={done}
          onCancel={() => setEditing(null)}
        />
      )}
      {admin && <Modes base={base} onChanged={list.reload} />}
      {confirmDialog}
    </Section>
  )
}

function SharedRow({
  base,
  account: a,
  admin,
  onEdit,
  onRemoved,
  confirm,
}: {
  base: string
  account: SharedCliAccount
  admin: boolean
  onEdit: () => void
  onRemoved: () => void
  confirm: (options: ConfirmOptions) => Promise<boolean>
}) {
  const [test, setTest] = useState<Test | null>(null)
  const action = useAction()
  const t = useT()
  const title = t('settings.cliAccounts.accountLabeled', { name: a.name, label: a.label })
  const run = () => {
    setTest(null)
    action.run(async () => setTest(await api<Test>(`${base}/${a.id}/test`, { method: 'POST', body: {} })))
  }
  const remove = async () => {
    const yes = await confirm({
      title: t('settings.sharedCli.removeQuestion', { name: title }),
      confirmLabel: t('settings.actions.removeConfirm'),
      tone: 'danger',
    })
    if (yes) action.run(() => api(`${base}/${a.id}`, { method: 'DELETE' })).then((ok) => ok && onRemoved())
  }
  return (
    <Row
      title={title}
      status={
        test &&
        (test.ok ? (
          <Badge tone="success" dot>
            {t('settings.sharedCli.accepted')}
          </Badge>
        ) : (
          <Badge tone="danger" dot>
            {t('settings.sharedCli.refused')}
          </Badge>
        ))
      }
      detail={
        <span className="settings-row-extra">
          <Details
            items={[
              <code key="url">{a.base_url}</code>,
              a.model && t.rich('settings.sharedCli.model', { model: <code>{a.model}</code> }),
              t('settings.sharedCli.keySet'),
            ]}
          />
          {admin && <span>{t('settings.sharedCli.testHelp')}</span>}
          {test && (
            <span role={test.ok ? 'status' : 'alert'} className={test.ok ? undefined : 'settings-error-text'}>
              {test.ok ? t('settings.sharedCli.keyAccepted') : codeText(test.code, test.params, test.message)}
            </span>
          )}
          {action.error && (
            <span role="alert" className="settings-error-text">
              {action.error}
            </span>
          )}
          <CliLimits
            account={{
              id: String(a.id),
              cli: a.cli,
              slot: 0,
              label: a.label,
              name: a.name,
              available: true,
              state: 'connected',
              auth_method: 'api_key',
              limits: a.limits,
              limits_at: a.limits_at,
              login: null,
              node_id: null,
              node_name: '',
              node_online: false,
            }}
          />
        </span>
      }
      actions={
        admin && (
          <>
            <Button
              size="sm"
              aria-label={t('settings.actions.testNamed', { name: title })}
              loading={action.busy && !test}
              disabled={action.busy}
              onClick={run}
            >
              {t('settings.actions.test')}
            </Button>
            <MoreMenu label={t('settings.moreFor', { name: title })}>
              <MenuItem icon="edit" onSelect={onEdit}>
                {t('settings.actions.edit')}
              </MenuItem>
              <MenuSeparator />
              <MenuItem icon="trash" tone="danger" onSelect={remove} disabled={action.busy}>
                {t('settings.actions.remove')}
              </MenuItem>
            </MoreMenu>
          </>
        )
      }
    />
  )
}

function SharedForm({
  base,
  account,
  onDone,
  onCancel,
}: {
  base: string
  account?: SharedCliAccount
  onDone: () => void
  onCancel: () => void
}) {
  const [form, setForm] = useState({
    cli: (account?.cli ?? 'claude') as SharedCliName,
    label: account?.label ?? '',
    base_url: account?.base_url ?? '',
    model: account?.model ?? '',
    api_key: '',
  })
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) =>
    setForm((f) => ({ ...f, [key]: e.target.value }))
  const action = useAction()
  const t = useT()
  const formId = useId()
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const body: Record<string, string> = { label: form.label.trim(), model: form.model.trim() }
    if (form.base_url.trim()) body.base_url = form.base_url.trim()
    if (form.api_key.trim()) body.api_key = form.api_key.trim()
    const ok = await action.run(() =>
      account
        ? api(`${base}/${account.id}`, { method: 'PATCH', body })
        : api(base, { method: 'POST', body: { cli: form.cli, ...body } }),
    )
    if (ok) onDone()
  }
  const label = account
    ? t('settings.actions.editNamed', {
        name: t('settings.cliAccounts.accountLabeled', { name: account.name, label: account.label }),
      })
    : t('settings.sharedCli.newAccount')
  return (
    <Dialog
      open
      onClose={onCancel}
      title={label}
      actions={
        <>
          <Button onClick={onCancel}>{t('common.cancel')}</Button>
          <Button type="submit" form={formId} variant="primary" loading={action.busy}>
            {account ? t('settings.actions.save') : t('settings.actions.add')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit} aria-label={label}>
        {!account && (
          <Field label={t('settings.sharedCli.cli')}>
            <Select value={form.cli} onChange={set('cli')}>
              {(Object.keys(SHARED_TERMS) as SharedCliName[]).map((cli) => (
                <option key={cli} value={cli}>
                  {CLI_PRODUCTS[cli]}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <Field label={t('settings.actions.name')} required>
          <Input
            value={form.label}
            onChange={set('label')}
            maxLength={60}
            placeholder={t('settings.sharedCli.namePlaceholder')}
          />
        </Field>
        <Field
          label={t('settings.sharedCli.address')}
          hint={t('settings.sharedCli.addressHint', { name: CLI_PRODUCTS[form.cli] })}
        >
          <Input
            type="url"
            value={form.base_url}
            onChange={set('base_url')}
            placeholder={DEFAULT_URL[form.cli]}
            spellCheck={false}
          />
        </Field>
        <Field label={t('settings.actions.model')} hint={t('settings.sharedCli.modelHint')}>
          <Input
            value={form.model}
            onChange={set('model')}
            maxLength={128}
            spellCheck={false}
            placeholder={t('settings.actions.optional')}
          />
        </Field>
        <Field
          label={account ? t('settings.actions.newApiKey') : t('settings.actions.apiKey')}
          hint={t('settings.sharedCli.keyHint')}
          required={!account}
        >
          <Input
            type="password"
            value={form.api_key}
            onChange={set('api_key')}
            autoComplete="new-password"
            spellCheck={false}
            placeholder={account ? t('settings.actions.keepKey') : ''}
          />
        </Field>
        <Alert error={action.error} />
      </form>
    </Dialog>
  )
}

function Modes({ base, onChanged }: { base: string; onChanged: () => void }) {
  const modes = useLoad(() => api<CliMemberModes>(`${base}/modes`), [base])
  const action = useAction()
  const t = useT()
  const save = (body: unknown) =>
    action
      .run(() => api(`${base}/modes`, { method: 'PATCH', body }))
      .then((ok) => {
        if (!ok) return
        modes.reload()
        onChanged()
      })
  if (!modes.data) return <Alert error={modes.error} />
  const defaultMode = modes.data.default_mode
  return (
    <Section title={t('settings.sharedCli.modesTitle')} help={t('settings.sharedCli.modesHelp')} level={3}>
      <Field label={t('settings.sharedCli.defaultMode')}>
        <Select
          value={modes.data.default_mode}
          disabled={action.busy}
          onChange={(e) => save({ default_mode: e.target.value })}
        >
          {(Object.keys(MODE_LABEL) as CliAccountMode[]).map((m) => (
            <option key={m} value={m}>
              {t(MODE_LABEL[m])}
            </option>
          ))}
        </Select>
      </Field>
      <Panel>
        <ul className="settings-modes">
          {modes.data.members.map((m) => (
            <li key={m.user_id} className="settings-mode">
              <span className="settings-person-text">
                <span className="settings-person-name">{m.name}</span>
                <span className="settings-muted">
                  <Email address={m.email} />
                </span>
              </span>
              <Select
                size="sm"
                className="settings-mode-select"
                aria-label={t('settings.sharedCli.accountsFor', { name: m.name })}
                value={m.mode ?? ''}
                disabled={action.busy}
                onChange={(e) => save({ members: { [m.user_id]: e.target.value || null } })}
              >
                <option value="">{t('settings.sharedCli.theDefault', { mode: t(MODE_LABEL[defaultMode]) })}</option>
                {(Object.keys(MODE_LABEL) as CliAccountMode[]).map((mode) => (
                  <option key={mode} value={mode}>
                    {t(MODE_LABEL[mode])}
                  </option>
                ))}
              </Select>
            </li>
          ))}
        </ul>
      </Panel>
      <Alert error={action.error} />
    </Section>
  )
}
