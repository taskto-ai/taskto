const PAGE = /^\/p\/([^/]+)\/?$/

export function publicToken(pathname: string): string | null {
  return PAGE.exec(pathname)?.[1] ?? null
}
