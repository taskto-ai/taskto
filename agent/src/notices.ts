const NOTICES = new Map<string, Map<string, string>>([
  [
    'agent_tool_denied',
    new Map([
      ['en', 'this workspace’s agent policy doesn’t allow external tools, which a coding agent is'],
      [
        'pt',
        'a política de agentes deste espaço de trabalho não permite ferramentas externas, e um agente de código é uma delas',
      ],
    ]),
  ],
  [
    'agent_antigravity_denied',
    new Map([
      [
        'en',
        'Antigravity can’t ask before it acts, and this workspace’s agent policy doesn’t let anyone allow everything',
      ],
      [
        'pt',
        'o Antigravity não consegue perguntar antes de agir, e a política de agentes deste espaço de trabalho não deixa ninguém permitir tudo',
      ],
    ]),
  ],
  [
    'budget_exceeded',
    new Map([
      ['en', 'it did not continue on this workspace’s account: your monthly spending limit is reached'],
      ['pt', 'não continuou na conta deste espaço de trabalho: o seu limite mensal de gastos foi atingido'],
    ]),
  ],
  [
    'stopped_on_computer',
    new Map([
      ['en', 'this turn was stopped on the computer it ran on'],
      ['pt', 'este turno foi parado no computador em que rodava'],
    ]),
  ],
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
