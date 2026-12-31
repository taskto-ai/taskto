import { BROWSER, liveSocket } from '../api'

export type RFB = EventTarget & {
  viewOnly: boolean
  scaleViewport: boolean
  resizeSession: boolean
  focusOnClick: boolean
  background: string
  disconnect(): void
  focus(options?: FocusOptions): void
}

export type RFBConstructor = new (target: HTMLElement, channel: WebSocket) => RFB

export const NOVNC_URL = '/vendor/novnc/core/rfb.js'

let loading: Promise<RFBConstructor> | null = null

export function loadRFB(): Promise<RFBConstructor> {
  loading ??= import(/* @vite-ignore */ NOVNC_URL).then((m: { default: RFBConstructor }) => m.default)
  loading.catch(() => {
    loading = null
  })
  return loading
}

export const LIVE_PROTOCOL = 'taskto-live-2'

export const openLive = (): WebSocket => liveSocket(`${BROWSER}/live`, [LIVE_PROTOCOL])
