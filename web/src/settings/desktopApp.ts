export const inDesktopApp = (): boolean => /(^|\s)taskto-desktop\/\S/.test(navigator.userAgent)

export const pairLink = (server: string, code: string): string =>
  `taskto://pair?${new URLSearchParams({ server, code })}`

export const FOLDERS_LINK = 'taskto://folders'

export const opensFolders = (): boolean => inDesktopApp() && /\staskto-folders\/1(\s|$)/.test(navigator.userAgent)
