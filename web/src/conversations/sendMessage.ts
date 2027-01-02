import { api, type SendReply } from '../api'
import { browserLocale } from '../i18n'
import { waitingChanged } from '../waiting/useWaiting'
import type { FileRef } from './attachmentFiles'

export type WhenBusy = 'steer' | 'follow_up'

export type SendOptions = {
  whenBusy?: WhenBusy
  attachments?: FileRef[]
  headers?: Record<string, string>
  delegate?: boolean
  codingAccount?: string
  isPrivate?: boolean
  plain?: boolean
}

export function sendMessage(base: string, content: string, requestId: string, options: SendOptions = {}) {
  const { whenBusy, attachments = [], headers, delegate, codingAccount, isPrivate, plain } = options
  const sent = api<SendReply>(`${base}/messages`, {
    method: 'POST',
    headers,
    body: {
      content,
      ...(delegate ? { delegate: true } : {}),
      ...(codingAccount ? { coding_account: codingAccount } : {}),
      ...(plain ? { plain: true } : {}),
      ...(isPrivate ? { private: true } : {}),
      request_id: requestId,
      browser_locale: browserLocale(),
      ...(attachments.length > 0 ? { attachments } : {}),
      ...(whenBusy ? { when_busy: whenBusy } : {}),
    },
  })
  sent.then(waitingChanged, () => {})
  return sent
}

export function requestId(): string {
  return globalThis.crypto?.randomUUID?.() ?? `${Date.now()}-${Math.random().toString(36).slice(2)}`
}
