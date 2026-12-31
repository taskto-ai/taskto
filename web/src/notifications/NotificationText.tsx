import type { ReactNode } from 'react'
import { shownTyped } from '../apps/RecordParts'
import { type Format, has, type Key, type T, useFormat, useT } from '../i18n'
import type { NotificationItem } from './api'

type Params = Record<string, string>

export interface NotificationText {
  sentence: ReactNode
  after: string | null
  place: string
}

const PLACES: Partial<Record<NotificationItem['kind'], string>> = {
  card_assigned: 'board',
  card_comment: 'board',
  card_mention: 'board',
  card_due: 'board',
  card_overdue: 'board',
  document_mention: 'space',
  app_reminder: 'app',
  publication_form: 'app',
}

const ROUTINES = ['routine_finished', 'routine_failed']

function object(text: ReactNode) {
  return <span className="ui-inbox-object">{text}</span>
}

function effectRecord(params: Params, f: Format, t: T): string {
  const label = params.record ? shownTyped(params.record, params.record_type ?? 'string', f, t) : ''
  return label || t('apps.records.record', { id: params.record_id })
}

export function useNotificationText(item: NotificationItem): NotificationText {
  const t = useT()
  const f = useFormat()
  const params: Params = { ...item.params }
  const shown = {
    ...params,
    due: params.due ? f.calendarDate(params.due) : '',
    by: params.by || t('notifications.someone'),
    title: params.title === '' ? t('conversations.untitledShort') : (params.title ?? ''),
    object,
  }
  const place = (PLACES[item.kind] && params[PLACES[item.kind] ?? '']) || ''
  if (item.kind === 'conversation_permission' && params.state !== 'waiting') {
    return {
      sentence: t(params.state === 'closed' ? 'notifications.permissionClosed' : 'notifications.permissionUnknown'),
      after: null,
      place,
    }
  }
  if (item.kind === 'conversation_question' && params.state === 'closed') {
    return { sentence: t.rich('notifications.questionClosed', shown), after: null, place }
  }
  if (item.kind === 'conversation_browser' && params.state === 'closed') {
    return { sentence: t.rich('notifications.browserClosed', shown), after: null, place }
  }
  if (item.kind === 'conversation_finished' && (params.result === 'failed' || params.result === 'stopped')) {
    return { sentence: t.rich(`notifications.kind.conversation_${params.result}`, shown), after: null, place }
  }
  if (item.kind === 'assistant_request' && params.action)
    return {
      sentence: t.rich(
        params.action === 'switch_cli_account' ? 'notifications.switchRequest' : 'notifications.routineRequest',
        shown,
      ),
      after: null,
      place,
    }
  if (item.kind === 'gallery_reviewed' && params.decision) {
    return {
      sentence: t(
        params.decision === 'approved' ? 'settings.skills.review.bellApproved' : 'settings.skills.review.bellRefused',
      ),
      after: null,
      place,
    }
  }
  if (item.kind === 'routine_disabled' && params.reason === 'restore' && !params.title) {
    return { sentence: t('notifications.routinesRestored'), after: t('notifications.routinesRestoredHelp'), place }
  }
  if (item.kind === 'app_effect_failed') {
    const detailed = params.record_id && has(`notifications.step.${params.effect_kind}`)
    if (detailed) {
      return {
        sentence: t.rich('notifications.effectFailedDetail', {
          ...shown,
          step: t(`notifications.step.${params.effect_kind}` as Key),
          record: effectRecord(params, f, t),
        }),
        after: t('notifications.after.app_effect_detail'),
        place,
      }
    }
  }
  const refusedClass = `settings.agentActivity.approvals.classes.${params.class}`
  const after =
    item.kind === 'routine_failed' && params.reason === 'agent_approval_unavailable' && has(refusedClass)
      ? t('errors.agent_approval_unavailable', { class: t(refusedClass as Key) })
      : ROUTINES.includes(item.kind) && params.note
        ? params.note
        : has(`notifications.after.${item.kind}`)
          ? t(`notifications.after.${item.kind}` as Key)
          : null
  return { sentence: t.rich(`notifications.kind.${item.kind}` as Key, shown), after, place }
}
