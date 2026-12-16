const NOTICES = new Map<string, Map<string, string>>([
  [
    'node_reconnecting',
    new Map([
      ['en', 'waiting for your Windows computer to reconnect'],
      ['pt', 'esperando o seu computador Windows reconectar'],
    ]),
  ],
])

export function noticeText(code: string | undefined, language: string, fallback: string): string {
  const [primary = ''] = language.split('-')
  return (code === undefined ? undefined : NOTICES.get(code)?.get(primary)) ?? fallback
}
