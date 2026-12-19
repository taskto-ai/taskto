import type { T } from '../i18n'

export function pushStrings(t: T): Record<string, string> {
  return {
    assistant_request: t('notifications.push.assistant_request'),
    approval_requested: t('notifications.push.approval_requested'),
    card_assigned: t('notifications.push.card_assigned'),
    card_due: t('notifications.push.card_due'),
    card_overdue: t('notifications.push.card_overdue'),
    card_comment: t('notifications.push.card_comment'),
    card_mention: t('notifications.push.card_mention'),
    document_mention: t('notifications.push.document_mention'),
    app_effect_failed: t('notifications.push.app_effect_failed'),
    app_reminder: t('notifications.push.app_reminder'),
    app_schedule_failed: t('notifications.push.app_schedule_failed'),
    integration_event: t('notifications.push.integration_event'),
    mailbox_login_refused: t('notifications.push.mailbox_login_refused'),
    limit_wait_ended: t('notifications.push.limit_wait_ended'),
    conversation_mention: t('notifications.push.conversation_mention'),
    conversation_shared: t('notifications.push.conversation_shared'),
    conversation_held_parts: t('notifications.push.conversation_held_parts'),
    conversation_note: t('notifications.push.conversation_note'),
    routine_finished: t('notifications.push.routine_finished'),
    routine_failed: t('notifications.push.routine_failed'),
    routine_disabled: t('notifications.push.routine_disabled'),
    budget_reached: t('notifications.push.budget_reached'),
    budget_member_reached: t('notifications.push.budget_member_reached'),
    gallery_reviewed: t('notifications.push.gallery_reviewed'),
    publication_form: t('notifications.push.publication_form'),
    node_wake: t('notifications.push.node_wake'),
    node_new_address: t('notifications.push.node_new_address'),
    changed: t('notifications.push.changed'),
  }
}
