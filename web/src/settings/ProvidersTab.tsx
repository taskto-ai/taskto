import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import {
  api,
  codeText,
  type ListedModel,
  listedModels,
  type Model,
  type ProviderAccount,
  type ProviderCheck,
  type ProviderModelList,
  previewListedModels,
  refreshListedModels,
  ws,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { type ConfirmOptions, useConfirm } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { MenuItem, MenuSeparator, MoreMenu } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Textarea } from '../ui/Textarea'
import type { Scope } from './areas'
import { ModelChooser } from './ModelChooser'
import { Alert, EgressMessage, Loading, Section, SettingsTab, useAction, useRefocus } from './parts'

export function ProvidersTab({ workspace, scope }: { workspace: number; scope: Scope }) {
  const admin = scope === 'workspace'
  const t = useT()
  return (
    <SettingsTab title={t('settings.tabs.providers')} help={t('settings.help.providers')}>
      {!admin && (
        <Notice tone="neutral" title={t('settings.agentActivity.notice.title')}>
          {t('settings.agentActivity.notice.body')}
        </Notice>
      )}
      <Accounts
        title={t('settings.providers.workspaceTitle')}
        base={`${ws(workspace)}/providers`}
        editable={admin}
        intro={admin ? t('settings.providers.workspaceIntroAdmin') : t('settings.providers.workspaceIntro')}
      />
      {!admin && (
        <Accounts
          title={t('settings.providers.ownTitle')}
          base="/api/me/providers"
          editable
          intro={t('settings.providers.ownIntro')}
        />
      )}
    </SettingsTab>
  )
}

function Accounts({ title, base, editable, intro }: { title: string; base: string; editable: boolean; intro: string }) {
  const accounts = useLoad(() => api<{ providers: ProviderAccount[] }>(base).then((r) => r.providers), [base])
  const [editing, setEditing] = useState<number | 'new' | null>(null)
  const [confirmDialog, confirm] = useConfirm()
  const t = useT()
  const refocus = useRefocus(accounts.data)
  const done = () => {
    if (accounts.data?.length === 0) refocus.after()
    setEditing(null)
    accounts.reload()
  }
  const removed = () => {
    refocus.after()
    accounts.reload()
  }
  const add = (
    <Button icon="plus" onClick={() => setEditing('new')}>
      {t('settings.providers.add')}
    </Button>
  )
  const empty = accounts.data?.length === 0
  const account = typeof editing === 'number' ? accounts.data?.find((a) => a.id === editing) : undefined
  return (
    <Section title={title} help={intro} actions={editable && !empty && add} headingRef={refocus.heading}>
      <Alert error={accounts.error} />
      {!accounts.data && !accounts.error && <Loading lines={2} />}
      {empty && (
        <Panel>
          <EmptyState title={t('settings.providers.none')} actions={editable && add}>
            {editable && t('settings.providers.noneHelp')}
          </EmptyState>
        </Panel>
      )}
      {accounts.data && accounts.data.length > 0 && (
        <Panel>
          <Rows label={title}>
            {accounts.data.map((a) => (
              <AccountRow
                key={a.id}
                base={base}
                account={a}
                editable={editable}
                onEdit={() => setEditing(a.id)}
                onRemoved={removed}
                confirm={confirm}
              />
            ))}
          </Rows>
        </Panel>
      )}
      {(editing === 'new' || account) && (
        <AccountForm
          key={account?.id ?? 'new'}
          base={base}
          account={account}
          onDone={done}
          onCancel={() => setEditing(null)}
        />
      )}
      {confirmDialog}
    </Section>
  )
}

