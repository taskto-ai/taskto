import { readdirSync, readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import ptBR from './locales/pt-BR'

const allowed = new Set([
  'palette.keywords.goApps',
  'palette.keywords.buildApp',
  'palette.keywords.notifications',
  'settings.server.providers.scopesHint',
])

function strings(value: unknown, path: string, out: Map<string, string>) {
  if (typeof value === 'string') {
    out.set(path, value)
  } else if (value && typeof value === 'object') {
    for (const [key, child] of Object.entries(value)) {
      strings(child, path ? `${path}.${key}` : key, out)
    }
  }
  return out
}

function plain(text: string) {
  return text
    .replace(/\{[^}]*\}/g, '')
    .split(/[<>]/)
    .filter((_, index) => index % 2 === 0)
    .join(' ')
    .replace(/\(docs\/[^)]*\)/g, '')
    .replace(/\S*@\S*/g, '')
    .replace(/https?:\/\/\S+/g, '')
    .replace(/Google Workspace/g, '')
    .replace(/\bavi(?:ão|ões) de papel(?![\p{L}])/giu, '')
    .replace(/\.agents\/skills/g, '')
}

const mail = JSON.parse(readFileSync(new URL('../../../internal/mail/locales/pt-BR.json', import.meta.url), 'utf8'))

const packs = new URL('../../../internal/starterpacks/bundled/', import.meta.url)

function packStrings(value: unknown, path: string, out: Map<string, string>) {
  if (!value || typeof value !== 'object') return out
  for (const [key, child] of Object.entries(value)) {
    if (key === 'pt-BR') out.set(path, child)
    else packStrings(child, `${path}.${key}`, out)
  }
  return out
}

const bundled = readdirSync(packs).flatMap((file) => [
  ...packStrings(JSON.parse(readFileSync(new URL(file, packs), 'utf8')), `packs.${file}`, new Map()),
])

const all = new Map([...strings(ptBR, '', new Map()), ...strings(mail, 'mail', new Map()), ...bundled])

function found(pattern: RegExp, extra: Set<string> = allowed) {
  const hits: string[] = []
  for (const [path, text] of all) {
    if (!extra.has(path) && pattern.test(plain(text))) hits.push(path)
  }
  return hits
}

const templates = new URL('../../../internal/apps/templates/pt-BR/', import.meta.url)

const installed = new Map(
  readdirSync(templates).map((file) => [
    file.replace('.json', '').replaceAll('-', '_'),
    JSON.parse(readFileSync(new URL(file, templates), 'utf8')),
  ]),
)

for (const [id, text] of installed) strings(text, `templates.${id}`, all)

test('an app template is installed under the name and description its picker shows', () => {
  const { templates: picker } = (ptBR as unknown as { apps: { templates: Record<string, unknown> } }).apps
  const own = [...installed].map(([id, { name, description }]) => [id, { name, description }])
  expect(Object.fromEntries(own)).toEqual(picker.items)
})

const variants: [string, RegExp][] = [
  ['workspace', /workspace/i],
  ['aplicativo', /aplicativ|aplicaç/i],
  ['email without a hyphen', /(?<![-\w])emails?\b/i],
  ['papel for role', /\bpap(?:el|éis)\b/i],
  ['visualizador for reader', /visualizador/i],
  ['construtor for builder', /construtor/i],
  ['pesquisar for search', /pesquis/i],
  ['pré-visualizar for preview', /pré-?visualiz|visualizar/i],
  ['skill for habilidade', /\bskills?\b/i],
]

for (const [name, pattern] of variants) {
  test(`pt-BR never says ${name}`, () => {
    expect(found(pattern)).toEqual([])
  })
}

test('the paper of a paper plane is not a role, and papel for a role is still caught', () => {
  const papel = variants.find(([name]) => name === 'papel for role')?.[1] as RegExp
  expect(papel.test(plain('Avião de papel'))).toBe(false)
  for (const role of ['Papel', 'O papel de leitor', 'Dois papéis', 'Avião de papel com o papel de leitor']) {
    expect(papel.test(plain(role)), role).toBe(true)
  }
})

test('pt-BR reads the text of the bundled starter packs too', () => {
  expect(bundled.length).toBeGreaterThan(10)
})

test('pt-BR names the chosen words once', () => {
  const pt = ptBR as unknown as {
    settings: { members: Record<string, string>; spaces: Record<string, string> }
    apps: { roles: Record<string, string>; markdownInput: Record<string, string> }
    shell: Record<string, string>
  }
  expect(pt.settings.members.role).toBe('Função')
  expect(pt.settings.spaces.viewerBody).toContain('Um leitor')
  expect(pt.apps.roles.builder).toBe('Criador')
  expect(pt.apps.roles.open).toBe('Funções')
  expect(pt.apps.markdownInput.preview).toBe('Prévia')
  expect(pt.shell.newWorkspaceHelp).toContain('espaço de trabalho')
})

