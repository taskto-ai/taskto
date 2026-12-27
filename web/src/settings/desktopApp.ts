export const inDesktopApp = (): boolean => /(^|\s)taskto-desktop\/\S/.test(navigator.userAgent)

export const pairLink = (server: string, code: string): string =>
  `taskto://pair?${new URLSearchParams({ server, code })}`
