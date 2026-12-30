import { type ReactNode, useEffect, useRef, useState } from 'react'
import {
  api,
  CLI_PRODUCTS,
  type CliName,
  type CliQuestion,
  type Conversation,
  errorText,
  type CliQuestions as Questions,
} from '../api'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useChanged } from '../memo'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { DefaultPermissionItems, useDefaultPermission } from './NewChatDefaults'
import { permissionAction } from './PermissionAction'
import { ToolApprovalCard } from './ToolApprovalCard'

export const QUESTIONS_POLL_MS = 10_000

function questionKind(q: CliQuestion) {
  switch (q.kind) {
    case 'command':
      return 'command'
    case 'edit':
      return 'changeFile'
    case 'read':
      return 'readFile'
    case 'web':
      return 'openPage'
    case 'other':
      return 'unknown'
  }
  switch (q.tool) {
    case 'Bash':
      return 'command'
    case 'Edit':
    case 'Write':
      return 'changeFile'
    case 'Read':
      return 'readFile'
    case 'WebFetch':
      return 'openPage'
    default:
      return 'unknown'
  }
}

export function useCliQuestions(url: string, trigger: string, running: boolean, enabled: boolean) {
  const questions = useLoad(
    () => (enabled ? api<Questions>(`${url}/cli-permissions`) : Promise.resolve({ requests: [] })),
    [url, enabled],
  )
  const reload = questions.reload
  const triggered = useChanged(trigger)
  if (triggered) reload()
  const waiting = (questions.data?.requests.length ?? 0) > 0
  useEffect(() => {
    if (!(running || waiting) || !enabled) return
    const timer = window.setInterval(reload, QUESTIONS_POLL_MS)
    return () => window.clearInterval(timer)
  }, [running, waiting, enabled, reload])
  return questions
}

function QuestionBody({ question }: { question: CliQuestion }) {
  const t = useT()
  const command = questionKind(question) === 'command'
  const input =
    question.input != null ? (
      <pre className="ui-chat-output" dir={command ? 'ltr' : 'auto'}>
        {question.input}
      </pre>
    ) : null
  const upfront = command && input
  return (
    <>
      {upfront}
      <details>
        <summary>{t('conversations.question.details')}</summary>
        <p>{t('conversations.question.tool', { tool: question.tool })}</p>
        <p>{t('conversations.question.setting')}</p>
        {!upfront && input}
      </details>
    </>
  )
}

export function CliQuestions({
  url,
  cli,
  questions,
}: {
  url: string
  cli?: CliName
  questions: ReturnType<typeof useCliQuestions>
}) {
  const t = useT()
  const reload = questions.reload
  const [busy, setBusy] = useState<{ id: string; allow: boolean } | null>(null)
  const [error, setError] = useState<string | null>(null)
  const sending = useRef(false)
  const answer = async (q: CliQuestion, allow: boolean) => {
    if (sending.current) return
    sending.current = true
    setBusy({ id: q.id, allow })
    setError(null)
    try {
      await api(`${url}/cli-permissions/${encodeURIComponent(q.id)}`, { method: 'POST', body: { allow } })
    } catch (e) {
      setError(errorText(e))
    } finally {
      sending.current = false
      setBusy(null)
      reload()
    }
  }
  const list = questions.data?.requests ?? []
  if (list.length === 0 && !error) return null
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {list.map((q) => {
        if (q.class && q.id.startsWith('ta_'))
          return <ToolApprovalCard key={q.id} question={q} busy={busy} onAnswer={answer} />
        if (!cli) return null
        const action = questionKind(q) === 'unknown' ? permissionAction(q, CLI_PRODUCTS[cli], t) : null
        return (
          <section
            key={q.id}
            className="ui-chat-question"
            aria-label={action?.title ?? t('conversations.question.label', { cli: CLI_PRODUCTS[cli], tool: q.tool })}
          >
            <Notice
              tone="warning"
              title={action?.title ?? t(`conversations.question.${questionKind(q)}`, { cli: CLI_PRODUCTS[cli] })}
            >
              {action && <p>{action.detail}</p>}
              <p>{t('conversations.question.explanation')}</p>
              <QuestionBody question={q} />
              <span className="ui-chat-question-actions">
                <Button
                  size="sm"
                  variant="primary"
                  loading={busy?.id === q.id && busy.allow}
                  disabled={busy?.id === q.id && !busy.allow}
                  onClick={() => answer(q, true)}
                >
                  {t('conversations.question.allow')}
                </Button>
                <Button
                  size="sm"
                  loading={busy?.id === q.id && !busy.allow}
                  disabled={busy?.id === q.id && busy.allow}
                  onClick={() => answer(q, false)}
                >
                  {t('conversations.question.deny')}
                </Button>
              </span>
            </Notice>
          </section>
        )
      })}
    </>
  )
}

