export function shortcutKeys(): string {
  const nav = navigator as Navigator & { userAgentData?: { platform?: string } }
  const platform = nav.userAgentData?.platform || navigator.platform || ''
  return /mac/i.test(platform) ? '⌘K' : 'Ctrl+K'
}
