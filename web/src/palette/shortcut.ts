import { useMediaQuery } from '../media'

const APPLE = /mac|iphone|ipad|ipod/i

export const NO_KEYBOARD = '(hover: none) and (pointer: coarse)'

export function shortcutKeys(): string {
  const nav = navigator as Navigator & { userAgentData?: { platform?: string } }
  const platform = nav.userAgentData?.platform || navigator.platform || ''
  return APPLE.test(platform) ? '⌘K' : 'Ctrl+K'
}

export function useShortcutHint(): string | null {
  const touchOnly = useMediaQuery(NO_KEYBOARD)
  return touchOnly ? null : shortcutKeys()
}
