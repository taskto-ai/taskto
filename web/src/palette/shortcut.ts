const APPLE = /mac|iphone|ipad|ipod/i

export function shortcutKeys(): string {
  const nav = navigator as Navigator & { userAgentData?: { platform?: string } }
  const platform = nav.userAgentData?.platform || navigator.platform || ''
  return APPLE.test(platform) ? '⌘K' : 'Ctrl+K'
}