export function CliPermissionsChip({
  conversation,
  url,
  cli,
  disabled,
  onChanged,
}: {
  conversation: Conversation
  url: string
  cli?: CliName | null
  disabled: boolean
  onChanged: () => void
}) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [confirmDialog, confirm] = useConfirm()
  const allowAll = conversation.cli_permissions === 'allow_all'
  const set = async (on: boolean) => {
    if (busy || on === allowAll) return
    if (
      on &&
      !(await confirm({
        title: cli
          ? t('conversations.allowAll.title', { cli: CLI_PRODUCTS[cli] })
          : t('conversations.allowAll.anyTitle'),
        body: cli
          ? t(cli === 'antigravity' ? 'conversations.allowAll.confirmAlways' : 'conversations.allowAll.confirm', {
              cli: CLI_PRODUCTS[cli],
            })
          : t('conversations.allowAll.anyConfirm'),
        confirmLabel: t('conversations.allowAll.confirmButton'),
        tone: 'danger',
      }))
    ) {
      return
    }
    setBusy(true)
    setError(null)
    try {
      await api(url, { method: 'PATCH', body: { cli_permissions: on ? 'allow_all' : 'ask' } })
      onChanged()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <PermissionMenu
      workspace={conversation.workspace_id}
      cli={cli}
      allowAll={allowAll}
      disabled={disabled}
      busy={busy}
      error={error}
      onPick={set}
    >
      {confirmDialog}
    </PermissionMenu>
  )
}

export function PermissionMenu({
  workspace,
  cli,
  allowAll,
  mayAllow = true,
  disabled,
  busy = false,
  error,
  onPick,
  children,
}: {
  workspace: number
  cli?: CliName | null
  allowAll: boolean
  mayAllow?: boolean
  disabled: boolean
  busy?: boolean
  error?: string | null
  onPick: (allowAll: boolean) => void
  children?: ReactNode
}) {
  const t = useT()
  const forNewChats = useDefaultPermission(workspace)
  return (
    <div className="ui-chat-permissions">
      <Menu align="start">
        <MenuButton
          size="sm"
          className="ui-chat-toolbar-chip ui-chat-permissions-chip"
          data-mode={allowAll ? 'allow_all' : 'ask'}
          label={t('conversations.permissions.label')}
          disabled={disabled}
          aria-busy={busy || undefined}
        >
          {allowAll ? t('conversations.permissions.allowAll') : t('conversations.permissions.ask')}
        </MenuButton>
        <MenuList>
          <MenuItem checked={!allowAll} onSelect={() => onPick(false)}>
            {t('conversations.permissions.askOption')}
          </MenuItem>
          {mayAllow && (
            <MenuItem checked={allowAll} onSelect={() => onPick(true)}>
              {cli
                ? t('conversations.allowAll.label', { cli: CLI_PRODUCTS[cli] })
                : t('conversations.allowAll.anyLabel')}
            </MenuItem>
          )}
          <DefaultPermissionItems workspace={workspace} onSave={forNewChats.save} />
        </MenuList>
      </Menu>
      {allowAll && (
        <span className="ui-chat-model-note">
          {t(cli ? 'conversations.allowAll.on' : 'conversations.allowAll.anyOn')}
        </span>
      )}
      {!allowAll && cli === 'antigravity' && (
        <span className="ui-chat-model-note">{t('conversations.allowAll.needed', { cli: CLI_PRODUCTS[cli] })}</span>
      )}
      {error && (
        <span role="alert" className="ui-chat-model-note" data-tone="danger">
          {error}
        </span>
      )}
      {children}
      {forNewChats.dialog}
    </div>
  )
}
