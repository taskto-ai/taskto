import { type FormEvent, useId, useState } from 'react'
import { ApiError, api, type Token, type TokenCreated, type TokenList, ws } from '../api'
import { type Key, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Details } from '../ui/Details'
import { Dialog } from '../ui/Dialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Heading } from '../ui/Heading'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Row, Rows } from '../ui/Rows'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'
import { AssistantGrant, type Grant, restricted } from './AssistantGrant'
import { Alert, CopyButton, CopyField, day, FormActions, Loading, SettingsTab, useAction } from './parts'
import { useReauth } from './useReauth'

type Made = TokenCreated
type Scope = Pick<Token, 'read_conversations' | 'file_tools' | 'app_control'>
type Proof = { password: string; code: string }

const WIDENING = {
  read_conversations: {
    question: 'settings.tokens.allowReadsQuestion',
    hint: 'settings.tokens.readConversationsHint',
    allow: 'settings.tokens.allowReads',
  },
  file_tools: {
    question: 'settings.tokens.allowFilesQuestion',
    hint: 'settings.tokens.fileToolsHint',
    allow: 'settings.tokens.allowFiles',
  },
  app_control: {
    question: 'settings.tokens.allowControlQuestion',
    hint: 'settings.tokens.appControlHint',
    allow: 'settings.tokens.allowControl',
  },
} as const satisfies Record<keyof Scope, Record<'question' | 'hint' | 'allow', Key>>

const EXPIRY: { days: number | null; label: Key }[] = [
  { days: 30, label: 'settings.tokens.expiry.days30' },
  { days: 90, label: 'settings.tokens.expiry.days90' },
  { days: 365, label: 'settings.tokens.expiry.year' },
  { days: null, label: 'settings.tokens.expiry.never' },
]

type ExpiryOption = { days: number | null; label: Key | null }

function expiryOptions(maxDays: number | null): ExpiryOption[] {
  if (maxDays === null) return EXPIRY
  const within = EXPIRY.filter((x) => x.days !== null && x.days <= maxDays)
  return within.some((x) => x.days === maxDays) ? within : [...within, { days: maxDays, label: null }]
}

