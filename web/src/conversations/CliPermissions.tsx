import { type ReactNode, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  CLI_PRODUCTS,
  type CliName,
  type CliQuestion,
  type Conversation,
  errorText,
  type CliQuestions as Questions,
} from '../api'
import { COLUMNS } from '../boards/columns'
import { type T, useT } from '../i18n'
import { useLoad } from '../load'
import { useChanged } from '../memo'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Disclosure } from '../ui/Disclosure'
import { Menu, MenuButton, MenuItem, MenuList } from '../ui/Menu'
import { Notice } from '../ui/Notice'
import { Tooltip } from '../ui/Tooltip'
import { waitingChanged } from '../waiting/useWaiting'
import { DefaultPermissionItems, useDefaultPermission } from './NewChatDefaults'
import { type AskingChild, controlOf, ToolApprovalCard } from './ToolApprovalCard'
import { ToolbarMark } from './ToolbarMark'
import type { ToolUse } from './transcript'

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

const actions = [
  'create_card',
  'update_card',
  'move_card',
  'comment_card',
  'set_blocked',
  'unblock_card',
  'archive_card',
  'restore_card',
  'create_board',
  'update_board',
  'archive_board',
  'restore_board',
  'create_doc',
  'write_doc',
  'move_doc',
  'delete_doc',
  'restore_doc',
  'create_app',
  'update_app',
  'archive_app',
  'restore_app',
  'publish_app',
  'duplicate_app',
  'install_app_template',
  'install_gallery_app',
  'run_app_action',
] as const

function name(value: string | undefined, t: T) {
  const text = value?.replace(/[\p{Cc}\p{Bidi_Control}\p{Zl}\p{Zp}]/gu, ' ').trim()
  if (!text) return t('conversations.question.unavailable')
  const chars = Array.from(text)
  const shown = chars.length > 96 ? `${chars.slice(0, 64).join('')}…${chars.slice(-31).join('')}` : text
  return <bdi className="ui-chat-question-name">{t('conversations.question.quoted', { name: shown })}</bdi>
}

function permissionAction(q: CliQuestion, cli: string, t: T) {
  const a = q.action
  if (!a || (q.kind && q.kind !== 'other')) return null
  const kind = actions.find((k) => k === a.kind)
  if (!kind) return null
  const title = t(`conversations.question.action.${kind}`, { cli })
  if (!a.name && !a.space && !a.board) return { title, detail: t('conversations.question.missing') }
  const subject = name(a.name, t)
  const item =
    a.to || kind === 'move_doc'
      ? t.rich('conversations.question.change', { from: subject, to: name(a.to, t) })
      : subject
  const space = a.personal ? t('knowledge.spaces.private') : name(a.space, t)
  const board = name(a.board, t)
  const column = COLUMNS.find((c) => c.id === a.column)
  switch (kind) {
    case 'create_card':
    case 'move_card':
    case 'restore_card':
      return {
        title,
        detail: t.rich('conversations.question.column', {
          item,
          board,
          column: column ? t(column.label) : t('conversations.question.unavailable'),
        }),
      }
    case 'update_card':
    case 'archive_card':
    case 'set_blocked':
    case 'unblock_card':
    case 'comment_card':
      return { title, detail: t.rich('conversations.question.board', { item, board }) }
    case 'run_app_action':
      return {
        title,
        detail: t.rich('conversations.question.operation', { operation: name(a.operation, t), item, space }),
      }
    default:
      return { title, detail: t.rich('conversations.question.space', { item, space }) }
  }
}