function AccountRow({
  base,
  account: a,
  editable,
  onEdit,
  onRemoved,
  confirm,
}: {
  base: string
  account: ProviderAccount
  editable: boolean
  onEdit: () => void
  onRemoved: () => void
  confirm: Confirm
}) {
  const [check, setCheck] = useState<ProviderCheck | null>(null)
  const action = useAction()
  const t = useT()
  const f = useFormat()
  const test = () => {
    setCheck(null)
    action.run(async () => setCheck(await api<ProviderCheck>(`${base}/${a.id}/test`, { method: 'POST' })))
  }
  const remove = async () => {
    const yes = await confirm({
      title: t('settings.providers.removeQuestion', { name: a.display_name }),
      confirmLabel: t('settings.actions.removeConfirm'),
      tone: 'danger',
    })
    if (yes) action.run(() => api(`${base}/${a.id}`, { method: 'DELETE' })).then((ok) => ok && onRemoved())
  }

  return (
    <Row
      title={a.display_name}
      status={
        <>
          {check?.ok && (
            <Badge tone="success" dot>
              {t('settings.providers.answered')}
            </Badge>
          )}
          {check && !check.ok && (
            <Badge tone="danger" dot>
              {t('settings.providers.failing')}
            </Badge>
          )}
          {a.api_key === 'set' ? (
            <Badge>{t('settings.providers.keySet')}</Badge>
          ) : (
            <Badge>{t('settings.providers.keyNotSet')}</Badge>
          )}
        </>
      }
      detail={
        <span className="settings-row-extra">
          <span>
            <code>{a.base_url}</code>
          </span>
          <span>{f.list(a.models.map((m) => m.name || m.id))}</span>
          {action.busy && !check && <span>{t('settings.providers.testing')}</span>}
          {check?.ok && (
            <span role="status">
              {check.missing?.length
                ? t('settings.providers.answeredMissing', { models: f.list(check.missing) })
                : t('settings.providers.answeredAll')}
            </span>
          )}
          {check && !check.ok && (
            <span role="alert" className="settings-error-text">
              <EgressMessage code={check.code} fallback={codeText(check.code, check.params, check.error ?? '')} />
            </span>
          )}
          {action.error && (
            <span role="alert" className="settings-error-text">
              <EgressMessage code={action.code} fallback={action.error} />
            </span>
          )}
        </span>
      }
      actions={
        editable && (
          <>
            <Button
              size="sm"
              aria-label={t('settings.actions.testNamed', { name: a.display_name })}
              loading={action.busy && !check}
              disabled={action.busy}
              onClick={test}
            >
              {t('settings.actions.test')}
            </Button>
            <MoreMenu label={t('settings.moreFor', { name: a.display_name })}>
              <MenuItem icon="edit" onSelect={onEdit}>
                {t('settings.actions.edit')}
              </MenuItem>
              <MenuSeparator />
              <MenuItem tone="danger" onSelect={remove} disabled={action.busy}>
                {t('settings.actions.remove')}
              </MenuItem>
            </MoreMenu>
          </>
        )
      }
    />
  )
}

type Confirm = (options: ConfirmOptions) => Promise<boolean>

function modelIDs(text: string): string[] {
  return [...new Set(text.split('\n').map((l) => l.trim()))].filter(Boolean)
}

function parseModels(text: string, before: Model[], listed: (id: string) => ListedModel | undefined): Model[] {
  return modelIDs(text).map((id) => {
    const kept = before.find((m) => m.id === id)
    if (kept) return kept
    const found = listed(id)
    if (!found) return { id }
    const m: Model = { id, name: found.name }
    if (found.context_window) m.context_window = found.context_window
    if (found.max_tokens) m.max_tokens = found.max_tokens
    if (found.images) m.images = true
    return m
  })
}

function toggled(text: string, id: string, on: boolean): string {
  const ids = modelIDs(text).filter((m) => m !== id)
  return (on ? [...ids, id] : ids).join('\n')
}

const openCodeGoURL = 'https://opencode.ai/inference/go/openai/v1'

type Fetched = { inputs: string; list: ProviderModelList }

const inputsOf = (baseURL: string, key: string) => `${baseURL}\n${key}`

function useListing(base: string, account: ProviderAccount | undefined, baseURL: string, key: string) {
  const [fetched, setFetched] = useState<Fetched | null>(null)
  const [picked, setPicked] = useState<{ inputs: string; models: Map<string, ListedModel> } | null>(null)
  const action = useAction()
  const id = account?.id
  const storedURL = account?.base_url ?? ''
  const run = action.run
  useEffect(() => {
    if (id === undefined) return
    void run(async () => {
      const list = await listedModels(base, id)
      if (list.fetched_at) setFetched({ inputs: inputsOf(storedURL, ''), list })
    })
  }, [base, id, storedURL, run])
  const current = inputsOf(baseURL, key)
  const list = fetched?.inputs === current ? fetched.list : null
  const find = () => {
    const saved = account && baseURL === account.base_url && !key
    void action.run(async () =>
      setFetched({
        inputs: current,
        list: saved
          ? await refreshListedModels(base, account.id)
          : await previewListedModels(base, key ? { base_url: baseURL, api_key: key } : { base_url: baseURL }),
      }),
    )
  }
  const pick = (model: string) => {
    const found = list?.models.find((m) => m.id === model)
    if (!found) return
    setPicked((p) => {
      const models = new Map(p?.inputs === current ? p.models : [])
      models.set(found.id, found)
      return { inputs: current, models }
    })
  }
  const meta = (model: string) =>
    list?.models.find((m) => m.id === model) ?? (picked?.inputs === current ? picked.models.get(model) : undefined)
  return { listing: { list, error: action.error, code: action.code, busy: action.busy }, find, pick, meta }
}