export function TokensTab({
  workspace,
  workspaceName,
  admin,
  operator,
  hasPassword,
}: {
  admin: boolean
  operator: boolean
  hasPassword: boolean
  workspace: number
  workspaceName: string
}) {
  const base = `${ws(workspace)}/tokens`
  const list = useLoad(() => api<TokenList>(base), [base])
  const tokens = { ...list, data: list.data ? (list.data.tokens ?? []) : undefined }
  const maxDays = list.data?.max_days ?? null
  const [made, setMade] = useState<Made | null>(null)
  const [creating, setCreating] = useState<'general' | 'assistant' | null>(null)
  const [editing, setEditing] = useState<Token | null>(null)
  const [widening, setWidening] = useState<{ token: Token; scope: keyof Scope } | null>(null)
  const f = useFormat()
  const action = useAction()
  const [confirmDialog, confirm] = useConfirm()
  const t = useT()

  const revoke = async (token: Token) => {
    const yes = await confirm({
      title: t('settings.tokens.revokeQuestion', { name: token.name }),
      confirmLabel: t('settings.tokens.revokeConfirm'),
      tone: 'danger',
    })
    if (!yes) return
    const ok = await action.run(() => api(`${base}/${token.id}`, { method: 'DELETE' }))
    if (!ok) return
    if (made?.id === token.id) setMade(null)
    tokens.reload()
  }

  const change = (token: Token, body: Partial<Scope>, proof?: Proof) =>
    api(`${base}/${token.id}`, {
      method: 'PATCH',
      body: {
        read_conversations: token.read_conversations,
        ...body,
        scope_revision: token.scope_revision,
        ...proof,
      },
    })

  const flip = async (token: Token, scope: keyof Scope, enabled: boolean) => {
    if (enabled) {
      setWidening({ token, scope })
      return
    }
    await action.run(() => change(token, { [scope]: false }))
    tokens.reload()
  }

  const held = made !== null
  const createButton = (
    <Button variant="primary" icon="plus" disabled={held} onClick={() => setCreating('general')}>
      {t('settings.tokens.create')}
    </Button>
  )
  const empty = tokens.data?.length === 0

  return (
    <SettingsTab
      title={t('settings.tokens.title')}
      help={t('settings.help.tokens', { workspace: workspaceName })}
      actions={!empty && createButton}
    >
      <Panel padded className="settings-panel-body">
        <Heading level={3} size="subsection">
          {t('settings.tokens.assistants')}
        </Heading>
        <p className="settings-muted">{t('settings.tokens.consent')}</p>
        <FormActions>
          <Button disabled={held} onClick={() => setCreating('assistant')}>
            {t('settings.tokens.connectAssistant')}
          </Button>
        </FormActions>
      </Panel>
      {editing && (
        <EditAssistant
          token={editing}
          admin={admin}
          operator={operator}
          hasPassword={hasPassword}
          base={base}
          onClose={() => {
            setEditing(null)
            tokens.reload()
          }}
        />
      )}
      {made && <NewToken key={made.id} made={made} onDone={() => setMade(null)} />}
      <Alert error={tokens.error ?? action.error} />
      {!tokens.data && !tokens.error && <Loading />}
      {empty && (
        <EmptyState title={t('settings.tokens.none')} actions={createButton}>
          {t('settings.tokens.noneHelp')}
        </EmptyState>
      )}
      {tokens.data && tokens.data.length > 0 && (
        <Panel>
          <Rows label={t('settings.tokens.yours')}>
            {tokens.data.map((token) => {
              const expired = token.expires_at !== null && new Date(token.expires_at).getTime() <= Date.now()
              return (
                <Row
                  key={token.id}
                  title={token.name}
                  detail={
                    <Details
                      items={[
                        t('settings.tokens.created', {
                          date: token.assistant ? f.dateTime(token.created_at) : day(token.created_at),
                        }),
                        token.last_used_at
                          ? t('settings.tokens.lastUsed', {
                              date: token.assistant ? f.dateTime(token.last_used_at) : day(token.last_used_at),
                            })
                          : t('settings.tokens.neverUsed'),
                        expiry(t, token.expires_at),
                        ...(token.assistant
                          ? [
                              token.assistant.host || t('settings.tokens.local'),
                              t(
                                token.assistant.open === 'automatic'
                                  ? 'settings.tokens.automatic'
                                  : token.assistant.open === 'ask'
                                    ? 'settings.tokens.ask'
                                    : 'settings.tokens.blocked',
                              ),
                              ...choicesOf(t, token.assistant),
                            ]
                          : []),
                      ]}
                    />
                  }
                  status={
                    expired ? (
                      <Badge tone="neutral">{t('settings.tokens.expiredBadge')}</Badge>
                    ) : token.audit_read ? (
                      <Badge tone="neutral">{t('settings.tokens.auditOnly')}</Badge>
                    ) : undefined
                  }
                  actions={
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label={t('common.labelFor', {
                        label: t('settings.tokens.revoke'),
                        name: token.name,
                      })}
                      disabled={action.busy}
                      onClick={() => revoke(token)}
                    >
                      {t('settings.tokens.revoke')}
                    </Button>
                  }
                >
                  {!token.audit_read && (
                    <div className="settings-form">
                      <Switch
                        label={t('settings.tokens.readConversations')}
                        aria-label={t('common.labelFor', {
                          label: t('settings.tokens.readConversations'),
                          name: token.name,
                        })}
                        checked={token.read_conversations}
                        disabled={expired || action.busy || tokens.loading}
                        onChange={(event) => flip(token, 'read_conversations', event.target.checked)}
                      />
                      {!token.assistant && (
                        <Switch
                          label={t('settings.tokens.fileTools')}
                          aria-label={t('common.labelFor', {
                            label: t('settings.tokens.fileTools'),
                            name: token.name,
                          })}
                          checked={token.file_tools}
                          disabled={expired || action.busy || tokens.loading}
                          onChange={(event) => flip(token, 'file_tools', event.target.checked)}
                        />
                      )}
                      {!token.assistant && (
                        <Switch
                          label={t('settings.tokens.appControl')}
                          aria-label={t('common.labelFor', {
                            label: t('settings.tokens.appControl'),
                            name: token.name,
                          })}
                          checked={token.app_control}
                          disabled={expired || action.busy || tokens.loading}
                          onChange={(event) => flip(token, 'app_control', event.target.checked)}
                        />
                      )}
                      <Button
                        size="sm"
                        disabled={expired || action.busy || tokens.loading}
                        onClick={() => setEditing(token)}
                      >
                        {t(token.assistant ? 'settings.tokens.editAssistant' : 'settings.tokens.restrict')}
                      </Button>
                    </div>
                  )}
                </Row>
              )
            })}
          </Rows>
        </Panel>
      )}

      <details open={made ? true : undefined} className="settings-token-setup">
        <summary>{t('settings.tokens.connect')}</summary>
        <Setup token={made?.token} />
      </details>
      {creating && !held && (
        <CreateToken
          open
          admin={admin}
          operator={operator}
          scoped={creating === 'assistant'}
          maxDays={maxDays}
          base={base}
          onClose={() => setCreating(null)}
          onCreated={(token) => {
            setCreating(null)
            setMade(token)
            tokens.reload()
          }}
        />
      )}
      {widening && (
        <WidenToken
          token={widening.token}
          scope={widening.scope}
          hasPassword={hasPassword}
          widen={(proof) => change(widening.token, { [widening.scope]: true }, proof)}
          onClose={() => {
            setWidening(null)
            tokens.reload()
          }}
        />
      )}
      {confirmDialog}
    </SettingsTab>
  )
}

