import type { CliQuestion } from '../api'
import { COLUMNS } from '../boards/columns'
import type { T } from '../i18n'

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

export function permissionAction(q: CliQuestion, cli: string, t: T) {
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