function QuestionBody({
  question,
  described,
  child,
}: {
  question: CliQuestion
  described: boolean
  child?: AskingChild
}) {
  const t = useT()
  const command = questionKind(question) === 'command'
  const input =
    question.input != null ? (
      <pre className="ui-chat-output" dir={command ? 'ltr' : 'auto'}>
        {question.input}
      </pre>
    ) : null
  const upfront = (command || !described) && input
  return (
    <>
      {upfront}
      {question.input_cut && <p>{t('conversations.approval.cutByCli')}</p>}
      <Disclosure
        look="text"
        label={controlOf(t, child)(t('conversations.question.details'))}
        summary={t('conversations.question.details')}
      >
        <div className="ui-chat-question-more">
          <p>{t('conversations.question.tool', { tool: question.tool })}</p>
          <p>{t('conversations.question.setting')}</p>
          {!upfront && input}
        </div>
      </Disclosure>
    </>
  )
}

const NO_CALLS: ToolUse[] = []

export function CliQuestions({
  url,
  cli,
  questions,
  calls = NO_CALLS,
  child,
  onGone,
  onAnswered,
}: {
  url: string
  cli?: CliName
  calls?: ToolUse[]
  questions: ReturnType<typeof useCliQuestions>
  child?: AskingChild
  onGone?: () => void
  onAnswered?: () => void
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
      onAnswered?.()
    } catch (e) {
      if (onGone && e instanceof ApiError && [403, 404, 409, 410].includes(e.status)) onGone()
      else setError(errorText(e))
    } finally {
      sending.current = false
      setBusy(null)
      reload()
      waitingChanged()
    }
  }
  const list = questions.data?.requests ?? []
  const named = controlOf(t, child)
  if (list.length === 0 && !error) return null
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {list.map((q) => {
        if (q.class && q.id.startsWith('ta_'))
          return <ToolApprovalCard key={q.id} question={q} calls={calls} busy={busy} child={child} onAnswer={answer} />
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
              {child?.head}
              {action && <p>{action.detail}</p>}
              <p>{t('conversations.question.explanation')}</p>
              <QuestionBody question={q} described={Boolean(action)} child={child} />
              <span className="ui-chat-question-actions">
                <Button
                  size="sm"
                  variant="primary"
                  aria-label={named(t('conversations.question.allow'))}
                  loading={busy?.id === q.id && busy.allow}
                  disabled={busy?.id === q.id && !busy.allow}
                  onClick={() => answer(q, true)}
                >
                  {t('conversations.question.allow')}
                </Button>
                <Button
                  size="sm"
                  aria-label={named(t('conversations.question.deny'))}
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
  const acting = t(cli ? 'conversations.allowAll.on' : 'conversations.allowAll.anyOn')
  const needed = cli === 'antigravity' ? t('conversations.allowAll.needed', { cli: CLI_PRODUCTS[cli] }) : null
  const asking = needed ?? t(cli ? 'conversations.permissions.askHelp' : 'conversations.permissions.anyAskHelp')
  return (
    <div className="ui-chat-permissions">
      <Menu align="start">
        <Tooltip content={allowAll ? acting : asking}>
          <MenuButton
            size="sm"
            className="ui-chat-toolbar-chip ui-chat-permissions-chip"
            data-mode={allowAll ? 'allow_all' : 'ask'}
            label={t('conversations.permissions.label')}
            mark={<ToolbarMark name={allowAll ? 'acts' : 'asks'} />}
            disabled={disabled}
            aria-busy={busy || undefined}
          >
            {allowAll ? t('conversations.permissions.allowAll') : t('conversations.permissions.ask')}
          </MenuButton>
        </Tooltip>
        <MenuList>
          <MenuItem checked={!allowAll} description={asking} onSelect={() => onPick(false)}>
            {t('conversations.permissions.askOption')}
          </MenuItem>
          {mayAllow && (
            <MenuItem checked={allowAll} description={acting} onSelect={() => onPick(true)}>
              {cli
                ? t('conversations.allowAll.label', { cli: CLI_PRODUCTS[cli] })
                : t('conversations.allowAll.anyLabel')}
            </MenuItem>
          )}
          <DefaultPermissionItems workspace={workspace} onSave={forNewChats.save} />
        </MenuList>
      </Menu>
      {!allowAll && needed && <span className="ui-chat-model-note">{needed}</span>}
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