const devices = new Set([
  'apps.barcode.decoderStopped',
  'conversations.computers.help.offline',
  'conversations.model.note.cli_computer_offline',
  'errors.browser_node_offline',
  'errors.browser_route_node_offline',
  'errors.cli_node_offline',
  'errors.cli_worker_closing',
  'errors.live_closed',
  'settings.cliAccounts.place.offlineHelp',
  'settings.cliAccounts.place.signingInOn',
])

test('pt-BR switches settings on and off with Ativar and Desativar, and Ligar only for a device', () => {
  expect(found(/(?<![\p{L}])(?:des)?lig(?:ad|ar|ue|ou|a|á)/iu, devices)).toEqual([])
})

const technical = new Set([
  'apps.effects.reply.integration_credentials_refused',
  'errors.conversation_shared_cli',
  'settings.about.updates.reasons.registry',
  'settings.cliAccounts.ownLogin',
  'settings.switching.warning',
  'settings.computers.consent',
  'browser.location.filter',
])

test('pt-BR says Entrar and Sair, and login only in the technical sentences', () => {
  expect(found(/\blogins?\b|\blogou\b|\blogar\b|\blogad/i, technical)).toEqual([])
})

const signInVariants: [string, RegExp][] = [
  [
    'conectado for a person who signed in',
    /você (?:está|continua) conectad|conectad[oa]s? (?:como|em \{date\}|com sua conta)/i,
  ],
  [
    'desconectar for signing someone out',
    /desconecta (?:você|a pessoa)|você é desconectad|desconectados? por alguns|membros desconectados|será desconectada/i,
  ],
  ['membros conectados for signed-in members', /membros conectados|pessoa conectada|membro conectado/i],
  [
    'entrada for signing in',
    /\b(?:voltar|ir) para entrar|concluir a entrada|entrada por senha|links de entrada|tentativa de entrada|limites de entrada|provedores de entrada|contas e entrada|sem login/i,
  ],
  ['login único for single sign-on', /login único/i],
]

for (const [name, pattern] of signInVariants) {
  test(`pt-BR never says ${name}`, () => {
    expect(found(pattern)).toEqual([])
  })
}

const genderVariants: [string, RegExp][] = [
  ['Você foi mencionado', /você foi mencionad/i],
  ['Você foi convidado', /você foi convidad/i],
  ['Obrigado for a thank-you', /\bobrigad[oa]\b/i],
  ['administrador or admin as the person', /\badministradores?\b|\b(?:um|o|do|ao|seu|outro) admin\b/i],
  ['torná-lo', /torná-lo|torná-la/i],
  ['você mesmo', /\b(?:você|eu) mesm[oa]\b/i],
  ['Como operador', /\bcomo operador\b/i],
]

for (const [name, pattern] of genderVariants) {
  test(`pt-BR never says ${name}`, () => {
    expect(found(pattern)).toEqual([])
  })
}

test('pt-BR names the chosen sign-in, gender-neutral and on-off words once', () => {
  const pt = ptBR as unknown as {
    shell: Record<string, string>
    auth: { login: Record<string, string>; invite: Record<string, string> }
    notifications: { push: Record<string, string>; settings: { onBadge: string; offBadge: string } }
    settings: {
      members: { roles: Record<string, string>; promoteQuestion: string }
      twoFactor: Record<string, string>
      cliAccounts: Record<string, string>
    }
  }
  expect(pt.shell.signOut).toBe('Sair')
  expect(pt.auth.login.submit).toBe('Entrar')
  expect(pt.auth.invite.loggedInAs).toContain('Você entrou como')
  expect(pt.notifications.push.card_mention).toBe('Mencionaram você em um comentário')
  expect(pt.notifications.settings.onBadge).toBe('Ativado')
  expect(pt.notifications.settings.offBadge).toBe('Desativado')
  expect(pt.settings.members.roles.admin).toBe('Pessoa administradora')
  expect(pt.settings.twoFactor.turnOffQuestion).toContain('Desativar')
  expect(pt.settings.members.promoteQuestion).toBe('Tornar {name} uma pessoa administradora?')
  expect(pt.settings.cliAccounts.methodUnknown).toBe('Entrou')
  expect(mail.messages.notification_card_mention.subject).toBe('Mencionaram você em um comentário')
  expect(mail.messages.notification_card_mention.title).toBe('{by} mencionou você em um comentário')
  expect(mail.messages.invite.title).toContain('Convidaram você')
})
