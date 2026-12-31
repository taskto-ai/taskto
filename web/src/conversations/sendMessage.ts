import { api, type SendReply } from '../api'
import { browserLocale } from '../i18n'
import type { FileRef } from './attachmentFiles'

export type WhenBusy = 'steer' | 'follow_up'

export function sendMessage(
  base: string,
  content: string,
  requestId: string,
  whenBusy?: WhenBusy,
  attachments: FileRef[] = [],
  headers?: Record<string, string>,
  delegate = false,
  isPrivate = false,
  codingAccount?: string,
) {
  return api<SendReply>(`${base}/messages`, {
    method: 'POST',
    headers,
    body: {
      content,
      ...(delegate ? { delegate: true } : {}),
      ...(codingAccount ? { coding_account: codingAccount } : {}),
      ...(isPrivate ? { private: true } : {}),
      request_id: requestId,
      browser_locale: browserLocale(),
      ...(attachments.length > 0 ? { attachments } : {}),
      ...(whenBusy ? { when_busy: whenBusy } : {}),
    },
  })
}

export function requestId(): string {
  return globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
}