function choicesOf(t: T, grant: Grant): string[] {
  const given = [
    grant.write_docs && t('settings.tokens.mayWriteDocs'),
    grant.boards && t('settings.tokens.mayUseBoards'),
    grant.apps && t('settings.tokens.mayUseApps'),
  ].filter((x) => typeof x === 'string')
  return given.length > 0 ? given : [t('settings.tokens.noChoices')]
}

function expiry(t: T, at: string | null): string {
  if (!at) return t('settings.tokens.neverExpires')
  return new Date(at).getTime() <= Date.now()
    ? t('settings.tokens.expired', { date: day(at) })
    : t('settings.tokens.expires', { date: day(at) })
}

function CreateToken({
  admin,
  operator,
  scoped,
  maxDays,
  open,
  base,
  onClose,
  onCreated,
}: {
  admin: boolean
  operator: boolean
  scoped: boolean
  maxDays: number | null
  open: boolean
  base: string
  onClose: () => void
  onCreated: (t: Made) => void
}) {
  const [grant, setGrant] = useState(restricted)
  const [name, setName] = useState('')
  const f = useFormat()
  const options = expiryOptions(maxDays)
  const [days, setDays] = useState(String(maxDays === null ? 90 : Math.min(90, maxDays)))
  const [readConversations, setReadConversations] = useState(false)
  const [auditRead, setAuditRead] = useState(false)
  const [fileTools, setFileTools] = useState(true)
  const [appControl, setAppControl] = useState(false)
  const plain = !scoped && !auditRead
  const action = useAction()
  const t = useT()
  const formId = useId()
  const close = () => {
    if (!action.busy) onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (action.busy) return
    const expires_at = days
      ? new Date(Date.now() + Number(days) * 86_400_000 - (Number(days) === maxDays ? 300_000 : 0)).toISOString()
      : undefined
    let made: Made | undefined
    const ok = await action.run(async () => {
      made = await api<Made>(base, {
        method: 'POST',
        body: {
          name,
          expires_at,
          assistant: scoped ? grant : undefined,
          read_conversations: readConversations || undefined,
          audit_read: auditRead || undefined,
          file_tools: plain && !fileTools ? false : undefined,
          app_control: (plain && appControl) || undefined,
        },
      })
    })
    if (ok && made) {
      setName('')
      onCreated(made)
    }
  }
  return (
    <Dialog
      open={open}
      onClose={close}
      title={t(scoped ? 'settings.tokens.connectAssistant' : 'settings.tokens.newTitle')}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={action.busy}>
            {t('settings.tokens.create')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <p className="settings-muted">{t(scoped ? 'settings.tokens.consent' : 'settings.tokens.intro')}</p>
        <Field label={t('settings.tokens.name')} required>
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={100}
            placeholder={t('settings.tokens.namePlaceholder')}
            autoComplete="off"
            data-autofocus
          />
        </Field>
        <Field
          label={t('settings.tokens.expiresLabel')}
          hint={
            maxDays === null ? t('settings.tokens.expiryHint') : t('settings.tokens.expiryLimit', { count: maxDays })
          }
        >
          <Select value={days} onChange={(e) => setDays(e.target.value)}>
            {options.map((x) => (
              <option key={x.days ?? 'never'} value={x.days ?? ''}>
                {x.label
                  ? t(x.label)
                  : t('settings.tokens.expiry.within', {
                      days: f.number(x.days ?? 0, { style: 'unit', unit: 'day', unitDisplay: 'long' }),
                    })}
              </option>
            ))}
          </Select>
        </Field>
        <Switch
          label={t('settings.tokens.readConversations')}
          checked={readConversations}
          disabled={auditRead}
          onChange={(event) => setReadConversations(event.target.checked)}
        />
        <p className="settings-muted">{t('settings.tokens.readConversationsHint')}</p>
        {!scoped && (
          <>
            <Switch
              label={t('settings.tokens.fileTools')}
              checked={plain && fileTools}
              disabled={!plain}
              onChange={(event) => setFileTools(event.target.checked)}
            />
            <p className="settings-muted">{t('settings.tokens.fileToolsHint')}</p>
            <Switch
              label={t('settings.tokens.appControl')}
              checked={plain && appControl}
              disabled={!plain}
              onChange={(event) => setAppControl(event.target.checked)}
            />
            <p className="settings-muted">{t('settings.tokens.appControlHint')}</p>
          </>
        )}
        {admin && !scoped && (
          <>
            <Switch
              label={t('settings.tokens.auditRead')}
              checked={auditRead}
              onChange={(event) => {
                setAuditRead(event.target.checked)
                if (event.target.checked) setReadConversations(false)
              }}
            />
            <p className="settings-muted">{t('settings.tokens.auditReadHint')}</p>
          </>
        )}
        {scoped && (
          <AssistantGrant admin={admin} operator={operator} value={grant} onChange={setGrant} disabled={action.busy} />
        )}
        <Alert error={action.error} />
      </form>
    </Dialog>
  )
}

function NewToken({ made, onDone }: { made: Made; onDone: () => void }) {
  const t = useT()
  return (
    <Notice
      tone="warning"
      title={t('settings.tokens.newToken')}
      action={<Button onClick={onDone}>{t('settings.tokens.done')}</Button>}
    >
      <div className="settings-panel-body">
        <p className="settings-text">
          {t.rich('settings.tokens.made', {
            name: <strong>{made.name}</strong>,
            b: (text) => <strong>{text}</strong>,
          })}
        </p>
        <CopyField value={made.token} label={t('settings.tokens.newToken')} />
        <p className="settings-muted">{t('settings.tokens.held')}</p>
      </div>
    </Notice>
  )
}

function Setup({ token }: { token?: string }) {
  const t = useT()
  const url = `${window.location.origin}/mcp`
  const value = token ?? 'ttp_…'
  const snippets = [
    {
      label: t('settings.tokens.setup.env'),
      note: t('settings.tokens.setup.envNote'),
      text: `export TASKTO_TOKEN='${value}'`,
    },
    {
      label: 'Claude Code',
      note: t('settings.tokens.setup.claudeNote'),
      text: `claude mcp add --transport http --scope user taskto ${url} \\\n  --header "Authorization: Bearer $TASKTO_TOKEN"`,
    },
    {
      label: 'Codex',
      note: t('settings.tokens.setup.codexNote'),
      text: `codex mcp add taskto --url ${url} --bearer-token-env-var TASKTO_TOKEN`,
    },
    {
      label: t('settings.tokens.setup.other'),
      note: t('settings.tokens.setup.otherNote'),
      text: JSON.stringify(
        {
          mcpServers: {
            taskto: { url, headers: { Authorization: `Bearer ${value}` } },
          },
        },
        null,
        2,
      ),
    },
  ]
  return (
    <>
      <p className="settings-muted">{t('settings.tokens.setup.intro')}</p>
      <p className="settings-muted">{t.rich('settings.tokens.setup.endpoint', { url: <code>{url}</code> })}</p>
      {!token && <p className="settings-muted">{t('settings.tokens.setup.placeholder')}</p>}
      {snippets.map((s) => (
        <Panel
          key={s.label}
          as="section"
          plain
          className="settings-panel-body"
          aria-label={t('settings.tokens.setup.named', { name: s.label })}
        >
          <div className="settings-snippet-head">
            <div className="settings-section-titles">
              <Heading level={3} size="subsection">
                {s.label}
              </Heading>
              <p className="settings-section-help">{s.note}</p>
            </div>
            <CopyButton size="sm" text={s.text} name={t('settings.tokens.setup.theNamed', { name: s.label })} />
          </div>
          <pre>
            <code>{s.text}</code>
          </pre>
        </Panel>
      ))}
    </>
  )
}

function WidenToken({
  token,
  scope,
  hasPassword,
  widen,
  onClose,
}: {
  token: Token
  scope: keyof Scope
  hasPassword: boolean
  widen: (proof: Proof) => Promise<unknown>
  onClose: () => void
}) {
  const t = useT()
  const reauth = useReauth()
  const action = useAction()
  const formId = useId()
  const text = WIDENING[scope]
  const close = () => {
    if (action.busy) return
    reauth.clear()
    onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (action.busy || !reauth.ready) return
    if (await action.run(() => widen(reauth.take()))) onClose()
  }
  return (
    <Dialog
      open
      title={t(text.question, { name: token.name })}
      description={t(text.hint)}
      onClose={close}
      actions={
        <>
          <Button disabled={action.busy} onClick={close}>
            {t('common.cancel')}
          </Button>
          {hasPassword && (
            <Button type="submit" form={formId} variant="primary" loading={action.busy} disabled={!reauth.ready}>
              {t(text.allow)}
            </Button>
          )}
        </>
      }
    >
      {hasPassword ? (
        <form id={formId} className="settings-form" onSubmit={submit}>
          <p className="settings-muted">{t('settings.tokens.askAgain')}</p>
          {reauth.fields}
          <Alert error={action.error} />
        </form>
      ) : (
        <Notice tone="warning">{t('settings.tokens.noPassword')}</Notice>
      )}
    </Dialog>
  )
}

const NEEDS_PROOF = ['access_reauth_required', 'reauth_unavailable']

function EditAssistant({
  token,
  admin,
  operator,
  hasPassword,
  base,
  onClose,
}: {
  token: Token
  admin: boolean
  operator: boolean
  hasPassword: boolean
  base: string
  onClose: () => void
}) {
  const t = useT()
  const [grant, setGrant] = useState<Grant>(token.assistant ?? restricted)
  const action = useAction()
  const reauth = useReauth()
  const [asked, setAsked] = useState(false)
  const save = async () => {
    let refused = false
    const ok = await action.run(async () => {
      const body = {
        scope_revision: token.scope_revision,
        read_conversations: token.read_conversations,
        assistant: grant,
      }
      try {
        await api(`${base}/${token.id}`, { method: 'PATCH', body: { ...body, ...(asked && reauth.take()) } })
      } catch (e) {
        if (asked || !(e instanceof ApiError) || !NEEDS_PROOF.includes(e.code ?? '')) throw e
        refused = true
      }
    })
    if (refused) setAsked(true)
    else if (ok) onClose()
  }
  const change = (next: Grant) => {
    setGrant(next)
    setAsked(false)
    reauth.clear()
  }
  return (
    <Dialog
      open
      title={t('settings.tokens.editFor', { name: token.name })}
      onClose={() => {
        if (!action.busy) onClose()
      }}
      actions={
        <>
          <Button disabled={action.busy} onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button
            variant="primary"
            loading={action.busy}
            disabled={asked && !(hasPassword && reauth.ready)}
            onClick={save}
          >
            {t('settings.tokens.save')}
          </Button>
        </>
      }
    >
      <div className="settings-form">
        {!token.assistant && <Notice tone="warning">{t('settings.tokens.restrictHint')}</Notice>}
        <AssistantGrant admin={admin} operator={operator} value={grant} onChange={change} disabled={action.busy} />
        {asked && hasPassword && (
          <>
            <p className="settings-muted">{t('settings.tokens.askAgain')}</p>
            {reauth.fields}
          </>
        )}
        {asked && !hasPassword && <Notice tone="warning">{t('settings.tokens.noPassword')}</Notice>}
        <Alert error={action.error} />
      </div>
    </Dialog>
  )
}