function AccountForm({
  base,
  account,
  onDone,
  onCancel,
}: {
  base: string
  account?: ProviderAccount
  onDone: () => void
  onCancel: () => void
}) {
  const [manualModels, setManualModels] = useState(false)
  const [nameError, setNameError] = useState(false)
  const nameRef = useRef<HTMLInputElement>(null)
  const modelsRef = useRef<HTMLTextAreaElement>(null)
  const [internalName] = useState(
    () =>
      `s-${Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('')}`,
  )
  const [form, setForm] = useState({
    display_name: account?.display_name ?? '',
    base_url: account?.base_url ?? '',
    models: account?.models.map((m) => m.id).join('\n') ?? '',
    api_key: '',
    remove_key: false,
  })
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) =>
    setForm((f) => ({ ...f, [key]: e.target.value }))
  useEffect(() => {
    if (manualModels) modelsRef.current?.focus()
  }, [manualModels])
  const action = useAction()
  const t = useT()
  const hasKey = account?.api_key === 'set'
  const formId = useId()
  const { listing, find, pick, meta } = useListing(base, account, form.base_url.trim(), form.api_key.trim())

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const displayName = form.display_name.trim()
    if (!displayName) {
      setNameError(true)
      nameRef.current?.focus()
      return
    }
    const models = parseModels(form.models, account?.models ?? [], meta)
    const key = form.api_key.trim()
    const body: Record<string, unknown> = {
      display_name: displayName,
      base_url: form.base_url.trim(),
      models,
    }
    if (key) body.api_key = key
    else if (form.remove_key) body.api_key = null
    const ok = await action.run(() =>
      account
        ? api(`${base}/${account.id}`, { method: 'PATCH', body })
        : api(base, { method: 'POST', body: { name: internalName, ...body } }),
    )
    if (ok) onDone()
  }

  const chosen = modelIDs(form.models)
  const unlisted = chosen.filter((id) => !listing.list?.models.some((m) => m.id === id))
  const label = account
    ? t('settings.actions.editNamed', { name: account.display_name })
    : t('settings.providers.newAccount')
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
          <>
            <p>
              {t('settings.providers.openCodeGoIntro')}{' '}
              <a href="https://opencode.ai/docs/go/" target="_blank" rel="noreferrer">
                {t('settings.providers.openCodeGoTerms')}
              </a>
            </p>
            <Button
              type="button"
              onClick={() => {
                setForm((f) => ({
                  ...f,
                  display_name: f.display_name || 'OpenCode Go',
                  base_url: openCodeGoURL,
                  models: f.models || 'glm-5.3-flash',
                }))
              }}
            >
              {t('settings.providers.useOpenCodeGo')}
            </Button>
          </>
        )}
        {!account && form.base_url.trim() === openCodeGoURL && <p>{t('settings.providers.openCodeGoHint')}</p>}
        <Field label={t('settings.actions.name')} required error={nameError && t('settings.providers.nameRequired')}>
          <Input
            ref={nameRef}
            value={form.display_name}
            onChange={(e) => {
              setNameError(false)
              set('display_name')(e)
            }}
            maxLength={100}
          />
        </Field>
        <Field label={t('settings.providers.address')} hint={t('settings.providers.urlHint')} required>
          <Input
            type="url"
            value={form.base_url}
            onChange={set('base_url')}
            placeholder="http://localhost:11434/v1"
            spellCheck={false}
          />
        </Field>
        <Field
          label={hasKey ? t('settings.actions.newApiKey') : t('settings.actions.apiKey')}
          hint={hasKey ? t('settings.providers.keyHintStored') : t('settings.providers.keyHint')}
        >
          <Input
            type="password"
            value={form.api_key}
            onChange={set('api_key')}
            autoComplete="new-password"
            spellCheck={false}
            placeholder={hasKey ? t('settings.actions.keepKey') : t('settings.actions.optional')}
          />
        </Field>
        {hasKey && (
          <Checkbox
            label={t('settings.providers.removeKey')}
            checked={form.remove_key}
            disabled={form.api_key.trim() !== ''}
            onChange={(e) => setForm((f) => ({ ...f, remove_key: e.target.checked }))}
          />
        )}
        <ModelChooser
          listing={listing}
          chosen={chosen}
          onToggle={(id, on) => {
            if (on) pick(id)
            setForm((f) => ({ ...f, models: toggled(f.models, id, on) }))
          }}
          onFind={find}
          canFind={form.base_url.trim() !== ''}
        />
        {listing.list && chosen.length > 0 && !manualModels && unlisted.length === 0 ? (
          <Button type="button" onClick={() => setManualModels(true)}>
            {t('settings.providers.addModelById')}
          </Button>
        ) : (
          <Field label={t('settings.providers.models')} hint={t('settings.providers.modelsHint')} required>
            <Textarea
              ref={modelsRef}
              value={form.models}
              onChange={set('models')}
              rows={3}
              spellCheck={false}
              placeholder="llama3.1:8b"
            />
          </Field>
        )}
        <Alert error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}
